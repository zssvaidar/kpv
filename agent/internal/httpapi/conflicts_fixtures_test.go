// The Go half of the shared conflict fixtures (#44). The TypeScript half
// is packages/schema/src/conflicts-fixtures.test.ts and reads the same
// file, so what the agent sends and takes and what the browser parses
// and sends are held to the same cases.

package httpapi

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	// conflictFixtures is the one set of fixtures, outside the Go module.
	conflictFixtures = "../../../schema/fixtures/conflicts-responses.json"
	// conflictSchemaCopy is the copy of schema/conflicts.schema.json
	// generation writes beside the generated structs, for these tests only.
	conflictSchemaCopy = "conflicts.schema.json"
	conflictSchemaID   = "https://github.com/zssvaidar/kpv/schema/conflicts.schema.json"
)

type conflictFixtureFile struct {
	Requests          directoryFixtureSet `json:"requests"`
	Reports           directoryFixtureSet `json:"reports"`
	Resolved          directoryFixtureSet `json:"resolved"`
	Errors            directoryFixtureSet `json:"errors"`
	PairingViolations struct {
		Reports  []directoryFixtureCase `json:"reports"`
		Resolved []directoryFixtureCase `json:"resolved"`
		Errors   []directoryFixtureCase `json:"errors"`
	} `json:"pairingViolations"`
}

// conflictSchemaSet is every shape in the conflict schema, compiled.
type conflictSchemaSet struct {
	request, report, resolved, failure *jsonschema.Schema
}

func conflictSchemas(t *testing.T) conflictSchemaSet {
	t.Helper()
	raw, err := os.ReadFile(conflictSchemaCopy)
	if err != nil {
		t.Fatalf("read the generated schema copy: %v", err)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode the generated schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(conflictSchemaID, document); err != nil {
		t.Fatalf("add the generated schema: %v", err)
	}
	compile := func(location string) *jsonschema.Schema {
		schema, err := compiler.Compile(conflictSchemaID + location)
		if err != nil {
			t.Fatalf("compile %s: %v", location, err)
		}
		return schema
	}
	return conflictSchemaSet{
		request:  compile(""),
		report:   compile("#/$defs/conflictReport"),
		resolved: compile("#/$defs/conflictResolved"),
		failure:  compile("#/$defs/conflictError"),
	}
}

func loadConflictFixtures(t *testing.T) conflictFixtureFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(conflictFixtures))
	if err != nil {
		t.Fatalf("read the shared conflict fixtures: %v", err)
	}
	var loaded conflictFixtureFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("decode the shared conflict fixtures: %v", err)
	}
	for name, set := range map[string]directoryFixtureSet{
		"requests": loaded.Requests, "reports": loaded.Reports, "resolved": loaded.Resolved, "errors": loaded.Errors,
	} {
		if len(set.Valid) == 0 || len(set.Invalid) == 0 {
			t.Fatalf("the %s fixtures have %d valid and %d invalid cases, want some of each", name, len(set.Valid), len(set.Invalid))
		}
	}
	if len(loaded.PairingViolations.Reports) == 0 || len(loaded.PairingViolations.Resolved) == 0 || len(loaded.PairingViolations.Errors) == 0 {
		t.Fatal("there are no pairing violations, so the pairings are not tested")
	}
	return loaded
}

// conflictPairingsHold reports whether a shape keeps the pairings the
// schema states in words. A report's blocked flag is exactly whether a
// finding conflicts or fails to parse, or a file is not parsed; a
// resolved answer resolves at least one stage and carries a valid
// report; an error's reason and report are each present exactly with
// their kind.
func conflictPairingsHold(value any) bool {
	switch typed := value.(type) {
	case *ConflictReport:
		return reportHolds(typed)
	case *ConflictResolved:
		return typed.Resolved >= 1 && reportHolds(&typed.Report)
	case *ConflictError:
		return (typed.Error == ConflictErrorKindRootUnavailable) == (typed.Reason != nil) &&
			(typed.Error == ConflictErrorKindConflict) == (typed.Report != nil) &&
			(typed.Report == nil || reportHolds(typed.Report))
	default:
		return false
	}
}

// reportHolds reports whether a report keeps its files, hashes, messages
// and finding pairings.
func reportHolds(r *ConflictReport) bool {
	want := false
	for _, file := range r.Files {
		if file.State != ConflictFileStateParsed {
			want = true
		}
		for _, finding := range file.Findings {
			if finding.Outcome == ConflictOutcomeConflict || finding.Outcome == ConflictOutcomeParseFailed {
				want = true
			}
		}
	}
	if r.Blocked != want {
		return false
	}
	for i, file := range r.Files {
		if i > 0 && r.Files[i-1].Path >= file.Path {
			return false
		}
		hashed := file.State == ConflictFileStateParsed || file.State == ConflictFileStateParseFailed
		if (file.Sha256 != nil) != hashed {
			return false
		}
		if len(file.Messages) != 0 && file.State != ConflictFileStateParseFailed {
			return false
		}
		for _, finding := range file.Findings {
			if (finding.OpaqueBlockID != nil) != (finding.Reason == ConflictReasonOpaqueAdjacent) {
				return false
			}
			if finding.BlockID == nil && (finding.Graph != nil || finding.Source != nil) {
				return false
			}
			if (finding.Graph != nil || finding.Source != nil) && finding.BlockID == nil {
				return false
			}
		}
	}
	return true
}

func TestTheConflictFixturesHoldTheSchemaAndTheGeneratedStructs(t *testing.T) {
	t.Parallel()
	fixtures := loadConflictFixtures(t)
	schemas := conflictSchemas(t)
	for _, group := range []struct {
		name   string
		set    directoryFixtureSet
		schema *jsonschema.Schema
		into   func() any
		paired bool
	}{
		{"request", fixtures.Requests, schemas.request, func() any { return &ConflictResolveRequest{} }, false},
		{"report", fixtures.Reports, schemas.report, func() any { return &ConflictReport{} }, true},
		{"resolved", fixtures.Resolved, schemas.resolved, func() any { return &ConflictResolved{} }, true},
		{"error", fixtures.Errors, schemas.failure, func() any { return &ConflictError{} }, true},
	} {
		for _, fixture := range group.set.Valid {
			t.Run(group.name+"/"+fixture.Name, func(t *testing.T) {
				if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err != nil {
					t.Fatalf("should be valid (%s): %v", fixture.Why, err)
				}
				into := group.into()
				if err := json.Unmarshal(fixture.Body, into); err != nil {
					t.Fatalf("does not parse into the generated struct: %v", err)
				}
				again, err := json.Marshal(into)
				if err != nil {
					t.Fatalf("does not marshal back: %v", err)
				}
				if err := group.schema.Validate(decodeDocument(t, again)); err != nil {
					t.Fatalf("not valid after a round trip (%s): %v", again, err)
				}
				if group.paired && !conflictPairingsHold(into) {
					t.Errorf("breaks a pairing the schema states: %s", fixture.Body)
				}
			})
		}
		for _, fixture := range group.set.Invalid {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err == nil {
				t.Errorf("%s %s should be invalid (%s), and the schema accepted it", group.name, fixture.Name, fixture.Why)
			}
		}
	}
	for _, group := range []struct {
		cases  []directoryFixtureCase
		schema *jsonschema.Schema
		into   func() any
	}{
		{fixtures.PairingViolations.Reports, schemas.report, func() any { return &ConflictReport{} }},
		{fixtures.PairingViolations.Resolved, schemas.resolved, func() any { return &ConflictResolved{} }},
		{fixtures.PairingViolations.Errors, schemas.failure, func() any { return &ConflictError{} }},
	} {
		for _, fixture := range group.cases {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err != nil {
				t.Errorf("pairing violation %s should pass the schema: %v", fixture.Name, err)
			}
			into := group.into()
			if err := json.Unmarshal(fixture.Body, into); err != nil {
				t.Fatalf("%s does not parse: %v", fixture.Name, err)
			}
			if conflictPairingsHold(into) {
				t.Errorf("pairing violation %s keeps every pairing (%s)", fixture.Name, fixture.Why)
			}
		}
	}
}
