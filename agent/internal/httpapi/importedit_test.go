// The import graph and edit endpoints (#97) through a real server over the
// real catalog, import service, working copies, conflict store and edit
// service, on a real project tree: an import's graph is drawn, edited into
// staged source text, reviewed and applied through the routes the page will
// call; what stops an edit stages nothing; an outside edit under a staged edit
// is held at the apply until it is resolved. The rejection matrix is these
// routes' own; the checks every route inherits are held in guard_test.go.

package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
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
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
)

// editGoApp is a franz-go entry point with one source and two destinations,
// paid and late, and an opaque helper whose name no answer may carry.
const editGoApp = `package main

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

func secretHelperName() string { return "not a stage" }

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

// editPythonOnlyBody is a Python module whose only destination is a
// function's only statement: deleting it leaves a body that does not parse
// back as the wanted change, so the write-back refuses it with mapsBack and
// the new text's mapping.
const editPythonOnlyBody = "from confluent_kafka import Producer\np = Producer({})\ndef send():\n    p.produce('paid')\n"

// editTree is a scratch home with one authorized root holding the importable
// directory app, served by a server wired with every service an edit needs.
type editTree struct {
	home, root, dir string
	server          *testServer
	conflicts       *conflicts.Store
}

func newEditTree(t *testing.T, files map[string]string) *editTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := &editTree{home: filepath.Join(base, "home")}
	tree.root = filepath.Join(tree.home, "code")
	tree.dir = filepath.Join(tree.root, "app")
	mustMkdir(t, tree.dir)
	for path, text := range files {
		tree.write(t, path, text)
	}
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
	goParser, pythonParser := goparser.New(parser.Options{}), pythonparser.New(parser.Options{})
	imports, err := importer.New(pipelines, []importer.LanguageParser{
		{Language: detect.Go, Parser: goParser}, {Language: detect.Python, Parser: pythonParser},
	}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	privateTree, err := projectfs.OpenPrivateTree(roots, workcopy.TreeName)
	if err != nil {
		t.Fatal(err)
	}
	copies, err := workcopy.New(pipelines, privateTree, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	tree.conflicts, err = conflicts.New(pipelines, []conflicts.LanguageParser{
		{Language: pipeline.LanguageGo, Parser: goParser}, {Language: pipeline.LanguagePython, Parser: pythonParser},
	}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	edits, err := importedit.New(pipelines, imports, copies, tree.conflicts, []importedit.LanguageParser{
		{Language: pipeline.LanguageGo, Parser: goParser}, {Language: pipeline.LanguagePython, Parser: pythonParser},
	}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	tree.server = startServer(t, Options{
		Browser: browser, Roots: roots, Pipelines: pipelines, Import: imports,
		Workcopies: copies, Conflicts: tree.conflicts, ImportEdits: edits,
	})
	return tree
}

func goEditTree(t *testing.T) *editTree {
	t.Helper()
	return newEditTree(t, map[string]string{"go.mod": "module example.com/app\n", "main.go": editGoApp})
}

func (tree *editTree) write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.dir, filepath.FromSlash(path)), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (tree *editTree) read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(tree.dir, filepath.FromSlash(path)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (tree *editTree) post(t *testing.T, path, body string) response {
	t.Helper()
	want := tree.server.allowed(path)
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {"application/json"}}
	return tree.server.do(t, want)
}

func (tree *editTree) graphAnswer(t *testing.T, entryPoint string) response {
	t.Helper()
	return tree.post(t, "/api/imports/graph", mustJSON(t, map[string]any{"root": tree.root, "directory": "app", "entryPoint": entryPoint}))
}

// graph draws the entry point's graph, failing unless it is a schema-valid
// ImportGraph whose pipeline is a mappedPipeline.
func (tree *editTree) graph(t *testing.T, entryPoint string) ImportGraph {
	t.Helper()
	return graphOfAnswer(t, tree.graphAnswer(t, entryPoint))
}

// editBody is an edit request on top of graph; settings nil leaves them out.
func (tree *editTree) editBody(t *testing.T, graph ImportGraph, action, blockID, kind string, settings map[string]any) string {
	t.Helper()
	body := map[string]any{"root": tree.root, "directory": "app", "entryPoint": graph.EntryPoint, "sha256": graph.Sha256, "action": action}
	if blockID != "" {
		body["blockId"] = blockID
	}
	if kind != "" {
		body["type"] = kind
	}
	if settings != nil {
		body["settings"] = settings
	}
	return mustJSON(t, body)
}

func (tree *editTree) edit(t *testing.T, graph ImportGraph, action, blockID, kind string, settings map[string]any) response {
	t.Helper()
	return tree.post(t, "/api/imports/edit", tree.editBody(t, graph, action, blockID, kind, settings))
}

func (tree *editTree) review(t *testing.T) WorkcopyReview {
	t.Helper()
	answer := tree.server.do(t, tree.server.allowed("/api/workcopies/review?root="+tree.root+"&directory=app"))
	if answer.Status != http.StatusOK {
		t.Fatalf("want 200 with a review, got %s", answer)
	}
	var review WorkcopyReview
	if err := json.Unmarshal([]byte(answer.Body), &review); err != nil {
		t.Fatal(err)
	}
	return review
}

// staged is the text the review stages for path, "" with nothing staged.
func (tree *editTree) staged(t *testing.T, path string) string {
	t.Helper()
	answer := tree.server.do(t, tree.server.allowed("/api/workcopies/review?root="+tree.root+"&directory=app"))
	if answer.Status == http.StatusNotFound {
		return ""
	}
	if answer.Status != http.StatusOK {
		t.Fatalf("want 200 with a review, got %s", answer)
	}
	var review WorkcopyReview
	if err := json.Unmarshal([]byte(answer.Body), &review); err != nil {
		t.Fatal(err)
	}
	for _, file := range review.Files {
		if string(file.Path) == path {
			if file.State != WorkcopyStateReady || file.StagedText == nil || file.BaseText == nil || *file.BaseText != tree.read(t, path) {
				t.Fatalf("the staged %s is %+v", path, file)
			}
			return *file.StagedText
		}
	}
	return ""
}

func (tree *editTree) apply(t *testing.T, revision string) response {
	t.Helper()
	return tree.post(t, "/api/workcopies/apply", mustJSON(t, map[string]any{"root": tree.root, "directory": "app", "revision": revision}))
}

// check rechecks every file tracked for the import through the conflict
// query; a query naming a path derives it as a pipeline's file, which an
// import is not.
func (tree *editTree) check(t *testing.T) response {
	t.Helper()
	return tree.server.do(t, tree.server.allowed("/api/pipelines/conflicts?root="+tree.root+"&directory=app"))
}

func (tree *editTree) resolve(t *testing.T, path, blockID string, choice ConflictChoice) response {
	t.Helper()
	return tree.post(t, "/api/pipelines/conflicts/resolve", mustJSON(t, map[string]any{
		"root": tree.root, "directory": "app",
		"resolutions": []any{map[string]any{"path": path, "blockId": blockID, "choice": string(choice)}},
	}))
}

func digestOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// graphOfAnswer asserts an answer is a schema-valid ImportGraph whose pipeline
// is a mappedPipeline, and answers it.
func graphOfAnswer(t *testing.T, answer response) ImportGraph {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Fatalf("want 200 with a graph, got %s", answer)
	}
	schemas := importSchemas(t)
	if err := schemas.graph.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the graph is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var graph ImportGraph
	if err := json.Unmarshal([]byte(answer.Body), &graph); err != nil {
		t.Fatal(err)
	}
	holdsMapped(t, schemas, graph.Pipeline, "a graph the route answered")
	return graph
}

// importEditFailureOf asserts an answer is the schema's ImportEditError of
// the kind, at its status, with its fixed sentence, keeping its pairings.
func importEditFailureOf(t *testing.T, answer response, kind ImportEditErrorKind) ImportEditError {
	t.Helper()
	want := importEditFailures[kind]
	if answer.Status != want.status {
		t.Fatalf("want %d for %s, got %s", want.status, kind, answer)
	}
	schemas := importSchemas(t)
	if err := schemas.editFailure.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the error is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var failure ImportEditError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != kind || failure.Message != want.message || !importPairingsHold(&failure) {
		t.Fatalf("want a %s error with its sentence keeping its pairings, got %+v", kind, failure)
	}
	if failure.Refusal != nil && failure.Refusal.Pipeline != nil {
		holdsMapped(t, schemas, failure.Refusal.Pipeline, "a refusal the route answered")
	}
	return failure
}

// blockSettings is the settings of a graph's block with its topic replaced.
func blockSettings(t *testing.T, graph ImportGraph, blockID, topic string) map[string]any {
	t.Helper()
	blocks, _ := graph.Pipeline["blocks"].([]any)
	for _, entry := range blocks {
		block, _ := entry.(map[string]any)["block"].(map[string]any)
		if block["id"] != blockID {
			continue
		}
		settings := map[string]any{}
		for name, value := range block {
			if name != "id" && name != "type" {
				settings[name] = value
			}
		}
		settings["topic"] = topic
		return settings
	}
	t.Fatalf("no block %s in %+v", blockID, graph.Pipeline)
	return nil
}

func editLine(topic string) string {
	return "\t\t\tclient.Produce(ctx, &kgo.Record{Topic: \"" + topic + "\", Value: record.Value}, nil)\n"
}

// TestAnImportIsEditedReviewedAndApplied is the whole path the page will
// take: the import answers the mapped pipeline, the graph route draws it with
// nothing staged, an edit stages the new text and answers its graph, the
// review shows it beside the project's text, and the apply writes it. Nothing
// is written before the apply.
func TestAnImportIsEditedReviewedAndApplied(t *testing.T) {
	tree := goEditTree(t)
	before := sourcetest.Snapshot(t, tree.root)

	imported := tree.post(t, "/api/imports", mustJSON(t, map[string]any{"root": tree.root, "directory": "app", "entryPoint": "main.go"}))
	if imported.Status != http.StatusOK {
		t.Fatalf("the import answered %s", imported)
	}
	graph := tree.graph(t, "main.go")
	if graph.Staged != ImportStagedStateNone || graph.Sha256 != digestOf(editGoApp) || graph.Language != "go" || graph.EntryPoint != "main.go" || graph.Note != nil {
		t.Fatalf("the first graph: %+v", graph)
	}

	edited := graphOfAnswer(t, tree.edit(t, graph, "edit", "kafkaDestination-1", "", blockSettings(t, graph, "kafkaDestination-1", "paid.v2")))
	want := strings.Replace(editGoApp, `Topic: "paid"`, `Topic: "paid.v2"`, 1)
	if edited.Staged != ImportStagedStateStaged || edited.Sha256 != digestOf(want) {
		t.Fatalf("the edited graph: %+v", edited)
	}
	if again := tree.graph(t, "main.go"); again.Sha256 != edited.Sha256 || again.Staged != ImportStagedStateStaged {
		t.Fatalf("the graph drawn again: %+v", again)
	}
	if got := tree.staged(t, "main.go"); got != want {
		t.Fatalf("staged\n%s\nwant\n%s", got, want)
	}
	sameTree(t, tree.root, before)

	review := tree.review(t)
	if review.Revision == nil || len(review.Files) != 1 || review.Files[0].Change != WorkcopyChangeModified {
		t.Fatalf("the review: %+v", review)
	}
	if answer := tree.apply(t, string(*review.Revision)); answer.Status != http.StatusOK {
		t.Fatalf("the apply answered %s", answer)
	}
	if got := tree.read(t, "main.go"); got != want {
		t.Fatalf("applied\n%s", got)
	}
	// The applied text is the project's: the graph has nothing staged, and
	// the conflict store holds no finding for the user's own edit.
	if after := tree.graph(t, "main.go"); after.Staged != ImportStagedStateNone || after.Sha256 != digestOf(want) {
		t.Fatalf("the graph after the apply: %+v", after)
	}
	file := oneFile(t, reportOfAnswer(t, tree.check(t)))
	if len(file.Findings) != 0 {
		t.Fatalf("the user's own edit is a finding: %+v", file.Findings)
	}
}

// TestAnInsertADeleteAndAnEditBesideAnOpaqueBlock: each action stages its
// text on top of the one before; an insert's graph says what it copied.
func TestAnInsertADeleteAndAnEditBesideAnOpaqueBlock(t *testing.T) {
	tree := goEditTree(t)
	before := sourcetest.Snapshot(t, tree.root)
	graph := tree.graph(t, "main.go")

	graph = graphOfAnswer(t, tree.edit(t, graph, "insert", "", "kafkaDestination", map[string]any{"topic": "fresh"}))
	afterInsert := strings.Replace(editGoApp, editLine("late"), editLine("late")+editLine("fresh"), 1)
	if graph.Note == nil || *graph.Note != importedit.InsertNote || tree.staged(t, "main.go") != afterInsert {
		t.Fatalf("the insert: %+v", graph)
	}

	graph = graphOfAnswer(t, tree.edit(t, graph, "delete", "kafkaDestination-1", "", nil))
	// A Go delete takes the statement and leaves its line's indent.
	afterDelete := strings.Replace(afterInsert, editLine("paid"), "\t\t\t\n", 1)
	if graph.Note != nil || tree.staged(t, "main.go") != afterDelete {
		t.Fatalf("the delete: %+v", graph)
	}

	// The source sits beside the opaque helper, whose bytes stay as they are.
	graph = graphOfAnswer(t, tree.edit(t, graph, "edit", "kafkaSource-1", "", blockSettings(t, graph, "kafkaSource-1", "orders.v2")))
	afterEdit := strings.Replace(afterDelete, `ConsumeTopics("orders")`, `ConsumeTopics("orders.v2")`, 1)
	if got := tree.staged(t, "main.go"); got != afterEdit || !strings.Contains(got, "func secretHelperName() string { return \"not a stage\" }") {
		t.Fatalf("the edit beside an opaque block staged\n%s", got)
	}
	if graph.Sha256 != digestOf(afterEdit) {
		t.Fatalf("the last graph: %+v", graph)
	}
	sameTree(t, tree.root, before)
}

// TestAnUnreliableMappingIsAConflictAndStagesNothing: an outside change that
// leaves a stage opaque is the conflicts schema's ConflictError kind
// conflict, with the blocked report, and nothing is staged or written.
func TestAnUnreliableMappingIsAConflictAndStagesNothing(t *testing.T) {
	tree := goEditTree(t)
	graph := tree.graph(t, "main.go")
	tree.write(t, "main.go", strings.Replace(editGoApp, `Topic: "late"`, `Topic: "bad topic"`, 1))
	before := sourcetest.Snapshot(t, tree.root)
	answer := tree.edit(t, graph, "edit", "kafkaDestination-1", "", blockSettings(t, graph, "kafkaDestination-1", "x"))
	failure := conflictFailureOf(t, answer, ConflictErrorKindConflict)
	if failure.Report == nil || !failure.Report.Blocked {
		t.Fatalf("the conflict carries no blocked report: %+v", failure)
	}
	if tree.staged(t, "main.go") != "" {
		t.Fatal("something was staged")
	}
	sameTree(t, tree.root, before)
}

// TestAnOutsideEditUnderAStagedEditIsHeldAtTheApply: the apply is refused
// with the report; keepGraph stages a new text holding both edits, which the
// apply then writes; keepSource leaves nothing staged.
func TestAnOutsideEditUnderAStagedEditIsHeldAtTheApply(t *testing.T) {
	// The outside edit changes the destination the user edited, and adds a
	// blank line between the two destinations, which no stage and no opaque
	// block holds.
	outside := strings.Replace(strings.Replace(editGoApp, `Topic: "paid"`, `Topic: "paid.x"`, 1),
		"nil)\n\t\t\tclient.Produce", "nil)\n\n\t\t\tclient.Produce", 1)
	for _, test := range []struct {
		choice ConflictChoice
		want   string
	}{
		{ConflictChoiceKeepGraph, strings.Replace(outside, `Topic: "paid.x"`, `Topic: "paid.v2"`, 1)},
		{ConflictChoiceKeepSource, ""},
	} {
		t.Run(string(test.choice), func(t *testing.T) {
			tree := goEditTree(t)
			graph := tree.graph(t, "main.go")
			graphOfAnswer(t, tree.edit(t, graph, "edit", "kafkaDestination-1", "", blockSettings(t, graph, "kafkaDestination-1", "paid.v2")))
			revision := tree.review(t).Revision
			tree.write(t, "main.go", outside)
			before := sourcetest.Snapshot(t, tree.root)

			blocked := conflictFailureOf(t, tree.apply(t, string(*revision)), ConflictErrorKindConflict)
			if blocked.Report == nil || !blocked.Report.Blocked {
				t.Fatalf("the apply's refusal carries no blocked report: %+v", blocked)
			}
			sameTree(t, tree.root, before)
			file := oneFile(t, reportOfAnswer(t, tree.check(t)))
			if len(findingsOf(file, ConflictOutcomeConflict)) == 0 {
				t.Fatalf("the query finds no conflict: %+v", file.Findings)
			}
			if again := tree.graph(t, "main.go"); again.Staged != ImportStagedStateOutdated || again.Sha256 != digestOf(outside) {
				t.Fatalf("the graph with a conflict: %+v", again)
			}

			resolved := tree.resolve(t, "main.go", "kafkaDestination-1", test.choice)
			if resolved.Status != http.StatusOK {
				t.Fatalf("the resolve answered %s", resolved)
			}
			sameTree(t, tree.root, before)
			if got := tree.staged(t, "main.go"); got != test.want {
				t.Fatalf("staged\n%s\nwant\n%s", got, test.want)
			}
			if test.want == "" {
				return
			}
			review := tree.review(t)
			if answer := tree.apply(t, string(*review.Revision)); answer.Status != http.StatusOK {
				t.Fatalf("the apply after the resolve answered %s", answer)
			}
			if got := tree.read(t, "main.go"); got != test.want {
				t.Fatalf("applied\n%s", got)
			}
		})
	}
}

// TestEveryRefusalShapeOnce: each way an edit is refused answers its own
// shape and stages nothing; a refusal whose new text did not read back
// carries that text's mapping.
func TestEveryRefusalShapeOnce(t *testing.T) {
	t.Run("refused", func(t *testing.T) {
		tree := goEditTree(t)
		graph := tree.graph(t, "main.go")
		failure := importEditFailureOf(t, tree.edit(t, graph, "delete", "kafkaSource-1", "", nil), ImportEditErrorKindRefused)
		if failure.Refusal.Reason != ImportEditRefusalReasonGoSource || failure.Refusal.Message == "" || failure.Refusal.Pipeline != nil {
			t.Fatalf("the refusal: %+v", failure.Refusal)
		}
		if tree.staged(t, "main.go") != "" {
			t.Fatal("something was staged")
		}
	})
	t.Run("refused with the new text mapped", func(t *testing.T) {
		if _, err := exec.LookPath("python3"); err != nil {
			t.Skip("python3 is not on PATH, so the Python parser sidecar cannot be run")
		}
		tree := newEditTree(t, map[string]string{"main.py": editPythonOnlyBody})
		graph := tree.graph(t, "main.py")
		failure := importEditFailureOf(t, tree.edit(t, graph, "delete", "kafkaDestination-1", "", nil), ImportEditErrorKindRefused)
		if failure.Refusal.Reason != ImportEditRefusalReasonMapsBack || failure.Refusal.Pipeline == nil {
			t.Fatalf("the refusal: %+v", failure.Refusal)
		}
		if tree.staged(t, "main.py") != "" {
			t.Fatal("something was staged")
		}
	})
	t.Run("changed", func(t *testing.T) {
		tree := goEditTree(t)
		graph := tree.graph(t, "main.go")
		stale := graph
		stale.Sha256 = digestOf("another text")
		importEditFailureOf(t, tree.edit(t, stale, "edit", "kafkaDestination-1", "", blockSettings(t, graph, "kafkaDestination-1", "x")), ImportEditErrorKindChanged)
		if tree.staged(t, "main.go") != "" {
			t.Fatal("something was staged")
		}
	})
	t.Run("a block the graph does not hold", func(t *testing.T) {
		tree := goEditTree(t)
		graph := tree.graph(t, "main.go")
		failure := importEditFailureOf(t, tree.edit(t, graph, "delete", "kafkaDestination-9", "", nil), ImportEditErrorKindRefused)
		if failure.Refusal.Reason != ImportEditRefusalReasonUnknownBlock {
			t.Fatalf("the refusal: %+v", failure.Refusal)
		}
	})
	t.Run("an entry point detection did not offer", func(t *testing.T) {
		tree := goEditTree(t)
		tree.write(t, "other.go", "package main\n")
		importEditFailureOf(t, tree.graphAnswer(t, "other.go"), ImportEditErrorKindNotCandidate)
	})
	t.Run("a listed pipeline", func(t *testing.T) {
		tree := goEditTree(t)
		tree.write(t, catalog.FileName, "id: app\n")
		importEditFailureOf(t, tree.graphAnswer(t, "main.go"), ImportEditErrorKindAlreadyPipeline)
	})
}

// TestTheImportEditRoutesRefuseWhatTheyShould is both routes' rejection
// matrix: every body that is not exactly a request is invalid, before
// anything is read, and stages nothing.
func TestTheImportEditRoutesRefuseWhatTheyShould(t *testing.T) {
	tree := goEditTree(t)
	graph := tree.graph(t, "main.go")
	before := sourcetest.Snapshot(t, tree.root)
	notARoot := filepath.Join(tree.home, "elsewhere")
	mustMkdir(t, notARoot)
	valid := func(changes map[string]any, drop ...string) string {
		body := map[string]any{"root": tree.root, "directory": "app", "entryPoint": "main.go", "sha256": graph.Sha256,
			"action": "edit", "blockId": "kafkaDestination-1", "settings": map[string]any{"topic": "x"}}
		for name, value := range changes {
			body[name] = value
		}
		for _, name := range drop {
			delete(body, name)
		}
		return mustJSON(t, body)
	}
	graphBody := func(changes map[string]any, drop ...string) string {
		body := map[string]any{"root": tree.root, "directory": "app", "entryPoint": "main.go"}
		for name, value := range changes {
			body[name] = value
		}
		for _, name := range drop {
			delete(body, name)
		}
		return mustJSON(t, body)
	}
	for _, test := range []struct {
		name, path, body string
		want             ImportEditErrorKind
	}{
		{"graph: no body", "/api/imports/graph", "", ImportEditErrorKindInvalid},
		{"graph: not an object", "/api/imports/graph", `[]`, ImportEditErrorKindInvalid},
		{"graph: no root", "/api/imports/graph", graphBody(nil, "root"), ImportEditErrorKindInvalid},
		{"graph: no entry point", "/api/imports/graph", graphBody(nil, "entryPoint"), ImportEditErrorKindInvalid},
		{"graph: an unknown field", "/api/imports/graph", graphBody(map[string]any{"sha256": graph.Sha256}), ImportEditErrorKindInvalid},
		{"graph: a key twice", "/api/imports/graph", `{"root":"` + tree.root + `","root":"` + tree.root + `","entryPoint":"main.go"}`, ImportEditErrorKindInvalid},
		{"graph: a NUL in the entry point", "/api/imports/graph", graphBody(map[string]any{"entryPoint": "main\u0000.go"}), ImportEditErrorKindInvalid},
		{"graph: a root that is not authorized", "/api/imports/graph", graphBody(map[string]any{"root": notARoot}, "directory"), ImportEditErrorKindNotAuthorized},
		{"graph: a missing directory", "/api/imports/graph", graphBody(map[string]any{"directory": "missing"}), ImportEditErrorKindNotFound},
		{"edit: no body", "/api/imports/edit", "", ImportEditErrorKindInvalid},
		{"edit: not an object", "/api/imports/edit", `"x"`, ImportEditErrorKindInvalid},
		{"edit: no sha256", "/api/imports/edit", valid(nil, "sha256"), ImportEditErrorKindInvalid},
		{"edit: an uppercase sha256", "/api/imports/edit", valid(map[string]any{"sha256": strings.ToUpper(graph.Sha256)}), ImportEditErrorKindInvalid},
		{"edit: no action", "/api/imports/edit", valid(nil, "action"), ImportEditErrorKindInvalid},
		{"edit: an unknown action", "/api/imports/edit", valid(map[string]any{"action": "move"}), ImportEditErrorKindInvalid},
		{"edit: a block id that is not an identifier", "/api/imports/edit", valid(map[string]any{"blockId": "../x"}), ImportEditErrorKindInvalid},
		{"edit: an edit without settings", "/api/imports/edit", valid(nil, "settings"), ImportEditErrorKindInvalid},
		{"edit: an edit with a type", "/api/imports/edit", valid(map[string]any{"type": "kafkaDestination"}), ImportEditErrorKindInvalid},
		{"edit: settings that are not an object", "/api/imports/edit", valid(map[string]any{"settings": []any{}}), ImportEditErrorKindInvalid},
		{"edit: a settings key that is not a name", "/api/imports/edit", valid(map[string]any{"settings": map[string]any{"to pic": "x"}}), ImportEditErrorKindInvalid},
		{"edit: a settings key twice", "/api/imports/edit", `{"root":"` + tree.root + `","directory":"app","entryPoint":"main.go","sha256":"` + graph.Sha256 +
			`","action":"edit","blockId":"kafkaDestination-1","settings":{"topic":"x","topic":"y"}}`, ImportEditErrorKindInvalid},
		{"edit: an insert with a block id", "/api/imports/edit", valid(map[string]any{"action": "insert", "type": "kafkaDestination"}), ImportEditErrorKindInvalid},
		{"edit: an insert without a type", "/api/imports/edit", valid(map[string]any{"action": "insert"}, "blockId"), ImportEditErrorKindInvalid},
		{"edit: a type with a hyphen", "/api/imports/edit", valid(map[string]any{"action": "insert", "type": "kafka-destination"}, "blockId"), ImportEditErrorKindInvalid},
		{"edit: a delete with settings", "/api/imports/edit", valid(map[string]any{"action": "delete"}), ImportEditErrorKindInvalid},
		{"edit: an unknown field", "/api/imports/edit", valid(map[string]any{"revision": "x"}), ImportEditErrorKindInvalid},
		{"edit: a lone surrogate", "/api/imports/edit", strings.Replace(valid(nil), `"main.go"`, `"main\ud800.go"`, 1), ImportEditErrorKindInvalid},
		{"edit: a root that is not authorized", "/api/imports/edit", valid(map[string]any{"root": notARoot}, "directory"), ImportEditErrorKindNotAuthorized},
	} {
		t.Run(test.name, func(t *testing.T) {
			importEditFailureOf(t, tree.post(t, test.path, test.body), test.want)
		})
	}
	t.Run("a body that is not JSON", func(t *testing.T) {
		want := tree.server.allowed("/api/imports/edit")
		want.method = http.MethodPost
		want.body = valid(nil)
		want.headers = http.Header{"Content-Type": {"text/plain"}}
		importEditFailureOf(t, tree.server.do(t, want), ImportEditErrorKindInvalid)
	})
	t.Run("a body over the cap", func(t *testing.T) {
		over := valid(map[string]any{"settings": map[string]any{"topic": strings.Repeat("a", maxImportEditRequestBytes)}})
		importEditFailureOf(t, tree.post(t, "/api/imports/edit", over), ImportEditErrorKindInvalid)
	})
	if tree.staged(t, "main.go") != "" {
		t.Fatal("something was staged")
	}
	sameTree(t, tree.root, before)
}

// TestTheImportEditRoutesAreTheUniformRejectionWithNoService: a nil service
// is the uniform rejection, like every other.
func TestTheImportEditRoutesAreTheUniformRejectionWithNoService(t *testing.T) {
	server := startServer(t, Options{})
	uniform := server.do(t, request{path: "/api/imports/graph"})
	for _, pattern := range []string{importsGraphPattern, importsEditPattern} {
		method, path := methodAndPathOf(t, pattern)
		want := server.allowed(path)
		want.method = method
		want.body = `{"root":"/x","entryPoint":"main.go","sha256":"` + strings.Repeat("0", 64) + `","action":"delete","blockId":"kafkaDestination-1"}`
		want.headers = http.Header{"Content-Type": {"application/json"}}
		if answer := server.do(t, want); answer.Status != http.StatusNotFound || answer.Body != uniform.Body {
			t.Errorf("%s with no service answered %s", pattern, answer)
		}
	}
}

// withoutPipelines is an answer with the mapped pipelines it may carry, a
// graph's and a refusal's, taken out: the opaque blocks of a mapped pipeline
// hold the file's text by design, and nothing else may.
func withoutPipelines(t *testing.T, body string) string {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal([]byte(body), &object); err != nil {
		t.Fatalf("an answer is not a JSON object: %s", body)
	}
	delete(object, "pipeline")
	if refusal, ok := object["refusal"].(map[string]any); ok {
		delete(refusal, "pipeline")
	}
	return mustJSON(t, object)
}

// TestNoImportEditAnswerOrLogLineHoldsFileText: what the routes answer and
// log carries no line of the file beyond what the mapped pipeline holds, and
// no path but the location and entry point named.
func TestNoImportEditAnswerOrLogLineHoldsFileText(t *testing.T) {
	tree := goEditTree(t)
	graph := tree.graph(t, "main.go")
	answers := []response{tree.graphAnswer(t, "main.go")}
	edited := tree.edit(t, graph, "edit", "kafkaDestination-1", "", blockSettings(t, graph, "kafkaDestination-1", "paid.v2"))
	answers = append(answers, edited)
	next := graphOfAnswer(t, edited)
	answers = append(answers,
		tree.edit(t, next, "delete", "kafkaSource-1", "", nil),
		tree.edit(t, graph, "delete", "kafkaDestination-1", "", nil),
		tree.graphAnswer(t, "missing.go"))
	tree.write(t, "main.go", strings.Replace(editGoApp, `Topic: "late"`, `Topic: "bad topic"`, 1))
	answers = append(answers, tree.edit(t, next, "delete", "kafkaDestination-2", "", nil))
	for _, answer := range answers {
		rest := withoutPipelines(t, answer.Body)
		for _, text := range []string{"secretHelperName", "SeedBrokers", "PollFetches", "record.Value", tree.dir} {
			if strings.Contains(rest, text) {
				t.Errorf("%q is in an answer beyond its mapped pipeline: %s", text, rest)
			}
		}
	}
	logs := tree.server.logs.String()
	for _, text := range []string{"secretHelperName", "SeedBrokers", "PollFetches", "record.Value", "main.go", tree.root} {
		if strings.Contains(logs, text) {
			t.Errorf("%q is in a log line:\n%s", text, logs)
		}
	}
}
