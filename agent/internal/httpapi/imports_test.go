// The import endpoints (#96, slice B) through a real server, a real
// catalog and the real import service over real project trees: the
// rejection matrix is these routes' own, the checks every route
// inherits are held in guard_test.go, and the whole root is snapshotted
// byte for byte around the calls — nothing is written into the project,
// failure cases included, and no pipeline.yaml appears.

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/detect"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/importer"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const goImportProject = `package main

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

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

// importTree is a scratch home with one authorized root holding a Go
// project with no pipeline.yaml, served by a server whose import
// service runs the real parsers.
type importTree struct {
	home, root string
	server     *testServer
}

func newImportTree(t *testing.T, parsers []importer.LanguageParser) *importTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := &importTree{home: filepath.Join(base, "home")}
	tree.root = filepath.Join(tree.home, "code")
	mustMkdir(t, tree.root)
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, tree.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(tree.root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if parsers == nil {
		parsers = []importer.LanguageParser{
			{Language: detect.Go, Parser: goparser.New(parser.Options{})},
			{Language: detect.Python, Parser: pythonparser.New(parser.Options{})},
		}
	}
	store, err := importer.New(pipelines, parsers, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	tree.server = startServer(t, Options{Browser: browser, Roots: roots, Pipelines: pipelines, Import: store})
	return tree
}

func realImportParsers() []importer.LanguageParser {
	return []importer.LanguageParser{
		{Language: detect.Go, Parser: goparser.New(parser.Options{})},
		{Language: detect.Python, Parser: pythonparser.New(parser.Options{})},
	}
}

// plantOrders writes the Go project as orders/ inside the root.
func (tree *importTree) plantOrders(t *testing.T) {
	t.Helper()
	dir := filepath.Join(tree.root, "orders")
	mustMkdir(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(goImportProject), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/orders\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// plantPipeline writes a directory holding pipeline.yaml, which is a
// listed pipeline and never imported.
func (tree *importTree) plantPipeline(t *testing.T, directory string) {
	t.Helper()
	dir := filepath.Join(tree.root, directory)
	mustMkdir(t, dir)
	if err := os.WriteFile(filepath.Join(dir, catalog.FileName), []byte("id: billing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte(goImportProject), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (tree *importTree) get(t *testing.T, path string) response {
	t.Helper()
	return tree.server.do(t, tree.server.allowed(path))
}

func (tree *importTree) post(t *testing.T, body, contentType string) response {
	t.Helper()
	want := tree.server.allowed("/api/imports")
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {contentType}}
	return tree.server.do(t, want)
}

func (tree *importTree) importBody(directory, entryPoint string) string {
	body := map[string]any{"root": tree.root, "entryPoint": entryPoint}
	if directory != "" {
		body["directory"] = directory
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// importFailureOf asserts an answer is the schema's ImportError of the
// kind, at its status, with its fixed message (or, for unavailable, the
// sentence the test names), keeping the pairings.
func importFailureOf(t *testing.T, answer response, kind ImportErrorKind) ImportError {
	t.Helper()
	want := importFailures[kind]
	if answer.Status != want.status {
		t.Fatalf("want %d for %s, got %s", want.status, kind, answer)
	}
	if err := importSchemas(t).failure.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the error is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var failure ImportError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != kind || !importPairingsHold(&failure) {
		t.Fatalf("want a %s error keeping its pairings, got %+v", kind, failure)
	}
	if failure.Message != want.message && (kind != ImportErrorKindUnavailable || !strings.HasSuffix(failure.Message, "is not installed.")) {
		t.Fatalf("the message is %q, want %q", failure.Message, want.message)
	}
	return failure
}

func TestImportRoutesEndToEndWriteNothing(t *testing.T) {
	tree := newImportTree(t, realImportParsers())
	tree.plantOrders(t)
	tree.plantPipeline(t, "billing")

	before := sourcetest.Snapshot(t, tree.root)

	// The list: the root itself and orders hold no pipeline.yaml;
	// billing does and is not listed.
	listAnswer := tree.get(t, "/api/imports")
	if listAnswer.Status != http.StatusOK {
		t.Fatalf("the list answered %s", listAnswer)
	}
	if err := importSchemas(t).list.Validate(decodeDocument(t, []byte(listAnswer.Body))); err != nil {
		t.Fatalf("the list is not valid against the schema: %v\n%s", err, listAnswer.Body)
	}
	var list ImportableList
	if err := json.Unmarshal([]byte(listAnswer.Body), &list); err != nil {
		t.Fatal(err)
	}
	if !importPairingsHold(&list) || len(list.Roots) != 1 {
		t.Fatalf("the list is %+v", list)
	}
	names := []string{}
	for _, directory := range list.Roots[0].Directories {
		if directory.Directory == nil {
			names = append(names, "")
		} else {
			names = append(names, *directory.Directory)
		}
	}
	if strings.Join(names, ",") != ",orders" {
		t.Fatalf("the directories are %v, want the root itself and orders", names)
	}

	// Detection: one candidate, main.go, with its reasons and no message.
	detectAnswer := tree.get(t, "/api/imports/detect?root="+tree.root+"&directory=orders")
	if detectAnswer.Status != http.StatusOK {
		t.Fatalf("detect answered %s", detectAnswer)
	}
	if err := importSchemas(t).detection.Validate(decodeDocument(t, []byte(detectAnswer.Body))); err != nil {
		t.Fatalf("the detection is not valid against the schema: %v\n%s", err, detectAnswer.Body)
	}
	var detection ImportDetection
	if err := json.Unmarshal([]byte(detectAnswer.Body), &detection); err != nil {
		t.Fatal(err)
	}
	if !importPairingsHold(&detection) || detection.Outcome != ImportOutcomeFound ||
		len(detection.Candidates) != 1 || detection.Candidates[0].Path != "main.go" ||
		detection.Candidates[0].Language != ImportLanguageGo {
		t.Fatalf("the detection is %+v", detection)
	}

	// The import: the mapped Go pipeline, valid as a mappedPipeline.
	importAnswer := tree.post(t, tree.importBody("orders", "main.go"), "application/json")
	if importAnswer.Status != http.StatusOK {
		t.Fatalf("the import answered %s", importAnswer)
	}
	if err := importSchemas(t).answer.Validate(decodeDocument(t, []byte(importAnswer.Body))); err != nil {
		t.Fatalf("the answer is not valid against the schema: %v\n%s", err, importAnswer.Body)
	}
	var answer ImportAnswer
	if err := json.Unmarshal([]byte(importAnswer.Body), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Language != ImportLanguageGo || answer.EntryPoint != "main.go" {
		t.Fatalf("the answer is %+v", answer)
	}
	encoded, err := json.Marshal(answer.Pipeline)
	if err != nil {
		t.Fatal(err)
	}
	if err := importSchemas(t).mapped.Validate(decodeDocument(t, encoded)); err != nil {
		t.Fatalf("the answer's pipeline is not a mappedPipeline: %v\n%s", err, encoded)
	}
	var blocks struct {
		Blocks []struct {
			Block struct {
				Type  string `json:"type"`
				Topic string `json:"topic"`
			} `json:"block"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(encoded, &blocks); err != nil {
		t.Fatal(err)
	}
	var topics []string
	for _, block := range blocks.Blocks {
		if block.Block.Topic != "" {
			topics = append(topics, block.Block.Topic)
		}
	}
	if len(topics) != 2 || topics[0] != "orders.in" || topics[1] != "orders.out" {
		t.Fatalf("the mapped topics are %v", topics)
	}

	// Nothing was written, and no pipeline.yaml appeared anywhere.
	if after := sourcetest.Snapshot(t, tree.root); len(before) != len(after) {
		t.Fatalf("the root changed size:\nbefore %v\nafter  %v", before, after)
	}
	for name, content := range before {
		if after := sourcetest.Snapshot(t, tree.root); after[name] != content {
			t.Fatalf("the root changed at %s", name)
		}
		if filepath.Base(name) == catalog.FileName && !strings.HasPrefix(name, "billing") {
			t.Errorf("a pipeline.yaml appeared at %s", name)
		}
	}
}

func TestTheImportDetectRouteRejectionMatrix(t *testing.T) {
	tree := newImportTree(t, realImportParsers())
	tree.plantOrders(t)
	tree.plantPipeline(t, "billing")
	notARoot := filepath.Join(tree.home, "not-a-root")
	mustMkdir(t, notARoot)

	cases := []struct {
		name string
		path string
		kind ImportErrorKind
	}{
		{"no root", "/api/imports/detect", ImportErrorKindInvalid},
		{"empty root", "/api/imports/detect?root=", ImportErrorKindInvalid},
		{"root twice", "/api/imports/detect?root=" + tree.root + "&root=" + tree.root, ImportErrorKindInvalid},
		{"empty directory", "/api/imports/detect?root=" + tree.root + "&directory=", ImportErrorKindInvalid},
		{"directory twice", "/api/imports/detect?root=" + tree.root + "&directory=orders&directory=orders", ImportErrorKindInvalid},
		{"an unknown parameter", "/api/imports/detect?root=" + tree.root + "&path=orders", ImportErrorKindInvalid},
		{"a directory with a slash", "/api/imports/detect?root=" + tree.root + "&directory=a/b", ImportErrorKindInvalid},
		{"a root that is not authorized", "/api/imports/detect?root=" + notARoot, ImportErrorKindNotAuthorized},
		{"a directory holding pipeline.yaml", "/api/imports/detect?root=" + tree.root + "&directory=billing", ImportErrorKindAlreadyPipeline},
		{"a missing directory", "/api/imports/detect?root=" + tree.root + "&directory=missing", ImportErrorKindNotFound},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			before := sourcetest.Snapshot(t, tree.root)
			importFailureOf(t, tree.get(t, test.path), test.kind)
			if after := sourcetest.Snapshot(t, tree.root); len(before) != len(after) {
				t.Fatalf("the root changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

func TestTheImportRouteRejectionMatrix(t *testing.T) {
	tree := newImportTree(t, realImportParsers())
	tree.plantOrders(t)
	tree.plantPipeline(t, "billing")
	// A directory whose Go file imports no Kafka client: no candidate.
	plain := filepath.Join(tree.root, "plain")
	mustMkdir(t, plain)
	if err := os.WriteFile(filepath.Join(plain, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	valid := tree.importBody("orders", "main.go")
	cases := []struct {
		name        string
		body        string
		contentType string
		kind        ImportErrorKind
	}{
		{"text plain", valid, "text/plain", ImportErrorKindInvalid},
		{"no content type", valid, "", ImportErrorKindInvalid},
		{"not json", "orders", "application/json", ImportErrorKindInvalid},
		{"an array", "[]", "application/json", ImportErrorKindInvalid},
		{"over the cap", valid + strings.Repeat(" ", maxImportRequestBytes), "application/json", ImportErrorKindInvalid},
		{"a duplicate key", `{"root":` + jsonString(tree.root) + `,"root":` + jsonString(tree.root) + `,"directory":"orders","entryPoint":"main.go"}`, "application/json", ImportErrorKindInvalid},
		{"an unknown key", `{"root":` + jsonString(tree.root) + `,"directory":"orders","entryPoint":"main.go","pipeline":{}}`, "application/json", ImportErrorKindInvalid},
		{"a case variant key", `{"Root":` + jsonString(tree.root) + `,"directory":"orders","entryPoint":"main.go"}`, "application/json", ImportErrorKindInvalid},
		{"no entry point", `{"root":` + jsonString(tree.root) + `,"directory":"orders"}`, "application/json", ImportErrorKindInvalid},
		{"an empty entry point", tree.importBody("orders", ""), "application/json", ImportErrorKindInvalid},
		{"a numeric entry point", `{"root":` + jsonString(tree.root) + `,"directory":"orders","entryPoint":7}`, "application/json", ImportErrorKindInvalid},
		{"a NUL in the entry point", nulEntryPoint(tree.root), "application/json", ImportErrorKindInvalid},
		{"a lone surrogate", `{"root":` + jsonString(tree.root) + `,"directory":"orders","entryPoint":"\ud800"}`, "application/json", ImportErrorKindInvalid},
		{"bytes after the object", valid + ` {}`, "application/json", ImportErrorKindInvalid},
		{"a root that is not authorized", `{"root":` + jsonString(filepath.Join(tree.home, "not-a-root")) + `,"directory":"orders","entryPoint":"main.go"}`, "application/json", ImportErrorKindNotAuthorized},
		{"a directory holding pipeline.yaml", tree.importBody("billing", "main.go"), "application/json", ImportErrorKindAlreadyPipeline},
		{"a missing directory", tree.importBody("missing", "main.go"), "application/json", ImportErrorKindNotFound},
		{"an entry point detection did not offer", tree.importBody("orders", "other.go"), "application/json", ImportErrorKindNotCandidate},
		{"a traversed entry point", tree.importBody("orders", "../orders/main.go"), "application/json", ImportErrorKindNotCandidate},
		{"no candidate in the directory", tree.importBody("plain", "main.go"), "application/json", ImportErrorKindNoCandidate},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			before := sourcetest.Snapshot(t, tree.root)
			importFailureOf(t, tree.post(t, test.body, test.contentType), test.kind)
			if after := sourcetest.Snapshot(t, tree.root); len(before) != len(after) {
				t.Fatalf("the root changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

func nulEntryPoint(root string) string {
	body, err := json.Marshal(map[string]any{"root": root, "directory": "orders", "entryPoint": "main.go\x00x"})
	if err != nil {
		panic(err)
	}
	return string(body)
}

func jsonString(text string) string {
	encoded, err := json.Marshal(text)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func TestTheImportRouteAnswersUnavailableWithTheProgramsSentence(t *testing.T) {
	// Not parallel: PATH is emptied so pythonparsers's Lookup at wiring
	// time finds no python3, and prereq's probes name it not installed.
	t.Setenv("PATH", t.TempDir())
	tree := newImportTree(t, []importer.LanguageParser{
		{Language: detect.Python, Parser: pythonparser.New(parser.Options{})},
	})
	dir := filepath.Join(tree.root, "orders")
	mustMkdir(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "main.py"), []byte("from confluent_kafka import Consumer\n\nconsumer = Consumer({\"group.id\": \"g\"})\nconsumer.subscribe([\"orders.in\"])\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	before := sourcetest.Snapshot(t, tree.root)
	failure := importFailureOf(t, tree.post(t, tree.importBody("orders", "main.py"), "application/json"), ImportErrorKindUnavailable)
	if failure.Message != "python3 is not installed." {
		t.Fatalf("the message is %q, want prereq's python3 sentence", failure.Message)
	}
	if after := sourcetest.Snapshot(t, tree.root); len(before) != len(after) {
		t.Fatal("the root changed")
	}
}

func TestTheImportRouteParseFailureThroughAFakeParser(t *testing.T) {
	garbage := parser.InProcess(func(_ context.Context, _ []byte) ([]byte, error) {
		return []byte("not contract json"), nil
	}, parser.Options{})
	tree := newImportTree(t, []importer.LanguageParser{
		{Language: detect.Go, Parser: garbage},
	})
	tree.plantOrders(t)

	before := sourcetest.Snapshot(t, tree.root)
	importFailureOf(t, tree.post(t, tree.importBody("orders", "main.go"), "application/json"), ImportErrorKindParseFailed)
	if after := sourcetest.Snapshot(t, tree.root); len(before) != len(after) {
		t.Fatal("the root changed")
	}
}

func TestTheImportRoutesAreBehindTheChecks(t *testing.T) {
	// A server with no import service wired: every import route answers
	// the uniform rejection, authorized or not, like every other.
	server := startServer(t, Options{})
	unauthorized := server.do(t, request{path: "/api/imports"})
	if unauthorized.Status != http.StatusNotFound || unauthorized.Body != "not found\n" {
		t.Fatalf("an unauthorized import list answered %s, want the uniform rejection", unauthorized)
	}
	for _, path := range []string{"/api/imports", "/api/imports/detect?root=/tmp"} {
		if got := server.do(t, server.allowed(path)); got.Status != unauthorized.Status || got.Body != unauthorized.Body {
			t.Errorf("GET %s with no service wired answered %s, want the uniform rejection", path, got)
		}
	}
	want := server.allowed("/api/imports")
	want.method = http.MethodPost
	want.body = `{"root":"/tmp","entryPoint":"main.go"}`
	want.headers = http.Header{"Content-Type": {"application/json"}}
	if got := server.do(t, want); got.Status != unauthorized.Status || got.Body != unauthorized.Body {
		t.Errorf("POST /api/imports with no service wired answered %s, want the uniform rejection", got)
	}
}
