// The Go half of the shared import fixtures (#96, slice B). The
// TypeScript half is packages/schema/src/import-fixtures.test.ts and
// reads the same file, so what the agent sends and takes and what the
// browser parses and sends are held to the same cases. An answer's
// pipeline is also checked against pipeline.schema.json's
// $defs/mappedPipeline, because a $ref cannot reach that file from the
// import schema, and so are a graph's pipeline and a refusal's (#97).

package httpapi

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

const (
	// importFixtures is the one set of fixtures, outside the Go module.
	importFixtures = "../../../schema/fixtures/import-responses.json"
	// importSchemaCopy is the copy of schema/import.schema.json
	// generation writes beside the generated structs, for these tests only.
	importSchemaCopy = "import.schema.json"
	importSchemaID   = "https://github.com/zssvaidar/kpv/schema/import.schema.json"
)

type importFixtureFile struct {
	Requests          directoryFixtureSet `json:"requests"`
	Lists             directoryFixtureSet `json:"lists"`
	Detections        directoryFixtureSet `json:"detections"`
	Answers           directoryFixtureSet `json:"answers"`
	Errors            directoryFixtureSet `json:"errors"`
	EditRequests      directoryFixtureSet `json:"editRequests"`
	Graphs            directoryFixtureSet `json:"graphs"`
	EditErrors        directoryFixtureSet `json:"editErrors"`
	PairingViolations struct {
		Lists      []directoryFixtureCase `json:"lists"`
		Detections []directoryFixtureCase `json:"detections"`
		Errors     []directoryFixtureCase `json:"errors"`
		EditErrors []directoryFixtureCase `json:"editErrors"`
	} `json:"pairingViolations"`
}

// importSchemaSet is every shape in the import schema, compiled.
type importSchemaSet struct {
	request, list, detection, answer, failure *jsonschema.Schema
	editRequest, graph, editFailure           *jsonschema.Schema
	mapped                                    *jsonschema.Schema
}

func importSchemas(t *testing.T) importSchemaSet {
	t.Helper()
	raw, err := os.ReadFile(importSchemaCopy)
	if err != nil {
		t.Fatalf("read the generated schema copy: %v", err)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode the generated schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(importSchemaID, document); err != nil {
		t.Fatalf("add the generated schema: %v", err)
	}
	compile := func(location string) *jsonschema.Schema {
		schema, err := compiler.Compile(importSchemaID + location)
		if err != nil {
			t.Fatalf("compile %s: %v", location, err)
		}
		return schema
	}
	pipelineDocument, err := jsonschema.UnmarshalJSON(bytes.NewReader(pipeline.SchemaJSON()))
	if err != nil {
		t.Fatalf("decode the pipeline schema: %v", err)
	}
	pipelineCompiler := jsonschema.NewCompiler()
	const pipelineSchemaID = "https://github.com/zssvaidar/kpv/schema/pipeline.schema.json"
	if err := pipelineCompiler.AddResource(pipelineSchemaID, pipelineDocument); err != nil {
		t.Fatalf("add the pipeline schema: %v", err)
	}
	mapped, err := pipelineCompiler.Compile(pipelineSchemaID + "#/$defs/mappedPipeline")
	if err != nil {
		t.Fatalf("compile $defs/mappedPipeline: %v", err)
	}
	return importSchemaSet{
		request:   compile(""),
		list:      compile("#/$defs/importableList"),
		detection: compile("#/$defs/importDetection"),
		answer:    compile("#/$defs/importAnswer"),
		failure:   compile("#/$defs/importError"),
		mapped:    mapped,

		editRequest: compile("#/$defs/importEditRequest"),
		graph:       compile("#/$defs/importGraph"),
		editFailure: compile("#/$defs/importEditError"),
	}
}

func loadImportFixtures(t *testing.T) importFixtureFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(importFixtures))
	if err != nil {
		t.Fatalf("read the shared import fixtures: %v", err)
	}
	var loaded importFixtureFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("decode the shared import fixtures: %v", err)
	}
	for name, set := range map[string]directoryFixtureSet{
		"requests": loaded.Requests, "lists": loaded.Lists, "detections": loaded.Detections,
		"answers": loaded.Answers, "errors": loaded.Errors,
		"editRequests": loaded.EditRequests, "graphs": loaded.Graphs, "editErrors": loaded.EditErrors,
	} {
		if len(set.Valid) == 0 || len(set.Invalid) == 0 {
			t.Fatalf("the %s fixtures have %d valid and %d invalid cases, want some of each", name, len(set.Valid), len(set.Invalid))
		}
	}
	if len(loaded.PairingViolations.Lists) == 0 || len(loaded.PairingViolations.Detections) == 0 || len(loaded.PairingViolations.Errors) == 0 ||
		len(loaded.PairingViolations.EditErrors) == 0 {
		t.Fatal("there are no pairing violations, so the pairings are not tested")
	}
	return loaded
}

// importPairingsHold reports whether a shape keeps the pairings the
// schema states in words: a list root's reason exactly when it is
// unavailable (and then no directories), a detection's message exactly
// when its outcome is not found (and candidates exactly when found),
// an error's reason exactly when rootUnavailable, and an edit error's
// reason exactly when rootUnavailable and refusal exactly when refused.
func importPairingsHold(value any) bool {
	switch typed := value.(type) {
	case *ImportableList:
		for _, root := range typed.Roots {
			if root.Available == (root.Reason != nil) {
				return false
			}
			if !root.Available && len(root.Directories) != 0 {
				return false
			}
		}
		return true
	case *ImportDetection:
		if (typed.Outcome == ImportOutcomeFound) != (len(typed.Candidates) > 0) {
			return false
		}
		return (typed.Outcome == ImportOutcomeFound) == (typed.Message == nil)
	case *ImportError:
		return (typed.Error == ImportErrorKindRootUnavailable) == (typed.Reason != nil)
	case *ImportEditError:
		return (typed.Error == ImportEditErrorKindRootUnavailable) == (typed.Reason != nil) &&
			(typed.Error == ImportEditErrorKindRefused) == (typed.Refusal != nil)
	}
	return true
}

func TestTheImportFixturesHoldTheSchemaAndTheGeneratedStructs(t *testing.T) {
	t.Parallel()
	fixtures := loadImportFixtures(t)
	schemas := importSchemas(t)
	for _, group := range []struct {
		name   string
		set    directoryFixtureSet
		schema *jsonschema.Schema
		into   func() any
	}{
		{"request", fixtures.Requests, schemas.request, func() any { return &ImportRequest{} }},
		{"list", fixtures.Lists, schemas.list, func() any { return &ImportableList{} }},
		{"detection", fixtures.Detections, schemas.detection, func() any { return &ImportDetection{} }},
		{"answer", fixtures.Answers, schemas.answer, func() any { return &ImportAnswer{} }},
		{"error", fixtures.Errors, schemas.failure, func() any { return &ImportError{} }},
		{"editRequest", fixtures.EditRequests, schemas.editRequest, func() any { return &ImportEditRequest{} }},
		{"graph", fixtures.Graphs, schemas.graph, func() any { return &ImportGraph{} }},
		{"editError", fixtures.EditErrors, schemas.editFailure, func() any { return &ImportEditError{} }},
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
				if !importPairingsHold(into) {
					t.Errorf("breaks a pairing the schema states: %s", fixture.Body)
				}
				if answer, ok := into.(*ImportAnswer); ok {
					encoded, err := json.Marshal(answer.Pipeline)
					if err != nil {
						t.Fatalf("the answer's pipeline does not marshal: %v", err)
					}
					if err := schemas.mapped.Validate(decodeDocument(t, encoded)); err != nil {
						t.Errorf("the answer's pipeline is not a mappedPipeline (%s): %v", fixture.Why, err)
					}
				}
				if graph, ok := into.(*ImportGraph); ok {
					holdsMapped(t, schemas, graph.Pipeline, fixture.Why)
				}
				if failure, ok := into.(*ImportEditError); ok {
					if failure.Refusal != nil && failure.Refusal.Pipeline != nil {
						holdsMapped(t, schemas, failure.Refusal.Pipeline, fixture.Why)
					}
					if failure.Message != importEditFailures[failure.Error].message {
						t.Errorf("the %s message %q is not the handler table's sentence", failure.Error, failure.Message)
					}
				}
				if failure, ok := into.(*ImportError); ok && !importMessageMatches(failure) {
					t.Errorf("the %s message %q is not the handler table's or the missing program's sentence", failure.Error, failure.Message)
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
		{fixtures.PairingViolations.Lists, schemas.list, func() any { return &ImportableList{} }},
		{fixtures.PairingViolations.Detections, schemas.detection, func() any { return &ImportDetection{} }},
		{fixtures.PairingViolations.Errors, schemas.failure, func() any { return &ImportError{} }},
		{fixtures.PairingViolations.EditErrors, schemas.editFailure, func() any { return &ImportEditError{} }},
	} {
		for _, fixture := range group.cases {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err != nil {
				t.Errorf("pairing violation %s should pass the schema: %v", fixture.Name, err)
			}
			into := group.into()
			if err := json.Unmarshal(fixture.Body, into); err != nil {
				t.Fatalf("%s does not parse: %v", fixture.Name, err)
			}
			if importPairingsHold(into) {
				t.Errorf("pairing violation %s keeps every pairing (%s)", fixture.Name, fixture.Why)
			}
		}
	}
}

// importMessageMatches reports whether an error fixture's message is
// its kind's fixed sentence — or, for unavailable, the missing parser
// program's own prereq sentence, which is what the route answers when
// prereq can name the program (#51).
func importMessageMatches(failure *ImportError) bool {
	if failure.Message == importFailures[failure.Error].message {
		return true
	}
	if failure.Error != ImportErrorKindUnavailable {
		return false
	}
	return failure.Message == "python3 is not installed." || failure.Message == "node is not installed."
}

// holdsMapped fails t when a graph's or a refusal's pipeline is not a
// mappedPipeline.
func holdsMapped(t *testing.T, schemas importSchemaSet, pipeline any, why string) {
	t.Helper()
	encoded, err := json.Marshal(pipeline)
	if err != nil {
		t.Fatalf("the pipeline does not marshal: %v", err)
	}
	if err := schemas.mapped.Validate(decodeDocument(t, encoded)); err != nil {
		t.Errorf("the pipeline is not a mappedPipeline (%s): %v", why, err)
	}
}
