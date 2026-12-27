//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/detect"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/importedit"
	"github.com/zssvaidar/kpv/agent/internal/importer"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/tsparser"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
	"github.com/zssvaidar/kpv/agent/internal/writeback"
)

// preservationImportCase is one imported source file of case 6. Its text is
// head, source, between, paid, gap, late, tail: three supported stages (one
// Kafka source, two destinations) with code no stage covers before, between
// and after them. The opaque texts hold what a rewrite would lose: trailing
// spaces, a tab-only line, non-ASCII text, comments that name the topics
// and, in Go and TypeScript, a carriage return.
type preservationImportCase struct {
	name, program, entryPoint string
	// others are the project's other files.
	others                                       map[string]string
	head, source, between, paid, gap, late, tail string
	// separator is the whitespace an insert puts before its statement: a
	// newline and the last destination's indent.
	separator string
}

func (c preservationImportCase) text() string {
	return c.head + c.source + c.between + c.paid + c.gap + c.late + c.tail
}

var preservationImportCases = []preservationImportCase{
	{
		name: "go", entryPoint: "main.go",
		others: map[string]string{"go.mod": "module example.com/service\n"},
		head: "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\n" +
			"// helper is the user's: Grüße, 注文, \"paid\".   \nfunc helper()   string { return `a\t\r\n  b` }\n\t\n" +
			"func main() {\n\tctx := context.Background()\n\t",
		source: "client, err := kgo.NewClient(kgo.SeedBrokers(\"localhost:9092\"), kgo.ConsumeTopics(\"orders\"), kgo.ConsumerGroup(\"kpv\"))",
		between: "\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tdefer client.Close()\n\tseen := 0 // not \"orders\"   \n\t\n\tfor {\n" +
			"\t\tfetches := client.PollFetches(ctx)\n\t\tfetches.EachRecord(func(record *kgo.Record) {\n\t\t\t",
		paid:      "client.Produce(ctx, &kgo.Record{Topic: \"paid\", Value: record.Value}, nil)",
		gap:       "\n\t\t\tseen   +=   len(helper()) // gap: \"paid\", \"late\", é   \n\t\t\t",
		late:      "client.Produce(ctx, &kgo.Record{Topic: \"late\", Value: record.Value}, nil)",
		tail:      "\n\t\t})\n\t}\n}\n\n/* trailing   \n\t\"late\" */\n",
		separator: "\n\t\t\t",
	},
	{
		name: "python", program: "python3", entryPoint: "main.py",
		head: "from confluent_kafka import Consumer, Producer\n\n\n" +
			"def helper(value):   \n\t# the user's: Grüße, 注文, \"paid\"\n\treturn  value or b'''a\t\n  b'''\n\t\n" +
			"consumer = Consumer({\"group.id\": \"g\"})\n",
		source:    "consumer.subscribe([\"orders\"])",
		between:   "\nseen = {  'orders' : 0 }   # not \"orders\"\nproducer = Producer({})\n",
		paid:      "producer.produce(\"paid\", value=b\"x\")",
		gap:       "\nseen['orders']   +=   len(helper(b\"\"))  # gap: \"paid\", \"late\", é   \n",
		late:      "producer.produce(\"late\", value=b\"y\")",
		tail:      "\n\n@staticmethod\ndef trailing( ): pass   \n# \"late\"\n",
		separator: "\n",
	},
	{
		name: "typescript", program: "node", entryPoint: "main.ts",
		head: "import { KafkaJS } from \"@confluentinc/kafka-javascript\";\n" +
			"const kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: [\"localhost:9092\"] } });\n" +
			"const consumer = kafka.consumer({ kafkaJS: { groupId: \"orders\" } });\nconst producer = kafka.producer();\n\n" +
			"// the user's: Grüße, 注文, \"paid\"   \nfunction helper( value : string ) { return `a\t\r\n  ${value}` }\n\t\n",
		source:    "await consumer.subscribe({ topics: [\"orders\"] });",
		between:   "\nlet seen   = 0   // not \"orders\"\n",
		paid:      "await producer.send({ topic: \"paid\", messages: [{ value: \"x\" }] });",
		gap:       "\nseen   +=   helper(\"\").length; // gap: \"paid\", \"late\", é   \n",
		late:      "await producer.send({ topic: \"late\", messages: [{ value: \"y\" }] });",
		tail:      "\n\nclass Trailing   { }\n/* \"late\"   */\n",
		separator: "\n",
	},
}

// preservationImport is an imported project, root/service, beside the
// fixture's own pipeline root/app, with the real import, conflict and edit
// stores main.go wires over the fixture's catalog and working copies.
type preservationImport struct {
	*preservationFixture
	at    catalog.Location
	file  string // the entry point, absolute
	rel   string // the entry point, relative to the fixture root
	edits *importedit.Store
}

func newPreservationImport(t *testing.T, c preservationImportCase) *preservationImport {
	t.Helper()
	f := newPreservationFixture(t, []byte(preservationPythonV1))
	service := filepath.Join(f.root, "service")
	preservationWrite(t, filepath.Join(service, c.entryPoint), []byte(c.text()))
	preservationWrite(t, filepath.Join(service, "src", "blob.bin"), f.blob)
	preservationWrite(t, filepath.Join(service, "notes.txt"), []byte("the user's: \"paid\"  \r\n"))
	for path, text := range c.others {
		preservationWrite(t, filepath.Join(service, path), []byte(text))
	}

	goParser, pythonParser, tsParser := goparser.New(parser.Options{}), pythonparser.New(parser.Options{}), tsparser.New(parser.Options{})
	imports, err := importer.New(f.pipelines, []importer.LanguageParser{
		{Language: detect.Go, Parser: goParser}, {Language: detect.Python, Parser: pythonParser}, {Language: detect.TypeScript, Parser: tsParser},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	conflictStore, err := conflicts.New(f.pipelines, []conflicts.LanguageParser{
		{Language: pipeline.LanguageGo, Parser: goParser}, {Language: pipeline.LanguagePython, Parser: pythonParser}, {Language: pipeline.LanguageTypescript, Parser: tsParser},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	edits, err := importedit.New(f.pipelines, imports, f.workcopies, conflictStore, []importedit.LanguageParser{
		{Language: pipeline.LanguageGo, Parser: goParser}, {Language: pipeline.LanguagePython, Parser: pythonParser}, {Language: pipeline.LanguageTypescript, Parser: tsParser},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &preservationImport{
		preservationFixture: f,
		at:                  catalog.Location{Root: f.root, Directory: "service"},
		file:                filepath.Join(service, c.entryPoint),
		rel:                 "service/" + c.entryPoint,
		edits:               edits,
	}
}

func (i *preservationImport) graph(t *testing.T) *importedit.Graph {
	t.Helper()
	graph, err := i.edits.Graph(context.Background(), i.at, filepath.Base(i.file))
	if err != nil {
		t.Fatalf("graph: %v", err)
	}
	return graph
}

// preservationBlock is a mapped block's id and, for an opaque one, its text.
type preservationBlock struct {
	ID         string `json:"id"`
	SourceText string `json:"sourceText"`
}

func preservationBlocks(t *testing.T, graph *importedit.Graph) []preservationBlock {
	t.Helper()
	var mapped struct {
		Blocks []struct {
			Block preservationBlock `json:"block"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(graph.PipelineJSON, &mapped); err != nil {
		t.Fatal(err)
	}
	out := make([]preservationBlock, 0, len(mapped.Blocks))
	for _, entry := range mapped.Blocks {
		out = append(out, entry.Block)
	}
	return out
}

// preservationNeedProgram skips a case whose parser sidecar cannot run on
// this machine, as the parsers' own tests do. In CI, where the suite blocks
// a release, a missing program fails it instead.
func preservationNeedProgram(t *testing.T, program string) {
	t.Helper()
	if program == "" {
		return
	}
	if _, err := exec.LookPath(program); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is not on PATH, so this preservation case cannot run", program)
		}
		t.Skipf("%s is not on PATH, so its parser sidecar cannot be run", program)
	}
}

// Case 6: editing the supported stages around opaque blocks of an imported
// source. An edit, an insert and a delete are each staged through
// importedit.Store.Edit and applied through the working copy. Staging
// touches nothing in the project. Each apply changes the entry point alone,
// to exactly the text with that one stage changed, so every opaque block
// keeps its bytes. Untouched: everything else in the root, both blobs
// included. The opaque blocks are the regions the real parsers report for
// the code around the stages: they cover all of it, so no block here is
// one internal/mapping mints for code a parser left out (mapping_test.go).
func TestPreservationImportedEditsAroundOpaqueBlocks(t *testing.T) {
	t.Parallel()
	for _, c := range preservationImportCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			preservationNeedProgram(t, c.program)
			i := newPreservationImport(t, c)

			// The fixture is what it says: three stages, and four opaque
			// blocks holding exactly the text around them, trimmed.
			opaque := []string{c.head, c.between, c.gap, c.tail}
			for at, text := range opaque {
				opaque[at] = strings.Trim(text, " \t\r\n\f")
			}
			want := []preservationBlock{
				{"unsupportedCode-1", opaque[0]}, {"kafkaSource-1", ""},
				{"unsupportedCode-2", opaque[1]}, {"kafkaDestination-1", ""},
				{"unsupportedCode-3", opaque[2]}, {"kafkaDestination-2", ""},
				{"unsupportedCode-4", opaque[3]},
			}
			got := preservationBlocks(t, i.graph(t))
			if len(got) != len(want) {
				t.Fatalf("blocks %q, want %q", got, want)
			}
			for at := range want {
				if got[at] != want[at] {
					t.Fatalf("block %d is %q, want %q", at, got[at], want[at])
				}
			}

			paid := strings.Replace(c.paid, `"paid"`, `"paid.v2"`, 1)
			fresh := c.late + c.separator + strings.Replace(c.late, `"late"`, `"fresh"`, 1)
			for _, step := range []struct {
				name    string
				request importedit.Request
				want    string
			}{
				{"edit", importedit.Request{Action: "edit", BlockID: "kafkaDestination-1", Settings: map[string]any{"topic": "paid.v2"}},
					c.head + c.source + c.between + paid + c.gap + c.late + c.tail},
				{"insert", importedit.Request{Action: "insert", Type: "kafkaDestination", Settings: map[string]any{"topic": "fresh"}},
					c.head + c.source + c.between + paid + c.gap + fresh + c.tail},
				{"delete", importedit.Request{Action: "delete", BlockID: "kafkaDestination-1"},
					c.head + c.source + c.between + c.gap + fresh + c.tail},
			} {
				before := i.whole(t)
				graph := i.graph(t)
				step.request.EntryPoint, step.request.SHA256 = graph.EntryPoint, graph.SHA256
				if _, err := i.edits.Edit(context.Background(), i.at, step.request); err != nil {
					t.Fatalf("%s: %v", step.name, err)
				}
				preservationAssertSameTree(t, "the whole tree after staging the "+step.name, before, i.whole(t))

				review, err := i.workcopies.Review(i.at)
				if err != nil {
					t.Fatalf("%s: review: %v", step.name, err)
				}
				report, err := i.workcopies.Apply(i.at, review.Revision)
				if err != nil {
					t.Fatalf("%s: apply: %v", step.name, err)
				}
				if !report.Complete || len(report.Files) != 1 || report.Files[0] != (workcopy.Outcome{Path: c.entryPoint, Result: workcopy.Written}) {
					t.Fatalf("%s: apply report %+v, want %s alone written", step.name, report, c.entryPoint)
				}
				applied := preservationRead(t, i.file)
				if !bytes.Equal(applied, []byte(step.want)) {
					t.Fatalf("%s applied\n%q\nwant\n%q", step.name, applied, step.want)
				}
				for _, text := range opaque {
					if !bytes.Contains(applied, []byte(text)) {
						t.Fatalf("%s: the opaque text %q is gone", step.name, text)
					}
				}
				preservationAssertSameTree(t, "the whole tree after applying the "+step.name, before, i.whole(t), i.rel)
				i.assertBlob(t)
			}
		})
	}
}

// Case 6, the refusal: an edit or a delete aimed at an opaque block between
// two stages is refused, nothing is staged, and nothing in the root changes.
func TestPreservationOpaqueBlockEditIsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range preservationImportCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			preservationNeedProgram(t, c.program)
			i := newPreservationImport(t, c)
			before := i.whole(t)
			graph := i.graph(t)
			for _, request := range []importedit.Request{
				{Action: "edit", BlockID: "unsupportedCode-3", Settings: map[string]any{"topic": "x"}},
				{Action: "delete", BlockID: "unsupportedCode-3"},
			} {
				request.EntryPoint, request.SHA256 = graph.EntryPoint, graph.SHA256
				_, err := i.edits.Edit(context.Background(), i.at, request)
				var fault *importedit.Error
				if !errors.As(err, &fault) || fault.Kind != importedit.KindRefused || fault.Refusal == nil || fault.Refusal.Reason != string(writeback.ReasonOpaqueBlock) {
					t.Fatalf("%s of an opaque block answered %v, want a refusal for the opaque block", request.Action, err)
				}
				if review, err := i.workcopies.Review(i.at); workcopy.KindOf(err) != workcopy.KindNotFound && (err != nil || len(review.Files) != 0) {
					t.Fatalf("%s of an opaque block left %+v, %v staged", request.Action, review, err)
				}
				preservationAssertSameTree(t, "the whole tree after a refused "+request.Action, before, i.whole(t))
				i.assertBlob(t)
			}
		})
	}
}
