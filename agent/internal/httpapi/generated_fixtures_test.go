// The Go half of the shared generated-files fixtures (#70). The
// TypeScript half is packages/schema/src/generated-fixtures.test.ts and
// reads the same file, so what the agent sends and takes and what the
// browser parses and sends are held to the same cases.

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
	// generatedFixtures is the one set of fixtures, outside the Go module.
	generatedFixtures = "../../../schema/fixtures/generated-responses.json"
	// generatedSchemaCopy is the copy of schema/generated.schema.json
	// generation writes beside the generated structs, for these tests only.
	generatedSchemaCopy = "generated.schema.json"
	generatedSchemaID   = "https://github.com/zssvaidar/kpv/schema/generated.schema.json"
)

type generatedFixtureFile struct {
	Previews          directoryFixtureSet `json:"previews"`
	Requests          directoryFixtureSet `json:"requests"`
	Reports           directoryFixtureSet `json:"reports"`
	Errors            directoryFixtureSet `json:"errors"`
	PairingViolations struct {
		Previews []directoryFixtureCase `json:"previews"`
		Requests []directoryFixtureCase `json:"requests"`
		Reports  []directoryFixtureCase `json:"reports"`
		Errors   []directoryFixtureCase `json:"errors"`
	} `json:"pairingViolations"`
}

// generatedSchemaSet is every shape in the generated schema, compiled.
type generatedSchemaSet struct {
	preview, request, report, failure *jsonschema.Schema
}

func generatedSchemas(t *testing.T) generatedSchemaSet {
	t.Helper()
	raw, err := os.ReadFile(generatedSchemaCopy)
	if err != nil {
		t.Fatalf("read the generated schema copy: %v", err)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode the generated schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(generatedSchemaID, document); err != nil {
		t.Fatalf("add the generated schema: %v", err)
	}
	compile := func(location string) *jsonschema.Schema {
		schema, err := compiler.Compile(generatedSchemaID + location)
		if err != nil {
			t.Fatalf("compile %s: %v", location, err)
		}
		return schema
	}
	return generatedSchemaSet{
		preview: compile(""),
		request: compile("#/$defs/generatedResolveRequest"),
		report:  compile("#/$defs/generatedReport"),
		failure: compile("#/$defs/generatedError"),
	}
}

func loadGeneratedFixtures(t *testing.T) generatedFixtureFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(generatedFixtures))
	if err != nil {
		t.Fatalf("read the shared generated fixtures: %v", err)
	}
	var loaded generatedFixtureFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("decode the shared generated fixtures: %v", err)
	}
	for name, set := range map[string]directoryFixtureSet{
		"previews": loaded.Previews, "requests": loaded.Requests,
		"reports": loaded.Reports, "errors": loaded.Errors,
	} {
		if len(set.Valid) == 0 || len(set.Invalid) == 0 {
			t.Fatalf("the %s fixtures have %d valid and %d invalid cases, want some of each", name, len(set.Valid), len(set.Invalid))
		}
	}
	if len(loaded.PairingViolations.Previews) == 0 || len(loaded.PairingViolations.Requests) == 0 ||
		len(loaded.PairingViolations.Reports) == 0 || len(loaded.PairingViolations.Errors) == 0 {
		t.Fatal("there are no pairing violations, so the pairings are not tested")
	}
	return loaded
}

// generatedPairingsHold reports whether a shape keeps the pairings the
// schema states in words: a preview file's hash and texts by status, a
// choice's hash by action, a problem's generator exactly with
// generatorFailed, an at only on a blocked file, and an error's reason
// exactly with rootUnavailable.
func generatedPairingsHold(value any) bool {
	switch typed := value.(type) {
	case *GeneratedPreview:
		for _, file := range typed.Files {
			if !generatedPreviewFilePaired(file) {
				return false
			}
		}
		return true
	case *GeneratedResolveRequest:
		for _, choice := range typed.Choices {
			if choice.Action != GeneratedActionKeep && choice.ExpectedSha256 == nil {
				return false
			}
		}
		return true
	case *GeneratedReport:
		if typed.Problem != nil &&
			(typed.Problem.Kind == GeneratedProblemKindGeneratorFailed) != (typed.Problem.Generator != nil) {
			return false
		}
		for _, file := range typed.Files {
			if file.At != nil && file.Status != GeneratedStatusBlocked {
				return false
			}
		}
		return true
	case *GeneratedError:
		return (typed.Error == GeneratedErrorKindRootUnavailable) == (typed.Reason != nil)
	}
	return true
}

func generatedPreviewFilePaired(file GeneratedPreviewFile) bool {
	switch file.Status {
	case GeneratedPreviewStatusNotRegularFile, GeneratedPreviewStatusBlocked, GeneratedPreviewStatusFailed:
		return file.ExpectedSha256 == nil && file.DiskText == nil && file.GeneratedText == nil
	case GeneratedPreviewStatusOrphaned:
		return file.GeneratedText == nil && (file.DiskText == nil || file.ExpectedSha256 != nil)
	case GeneratedPreviewStatusModified, GeneratedPreviewStatusUnowned:
		return file.ExpectedSha256 != nil && (file.DiskText != nil) == (file.GeneratedText != nil)
	}
	return true
}

// A valid fixture passes the schema, parses into the generated struct, is
// still valid after a round trip and keeps the pairings; an invalid one
// is refused; a pairing violation passes the schema and breaks a pairing.
// A valid error's message is the handler table's.
func TestTheGeneratedFixturesHoldTheSchemaAndTheGeneratedStructs(t *testing.T) {
	t.Parallel()
	fixtures := loadGeneratedFixtures(t)
	schemas := generatedSchemas(t)
	for _, group := range []struct {
		name   string
		set    directoryFixtureSet
		schema *jsonschema.Schema
		into   func() any
	}{
		{"preview", fixtures.Previews, schemas.preview, func() any { return &GeneratedPreview{} }},
		{"request", fixtures.Requests, schemas.request, func() any { return &GeneratedResolveRequest{} }},
		{"report", fixtures.Reports, schemas.report, func() any { return &GeneratedReport{} }},
		{"error", fixtures.Errors, schemas.failure, func() any { return &GeneratedError{} }},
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
				if !generatedPairingsHold(into) {
					t.Errorf("breaks a pairing the schema states: %s", fixture.Body)
				}
				if failure, ok := into.(*GeneratedError); ok && generatedFailures[failure.Error].message != failure.Message {
					t.Errorf("the %s message is not the handler table's: %q", failure.Error, failure.Message)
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
		{fixtures.PairingViolations.Previews, schemas.preview, func() any { return &GeneratedPreview{} }},
		{fixtures.PairingViolations.Requests, schemas.request, func() any { return &GeneratedResolveRequest{} }},
		{fixtures.PairingViolations.Reports, schemas.report, func() any { return &GeneratedReport{} }},
		{fixtures.PairingViolations.Errors, schemas.failure, func() any { return &GeneratedError{} }},
	} {
		for _, fixture := range group.cases {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err != nil {
				t.Errorf("pairing violation %s should pass the schema: %v", fixture.Name, err)
			}
			into := group.into()
			if err := json.Unmarshal(fixture.Body, into); err != nil {
				t.Fatalf("%s does not parse: %v", fixture.Name, err)
			}
			if generatedPairingsHold(into) {
				t.Errorf("pairing violation %s keeps every pairing (%s)", fixture.Name, fixture.Why)
			}
		}
	}
}
