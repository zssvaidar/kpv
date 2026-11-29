package pythonparser

// The fixtures in testdata/fixtures.json, each run through the real python3:
// its stages (type, topic and the exact statement text its range reads back),
// its regions (the exact text each reads back), its warnings, and every
// non-whitespace byte in exactly one stage or region.

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/mapping"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

type fixture struct {
	Name    string `json:"name"`
	Pattern string `json:"pattern"`
	Source  string `json:"source"`
	// Generated, when set, is the source instead: Repeat Times times, then
	// Suffix. Regions is then the whole source.
	Generated *struct {
		Repeat string `json:"repeat"`
		Times  int    `json:"times"`
		Suffix string `json:"suffix"`
	} `json:"generated"`
	Status string `json:"status"`
	Stages []struct {
		Type  string `json:"type"`
		Topic string `json:"topic"`
		Text  string `json:"text"`
	} `json:"stages"`
	Regions  []string `json:"regions"`
	Warnings []string `json:"warnings"`
	// WarningsArePrefixes is for a fixture whose message names a Python
	// exception that differs between versions.
	WarningsArePrefixes bool `json:"warningsArePrefixes"`
}

func (f fixture) source() []byte {
	if f.Generated != nil {
		return []byte(strings.Repeat(f.Generated.Repeat, f.Generated.Times) + f.Generated.Suffix)
	}
	return []byte(f.Source)
}

func fixtures(t *testing.T) []fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Fixtures []fixture `json:"fixtures"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	return file.Fixtures
}

func TestEveryFixture(t *testing.T) {
	t.Parallel()
	needPython(t)
	for _, f := range fixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			source := f.source()
			result := parse(t, source)
			if string(result.Status) != f.Status {
				t.Fatalf("status %s, want %s (warnings %+v)", result.Status, f.Status, result.Warnings)
			}
			if len(result.Stages) != len(f.Stages) {
				t.Fatalf("%d stages, want %d: %+v", len(result.Stages), len(f.Stages), result.Stages)
			}
			for i, want := range f.Stages {
				got := result.Stages[i]
				text := string(source[got.Range.Start:got.Range.End])
				if string(got.Type) != want.Type || text != want.Text {
					t.Errorf("stage %d is %s %q, want %s %q", i, got.Type, text, want.Type, want.Text)
				}
				if len(got.Configuration) != 1 || got.Configuration["topic"] != want.Topic {
					t.Errorf("stage %d configuration %v, want {topic: %q}", i, got.Configuration, want.Topic)
				}
			}
			regions := f.Regions
			if f.Generated != nil {
				regions = []string{string(source)}
			}
			if len(result.Unrecognized) != len(regions) {
				t.Fatalf("%d regions, want %d: %+v", len(result.Unrecognized), len(regions), result.Unrecognized)
			}
			for i, want := range regions {
				span := result.Unrecognized[i].Range
				if got := string(source[span.Start:span.End]); got != want {
					t.Errorf("region %d is %q, want %q", i, got, want)
				}
			}
			if len(result.Warnings) != len(f.Warnings) {
				t.Fatalf("warnings %+v, want %q", result.Warnings, f.Warnings)
			}
			for i, want := range f.Warnings {
				got := result.Warnings[i].Message
				if got != want && (!f.WarningsArePrefixes || !strings.HasPrefix(got, want)) {
					t.Errorf("warning %d is %q, want %q", i, got, want)
				}
			}
			checkCoverage(t, source, result)

			// The stages map onto their blocks through #42's configuration,
			// with no warning of the mapping's own.
			mapped, err := mapping.Map(result, source, pipeline.LanguagePython)
			if err != nil {
				t.Fatalf("map: %v", err)
			}
			if len(mapped.Warnings) != len(result.Warnings) {
				t.Errorf("the mapping added warnings: %+v", mapped.Warnings)
			}
		})
	}
}

// The fixtures cover what the issue names: each pattern, each near miss,
// the byte-range cases, no stage, empty and unparseable files.
func TestTheFixturesCoverEveryCase(t *testing.T) {
	t.Parallel()
	byPattern := map[string]int{}
	names := map[string]bool{}
	for _, f := range fixtures(t) {
		if names[f.Name] {
			t.Errorf("two fixtures are named %q", f.Name)
		}
		names[f.Name] = true
		for _, pattern := range strings.Split(f.Pattern, ", ") {
			byPattern[pattern]++
		}
		if f.Pattern == "near miss" && (len(f.Stages) != 0 || f.Status != "parsed") {
			t.Errorf("near miss %q expects a stage", f.Name)
		}
	}
	for _, pattern := range []string{"source", "destination", "import", "nesting", "binding", "coverage", "ranges", "no stage", "near miss", "unparseable"} {
		if byPattern[pattern] == 0 {
			t.Errorf("no fixture for %s", pattern)
		}
	}
	for _, name := range []string{
		"kafka.KafkaConsumer", "kafka-python's KafkaConsumer", "a Consumer from another module",
		"a topic held in a variable", "a topic built by an f-string", "a concatenated topic",
		"two topics in one subscribe", "a client assigned twice", "a client bound in another function",
		"a client on an attribute", "an import inside a function", "an import inside a try",
		"a call that is not its own statement", "non-ASCII before a stage", "non-ASCII on the stage's line",
		"non-ASCII inside a stage", "CRLF line endings", "a UTF-8 byte-order mark", "tabs", "a coding line",
		"an empty file", "a whitespace-only file", "no client", "a syntax error",
		"nesting deep enough to exhaust the parser", "a one-element tuple", "nested in a function and a loop",
	} {
		if !names[name] {
			t.Errorf("no fixture %q", name)
		}
	}
}
