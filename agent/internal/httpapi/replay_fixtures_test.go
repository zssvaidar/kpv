// The Go half of the shared replay fixtures (#29). The TypeScript half
// is packages/schema/src/replay-fixtures.test.ts and reads the same
// file, so the divergence kinds and the stage pairings are held to the
// same cases on both sides.

package httpapi

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zssvaidar/kpv/agent/internal/replay"
)

const (
	// replayFixtures is the one set of fixtures, outside the Go module.
	replayFixtures = "../../../schema/fixtures/replay-responses.json"
	// replaySchemaCopy is the copy of schema/replay.schema.json
	// generation writes beside the generated structs, for these tests only.
	replaySchemaCopy = "replay.schema.json"
	replaySchemaID   = "https://github.com/zssvaidar/kpv/schema/replay.schema.json"
)

type replayFixtureFile struct {
	DivergenceKinds struct {
		All                 []string `json:"all"`
		UnreachableInSlice1 []struct {
			Kind string `json:"kind"`
		} `json:"unreachableInSlice1"`
	} `json:"divergenceKinds"`
	Stages struct {
		Valid             []directoryFixtureCase `json:"valid"`
		Invalid           []directoryFixtureCase `json:"invalid"`
		PairingViolations []directoryFixtureCase `json:"pairingViolations"`
	} `json:"stages"`
}

func loadReplayFixtures(t *testing.T) replayFixtureFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(replayFixtures))
	if err != nil {
		t.Fatalf("read the shared replay fixtures: %v", err)
	}
	var loaded replayFixtureFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("decode the shared replay fixtures: %v", err)
	}
	return loaded
}

// replayStageSchema is the replayStage definition, compiled.
func replayStageSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	raw, err := os.ReadFile(replaySchemaCopy)
	if err != nil {
		t.Fatalf("read the generated schema copy: %v", err)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode the generated schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(replaySchemaID, document); err != nil {
		t.Fatalf("add the generated schema: %v", err)
	}
	schema, err := compiler.Compile(replaySchemaID + "#/$defs/replayStage")
	if err != nil {
		t.Fatalf("compile replayStage: %v", err)
	}
	return schema
}

// decodeCase reads a fixture body as a generic object, so the pairings can
// be checked on which members are present, not on a typed zero value.
func decodeCase(t *testing.T, body any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode a fixture body: %v", err)
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil {
		t.Fatalf("decode a fixture body: %v", err)
	}
	return object
}

// payloadPaired is json with no text member, text with a text member and no
// json member.
func payloadPaired(payload map[string]any) bool {
	_, hasText := payload["text"]
	_, hasJSON := payload["json"]
	if payload["format"] == "json" {
		return !hasText
	}
	return hasText && !hasJSON
}

// stagePaired keeps errorKind exactly with error, notRunReason exactly with
// notRun, validationAction only on a validate step, and each payload paired.
func stagePaired(stage map[string]any) bool {
	_, hasError := stage["errorKind"]
	_, hasNotRun := stage["notRunReason"]
	_, hasAction := stage["validationAction"]
	if (stage["status"] == "error") != hasError {
		return false
	}
	if (stage["status"] == "notRun") != hasNotRun {
		return false
	}
	if hasAction && stage["stepType"] != "validate" {
		return false
	}
	for _, name := range []string{"input", "output"} {
		if payload, ok := stage[name].(map[string]any); ok && !payloadPaired(payload) {
			return false
		}
	}
	return true
}

func TestReplayDivergenceKindsAreExhaustive(t *testing.T) {
	fixtures := loadReplayFixtures(t)

	raw, err := os.ReadFile(replaySchemaCopy)
	if err != nil {
		t.Fatalf("read the generated schema copy: %v", err)
	}
	var document struct {
		Defs map[string]struct {
			Enum []string `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("decode the generated schema: %v", err)
	}
	schemaKinds := document.Defs["replayDivergenceKind"].Enum

	want := slices.Clone(fixtures.DivergenceKinds.All)
	slices.Sort(want)
	schemaSorted := slices.Clone(schemaKinds)
	slices.Sort(schemaSorted)
	if !slices.Equal(schemaSorted, want) {
		t.Fatalf("schema enum %v differs from fixtures %v", schemaSorted, want)
	}

	var emitted []string
	for _, kind := range replay.DivergenceKinds() {
		emitted = append(emitted, string(kind))
	}
	slices.Sort(emitted)
	if !slices.Equal(emitted, want) {
		t.Fatalf("replay.DivergenceKinds() %v differs from fixtures %v", emitted, want)
	}

	if len(fixtures.DivergenceKinds.UnreachableInSlice1) != 1 ||
		fixtures.DivergenceKinds.UnreachableInSlice1[0].Kind != "customCodeExecution" {
		t.Fatalf("the slice 1 unreachable kinds are %+v, want customCodeExecution alone",
			fixtures.DivergenceKinds.UnreachableInSlice1)
	}
}

func TestReplayStageFixtures(t *testing.T) {
	fixtures := loadReplayFixtures(t)
	stage := replayStageSchema(t)

	for _, c := range fixtures.Stages.Valid {
		t.Run("valid/"+c.Name, func(t *testing.T) {
			if err := stage.Validate(decodeCase(t, c.Body)); err != nil {
				t.Fatalf("schema refused a valid stage (%s): %v", c.Why, err)
			}
			if !stagePaired(decodeCase(t, c.Body)) {
				t.Fatalf("a valid stage breaks its pairings (%s)", c.Why)
			}
		})
	}

	for _, c := range fixtures.Stages.Invalid {
		t.Run("invalid/"+c.Name, func(t *testing.T) {
			if err := stage.Validate(decodeCase(t, c.Body)); err == nil {
				t.Fatalf("schema accepted an invalid stage (%s)", c.Why)
			}
		})
	}

	for _, c := range fixtures.Stages.PairingViolations {
		t.Run("pairing/"+c.Name, func(t *testing.T) {
			if err := stage.Validate(decodeCase(t, c.Body)); err != nil {
				t.Fatalf("schema refused a pairing violation, which must pass it: %v", err)
			}
			if stagePaired(decodeCase(t, c.Body)) {
				t.Fatalf("a pairing violation holds its pairings (%s)", c.Why)
			}
		})
	}
}
