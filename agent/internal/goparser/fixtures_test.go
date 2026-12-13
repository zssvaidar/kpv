package goparser

// The fixtures in testdata/fixtures.json, each run through the real parser:
// its stages (type, topic and the exact text its range reads back), its
// regions (the exact text each reads back), its warnings, and every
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
	Status  string `json:"status"`
	Stages  []struct {
		Type  string `json:"type"`
		Topic string `json:"topic"`
		Text  string `json:"text"`
	} `json:"stages"`
	// Regions is the exact text of each region, unless WholeFileRegion is
	// set: the whole file, trimmed, is then the one region, which is what
	// every fixture with no stage answers.
	Regions         []string `json:"regions"`
	WholeFileRegion bool     `json:"wholeFileRegion"`
	Warnings        []string `json:"warnings"`
}

func (f fixture) regions() []string {
	if !f.WholeFileRegion {
		return f.Regions
	}
	return []string{strings.Trim(f.Source, " \t\r\n\f")}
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
	for _, f := range fixtures(t) {
		t.Run(f.Name, func(t *testing.T) {
			t.Parallel()
			source := []byte(f.Source)
			result := read(t, source)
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
			regions := f.regions()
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
				if got := result.Warnings[i].Message; got != want {
					t.Errorf("warning %d is %q, want %q", i, got, want)
				}
			}
			checkCoverage(t, source, result)

			// The stages map onto their blocks through #42's configuration,
			// with no warning of the mapping's own.
			mapped, err := mapping.Map(result, source, pipeline.LanguageGo)
			if err != nil {
				t.Fatalf("map: %v", err)
			}
			if len(mapped.Warnings) != len(result.Warnings) {
				t.Errorf("the mapping added warnings: %+v", mapped.Warnings)
			}
		})
	}
}

// The fixtures cover what the issue names: each pattern, each near miss, the
// byte-range cases, no stage, a syntax error, an unsupported client and a
// build-constrained file.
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
	for _, pattern := range []string{
		"source", "destination", "import", "nesting", "binding", "coverage",
		"ranges", "no stage", "near miss", "unparseable", "unsupported client",
		"build constraint",
	} {
		if byPattern[pattern] == 0 {
			t.Errorf("no fixture for %s", pattern)
		}
	}
	for _, name := range []string{
		"a consumer loop and a produce in its callback", "the client package under an alias",
		"a package-level client used in a function", "ProduceSync as its own statement",
		"a produce over several lines", "a topic held in a variable", "a concatenated topic",
		"two topics in one ConsumeTopics", "a topic pattern", "a client reassigned",
		"a produce on a field", "a record held in a variable", "a positional record literal",
		"a produce that is not its own statement", "the package name shadowed",
		"a client shadowed where it is used", "non-ASCII before a stage",
		"non-ASCII on the stage's line", "non-ASCII inside a stage",
		"an emoji before and inside a stage", "CRLF line endings", "tabs and blank lines", "a form feed outside a comment",
		"an empty file", "a whitespace-only file", "no client", "a syntax error",
		"sarama", "confluent-kafka-go", "segmentio's kafka-go",
		"an unsupported client beside franz-go", "a build-tag-excluded file",
		"an old-style build tag", "a go:build line below the package clause",
	} {
		if !names[name] {
			t.Errorf("no fixture %q", name)
		}
	}
}
