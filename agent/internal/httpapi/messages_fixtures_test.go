// The Go half of the shared saved-message-set fixtures (#28). The TypeScript
// half is packages/schema/src/messages-fixtures.test.ts and reads the same
// file, so what the agent reads and writes and what the browser parses and
// sends are held to the same cases.

package httpapi

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	// messagesFixtures is the one set of fixtures, outside the Go module.
	messagesFixtures = "../../../schema/fixtures/messages-responses.json"
	// messagesSchemaCopy is the copy of schema/messages.schema.json generation
	// writes beside the generated structs, for these tests only.
	messagesSchemaCopy = "messages.schema.json"
	messagesSchemaID   = "https://github.com/zssvaidar/kpv/schema/messages.schema.json"
)

type messagesFixtureFile struct {
	Files             directoryFixtureSet `json:"files"`
	Sets              directoryFixtureSet `json:"sets"`
	Lists             directoryFixtureSet `json:"lists"`
	Requests          directoryFixtureSet `json:"requests"`
	Deletes           directoryFixtureSet `json:"deletes"`
	Written           directoryFixtureSet `json:"written"`
	Errors            directoryFixtureSet `json:"errors"`
	PairingViolations struct {
		Files    []directoryFixtureCase `json:"files"`
		Sets     []directoryFixtureCase `json:"sets"`
		Requests []directoryFixtureCase `json:"requests"`
		Lists    []directoryFixtureCase `json:"lists"`
		Errors   []directoryFixtureCase `json:"errors"`
	} `json:"pairingViolations"`
}

// messagesSchemaSet is every shape in the messages schema, compiled.
type messagesSchemaSet struct {
	file, set, list, request, deleteRequest, written, failure *jsonschema.Schema
}

func messagesSchemas(t *testing.T) messagesSchemaSet {
	t.Helper()
	raw, err := os.ReadFile(messagesSchemaCopy)
	if err != nil {
		t.Fatalf("read the messages schema copy: %v", err)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode the messages schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(messagesSchemaID, document); err != nil {
		t.Fatalf("add the messages schema: %v", err)
	}
	compile := func(location string) *jsonschema.Schema {
		schema, err := compiler.Compile(messagesSchemaID + location)
		if err != nil {
			t.Fatalf("compile %s: %v", location, err)
		}
		return schema
	}
	return messagesSchemaSet{
		file:          compile(""),
		set:           compile("#/$defs/messagesSet"),
		list:          compile("#/$defs/messagesList"),
		request:       compile("#/$defs/messagesSetWriteRequest"),
		deleteRequest: compile("#/$defs/messagesSetDeleteRequest"),
		written:       compile("#/$defs/messagesWritten"),
		failure:       compile("#/$defs/messagesError"),
	}
}

func loadMessagesFixtures(t *testing.T) messagesFixtureFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(messagesFixtures))
	if err != nil {
		t.Fatalf("read the shared messages fixtures: %v", err)
	}
	var loaded messagesFixtureFile
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("decode the shared messages fixtures: %v", err)
	}
	for name, set := range map[string]directoryFixtureSet{
		"files": loaded.Files, "sets": loaded.Sets, "lists": loaded.Lists, "requests": loaded.Requests,
		"deletes": loaded.Deletes, "written": loaded.Written, "errors": loaded.Errors,
	} {
		if len(set.Valid) == 0 || len(set.Invalid) == 0 {
			t.Fatalf("the %s fixtures have %d valid and %d invalid cases, want some of each", name, len(set.Valid), len(set.Invalid))
		}
	}
	if len(loaded.PairingViolations.Files) == 0 || len(loaded.PairingViolations.Sets) == 0 ||
		len(loaded.PairingViolations.Requests) == 0 || len(loaded.PairingViolations.Lists) == 0 ||
		len(loaded.PairingViolations.Errors) == 0 {
		t.Fatal("there are no pairing violations, so the pairings are not tested")
	}
	return loaded
}

// storedMessageHolds reports whether a message keeps the pairing its schema
// description states: a valueEncoding marker rides only with valueType text.
func storedMessageHolds(m StoredMessage) bool {
	return m.ValueEncoding == nil || m.ValueType == StoredValueTypeText
}

// messagesPairingsHold reports whether a value keeps the pairings the schema
// states in words.
func messagesPairingsHold(value any) bool {
	switch typed := value.(type) {
	case *MessagesFile:
		names := map[MessageName]bool{}
		for _, set := range typed.Sets {
			if names[set.Name] {
				return false
			}
			names[set.Name] = true
			for _, m := range set.Messages {
				if !storedMessageHolds(m) {
					return false
				}
			}
		}
		return true
	case *MessagesSet:
		for _, m := range typed.Messages {
			if !storedMessageHolds(m) {
				return false
			}
		}
		return true
	case *MessagesSetWriteRequest:
		if (typed.ExpectedSha256 != nil) == (typed.ExpectedAbsent != nil) {
			return false
		}
		for _, m := range typed.Messages {
			if !storedMessageHolds(m) {
				return false
			}
		}
		return true
	case *MessagesList:
		return typed.Present == (typed.Sha256 != nil)
	case *MessagesError:
		return (typed.Error == MessagesErrorKindRootUnavailable) == (typed.Reason != nil) &&
			(typed.Sha256 == nil || typed.Error == MessagesErrorKindChanged)
	}
	return true
}

// storedNullStates names, in order, whether each key and header value of a
// file or a set is null, empty or a value, so a round trip can be compared
// state for state.
func storedNullStates(value any) []string {
	var messages []StoredMessage
	switch typed := value.(type) {
	case *MessagesFile:
		for _, set := range typed.Sets {
			messages = append(messages, set.Messages...)
		}
	case *MessagesSet:
		messages = typed.Messages
	}
	state := func(p *string) string {
		switch {
		case p == nil:
			return "null"
		case *p == "":
			return "empty"
		}
		return "value"
	}
	var states []string
	for _, m := range messages {
		states = append(states, "key:"+state((*string)(m.Key)))
		for _, h := range m.Headers {
			states = append(states, "header:"+state((*string)(h.Value)))
		}
	}
	return states
}

// A valid fixture passes the schema, parses into the generated struct, is
// still valid after a round trip and keeps the pairings; for a file or a set,
// a key or header value keeps its null or empty state through the round
// trip. An invalid one is refused; a pairing violation passes the schema and
// breaks a pairing.
func TestTheMessagesFixturesHoldTheSchemaAndTheGeneratedStructs(t *testing.T) {
	t.Parallel()
	fixtures := loadMessagesFixtures(t)
	schemas := messagesSchemas(t)
	for _, group := range []struct {
		name   string
		set    directoryFixtureSet
		schema *jsonschema.Schema
		into   func() any
	}{
		{"file", fixtures.Files, schemas.file, func() any { return &MessagesFile{} }},
		{"set", fixtures.Sets, schemas.set, func() any { return &MessagesSet{} }},
		{"list", fixtures.Lists, schemas.list, func() any { return &MessagesList{} }},
		{"request", fixtures.Requests, schemas.request, func() any { return &MessagesSetWriteRequest{} }},
		{"delete", fixtures.Deletes, schemas.deleteRequest, func() any { return &MessagesSetDeleteRequest{} }},
		{"written", fixtures.Written, schemas.written, func() any { return &MessagesWritten{} }},
		{"error", fixtures.Errors, schemas.failure, func() any { return &MessagesError{} }},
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
				if !messagesPairingsHold(into) {
					t.Errorf("breaks a pairing the schema states: %s", fixture.Body)
				}
				if group.name == "file" || group.name == "set" {
					reparsed := group.into()
					if err := json.Unmarshal(again, reparsed); err != nil {
						t.Fatalf("the round trip does not parse back: %v", err)
					}
					if !slices.Equal(storedNullStates(into), storedNullStates(reparsed)) {
						t.Errorf("a key or header value changed its null or empty state in the round trip: %s", again)
					}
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
		{fixtures.PairingViolations.Files, schemas.file, func() any { return &MessagesFile{} }},
		{fixtures.PairingViolations.Sets, schemas.set, func() any { return &MessagesSet{} }},
		{fixtures.PairingViolations.Requests, schemas.request, func() any { return &MessagesSetWriteRequest{} }},
		{fixtures.PairingViolations.Lists, schemas.list, func() any { return &MessagesList{} }},
		{fixtures.PairingViolations.Errors, schemas.failure, func() any { return &MessagesError{} }},
	} {
		for _, fixture := range group.cases {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err != nil {
				t.Errorf("pairing violation %s should pass the schema: %v", fixture.Name, err)
			}
			into := group.into()
			if err := json.Unmarshal(fixture.Body, into); err != nil {
				t.Fatalf("%s does not parse: %v", fixture.Name, err)
			}
			if messagesPairingsHold(into) {
				t.Errorf("pairing violation %s keeps every pairing (%s)", fixture.Name, fixture.Why)
			}
		}
	}
}
