// The Go half of the shared envelope fixtures. The TypeScript half is
// packages/schema/src/channel-fixtures.test.ts and reads the same file, so a
// fixture only has to be written once and both sides are held to it.
//
// What this proves that a hand-written test cannot: the envelope really is
// defined once. The schema compiled here is the embedded copy, the structs are
// generated from the same file, and both are checked against the same cases
// the TypeScript side checks. A generator whose output drifted from the schema
// fails here rather than at the first message a browser cannot read.

package channel_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/zssvaidar/kpv/agent/internal/channel"
)

// sharedFixtures is the one set of fixtures, outside the Go module because it
// belongs to neither language.
const sharedFixtures = "../../../schema/fixtures/channel-messages.json"

// schemaID is the $id the envelope schema declares, used as its compilation
// URL.
const schemaID = "https://github.com/zssvaidar/kpv/schema/channel.schema.json"

type payloadCase struct {
	Name string          `json:"name"`
	Why  string          `json:"why"`
	Body json.RawMessage `json:"body"`
}

type fixtureFile struct {
	Valid []struct {
		Name    string          `json:"name"`
		Why     string          `json:"why"`
		Message json.RawMessage `json:"message"`
	} `json:"valid"`
	Invalid []struct {
		Name    string          `json:"name"`
		Why     string          `json:"why"`
		Message json.RawMessage `json:"message"`
	} `json:"invalid"`
	StatusPayloads struct {
		Valid             []payloadCase `json:"valid"`
		Invalid           []payloadCase `json:"invalid"`
		PairingViolations []payloadCase `json:"pairingViolations"`
	} `json:"statusPayloads"`
}

func loadFixtures(t *testing.T) fixtureFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(sharedFixtures))
	if err != nil {
		t.Fatalf("read the shared envelope fixtures: %v", err)
	}
	var loaded fixtureFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("decode the shared envelope fixtures: %v", err)
	}
	if len(loaded.Valid) == 0 || len(loaded.Invalid) == 0 {
		t.Fatalf("the fixtures have %d valid and %d invalid cases, want some of each", len(loaded.Valid), len(loaded.Invalid))
	}
	if len(loaded.StatusPayloads.Valid) == 0 || len(loaded.StatusPayloads.Invalid) == 0 {
		t.Fatalf("the status payload fixtures have %d valid and %d invalid cases, want some of each", len(loaded.StatusPayloads.Valid), len(loaded.StatusPayloads.Invalid))
	}
	if len(loaded.StatusPayloads.PairingViolations) == 0 {
		t.Fatal("there are no status payload pairing violations, so the pairings are not tested")
	}
	return loaded
}

// compiled is the embedded schema, compiled. The embedded copy is what the
// agent ships, so it is what is tested; `pnpm run generate:check` is what
// keeps it the same bytes as schema/channel.schema.json.
func compiled(t *testing.T) *jsonschema.Schema {
	t.Helper()
	return compiledAt(t, "")
}

func compiledAt(t *testing.T, location string) *jsonschema.Schema {
	t.Helper()
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(channel.SchemaJSON()))
	if err != nil {
		t.Fatalf("decode the embedded envelope schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(schemaID, document); err != nil {
		t.Fatalf("add the embedded envelope schema: %v", err)
	}
	schema, err := compiler.Compile(schemaID + location)
	if err != nil {
		t.Fatalf("compile the embedded envelope schema at %q: %v", location, err)
	}
	return schema
}

func decode(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode a fixture: %v", err)
	}
	return document
}

// A valid fixture passes the schema, parses into the generated struct, and is
// still valid after a round trip through it. The last part is the one that
// catches a generated struct that cannot carry what the schema allows: a
// payload that loses its nesting, a field that marshals under another name.
func TestValidFixturesValidateAndRoundTripThroughTheGeneratedStruct(t *testing.T) {
	t.Parallel()
	schema := compiled(t)
	for _, fixture := range loadFixtures(t).Valid {
		t.Run(fixture.Name, func(t *testing.T) {
			t.Parallel()
			if err := schema.Validate(decode(t, fixture.Message)); err != nil {
				t.Fatalf("%s should be valid (%s): %v", fixture.Name, fixture.Why, err)
			}

			var message channel.ChannelMessage
			if err := json.Unmarshal(fixture.Message, &message); err != nil {
				t.Fatalf("%s does not parse into the generated struct: %v", fixture.Name, err)
			}
			if message.Kind == "" || message.PipelineID == "" {
				t.Fatalf("%s parsed into an envelope with no kind or no pipeline id: %+v", fixture.Name, message)
			}

			again, err := json.Marshal(message)
			if err != nil {
				t.Fatalf("%s does not marshal back: %v", fixture.Name, err)
			}
			if err := schema.Validate(decode(t, again)); err != nil {
				t.Fatalf("%s is not valid after a round trip through the generated struct (%s): %v", fixture.Name, again, err)
			}
		})
	}
}

// An invalid fixture is refused by the schema, which is the contract the
// TypeScript side is held to as well.
func TestInvalidFixturesAreRefusedByTheSchema(t *testing.T) {
	t.Parallel()
	schema := compiled(t)
	for _, fixture := range loadFixtures(t).Invalid {
		t.Run(fixture.Name, func(t *testing.T) {
			t.Parallel()
			if err := schema.Validate(decode(t, fixture.Message)); err == nil {
				t.Fatalf("%s should be invalid (%s), and the schema accepted it", fixture.Name, fixture.Why)
			}
		})
	}
}

// The generated struct refuses what it can. It is not the schema and does not
// claim to be -- it says nothing about a property the envelope does not have,
// for one -- so this asserts the overlap and names what is outside it.
func TestTheGeneratedStructRefusesWhatItCan(t *testing.T) {
	t.Parallel()
	// What the generated unmarshaller is expected to refuse: a required
	// property that is missing, a kind outside the enum, a pipeline id that
	// is not an identifier. Everything else in the invalid fixtures is the
	// schema's to refuse.
	refused := map[string]bool{
		"no-kind":                               true,
		"a-kind-that-does-not-exist":            true,
		"no-pipeline-id":                        true,
		"a-pipeline-id-no-pipeline-could-have":  true,
		"an-empty-pipeline-id":                  true,
		"no-payload":                            true,
		"a-payload-that-is-not-an-object":       true,
		"a-property-the-envelope-does-not-have": false,
	}
	for _, fixture := range loadFixtures(t).Invalid {
		want, known := refused[fixture.Name]
		if !known {
			t.Errorf("the fixture %s is not listed here, so nobody has said whether the generated struct refuses it", fixture.Name)
			continue
		}
		var message channel.ChannelMessage
		err := json.Unmarshal(fixture.Message, &message)
		if want && err == nil {
			t.Errorf("the generated struct accepted %s (%s)", fixture.Name, fixture.Why)
		}
		if !want && err != nil {
			t.Errorf("the generated struct refused %s, which this test says is the schema's job alone; update the list: %v", fixture.Name, err)
		}
	}
}

// statusPayloadPaired reports whether a payload keeps the pairings the schema
// states in words: reason only with unknown, exitCode exactly when a container
// exited (failed, and stopped by exit zero).
func statusPayloadPaired(payload channel.StatusPayload) bool {
	switch payload.State {
	case channel.RuntimeStateFailed:
		if payload.ExitCode == nil {
			return false
		}
	case channel.RuntimeStateStopped:
		if payload.ExitCode != nil && *payload.ExitCode != 0 {
			return false
		}
	default:
		if payload.ExitCode != nil {
			return false
		}
	}
	return payload.Reason == nil || payload.State == channel.RuntimeStateUnknown
}

// A valid status payload validates against the statusPayload definition and
// the generated struct, survives a round trip through it, and keeps every
// pairing the schema states in words.
func TestValidStatusPayloadFixturesValidateRoundTripAndKeepTheirPairings(t *testing.T) {
	t.Parallel()
	schema := compiledAt(t, "#/$defs/statusPayload")
	for _, fixture := range loadFixtures(t).StatusPayloads.Valid {
		t.Run(fixture.Name, func(t *testing.T) {
			t.Parallel()
			if err := schema.Validate(decode(t, fixture.Body)); err != nil {
				t.Fatalf("%s should be valid (%s): %v", fixture.Name, fixture.Why, err)
			}
			var payload channel.StatusPayload
			if err := json.Unmarshal(fixture.Body, &payload); err != nil {
				t.Fatalf("%s does not parse into the generated struct: %v", fixture.Name, err)
			}
			if !statusPayloadPaired(payload) {
				t.Fatalf("%s breaks a pairing the schema states: %+v", fixture.Name, payload)
			}
			again, err := json.Marshal(payload)
			if err != nil {
				t.Fatalf("%s does not marshal back: %v", fixture.Name, err)
			}
			if err := schema.Validate(decode(t, again)); err != nil {
				t.Fatalf("%s is not valid after a round trip through the generated struct (%s): %v", fixture.Name, again, err)
			}
			var roundTripped channel.StatusPayload
			if err := json.Unmarshal(again, &roundTripped); err != nil || !statusPayloadPaired(roundTripped) {
				t.Fatalf("%s lost a pairing in a round trip: %+v (%v)", fixture.Name, roundTripped, err)
			}
		})
	}
}

// An invalid status payload is refused by the statusPayload definition.
func TestInvalidStatusPayloadFixturesAreRefusedByTheSchema(t *testing.T) {
	t.Parallel()
	schema := compiledAt(t, "#/$defs/statusPayload")
	for _, fixture := range loadFixtures(t).StatusPayloads.Invalid {
		t.Run(fixture.Name, func(t *testing.T) {
			t.Parallel()
			if err := schema.Validate(decode(t, fixture.Body)); err == nil {
				t.Fatalf("%s should be invalid (%s), and the schema accepted it", fixture.Name, fixture.Why)
			}
		})
	}
}

// A payload that passes the schema can still break a pairing that is stated
// in words; these cases are what holds the predicate above to them.
func TestStatusPayloadPairingViolationsPassTheSchemaAndBreakAPairing(t *testing.T) {
	t.Parallel()
	schema := compiledAt(t, "#/$defs/statusPayload")
	for _, fixture := range loadFixtures(t).StatusPayloads.PairingViolations {
		t.Run(fixture.Name, func(t *testing.T) {
			t.Parallel()
			if err := schema.Validate(decode(t, fixture.Body)); err != nil {
				t.Fatalf("%s should pass the schema so the pairing check is what catches it: %v", fixture.Name, err)
			}
			var payload channel.StatusPayload
			if err := json.Unmarshal(fixture.Body, &payload); err != nil {
				t.Fatalf("%s does not parse into the generated struct: %v", fixture.Name, err)
			}
			if statusPayloadPaired(payload) {
				t.Fatalf("%s keeps every pairing (%s)", fixture.Name, fixture.Why)
			}
		})
	}
}

// The generated StatusPayload struct refuses what it can of the invalid
// payload fixtures: a missing required field and a value outside a closed
// enum. The schema decides the rest.
func TestTheGeneratedStatusPayloadStructRefusesWhatItCan(t *testing.T) {
	t.Parallel()
	refused := map[string]bool{
		"no state":                        true,
		"no derivedAt":                    true,
		"a state outside the six":         true,
		"a reason outside the six":        true,
		"exitCode that is not an integer": true,
		"derivedAt that is not a string":  true,
		"an extra field":                  false,
	}
	for _, fixture := range loadFixtures(t).StatusPayloads.Invalid {
		want, known := refused[fixture.Name]
		if !known {
			t.Errorf("the fixture %s is not listed here, so nobody has said whether the generated struct refuses it", fixture.Name)
			continue
		}
		var payload channel.StatusPayload
		err := json.Unmarshal(fixture.Body, &payload)
		if want && err == nil {
			t.Errorf("the generated struct accepted %s (%s)", fixture.Name, fixture.Why)
		}
		if !want && err != nil {
			t.Errorf("the generated struct refused %s, which this test says is the schema's job alone; update the list: %v", fixture.Name, err)
		}
	}
}
