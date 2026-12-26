package importedit

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/detect"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/importer"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
	"github.com/zssvaidar/kpv/agent/internal/tsparser"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
	"github.com/zssvaidar/kpv/agent/internal/writeback"
)

// goApp is a franz-go entry point with an opaque helper, one source and two
// destinations, paid and late.
const goApp = `package main

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

func helper() string { return "not a stage" }

func main() {
	ctx := context.Background()
	client, err := kgo.NewClient(kgo.SeedBrokers("localhost:9092"), kgo.ConsumeTopics("orders"), kgo.ConsumerGroup("kpv"))
	if err != nil {
		panic(err)
	}
	defer client.Close()
	for {
		fetches := client.PollFetches(ctx)
		fetches.EachRecord(func(record *kgo.Record) {
			client.Produce(ctx, &kgo.Record{Topic: "paid", Value: record.Value}, nil)
			client.Produce(ctx, &kgo.Record{Topic: "late", Value: record.Value}, nil)
		})
	}
}
`

const pythonApp = `from confluent_kafka import Consumer, Producer

consumer = Consumer({"group.id": "g"})
consumer.subscribe(["orders"])
producer = Producer({})
producer.produce("paid", value=b"x")
`

const typeScriptApp = `import { KafkaJS } from "@confluentinc/kafka-javascript";
const kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: ["localhost:9092"] } });
const consumer = kafka.consumer({ kafkaJS: { groupId: "orders" } });
const producer = kafka.producer();

await consumer.subscribe({ topics: ["orders"] });
await producer.send({ topic: "paid", messages: [{ value: "x" }] });
`

// world is a scratch home with one authorized root holding the importable
// directory app, and every store an edit needs over a scratch config
// directory. open builds them again over the same directory, as a restart
// of the agent does.
type world struct {
	t                  *testing.T
	home, config, root string
	location           catalog.Location
	logs               *sourcetest.LockedBuffer

	catalog    *catalog.Catalog
	importer   *importer.Store
	workcopies *workcopy.Store
	conflicts  *conflicts.Store
	store      *Store
}

func newWorld(t *testing.T) *world {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, home: filepath.Join(base, "home"), logs: &sourcetest.LockedBuffer{}}
	w.config = filepath.Join(w.home, ".config", "kpv")
	w.root = filepath.Join(w.home, "code")
	w.location = catalog.Location{Root: w.root, Directory: "app"}
	if err := os.MkdirAll(filepath.Join(w.root, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.open()
	return w
}

func (w *world) open() {
	t := w.t
	t.Helper()
	logger := slog.New(slog.NewTextHandler(w.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, w.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(w.config, "roots.json"), logger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(w.root); err != nil {
		t.Fatal(err)
	}
	w.catalog, err = catalog.New(roots, guard, logger)
	if err != nil {
		t.Fatal(err)
	}
	goParser, pythonParser, tsParser := goparser.New(parser.Options{}), pythonparser.New(parser.Options{}), tsparser.New(parser.Options{})
	w.importer, err = importer.New(w.catalog, []importer.LanguageParser{
		{Language: detect.Go, Parser: goParser}, {Language: detect.Python, Parser: pythonParser}, {Language: detect.TypeScript, Parser: tsParser},
	}, logger)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := projectfs.OpenPrivateTree(roots, workcopy.TreeName)
	if err != nil {
		t.Fatal(err)
	}
	w.workcopies, err = workcopy.New(w.catalog, tree, logger)
	if err != nil {
		t.Fatal(err)
	}
	w.conflicts, err = conflicts.New(w.catalog, []conflicts.LanguageParser{
		{Language: pipeline.LanguageGo, Parser: goParser}, {Language: pipeline.LanguagePython, Parser: pythonParser}, {Language: pipeline.LanguageTypescript, Parser: tsParser},
	}, logger)
	if err != nil {
		t.Fatal(err)
	}
	w.store, err = New(w.catalog, w.importer, w.workcopies, w.conflicts, []LanguageParser{
		{Language: pipeline.LanguageGo, Parser: goParser}, {Language: pipeline.LanguagePython, Parser: pythonParser}, {Language: pipeline.LanguageTypescript, Parser: tsParser},
	}, logger)
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) write(path, text string) {
	w.t.Helper()
	at := filepath.Join(w.root, "app", filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) read(path string) string {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.root, "app", filepath.FromSlash(path)))
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

// goWorld is a world whose app is the Go project goApp.
func goWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.write("go.mod", "module example.com/app\n")
	w.write("main.go", goApp)
	return w
}

func (w *world) graph(entryPoint string) *Graph {
	w.t.Helper()
	graph, err := w.store.Graph(context.Background(), w.location, entryPoint)
	if err != nil {
		w.t.Fatalf("Graph: %v", err)
	}
	return graph
}

// staged is the text the working copy stages for path, "" with nothing
// staged, failing unless it is ready and based on the project file as it is.
func (w *world) staged(path string) string {
	w.t.Helper()
	review, err := w.workcopies.Review(w.location)
	if workcopy.KindOf(err) == workcopy.KindNotFound {
		return ""
	}
	if err != nil {
		w.t.Fatal(err)
	}
	for _, file := range review.Files {
		if file.Path == path {
			if file.State != workcopy.Ready || string(file.Base) != w.read(path) {
				w.t.Fatalf("the staged %s is %+v", path, file)
			}
			return string(file.Staged)
		}
	}
	return ""
}

// edit sends one edit on top of graph.
func (w *world) edit(graph *Graph, action, blockID, kind string, settings map[string]any) (*Graph, error) {
	w.t.Helper()
	return w.store.Edit(context.Background(), w.location, Request{
		EntryPoint: graph.EntryPoint, SHA256: graph.SHA256, Action: action, BlockID: blockID, Type: kind, Settings: settings,
	})
}

func (w *world) mustEdit(graph *Graph, action, blockID, kind string, settings map[string]any) *Graph {
	w.t.Helper()
	next, err := w.edit(graph, action, blockID, kind, settings)
	if err != nil {
		w.t.Fatalf("%s %s: %v", action, blockID, err)
	}
	return next
}

// settingsOf is the settings of a graph's block with its topic replaced.
func settingsOf(t *testing.T, graph *Graph, blockID, topic string) map[string]any {
	t.Helper()
	var mapped struct {
		Blocks []struct {
			Block map[string]any `json:"block"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(graph.PipelineJSON, &mapped); err != nil {
		t.Fatal(err)
	}
	for _, block := range mapped.Blocks {
		if block.Block["id"] == blockID {
			settings := map[string]any{}
			for name, value := range block.Block {
				if name != "id" && name != "type" {
					settings[name] = value
				}
			}
			settings["topic"] = topic
			return settings
		}
	}
	t.Fatalf("no block %s in %s", blockID, graph.PipelineJSON)
	return nil
}

func line(topic string) string {
	return "\t\t\tclient.Produce(ctx, &kgo.Record{Topic: \"" + topic + "\", Value: record.Value}, nil)\n"
}

func TestGoEditsAreStagedOneOnTopOfAnother(t *testing.T) {
	t.Parallel()
	w := goWorld(t)
	before := sourcetest.Snapshot(t, w.root)
	graph := w.graph("main.go")
	if graph.Staged != StateNone || graph.SHA256 != digest([]byte(goApp)) || graph.Language != "go" || graph.EntryPoint != "main.go" {
		t.Fatalf("the first graph: %+v", graph)
	}

	steps := []struct {
		name, action, blockID, kind string
		settings                    func(*Graph) map[string]any
		want                        string
		note                        string
	}{
		{"an edit", "edit", "kafkaDestination-1", "", func(g *Graph) map[string]any { return settingsOf(t, g, "kafkaDestination-1", "paid.v2") },
			strings.Replace(goApp, `Topic: "paid"`, `Topic: "paid.v2"`, 1), ""},
		{"an insert", "insert", "", "kafkaDestination", func(*Graph) map[string]any { return map[string]any{"topic": "fresh"} },
			strings.Replace(goApp, `Topic: "paid"`, `Topic: "paid.v2"`, 1) + "", InsertNote},
		{"a delete", "delete", "kafkaDestination-1", "", func(*Graph) map[string]any { return nil }, "", ""},
		{"an edit beside an opaque block", "edit", "kafkaSource-1", "", func(g *Graph) map[string]any { return settingsOf(t, g, "kafkaSource-1", "orders.v2") }, "", ""},
	}
	afterInsert := strings.Replace(strings.Replace(goApp, `Topic: "paid"`, `Topic: "paid.v2"`, 1), line("late"), line("late")+line("fresh"), 1)
	// A Go delete takes the statement and leaves its line's indent.
	afterDelete := strings.Replace(afterInsert, line("paid.v2"), "\t\t\t\n", 1)
	steps[1].want = afterInsert
	steps[2].want = afterDelete
	steps[3].want = strings.Replace(afterDelete, `ConsumeTopics("orders")`, `ConsumeTopics("orders.v2")`, 1)
	for _, step := range steps {
		previous := graph
		graph = w.mustEdit(graph, step.action, step.blockID, step.kind, step.settings(graph))
		if got := w.staged("main.go"); got != step.want {
			t.Fatalf("%s staged\n%s\nwant\n%s", step.name, got, step.want)
		}
		if graph.Staged != StateStaged || graph.SHA256 != digest([]byte(step.want)) || graph.Note != step.note {
			t.Fatalf("%s answered %+v", step.name, graph)
		}
		sameTree(t, before, sourcetest.Snapshot(t, w.root))
		// The graph drawn again is the staged text's.
		if again := w.graph("main.go"); again.SHA256 != graph.SHA256 || again.Staged != StateStaged || string(again.PipelineJSON) != string(graph.PipelineJSON) {
			t.Fatalf("%s drawn again: %+v", step.name, again)
		}
		// An edit on the text before is stale.
		if _, err := w.edit(previous, "edit", "kafkaSource-1", "", settingsOf(t, previous, "kafkaSource-1", "x")); KindOf(err) != KindChanged {
			t.Fatalf("%s: an edit on the text before answered %v", step.name, err)
		}
	}
	// The conflict store holds the user's own edits as no finding.
	report, err := w.conflicts.Check(context.Background(), w.location, func(path string) bool { return path == "main.go" })
	if err != nil || report.Blocked || len(report.Files[0].Findings) != 0 {
		t.Fatalf("the conflict check after the edits: %+v, %v", report, err)
	}
}

func sameTree(t *testing.T, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("the project changed: %d files, then %d", len(before), len(after))
	}
	for path, content := range before {
		if after[path] != content {
			t.Fatalf("the project's %s changed", path)
		}
	}
}

func needProgram(t *testing.T, program string) {
	t.Helper()
	if _, err := exec.LookPath(program); err != nil {
		t.Skipf("%s is not on PATH, so its parser sidecar cannot be run", program)
	}
}

func TestTheSameEditInPythonAndTypeScript(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		program, path, project, from, to string
	}{
		{"python3", "main.py", pythonApp, `produce("paid"`, `produce("paid.v2"`},
		{"node", "main.ts", typeScriptApp, `topic: "paid"`, `topic: "paid.v2"`},
	} {
		t.Run(test.path, func(t *testing.T) {
			t.Parallel()
			needProgram(t, test.program)
			w := newWorld(t)
			w.write(test.path, test.project)
			graph := w.graph(test.path)
			graph = w.mustEdit(graph, "edit", "kafkaDestination-1", "", settingsOf(t, graph, "kafkaDestination-1", "paid.v2"))
			if got, want := w.staged(test.path), strings.Replace(test.project, test.from, test.to, 1); got != want {
				t.Fatalf("staged %q, want %q", got, want)
			}
			if w.read(test.path) != test.project || graph.Staged != StateStaged {
				t.Fatalf("the project changed, or the graph is %+v", graph)
			}
		})
	}
}

func TestWhatStopsAnEditStagesNothing(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		prepare func(w *world) (*Graph, Request)
		want    ErrorKind
	}{
		"a refusal": {func(w *world) (*Graph, Request) {
			graph := w.graph("main.go")
			return graph, Request{EntryPoint: "main.go", SHA256: graph.SHA256, Action: "delete", BlockID: "kafkaSource-1"}
		}, KindRefused},
		"a stale SHA-256": {func(w *world) (*Graph, Request) {
			graph := w.graph("main.go")
			return graph, Request{EntryPoint: "main.go", SHA256: digest([]byte("another text")), Action: "edit", BlockID: "kafkaDestination-1", Settings: settingsOf(w.t, graph, "kafkaDestination-1", "x")}
		}, KindChanged},
		"a conflict": {func(w *world) (*Graph, Request) {
			graph := w.graph("main.go")
			w.write("main.go", strings.Replace(goApp, `Topic: "late"`, `Topic: "bad topic"`, 1))
			return graph, Request{EntryPoint: "main.go", SHA256: digest([]byte(goApp)), Action: "edit", BlockID: "kafkaDestination-1", Settings: settingsOf(w.t, graph, "kafkaDestination-1", "x")}
		}, KindConflict},
		"a file that does not parse": {func(w *world) (*Graph, Request) {
			broken := strings.Replace(goApp, "func main() {", "func main() {{", 1)
			w.write("main.go", broken)
			return nil, Request{EntryPoint: "main.go", SHA256: digest([]byte(broken)), Action: "edit", BlockID: "kafkaDestination-1", Settings: map[string]any{"topic": "x"}}
		}, KindConflict},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := goWorld(t)
			_, request := test.prepare(w)
			before := sourcetest.Snapshot(t, w.root)
			_, err := w.store.Edit(context.Background(), w.location, request)
			if KindOf(err) != test.want {
				t.Fatalf("answered %v, want %s", err, test.want)
			}
			var fault *Error
			if test.want == KindConflict && (!asError(err, &fault) || fault.Report == nil || !fault.Report.Blocked) {
				t.Fatalf("a conflict carries no blocked report: %+v", err)
			}
			if test.want == KindRefused && (!asError(err, &fault) || fault.Refusal == nil || fault.Refusal.Reason != string(writeback.ReasonGoSource)) {
				t.Fatalf("a refusal carries no reason: %+v", err)
			}
			if w.staged("main.go") != "" {
				t.Fatal("something was staged")
			}
			sameTree(t, before, sourcetest.Snapshot(t, w.root))
		})
	}
}

func asError(err error, target **Error) bool {
	fault, ok := err.(*Error)
	*target = fault
	return ok
}

func TestAnEditAndItsReverseLeaveNothingStaged(t *testing.T) {
	t.Parallel()
	w := goWorld(t)
	graph := w.graph("main.go")
	graph = w.mustEdit(graph, "edit", "kafkaDestination-1", "", settingsOf(t, graph, "kafkaDestination-1", "paid.v2"))
	graph = w.mustEdit(graph, "edit", "kafkaDestination-1", "", settingsOf(t, graph, "kafkaDestination-1", "paid"))
	if graph.Staged != StateNone || graph.SHA256 != digest([]byte(goApp)) || w.staged("main.go") != "" {
		t.Fatalf("after the reverse: %+v", graph)
	}
	if w.conflicts.HasEdit(w.location, "main.go") {
		t.Fatal("the conflict store still holds an edit")
	}
	if again := w.graph("main.go"); again.Staged != StateNone {
		t.Fatalf("drawn again: %+v", again)
	}
}

func TestAfterARestartTheStagedTextIsKept(t *testing.T) {
	t.Parallel()
	w := goWorld(t)
	graph := w.graph("main.go")
	graph = w.mustEdit(graph, "edit", "kafkaDestination-1", "", settingsOf(t, graph, "kafkaDestination-1", "paid.v2"))
	w.open()
	again := w.graph("main.go")
	if again.Staged != StateStaged || again.SHA256 != graph.SHA256 {
		t.Fatalf("the graph after a restart: %+v", again)
	}
	again = w.mustEdit(again, "edit", "kafkaDestination-2", "", settingsOf(t, again, "kafkaDestination-2", "late.v2"))
	want := strings.Replace(strings.Replace(goApp, `Topic: "paid"`, `Topic: "paid.v2"`, 1), `Topic: "late"`, `Topic: "late.v2"`, 1)
	if got := w.staged("main.go"); got != want {
		t.Fatalf("the second edit staged\n%s", got)
	}
	// An outside edit to that stage is a conflict, and it cannot be
	// resolved: what was edited before the restart is not known.
	w.write("main.go", strings.Replace(goApp, `Topic: "paid"`, `Topic: "paid.x"`, 1))
	report, err := w.conflicts.Check(context.Background(), w.location, func(path string) bool { return path == "main.go" })
	if err != nil || !report.Blocked {
		t.Fatalf("the outside edit: %+v, %v", report, err)
	}
	_, err = w.conflicts.Resolve(w.location, []conflicts.Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: conflicts.KeepGraph}}, w.store.Writer(context.Background(), w.location))
	if conflicts.KindOf(err) != conflicts.KindInvalid {
		t.Fatalf("a resolve after a restart: %v", err)
	}
}

func TestAResolveAfterAnOutsideEditStagesANewText(t *testing.T) {
	t.Parallel()
	// The outside edit changes the destination the user edited, and adds a
	// blank line between the two destinations, which no stage and no opaque
	// block holds.
	outside := strings.Replace(strings.Replace(goApp, `Topic: "paid"`, `Topic: "paid.x"`, 1), "nil)\n\t\t\tclient.Produce", "nil)\n\n\t\t\tclient.Produce", 1)
	for _, test := range []struct {
		choice conflicts.Choice
		want   string
	}{
		{conflicts.KeepGraph, strings.Replace(outside, `Topic: "paid.x"`, `Topic: "paid.v2"`, 1)},
		{conflicts.KeepSource, ""},
	} {
		t.Run(string(test.choice), func(t *testing.T) {
			t.Parallel()
			w := goWorld(t)
			graph := w.graph("main.go")
			w.mustEdit(graph, "edit", "kafkaDestination-1", "", settingsOf(t, graph, "kafkaDestination-1", "paid.v2"))
			w.write("main.go", outside)
			report, err := w.conflicts.Check(context.Background(), w.location, func(path string) bool { return path == "main.go" })
			if err != nil || !report.Blocked {
				t.Fatalf("the outside edit: %+v, %v", report, err)
			}
			if again := w.graph("main.go"); again.Staged != StateOutdated || again.SHA256 != digest([]byte(outside)) {
				t.Fatalf("the graph with a conflict: %+v", again)
			}
			resolved, err := w.conflicts.Resolve(w.location, []conflicts.Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: test.choice}}, w.store.Writer(context.Background(), w.location))
			if err != nil || resolved.Blocked {
				t.Fatalf("Resolve = %+v, %v", resolved, err)
			}
			if got := w.staged("main.go"); got != test.want {
				t.Fatalf("staged\n%s\nwant\n%s", got, test.want)
			}
			if test.want == "" {
				return
			}
			review, err := w.workcopies.Review(w.location)
			if err != nil {
				t.Fatal(err)
			}
			if applied, err := w.workcopies.Apply(w.location, review.Revision); err != nil || !applied.Complete {
				t.Fatalf("Apply = %+v, %v", applied, err)
			}
			if got := w.read("main.go"); got != test.want {
				t.Fatalf("applied %q", got)
			}
		})
	}
}

func TestTwoEditsOnOneTextAtOnce(t *testing.T) {
	t.Parallel()
	w := goWorld(t)
	graph := w.graph("main.go")
	var wait sync.WaitGroup
	errs := make([]error, 2)
	for index, topic := range []string{"one", "two"} {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, errs[index] = w.edit(graph, "edit", "kafkaDestination-1", "", settingsOf(t, graph, "kafkaDestination-1", topic))
		}()
	}
	wait.Wait()
	staged := 0
	for _, err := range errs {
		switch KindOf(err) {
		case "":
			if err != nil {
				t.Fatal(err)
			}
			staged++
		case KindChanged:
		default:
			t.Fatalf("an edit answered %v", err)
		}
	}
	if staged != 1 {
		t.Fatalf("%d edits were staged, want 1: %v", staged, errs)
	}
}

func TestAnEditBesideAResolveNeverDeadlocks(t *testing.T) {
	t.Parallel()
	w := goWorld(t)
	graph := w.graph("main.go")
	w.mustEdit(graph, "edit", "kafkaDestination-1", "", settingsOf(t, graph, "kafkaDestination-1", "paid.v2"))
	w.write("main.go", strings.Replace(goApp, `Topic: "paid"`, `Topic: "paid.x"`, 1))
	staged := func(path string) bool { return path == "main.go" }
	if _, err := w.conflicts.Check(context.Background(), w.location, staged); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wait sync.WaitGroup
		for round := 0; round < 8; round++ {
			wait.Add(3)
			go func() {
				defer wait.Done()
				_, _ = w.store.Edit(context.Background(), w.location, Request{EntryPoint: "main.go", SHA256: digest([]byte(goApp)), Action: "edit", BlockID: "kafkaDestination-2", Settings: map[string]any{"topic": "late.v2"}})
			}()
			go func() {
				defer wait.Done()
				_, _ = w.conflicts.Resolve(w.location, []conflicts.Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: conflicts.KeepGraph}}, w.store.Writer(context.Background(), w.location))
			}()
			go func() {
				defer wait.Done()
				_, _ = w.store.Graph(context.Background(), w.location, "main.go")
			}()
		}
		wait.Wait()
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("an edit beside a resolve did not finish: a deadlock")
	}
}

func TestNoAnswerOrLogLineHoldsFileText(t *testing.T) {
	t.Parallel()
	w := goWorld(t)
	graph := w.graph("main.go")
	graph = w.mustEdit(graph, "edit", "kafkaDestination-1", "", settingsOf(t, graph, "kafkaDestination-1", "paid.v2"))
	_, err := w.edit(graph, "delete", "kafkaSource-1", "", nil)
	if KindOf(err) != KindRefused {
		t.Fatal(err)
	}
	for _, text := range []string{"helper", "SeedBrokers", "PollFetches", w.root} {
		if strings.Contains(err.Error(), text) || strings.Contains(w.logs.String(), text) {
			t.Fatalf("%q is in an answer or a log line", text)
		}
	}
}

func TestNewRefusesBadWiring(t *testing.T) {
	t.Parallel()
	w := goWorld(t)
	pair := []LanguageParser{{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})}}
	for name, build := range map[string]func() (*Store, error){
		"no catalog":    func() (*Store, error) { return New(nil, w.importer, w.workcopies, w.conflicts, pair, nil) },
		"no importer":   func() (*Store, error) { return New(w.catalog, nil, w.workcopies, w.conflicts, pair, nil) },
		"no workcopies": func() (*Store, error) { return New(w.catalog, w.importer, nil, w.conflicts, pair, nil) },
		"no conflicts":  func() (*Store, error) { return New(w.catalog, w.importer, w.workcopies, nil, pair, nil) },
		"no parsers":    func() (*Store, error) { return New(w.catalog, w.importer, w.workcopies, w.conflicts, nil, nil) },
		"a nil parser": func() (*Store, error) {
			return New(w.catalog, w.importer, w.workcopies, w.conflicts, []LanguageParser{{Language: pipeline.LanguageGo}}, nil)
		},
		"a duplicate": func() (*Store, error) {
			return New(w.catalog, w.importer, w.workcopies, w.conflicts, append(pair, pair...), nil)
		},
		"no language": func() (*Store, error) {
			return New(w.catalog, w.importer, w.workcopies, w.conflicts, []LanguageParser{{Parser: pair[0].Parser}}, nil)
		},
	} {
		if store, err := build(); store != nil || KindOf(err) != KindInvalid {
			t.Errorf("%s: %v, %v", name, store, err)
		}
	}
}
