package importedit

import (
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/writeback"
)

// The schema's importEditRefusalReason is the write-back's Reason, word for
// word: the route passes the reason on as it is, so a reason the schema does
// not name would be an answer the page cannot parse. writeback exports no
// list, so its twelve constants are named here; a new one fails the count in
// the schema until both have it.
func TestTheSchemaRefusalReasonsAreTheWriteBacksOwn(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../../schema/import.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]struct {
			Enum []string `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	got := append([]string{}, schema.Defs["importEditRefusalReason"].Enum...)
	want := []string{}
	for _, reason := range []writeback.Reason{
		writeback.ReasonUnparseable, writeback.ReasonUnknownBlock, writeback.ReasonOpaqueBlock,
		writeback.ReasonSetting, writeback.ReasonTopic, writeback.ReasonLiteral,
		writeback.ReasonStepType, writeback.ReasonNothingToCopy, writeback.ReasonPlacement,
		writeback.ReasonGoSource, writeback.ReasonUnused, writeback.ReasonMapsBack,
	} {
		want = append(want, string(reason))
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("schema/import.schema.json importEditRefusalReason is %v, writeback's reasons are %v", got, want)
	}
}

// The schema's importEditErrorKind is this package's kinds without conflict,
// which the route answers as the conflicts schema's ConflictError.
func TestTheSchemaEditErrorKindsAreThisPackagesOwn(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../../schema/import.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs map[string]struct {
			Enum []string `json:"enum"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	got := append([]string{}, schema.Defs["importEditErrorKind"].Enum...)
	want := []string{}
	for kind := range kinds {
		if kind != KindConflict {
			want = append(want, string(kind))
		}
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("schema importEditErrorKind is %v, this package's kinds are %v", got, want)
	}
}
