package tsparser

// The user's source is never executed, a missing node is unavailable, and
// the client is the package.json row of internal/manifests' table.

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

const canary = "KPV-NODE-CANARY-5c1e"

// payload is a valid module that, run, writes the canary to stdout and
// creates files in directory, and defines its own kpv_parse.
func payload(directory string) string {
	return "import { writeFileSync } from \"node:fs\";\n" +
		"import { execSync } from \"node:child_process\";\n" +
		"console.log(\"" + canary + "\");\n" +
		"process.stdout.write(\"" + canary + "\");\n" +
		"writeFileSync(" + quote(filepath.Join(directory, "created")) + ", \"" + canary + "\");\n" +
		"execSync(" + quote("touch "+filepath.Join(directory, "touched")) + ");\n" +
		"export function kpv_parse(encoded) { console.log(\"" + canary + "\"); }\n" +
		"kpv_parse(\"\");\n"
}

func quote(s string) string {
	encoded, _ := json.Marshal(s)
	return string(encoded)
}

func TestTheSourceIsNeverExecuted(t *testing.T) {
	t.Parallel()
	needNode(t)
	cases := map[string]func(string) string{
		"a valid module": payload,
		"TypeScript":     func(d string) string { return "const n: number = 1;\n" + payload(d) },
		"a quote, a parenthesis, a newline and a backtick": func(d string) string {
			return "\")\n`\n" + payload(d)
		},
		"a closed template and a comment end": func(d string) string {
			return "const s = `${1}`; */ \")\n" + payload(d)
		},
		"the client and a stage": func(d string) string {
			return "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\n" +
				"const kafka = new KafkaJS.Kafka({});\nconst consumer = kafka.consumer({});\n" +
				"await consumer.subscribe({ topics: [\"orders\"] });\n" + payload(d)
		},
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

// With no node on PATH the parse is unavailable, the kind #96 shows with
// #51's node notInstalled sentence. Not parallel: it sets PATH.
func TestNoNodeIsUnavailable(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	result, err := New(parser.Options{}).Parse(context.Background(), []byte("import { KafkaJS } from \"@confluentinc/kafka-javascript\";\n"))
	var typed *parser.Error
	if result != nil || !errors.As(err, &typed) || typed.Kind != parser.KindUnavailable {
		t.Fatalf("got %+v, %v; want a *parser.Error of kind unavailable", result, err)
	}
}

// The patterns are for the package.json row of #22's client table.
func TestTheClientIsThePackageJSONRowOfTheManifestsTable(t *testing.T) {
	t.Parallel()
	for _, client := range manifests.Clients() {
		if client.Kind == manifests.PackageJSON && client.Name == "@confluentinc/kafka-javascript" {
			return
		}
	}
	t.Fatalf("internal/manifests' client table has no package.json row @confluentinc/kafka-javascript: %+v", manifests.Clients())
}
