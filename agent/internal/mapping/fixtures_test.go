// The Go half of the shared mapped-pipeline fixtures (#42). The TypeScript
// half is packages/schema/src/mapped-fixtures.test.ts and reads the same
// file, so both sides are held to the same cases.

package mapping_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

const sharedFixtures = "../../../schema/fixtures/mapped-pipelines.json"

type mappedFixture struct {
	Name             string          `json:"name"`
	Why              string          `json:"why"`
	InstanceLocation string          `json:"instanceLocation"`
	Mapped           json.RawMessage `json:"mapped"`
}

func loadMappedFixtures(t *testing.T) (valid, invalid []mappedFixture) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(sharedFixtures))
	if err != nil {
		t.Fatalf("read the shared mapped-pipeline fixtures: %v", err)
	}
	var loaded struct {
		Valid   []mappedFixture `json:"valid"`
		Invalid []mappedFixture `json:"invalid"`
	}
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("decode the shared mapped-pipeline fixtures: %v", err)
	}
	if len(loaded.Valid) == 0 || len(loaded.Invalid) == 0 {
		t.Fatalf("%d valid and %d invalid fixtures, want some of each", len(loaded.Valid), len(loaded.Invalid))
	}
	return loaded.Valid, loaded.Invalid
}

func TestValidMappedFixturesPassTheSchemaAndDecode(t *testing.T) {
	t.Parallel()
	valid, _ := loadMappedFixtures(t)
	schema := mappedSchema(t)
	for _, fixture := range valid {
		document, err := jsonschema.UnmarshalJSON(bytes.NewReader(fixture.Mapped))
		if err != nil {
			t.Fatalf("%s: %v", fixture.Name, err)
		}
		if err := schema.Validate(document); err != nil {
			t.Errorf("%s should be valid (%s): %v", fixture.Name, fixture.Why, err)
		}
		var decoded pipeline.MappedPipeline
		if err := json.Unmarshal(fixture.Mapped, &decoded); err != nil {
			t.Errorf("%s does not decode into the generated MappedPipeline: %v", fixture.Name, err)
		}
	}
}

func TestInvalidMappedFixturesFailWhereTheyName(t *testing.T) {
	t.Parallel()
	_, invalid := loadMappedFixtures(t)
	schema := mappedSchema(t)
	for _, fixture := range invalid {
		document, err := jsonschema.UnmarshalJSON(bytes.NewReader(fixture.Mapped))
		if err != nil {
			t.Fatalf("%s: %v", fixture.Name, err)
		}
		err = schema.Validate(document)
		var failed *jsonschema.ValidationError
		if !errors.As(err, &failed) {
			t.Errorf("%s should be invalid (%s), got %v", fixture.Name, fixture.Why, err)
			continue
		}
		if !failsAt(failed, fixture.InstanceLocation) {
			t.Errorf("%s fails, but not at %q: %v", fixture.Name, fixture.InstanceLocation, err)
		}
	}
}

func failsAt(e *jsonschema.ValidationError, location string) bool {
	if "/"+strings.Join(e.InstanceLocation, "/") == location || (location == "" && len(e.InstanceLocation) == 0) {
		return true
	}
	for _, cause := range e.Causes {
		if failsAt(cause, location) {
			return true
		}
	}
	return false
}
