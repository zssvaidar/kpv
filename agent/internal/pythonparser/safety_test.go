package pythonparser

// The user's source is never executed, a missing python3 is unavailable, and
// the client is the Python row of internal/manifests' table.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/manifests"
	"github.com/zssvaidar/kpv/agent/internal/parser"
)

const canary = "KPV-PYTHON-CANARY-7f3a"

// payload is valid Python that, run, writes the canary to stdout and creates
// files in directory.
func payload(directory string) string {
	file := filepath.Join(directory, "created")
	return "import os, sys\n" +
		"print(\"" + canary + "\")\n" +
		"sys.stdout.write(\"" + canary + "\")\n" +
		"open(" + quote(file) + ", \"w\").write(\"" + canary + "\")\n" +
		"os.system(\"touch " + filepath.Join(directory, "touched") + "\")\n" +
		"def kpv_parse(encoded):\n    print(\"" + canary + "\")\n" +
		"kpv_parse(\"\")\n"
}

func quote(s string) string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

func TestTheSourceIsNeverExecuted(t *testing.T) {
	t.Parallel()
	needPython(t)
	cases := map[string]func(string) string{
		"valid Python":              payload,
		"a quote and a parenthesis": func(d string) string { return "\")\nimport os\n" + payload(d) },
		"a quote, a newline, import os": func(d string) string {
			return "x = 1\n\")\nimport os\nos.system(\"touch " + filepath.Join(d, "touched") + "\")\n" + payload(d)
		},
		"a triple quote":        func(d string) string { return "\"\"\"\n" + payload(d) },
		"a closed triple quote": func(d string) string { return "x = \"\"\"\"\"\"\n" + payload(d) + "\"\"\"\n" },
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			directory := t.TempDir()
			source := []byte(build(directory))
			result := parse(t, source)
			encoded, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), canary) {
				t.Fatalf("the canary is in the result: %s", encoded)
			}
			checkCoverage(t, source, result)
			entries, err := os.ReadDir(directory)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("the source ran: %s holds %v", directory, entries)
			}
		})
	}
}

// With no python3 on PATH the parse is unavailable, the kind #96 shows with
// #51's python3 notInstalled sentence. Not parallel: it sets PATH.
func TestNoPython3IsUnavailable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	result, err := New(parser.Options{}).Parse(context.Background(), []byte("import confluent_kafka\n"))
	var typed *parser.Error
	if result != nil || !errors.As(err, &typed) || typed.Kind != parser.KindUnavailable {
		t.Fatalf("got %+v, %v; want a *parser.Error of kind unavailable", result, err)
	}
}

// The patterns are for the Python row of #22's client table.
func TestTheClientIsThePythonRowOfTheManifestsTable(t *testing.T) {
	t.Parallel()
	for _, client := range manifests.Clients() {
		if client.Kind == manifests.Requirements && client.Name == "confluent-kafka" {
			return
		}
	}
	t.Fatalf("internal/manifests' client table has no requirements.txt row confluent-kafka: %+v", manifests.Clients())
}
