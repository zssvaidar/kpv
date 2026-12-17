// The import service (#96, slice B) over guard-rooted real project trees:
// listing, detection, and import through the real parsers (#38–#40) where
// they are present, with the whole root snapshot before and after every
// operation — nothing is written into the project, failure cases included,
// and no pipeline.yaml appears.

package importer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/detect"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
	"github.com/zssvaidar/kpv/agent/internal/tsparser"
)

// world is a scratch home with a roots store, a catalog and an import
// store wired with the given parsers.
type world struct {
	t       *testing.T
	home    string
	roots   *projectfs.Roots
	catalog *catalog.Catalog
	store   *Store
}

func realParsers() []LanguageParser {
	return []LanguageParser{
		{Language: detect.Python, Parser: pythonparser.New(parser.Options{})},
		{Language: detect.TypeScript, Parser: tsparser.New(parser.Options{})},
		{Language: detect.Go, Parser: goparser.New(parser.Options{})},
	}
}

func newWorld(t *testing.T, parsers []LanguageParser) *world {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(home, ".config", "kpv", "roots.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.New(roots, guard, nil)
	if err != nil {
		t.Fatal(err)
	}
	store, err := New(cat, parsers, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &world{t: t, home: home, roots: roots, catalog: cat, store: store}
}

// root makes a directory under home and authorizes it, returning its path.
func (w *world) root(name string) string {
	w.t.Helper()
	path := filepath.Join(w.home, name)
	if err := os.MkdirAll(path, 0o755); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.roots.Authorize(path); err != nil {
		w.t.Fatalf("authorize %s: %v", name, err)
	}
	return path
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// assertUnchanged fails when the tree under dir differs from before.
func assertUnchanged(t *testing.T, dir string, before map[string]string) {
	t.Helper()
	after := sourcetest.Snapshot(t, dir)
	if reflect.DeepEqual(before, after) {
		return
	}
	for name, content := range before {
		if after[name] != content {
			t.Fatalf("the tree changed at %s:\nbefore %q\nafter  %q", name, content, after[name])
		}
	}
	for name := range after {
		if _, ok := before[name]; !ok {
			t.Fatalf("the tree gained %s", name)
		}
	}
	t.Fatalf("the tree changed")
}

// assertNoPipelineYAML fails when any pipeline.yaml is under dir.
func assertNoPipelineYAML(t *testing.T, dir string) {
	t.Helper()
	for name := range sourcetest.Snapshot(t, dir) {
		if filepath.Base(name) == catalog.FileName {
			t.Errorf("a pipeline.yaml is at %s", name)
		}
	}
}

func needProgram(t *testing.T, program string) {
	t.Helper()
	if _, err := exec.LookPath(program); err != nil {
		t.Skipf("%s is not on PATH, so its parser sidecar cannot be run", program)
	}
}

// mapped is the decoded shape of an import's pipeline JSON that these
// tests read: block types, topics and opaque texts, ranges and warnings.
type mapped struct {
	Language string `json:"language"`
	Blocks   []struct {
		Block map[string]any `json:"block"`
		Range struct {
			Start int `json:"start"`
			End   int `json:"end"`
		} `json:"range"`
	} `json:"blocks"`
	Warnings []struct {
		Message string `json:"message"`
	} `json:"warnings"`
}

func decodeMapped(t *testing.T, imported *Imported) mapped {
	t.Helper()
	var out mapped
	if err := json.Unmarshal(imported.PipelineJSON, &out); err != nil {
		t.Fatalf("the imported pipeline is not JSON: %v (%s)", err, imported.PipelineJSON)
	}
	return out
}

func blockTypes(m mapped) []string {
	out := []string{}
	for _, block := range m.Blocks {
		if blockType, ok := block.Block["type"].(string); ok {
			out = append(out, blockType)
		}
	}
	return out
}

const pythonProject = `from confluent_kafka import Consumer, Producer

def helper():
    return "not a stage"


consumer = Consumer({"group.id": "g"})
consumer.subscribe(["orders.in"])
producer = Producer({})
producer.produce("orders.out", value=b"x")
`

const typeScriptProject = `import { KafkaJS } from "@confluentinc/kafka-javascript";
const kafka = new KafkaJS.Kafka({ kafkaJS: { brokers: ["localhost:9092"] } });
const consumer = kafka.consumer({ kafkaJS: { groupId: "orders" } });
const producer = kafka.producer();

function helper() { return "not a stage"; }

await consumer.subscribe({ topics: ["orders.in"] });
await producer.send({ topic: "orders.out", messages: [{ value: "x" }] });
`

const goProject = `package main

import (
	"context"
	"errors"

	"github.com/twmb/franz-go/pkg/kgo"
)

func helper() string { return "not a stage" }

func main() {
	ctx := context.Background()
	client, err := kgo.NewClient(kgo.SeedBrokers("localhost:9092"), kgo.ConsumeTopics("orders.in"), kgo.ConsumerGroup("kpv"))
	if err != nil {
		panic(err)
	}
	defer client.Close()
	for {
		fetches := client.PollFetches(ctx)
		fetches.EachRecord(func(record *kgo.Record) {
			client.Produce(ctx, &kgo.Record{Topic: "orders.out", Value: record.Value}, nil)
		})
	}
}
`

func TestDirectoriesListsImportableDirectoriesOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "main.py"), pythonProject)
	writeFile(t, filepath.Join(root, "billing", catalog.FileName), "id: billing\n")
	before := sourcetest.Snapshot(t, root)

	list := w.store.Directories()
	assertUnchanged(t, root, before)
	if len(list.Roots) != 1 {
		t.Fatalf("listed %d roots, want 1: %+v", len(list.Roots), list)
	}
	got := list.Roots[0]
	if !got.Available || got.Path != root {
		t.Fatalf("the root is %+v", got)
	}
	names := []string{}
	for _, directory := range got.Directories {
		names = append(names, directory.Directory)
	}
	// The root itself and orders hold no pipeline.yaml; billing does.
	if want := []string{"", "orders"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("directories %v, want %v", names, want)
	}
}

func TestDetectReportsCandidatesWithReasonsForEachLanguage(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "pyproj", "main.py"), pythonProject)
	writeFile(t, filepath.Join(root, "pyproj", "requirements.txt"), "confluent-kafka==2.16.2\n")
	writeFile(t, filepath.Join(root, "tsproj", "main.ts"), typeScriptProject)
	writeFile(t, filepath.Join(root, "goproj", "main.go"), goProject)
	writeFile(t, filepath.Join(root, "goproj", "go.mod"), "module example.com/orders\n")

	cases := []struct {
		directory string
		language  detect.Language
		imports   string
		manifest  string
	}{
		{"pyproj", detect.Python, "it imports confluent_kafka", "requirements.txt"},
		{"tsproj", detect.TypeScript, "it imports @confluentinc/kafka-javascript", ""},
		{"goproj", detect.Go, "it imports github.com/twmb/franz-go", "go.mod"},
	}
	for _, test := range cases {
		t.Run(test.directory, func(t *testing.T) {
			t.Parallel()
			before := sourcetest.Snapshot(t, root)
			detection, err := w.store.Detect(catalog.Location{Root: root, Directory: test.directory})
			assertUnchanged(t, root, before)
			if err != nil {
				t.Fatal(err)
			}
			if detection.Outcome != detect.Found || detection.Message != "" {
				t.Fatalf("the detection is %+v, want found with no message", detection)
			}
			if len(detection.Languages) != 1 || detection.Languages[0].Language != test.language {
				t.Fatalf("the languages are %+v, want only %s", detection.Languages, test.language)
			}
			if test.manifest != "" && !reflect.DeepEqual(detection.Languages[0].Manifests, []string{test.manifest}) {
				t.Errorf("the manifests are %v, want [%s]", detection.Languages[0].Manifests, test.manifest)
			}
			if len(detection.Candidates) != 1 {
				t.Fatalf("there are %d candidates, want 1: %+v", len(detection.Candidates), detection.Candidates)
			}
			candidate := detection.Candidates[0]
			wantPath := map[string]string{"pyproj": "main.py", "tsproj": "main.ts", "goproj": "main.go"}[test.directory]
			if candidate.Path != wantPath || candidate.Language != test.language {
				t.Errorf("the candidate is %+v, want %s in %s", candidate, wantPath, test.language)
			}
			if !strings.Contains(strings.Join(candidate.Reasons, "; "), test.imports) {
				t.Errorf("the reasons %v do not say %q", candidate.Reasons, test.imports)
			}
		})
	}
}

func TestImportMapsAPythonProjectWithoutWritingAnything(t *testing.T) {
	t.Parallel()
	needProgram(t, "python3")
	w := newWorld(t, realParsers())
	root := w.root("code")
	project := filepath.Join(root, "orders")
	writeFile(t, filepath.Join(project, "src", "main.py"), pythonProject)
	writeFile(t, filepath.Join(project, "src", "util.py"), "x = 1\n")

	before := sourcetest.Snapshot(t, root)
	imported, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "src/main.py")
	assertUnchanged(t, root, before)
	assertNoPipelineYAML(t, root)
	if err != nil {
		t.Fatal(err)
	}
	if imported.Language != detect.Python || imported.EntryPoint != "src/main.py" {
		t.Fatalf("the import is %+v", imported)
	}
	m := decodeMapped(t, imported)
	if m.Language != "python" {
		t.Fatalf("the mapped language is %q", m.Language)
	}
	types := blockTypes(m)
	var topics []string
	var opaque string
	for _, block := range m.Blocks {
		if topic, ok := block.Block["topic"].(string); ok {
			topics = append(topics, topic)
		}
		if text, ok := block.Block["sourceText"].(string); ok {
			opaque += text
		}
	}
	if !reflect.DeepEqual(topics, []string{"orders.in", "orders.out"}) {
		t.Fatalf("the topics are %v, want [orders.in orders.out]; blocks %v", topics, types)
	}
	if !strings.Contains(opaque, "def helper") {
		t.Fatalf("no opaque block holds the skipped helper; blocks %v", types)
	}
}

func TestImportMapsATypeScriptProjectWithoutWritingAnything(t *testing.T) {
	t.Parallel()
	needProgram(t, "node")
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "main.ts"), typeScriptProject)

	before := sourcetest.Snapshot(t, root)
	imported, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.ts")
	assertUnchanged(t, root, before)
	assertNoPipelineYAML(t, root)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMapped(t, imported)
	var topics []string
	for _, block := range m.Blocks {
		if topic, ok := block.Block["topic"].(string); ok {
			topics = append(topics, topic)
		}
	}
	if !reflect.DeepEqual(topics, []string{"orders.in", "orders.out"}) {
		t.Fatalf("the topics are %v; blocks %v", topics, blockTypes(m))
	}
}

func TestImportMapsAGoProjectWithoutWritingAnything(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "main.go"), goProject)
	writeFile(t, filepath.Join(root, "orders", "go.mod"), "module example.com/orders\n")

	before := sourcetest.Snapshot(t, root)
	imported, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.go")
	assertUnchanged(t, root, before)
	assertNoPipelineYAML(t, root)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMapped(t, imported)
	var topics []string
	var opaque string
	for _, block := range m.Blocks {
		if topic, ok := block.Block["topic"].(string); ok {
			topics = append(topics, topic)
		}
		if text, ok := block.Block["sourceText"].(string); ok {
			opaque += text
		}
	}
	if !reflect.DeepEqual(topics, []string{"orders.in", "orders.out"}) {
		t.Fatalf("the topics are %v; blocks %v", topics, blockTypes(m))
	}
	if !strings.Contains(opaque, "func helper") {
		t.Fatalf("no opaque block holds the skipped helper; blocks %v", blockTypes(m))
	}
}

// #161: detection filters Go files excluded by name before the import service
// offers any to goparser. The excluded test and platform files hold tempting
// client calls with topics of their own; only their included sibling is a
// candidate, only it imports, and no excluded file yields a stage.
func TestImportOffersOnlyGoFilesDetectionIncludedByName(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	otherOS, otherArch := "windows", "arm64"
	if runtime.GOOS == "windows" {
		otherOS = "linux"
	}
	if runtime.GOARCH == "arm64" {
		otherArch = "amd64"
	}
	project := filepath.Join(root, "orders")
	writeFile(t, filepath.Join(project, "main.go"), goProject)
	writeFile(t, filepath.Join(project, "go.mod"), "module example.com/orders\n")
	writeFile(t, filepath.Join(project, "main_test.go"),
		"package main\n\nimport \"github.com/twmb/franz-go/pkg/kgo\"\n\n"+
			"func testOnly() {\n\t_, _ = kgo.NewClient(kgo.ConsumeTopics(\"orders.test.in\"))\n}\n")
	writeFile(t, filepath.Join(project, "thing_"+otherOS+".go"),
		"package main\n\nimport \"github.com/twmb/franz-go/pkg/kgo\"\n\n"+
			"func platformOnly() {\n\t_, _ = kgo.NewClient(kgo.ConsumeTopics(\"orders.platform.in\"))\n}\n")
	writeFile(t, filepath.Join(project, "thing_"+otherArch+".go"),
		"package main\n\nimport \"github.com/twmb/franz-go/pkg/kgo\"\n\n"+
			"func archOnly() {\n\t_, _ = kgo.NewClient(kgo.ConsumeTopics(\"orders.arch.in\"))\n}\n")

	before := sourcetest.Snapshot(t, root)
	detection, err := w.store.Detect(catalog.Location{Root: root, Directory: "orders"})
	assertUnchanged(t, root, before)
	if err != nil {
		t.Fatal(err)
	}
	if len(detection.Candidates) != 1 || detection.Candidates[0].Path != "main.go" {
		t.Fatalf("candidates %+v, want only main.go", detection.Candidates)
	}
	for _, excluded := range []string{"main_test.go", "thing_" + otherOS + ".go", "thing_" + otherArch + ".go"} {
		before = sourcetest.Snapshot(t, root)
		_, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, excluded)
		assertUnchanged(t, root, before)
		if KindOf(err) != KindNotCandidate {
			t.Errorf("Import(%q) answered %v (%v), want notCandidate", excluded, KindOf(err), err)
		}
	}
	before = sourcetest.Snapshot(t, root)
	imported, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.go")
	assertUnchanged(t, root, before)
	assertNoPipelineYAML(t, root)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMapped(t, imported)
	var topics []string
	for _, block := range m.Blocks {
		if topic, ok := block.Block["topic"].(string); ok {
			topics = append(topics, topic)
		}
	}
	if !reflect.DeepEqual(topics, []string{"orders.in", "orders.out"}) {
		t.Fatalf("the topics are %v, want only main.go's [orders.in orders.out]; blocks %v", topics, blockTypes(m))
	}
}

func TestImportAtTheRootItself(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "main.go"), goProject)

	before := sourcetest.Snapshot(t, root)
	imported, err := w.store.Import(context.Background(), catalog.Location{Root: root}, "main.go")
	assertUnchanged(t, root, before)
	if err != nil {
		t.Fatal(err)
	}
	if imported.EntryPoint != "main.go" {
		t.Fatalf("the import is %+v", imported)
	}
}

func TestImportRefusesAnEntryPointDetectionDidNotOffer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "main.go"), goProject)
	writeFile(t, filepath.Join(root, "orders", "other.go"), "package main\n")
	writeFile(t, filepath.Join(root, "outside.go"), goProject)

	for _, entryPoint := range []string{"other.go", "main.go.bak", "../outside.go", "/main.go", "sub/../../main.go"} {
		before := sourcetest.Snapshot(t, root)
		_, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, entryPoint)
		assertUnchanged(t, root, before)
		if KindOf(err) != KindNotCandidate {
			t.Errorf("Import(%q) answered %v (%v), want notCandidate", entryPoint, KindOf(err), err)
		}
	}
}

func TestDetectOutcomesWithNoCandidateHaveTheirOwnSentence(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "plainpy", "main.py"), "print('hello')\n")
	writeFile(t, filepath.Join(root, "javaproject", "src", "Main.java"), "class Main {}\n")

	cases := []struct {
		directory string
		outcome   detect.Outcome
		message   string
		kind      ErrorKind
	}{
		{"plainpy", detect.NoCandidate, MessageNoCandidate, KindNoCandidate},
		{"javaproject", detect.NoSupportedLanguage, MessageNoSupportedLanguage, KindNoSupportedLanguage},
	}
	for _, test := range cases {
		t.Run(test.directory, func(t *testing.T) {
			t.Parallel()
			before := sourcetest.Snapshot(t, root)
			detection, err := w.store.Detect(catalog.Location{Root: root, Directory: test.directory})
			assertUnchanged(t, root, before)
			if err != nil {
				t.Fatal(err)
			}
			if detection.Outcome != test.outcome || detection.Message != test.message || len(detection.Candidates) != 0 {
				t.Fatalf("the detection is %+v, want %s with its sentence and no candidates", detection, test.outcome)
			}
			before = sourcetest.Snapshot(t, root)
			_, err = w.store.Import(context.Background(), catalog.Location{Root: root, Directory: test.directory}, "main.py")
			assertUnchanged(t, root, before)
			if KindOf(err) != test.kind {
				t.Fatalf("Import answered %v (%v), want %s", KindOf(err), err, test.kind)
			}
		})
	}
}

func TestADirectoryHoldingPipelineYAMLIsNeverImported(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "billing", catalog.FileName), "id: billing\n")
	writeFile(t, filepath.Join(root, "billing", "main.go"), goProject)

	before := sourcetest.Snapshot(t, root)
	if _, err := w.store.Detect(catalog.Location{Root: root, Directory: "billing"}); KindOf(err) != KindAlreadyPipeline {
		t.Fatalf("Detect answered %v (%v), want alreadyPipeline", KindOf(err), err)
	}
	if _, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "billing"}, "main.go"); KindOf(err) != KindAlreadyPipeline {
		t.Fatalf("Import answered %v (%v), want alreadyPipeline", KindOf(err), err)
	}
	assertUnchanged(t, root, before)
}

func TestImportAnUnparseableFileAnswersItsWarningsAndNoBlocks(t *testing.T) {
	t.Parallel()
	needProgram(t, "python3")
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "main.py"),
		"from confluent_kafka import Consumer\n\nconsumer = Consumer({\n")

	before := sourcetest.Snapshot(t, root)
	imported, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.py")
	assertUnchanged(t, root, before)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeMapped(t, imported)
	if len(m.Blocks) != 0 {
		t.Fatalf("an unparseable file mapped to %d blocks, want none", len(m.Blocks))
	}
	if len(m.Warnings) == 0 {
		t.Fatal("an unparseable file carried no warning")
	}
}

func TestImportReReadsTheProjectOnEveryOpen(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	project := filepath.Join(root, "orders")
	writeFile(t, filepath.Join(project, "main.go"), goProject)

	before := sourcetest.Snapshot(t, root)
	first, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.go")
	assertUnchanged(t, root, before)
	if err != nil {
		t.Fatal(err)
	}
	if topics := blockTopics(decodeMapped(t, first)); !reflect.DeepEqual(topics, []string{"orders.in", "orders.out"}) {
		t.Fatalf("the first import's topics are %v", topics)
	}

	// The project changed on disk: the next open re-detects, re-parses and
	// re-maps what is there now. Nothing was kept from the first.
	writeFile(t, filepath.Join(project, "main.go"), strings.ReplaceAll(goProject, "orders.in", "shipments.in"))
	before = sourcetest.Snapshot(t, root)
	second, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.go")
	assertUnchanged(t, root, before)
	if err != nil {
		t.Fatal(err)
	}
	if topics := blockTopics(decodeMapped(t, second)); !reflect.DeepEqual(topics, []string{"shipments.in", "orders.out"}) {
		t.Fatalf("the second import's topics are %v, want the changed project", topics)
	}

	// And a project that stops offering a candidate stops importing.
	writeFile(t, filepath.Join(project, "main.go"), "package main\n\nfunc main() {}\n")
	before = sourcetest.Snapshot(t, root)
	_, err = w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.go")
	assertUnchanged(t, root, before)
	if KindOf(err) != KindNoCandidate {
		t.Fatalf("the third import answered %v (%v), want noCandidate", KindOf(err), err)
	}
}

func blockTopics(m mapped) []string {
	var topics []string
	for _, block := range m.Blocks {
		if topic, ok := block.Block["topic"].(string); ok {
			topics = append(topics, topic)
		}
	}
	return topics
}

func TestImportWithNoParserProgramAnswersUnavailableWithItsSentence(t *testing.T) {
	// Not parallel: PATH is emptied for this test alone.
	empty := t.TempDir()
	t.Setenv("PATH", empty)
	parsers := []LanguageParser{
		{Language: detect.Python, Parser: pythonparser.New(parser.Options{})},
	}
	w := newWorld(t, parsers)
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "main.py"), pythonProject)

	before := sourcetest.Snapshot(t, root)
	_, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.py")
	assertUnchanged(t, root, before)
	var fault *Error
	if !errors.As(err, &fault) || fault.Kind != KindUnavailable {
		t.Fatalf("Import answered %v (%v), want unavailable", err, err)
	}
	if fault.Sentence != "python3 is not installed." {
		t.Fatalf("the unavailable sentence is %q, want prereq's python3 sentence", fault.Sentence)
	}
}

func TestImportParseFailureIsParseFailed(t *testing.T) {
	t.Parallel()
	garbage := parser.InProcess(func(_ context.Context, _ []byte) ([]byte, error) {
		return []byte("this is not contract JSON"), nil
	}, parser.Options{})
	w := newWorld(t, []LanguageParser{{Language: detect.Python, Parser: garbage}})
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "main.py"), pythonProject)

	before := sourcetest.Snapshot(t, root)
	_, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.py")
	assertUnchanged(t, root, before)
	if KindOf(err) != KindParseFailed {
		t.Fatalf("Import answered %v (%v), want parseFailed", KindOf(err), err)
	}
}

func TestImportWithNoParserWiredForTheLanguageIsUnavailable(t *testing.T) {
	t.Parallel()
	onlyGo := []LanguageParser{{Language: detect.Go, Parser: goparser.New(parser.Options{})}}
	w := newWorld(t, onlyGo)
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "main.py"), pythonProject)

	before := sourcetest.Snapshot(t, root)
	_, err := w.store.Import(context.Background(), catalog.Location{Root: root, Directory: "orders"}, "main.py")
	assertUnchanged(t, root, before)
	if KindOf(err) != KindUnavailable {
		t.Fatalf("Import answered %v (%v), want unavailable", KindOf(err), err)
	}
}

func TestNewRefusesBadWiring(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	cases := []struct {
		name    string
		catalog *catalog.Catalog
		parsers []LanguageParser
	}{
		{"no catalog", nil, realParsers()},
		{"no parsers", w.catalog, nil},
		{"no language", w.catalog, []LanguageParser{{Parser: goparser.New(parser.Options{})}}},
		{"no parser", w.catalog, []LanguageParser{{Language: detect.Go}}},
		{"a language twice", w.catalog, []LanguageParser{
			{Language: detect.Go, Parser: goparser.New(parser.Options{})},
			{Language: detect.Go, Parser: goparser.New(parser.Options{})},
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			store, err := New(test.catalog, test.parsers, nil)
			if store != nil || KindOf(err) != KindInvalid {
				t.Fatalf("New answered %v (%v), want nil and invalid", store, err)
			}
		})
	}
}
