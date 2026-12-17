// The Go half of the shared connection endpoint fixtures (#24). The
// TypeScript half is packages/schema/src/connection-fixtures.test.ts and
// reads the same file, so what the agent answers and what the browser parses
// are held to the same cases. The records and their combination rules are
// internal/connections/fixtures_test.go's.

package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	connectionsFixtures   = "../../../schema/fixtures/connections.json"
	connectionsSchemaCopy = "connection.schema.json"
	connectionsSchemaID   = "https://github.com/zssvaidar/kpv/schema/connection.schema.json"
)

type connectionsFixtureFile struct {
	Responses struct {
		Lists         directoryFixtureSet `json:"lists"`
		Names         directoryFixtureSet `json:"names"`
		Updates       directoryFixtureSet `json:"updates"`
		Deletes       directoryFixtureSet `json:"deletes"`
		Errors        directoryFixtureSet `json:"errors"`
		Samples       directoryFixtureSet `json:"samples"`
		SampleErrors  directoryFixtureSet `json:"sampleErrors"`
		ProbeRequests directoryFixtureSet `json:"probeRequests"`
		Probes        directoryFixtureSet `json:"probes"`
	} `json:"responses"`
}

type connectionsSchemaSet struct {
	list, names, summary, update, remove, failure, sample, sampleFailure, probeRequest, probeResult *jsonschema.Schema
}

func connectionsSchemas(t *testing.T) connectionsSchemaSet {
	t.Helper()
	raw, err := os.ReadFile(connectionsSchemaCopy)
	if err != nil {
		t.Fatalf("read the connection schema copy: %v", err)
	}
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode the connection schema: %v", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(connectionsSchemaID, document); err != nil {
		t.Fatalf("add the connection schema: %v", err)
	}
	compile := func(location string) *jsonschema.Schema {
		schema, err := compiler.Compile(connectionsSchemaID + location)
		if err != nil {
			t.Fatalf("compile %s: %v", location, err)
		}
		return schema
	}
	return connectionsSchemaSet{
		list:          compile(""),
		names:         compile("#/$defs/connectionNameList"),
		summary:       compile("#/$defs/connectionSummary"),
		update:        compile("#/$defs/connectionUpdate"),
		remove:        compile("#/$defs/connectionDelete"),
		failure:       compile("#/$defs/connectionsError"),
		sample:        compile("#/$defs/sampleResult"),
		sampleFailure: compile("#/$defs/sampleError"),
		probeRequest:  compile("#/$defs/probeRequest"),
		probeResult:   compile("#/$defs/probeResult"),
	}
}

func TestTheConnectionFixturesHoldTheSchemaAndTheGeneratedStructs(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Clean(connectionsFixtures))
	if err != nil {
		t.Fatal(err)
	}
	var fixtures connectionsFixtureFile
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	schemas := connectionsSchemas(t)
	responses := fixtures.Responses
	for _, group := range []struct {
		name   string
		set    directoryFixtureSet
		schema *jsonschema.Schema
		into   func() any
	}{
		{"list", responses.Lists, schemas.list, func() any { return &ConnectionList{} }},
		{"names", responses.Names, schemas.names, func() any { return &ConnectionNameList{} }},
		{"update", responses.Updates, schemas.update, func() any { return &map[string]any{} }},
		{"delete", responses.Deletes, schemas.remove, func() any { return &ConnectionDelete{} }},
		{"error", responses.Errors, schemas.failure, func() any { return &ConnectionsError{} }},
		{"sample", responses.Samples, schemas.sample, func() any { return &SampleResult{} }},
		{"sample error", responses.SampleErrors, schemas.sampleFailure, func() any { return &SampleError{} }},
		{"probe request", responses.ProbeRequests, schemas.probeRequest, func() any { return &ProbeRequest{} }},
		{"probe result", responses.Probes, schemas.probeResult, func() any { return &ProbeResult{} }},
	} {
		if len(group.set.Valid) == 0 || len(group.set.Invalid) == 0 {
			t.Fatalf("the %s fixtures need valid and invalid cases", group.name)
		}
		for _, fixture := range group.set.Valid {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err != nil {
				t.Errorf("%s/%s should be valid (%s): %v", group.name, fixture.Name, fixture.Why, err)
				continue
			}
			into := group.into()
			if err := json.Unmarshal(fixture.Body, into); err != nil {
				t.Errorf("%s/%s does not parse into the generated struct: %v", group.name, fixture.Name, err)
				continue
			}
			again, err := json.Marshal(into)
			if err != nil {
				t.Fatal(err)
			}
			if err := group.schema.Validate(decodeDocument(t, again)); err != nil {
				t.Errorf("%s/%s is not valid after a round trip: %v", group.name, fixture.Name, err)
			}
		}
		for _, fixture := range group.set.Invalid {
			if err := group.schema.Validate(decodeDocument(t, fixture.Body)); err == nil {
				t.Errorf("%s/%s should be invalid (%s)", group.name, fixture.Name, fixture.Why)
			}
		}
	}
}

// The pairings sampledMessage's description states in words, which JSON
// Schema cannot: an encoding marker is present exactly on the base64 form,
// a text field holds valid UTF-8 with no NUL, a null key or header value
// carries no marker, and valueBytes is the payload's original length
// (exactly the spelled bytes when not truncated, more when truncated). The
// TypeScript half holds the same cases in connection-fixtures.test.ts.
func TestTheSampleFixturesHoldTheirPairings(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Clean(connectionsFixtures))
	if err != nil {
		t.Fatal(err)
	}
	var fixtures connectionsFixtureFile
	if err := json.Unmarshal(raw, &fixtures); err != nil {
		t.Fatal(err)
	}
	set := fixtures.Responses.Samples
	if len(set.PairingViolations) == 0 {
		t.Fatal("the sample fixtures need pairing violations")
	}
	for _, fixture := range set.Valid {
		var result SampleResult
		if err := json.Unmarshal(fixture.Body, &result); err != nil {
			t.Errorf("sample/%s does not parse: %v", fixture.Name, err)
			continue
		}
		if !samplePairingsHold(result) {
			t.Errorf("sample/%s breaks a pairing (%s)", fixture.Name, fixture.Why)
		}
	}
	schemas := connectionsSchemas(t)
	for _, fixture := range set.PairingViolations {
		if err := schemas.sample.Validate(decodeDocument(t, fixture.Body)); err != nil {
			t.Errorf("sample/%s should pass the schema and break only a pairing (%s): %v", fixture.Name, fixture.Why, err)
			continue
		}
		var result SampleResult
		if err := json.Unmarshal(fixture.Body, &result); err != nil {
			t.Errorf("sample/%s does not parse into the generated struct: %v", fixture.Name, err)
			continue
		}
		if samplePairingsHold(result) {
			t.Errorf("sample/%s holds every pairing, so it proves nothing (%s)", fixture.Name, fixture.Why)
		}
	}
}

func samplePairingsHold(result SampleResult) bool {
	for _, message := range result.Messages {
		if !sampledFieldHolds(message.Key, message.KeyEncoding) {
			return false
		}
		value := message.Value
		if !sampledFieldHolds(&value, message.ValueEncoding) {
			return false
		}
		for _, header := range message.Headers {
			if !sampledFieldHolds(header.Value, header.ValueEncoding) {
				return false
			}
		}
		spelled := spelledLength(value, message.ValueEncoding)
		if message.Truncated {
			if message.ValueBytes <= spelled {
				return false
			}
		} else if message.ValueBytes != spelled {
			return false
		}
	}
	return true
}

func sampledFieldHolds(content *string, encoding *SampledEncoding) bool {
	if content == nil {
		return encoding == nil
	}
	if encoding != nil {
		if *encoding != SampledEncodingBase64 {
			return false
		}
		_, err := base64.StdEncoding.Strict().DecodeString(*content)
		return err == nil
	}
	return utf8.ValidString(*content) && !strings.ContainsRune(*content, 0)
}

func spelledLength(text string, encoding *SampledEncoding) int {
	if encoding != nil {
		decoded, err := base64.StdEncoding.Strict().DecodeString(text)
		if err != nil {
			return -1
		}
		return len(decoded)
	}
	return len(text)
}
