// The conflict endpoints and the apply gate (#44, slice 1) through a real
// server, a real catalog, the real conflicts service over the real in-process
// Go parser (#40) and a real working-copy store (#43), on guard-rooted scratch
// pipelines. These are the feature tests: every criterion of the issue is
// driven through the routes a client calls, and the whole root is snapshotted
// byte for byte around the paths that must write nothing.
//
// The concurrent-writer race is proved the honest way the issue states, with
// sequential route calls and an external edit between them: the race window
// is the snapshot compare, not a thread, so no thread is needed to prove it.
// Staging is done in process through workcopy.Store.Stage, as #97 will,
// because no route stages.

package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
)

// conflictSourcePath is the one tracked source file of the scratch pipeline.
const conflictSourcePath = "src/main.go"

// conflictSource is a franz-go project the Go parser reads: one consumer
// loop, one produce, and a helper function it does not recognize, which the
// mapping keeps as an opaque block. %s is the consumed topic, so a test can
// make the one external edit it is about.
const conflictSource = `package main

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

func helper(value []byte) []byte {
	return append(value, '!')
}

func main() {
	ctx := context.Background()
	client, err := kgo.NewClient(kgo.SeedBrokers("localhost:9092"), kgo.ConsumeTopics("%s"), kgo.ConsumerGroup("kpv"))
	if err != nil {
		panic(err)
	}
	defer client.Close()
	for {
		fetches := client.PollFetches(ctx)
		fetches.EachRecord(func(record *kgo.Record) {
			client.Produce(ctx, &kgo.Record{Topic: "orders.out", Value: helper(record.Value)}, nil)
		})
	}
}
`

// conflictHelper is the exact text of the helper function the parser does not
// recognize. Every path in #44 has to leave it byte for byte as it is.
const conflictHelper = "func helper(value []byte) []byte {\n\treturn append(value, '!')\n}"

// conflictTree is a scratch home with one authorized root holding the Go
// pipeline orders, served by a server with the real conflicts service, the
// real catalog and a real working-copy store.
type conflictTree struct {
	home, root, dir string
	location        catalog.Location
	copies          *workcopy.Store
	store           *conflicts.Store
	server          *testServer
	// options is what server was started with, so a test can start a second
	// server over the same tree with one field changed.
	options Options
}

func newConflictTree(t *testing.T, languages []conflicts.LanguageParser) *conflictTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := &conflictTree{home: filepath.Join(base, "home")}
	tree.root = filepath.Join(tree.home, "code")
	tree.dir = filepath.Join(tree.root, "orders")
	mustMkdir(t, filepath.Join(tree.dir, "src"))
	tree.write(t, "pipeline.yaml", goPipelineYAML)
	tree.write(t, conflictSourcePath, conflictSourceWith("orders.in"))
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
	privateTree, err := projectfs.OpenPrivateTree(roots, workcopy.TreeName)
	if err != nil {
		t.Fatal(err)
	}
	copies, err := workcopy.New(pipelines, privateTree, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if languages == nil {
		languages = []conflicts.LanguageParser{{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})}}
	}
	store, err := conflicts.New(pipelines, languages, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	tree.copies, tree.store = copies, store
	tree.location = catalog.Location{Root: tree.root, Directory: "orders"}
	tree.options = Options{
		Browser: browser, Roots: roots, Pipelines: pipelines, Workcopies: copies, Conflicts: store,
	}
	tree.server = startServer(t, tree.options)
	return tree
}

// goPipelineYAML is the scratch pipeline's pipeline.yaml: a Go pipeline, so
// the reparse at every trigger runs the in-process Go parser, which needs no
// program on PATH and is never skipped.
const goPipelineYAML = "id: orders\nname: Orders\nlanguage: go\nsource:\n  id: in\n  type: kafkaSource\n  topic: in\n" +
	"destination:\n  id: out\n  type: kafkaDestination\n  topic: out\nruntimeConfiguration:\n  networkMode: docker\n"

func conflictSourceWith(topic string) string {
	return strings.Replace(conflictSource, "%s", topic, 1)
}

func (tree *conflictTree) write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.dir, filepath.FromSlash(path)), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// editSource is the external writer: a change made to the project file behind
// the agent's back, which is what every detection here is about. The agent
// watches nothing, so it is seen at the next trigger and not before.
func (tree *conflictTree) editSource(t *testing.T, text string) {
	t.Helper()
	tree.write(t, conflictSourcePath, text)
}

func (tree *conflictTree) query(t *testing.T, path string) response {
	t.Helper()
	target := "/api/pipelines/conflicts?root=" + tree.root + "&directory=orders"
	if path != "" {
		target += "&path=" + path
	}
	return tree.server.do(t, tree.server.allowed(target))
}

func (tree *conflictTree) post(t *testing.T, path, body string) response {
	t.Helper()
	want := tree.server.allowed(path)
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {"application/json"}}
	return tree.server.do(t, want)
}

func (tree *conflictTree) resolve(t *testing.T, blockID string, choice ConflictChoice) response {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"root": tree.root, "directory": "orders",
		"resolutions": []any{map[string]any{"path": conflictSourcePath, "blockId": blockID, "choice": string(choice)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree.post(t, "/api/pipelines/conflicts/resolve", string(body))
}

func (tree *conflictTree) apply(t *testing.T, revision string) response {
	t.Helper()
	body, err := json.Marshal(map[string]any{"root": tree.root, "directory": "orders", "revision": revision})
	if err != nil {
		t.Fatal(err)
	}
	return tree.post(t, "/api/workcopies/apply", string(body))
}

func (tree *conflictTree) stage(t *testing.T, changes ...workcopy.Change) string {
	t.Helper()
	revision, err := tree.copies.Stage(tree.location, changes...)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	return revision
}

// sameTree fails the test when the tree under root no longer matches a
// snapshot taken earlier: it names every path added, removed or changed.
func sameTree(t *testing.T, root string, before map[string]string) {
	t.Helper()
	now := sourcetest.Snapshot(t, root)
	if maps.Equal(now, before) {
		return
	}
	for path, hash := range now {
		if old, ok := before[path]; !ok {
			t.Errorf("added: %s", path)
		} else if old != hash {
			t.Errorf("changed: %s", path)
		}
	}
	for path := range before {
		if _, ok := now[path]; !ok {
			t.Errorf("removed: %s", path)
		}
	}
	t.FailNow()
}

// reportOfAnswer asserts an answer is a schema-valid ConflictReport keeping
// every pairing the schema states, and answers it.
func reportOfAnswer(t *testing.T, answer response) ConflictReport {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Fatalf("want 200 with a report, got %s", answer)
	}
	if err := conflictSchemas(t).report.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the report is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var report ConflictReport
	if err := json.Unmarshal([]byte(answer.Body), &report); err != nil {
		t.Fatal(err)
	}
	if !conflictPairingsHold(&report) {
		t.Fatalf("the report breaks a pairing the schema states: %s", answer.Body)
	}
	return report
}

// oneFile asserts the report holds exactly one file and answers it.
func oneFile(t *testing.T, report ConflictReport) ConflictFile {
	t.Helper()
	if len(report.Files) != 1 {
		t.Fatalf("want one tracked file, got %d: %+v", len(report.Files), report.Files)
	}
	return report.Files[0]
}

// findingsOf answers the findings of an outcome, so a test names what it is
// about rather than indexing into a list.
func findingsOf(file ConflictFile, outcome ConflictOutcome) []ConflictFinding {
	out := []ConflictFinding{}
	for _, finding := range file.Findings {
		if finding.Outcome == outcome {
			out = append(out, finding)
		}
	}
	return out
}

func blockIDOf(finding ConflictFinding) string {
	if finding.BlockID == nil {
		return ""
	}
	return string(*finding.BlockID)
}

// conflictFailureOf asserts an answer is the schema's ConflictError of the
// kind, at its status, with its fixed sentence, and answers it.
func conflictFailureOf(t *testing.T, answer response, kind ConflictErrorKind) ConflictError {
	t.Helper()
	want := conflictFailures[kind]
	if answer.Status != want.status {
		t.Fatalf("want %d for %s, got %s", want.status, kind, answer)
	}
	if err := conflictSchemas(t).failure.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the error is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var failure ConflictError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != kind || failure.Message != want.message || !conflictPairingsHold(&failure) {
		t.Fatalf("want a %s error with its sentence, got %+v", kind, failure)
	}
	return failure
}

// TestAFirstDerivationEstablishesTheSnapshotAndFindsNothing is the first
// trigger: the snapshot is established from the file as it stands, with no
// conflicts by definition, and a second derivation with nothing changed finds
// nothing either. The derived-from values are read back from the report,
// which is the stored snapshot's, not the file read again.
func TestAFirstDerivationEstablishesTheSnapshotAndFindsNothing(t *testing.T) {
	tree := newConflictTree(t, nil)
	before := sourcetest.Snapshot(t, tree.root)

	file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	if file.State != ConflictFileStateParsed || len(file.Findings) != 0 || file.Sha256 == nil {
		t.Fatalf("the established file is %+v", file)
	}
	established := *file.Sha256

	again := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	if len(again.Findings) != 0 || again.Sha256 == nil || *again.Sha256 != established {
		t.Fatalf("a second derivation of an unchanged file is %+v", again)
	}
	standing := reportOfAnswer(t, tree.query(t, ""))
	if standing.Blocked || len(standing.Files) != 1 {
		t.Fatalf("the standing report is %+v", standing)
	}
	sameTree(t, tree.root, before)
}

// TestAReliableExternalEditIsAutoUpdatedAndIsNotAConflict is the auto-update
// half of the matrix: the stage maps to its typed block on both sides and
// matched, so the graph block takes the source configuration, the snapshot
// advances and nothing is blocked. The warning beside it is the opaque
// neighbour's, which blocks nothing either.
func TestAReliableExternalEditIsAutoUpdatedAndIsNotAConflict(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.editSource(t, conflictSourceWith("orders.changed"))
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	updated := findingsOf(file, ConflictOutcomeAutoUpdated)
	if len(updated) != 1 || updated[0].Reason != ConflictReasonUpdated || updated[0].Reliability != ConflictReliabilityReliable {
		t.Fatalf("want one reliable auto-update, got %+v", file.Findings)
	}
	if updated[0].Graph == nil || updated[0].Source == nil {
		t.Fatalf("an auto-update carries both versions, got %+v", updated[0])
	}
	if updated[0].Graph["topic"] != "orders.in" || updated[0].Source["topic"] != "orders.changed" {
		t.Fatalf("the two versions are %+v and %+v", updated[0].Graph, updated[0].Source)
	}
	if len(findingsOf(file, ConflictOutcomeConflict)) != 0 || report.Blocked {
		t.Fatalf("an auto-update is not a conflict and blocks nothing: %+v", report)
	}

	// The snapshot advanced, so the same edit does not report twice.
	settled := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	if len(findingsOf(settled, ConflictOutcomeAutoUpdated)) != 0 {
		t.Fatalf("the auto-update reported again: %+v", settled.Findings)
	}
}

// TestAStageThatBecomesOpaqueIsAConflictWithBothVersions is the unreliable
// half: the external edit leaves a topic the block definition refuses, the
// mapping makes the stage an opaque block, and nothing is synchronized on it.
//
// A block id is the block's type and its ordinal, so the stage cannot keep its
// id when it becomes opaque: kafkaSource-1 is gone from the source and the
// opaque block it became takes an unsupportedCode ordinal, which renumbers the
// opaque blocks after it. So the graph's version of the stage rides a conflict
// under kafkaSource-1 with no source side, and the source's opaque version
// rides an unreliableSource conflict as the hash of its text and never the
// text, so no file bytes ride the report.
func TestAStageThatBecomesOpaqueIsAConflictWithBothVersions(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	// A non-ASCII topic fails $defs/kafkaTopic, so the stage maps to an
	// opaque block (internal/mapping) instead of a kafkaSource.
	tree.editSource(t, conflictSourceWith("ordrés.in"))
	answer := tree.query(t, conflictSourcePath)
	report := reportOfAnswer(t, answer)
	file := oneFile(t, report)
	found := findingsOf(file, ConflictOutcomeConflict)
	if len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 {
		t.Fatalf("nothing is synchronized when the ids shift, got %+v", file.Findings)
	}

	// The graph side: the stage as it was derived, with nothing in the
	// source under its id any more.
	var graphSide *ConflictFinding
	for index, finding := range found {
		if blockIDOf(finding) == "kafkaSource-1" {
			graphSide = &found[index]
		}
	}
	if graphSide == nil {
		t.Fatalf("want a conflict for kafkaSource-1, got %+v", file.Findings)
	}
	if graphSide.Reason != ConflictReasonUnmatched || graphSide.Graph["topic"] != "orders.in" || graphSide.Source != nil {
		t.Fatalf("the stage's graph version is %+v, want the topic it was derived with and no source side", graphSide)
	}

	// The source side: an opaque block, carried as the hash of its text.
	hashed := 0
	for _, finding := range found {
		if finding.Reason != ConflictReasonUnreliableSource {
			continue
		}
		if finding.Reliability != ConflictReliabilityUnreliable {
			t.Fatalf("an opaque side is unreliable, got %+v", finding)
		}
		if _, ok := finding.Source["sha256"]; !ok || finding.Source["topic"] != nil {
			t.Fatalf("the opaque source version is %+v, want the hash of its text", finding.Source)
		}
		hashed++
	}
	if hashed == 0 {
		t.Fatalf("want an unreliableSource conflict carrying the opaque source version, got %+v", found)
	}
	if !report.Blocked {
		t.Fatal("an unresolved conflict blocks the pipeline")
	}
	if strings.Contains(answer.Body, "sourceText") || strings.Contains(answer.Body, "franz-go") || strings.Contains(answer.Body, "ordr") {
		t.Fatalf("the report carries file bytes: %s", answer.Body)
	}
}

// TestAnInsertionThatShiftsTheOrdinalsFailsClosed: a block id is a type and an
// ordinal, so a consumer inserted above the first one takes its id and
// renumbers it. Matching by id would then be a guessed match, so nothing is
// auto-updated: the shifted id is a conflict carrying both versions, and the
// id that is new in the source is one carrying the source's alone. The
// inserted client is bound to a name because the Go parser does not read a bare
// kgo.NewClient call as a consumer, and the test would then insert nothing.
func TestAnInsertionThatShiftsTheOrdinalsFailsClosed(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.editSource(t, strings.Replace(conflictSourceWith("orders.in"),
		"func main() {", "func other() {\n\tconsumer, _ := kgo.NewClient(kgo.ConsumeTopics(\"orders.other\"), kgo.ConsumerGroup(\"kpv\"))\n\tdefer consumer.Close()\n}\n\nfunc main() {", 1))
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	if len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 {
		t.Fatalf("a shifted ordinal must never auto-update: %+v", file.Findings)
	}

	// Every source stage that conflicts, by the id it has in the report.
	sources := map[string]ConflictFinding{}
	for _, finding := range findingsOf(file, ConflictOutcomeConflict) {
		if finding.Reason != ConflictReasonUnmatched && finding.Reason != ConflictReasonUnreliableSource &&
			finding.Reason != ConflictReasonUnreliableGraph {
			t.Errorf("a shifted stage is unmatched or unreliable, got %s", finding.Reason)
		}
		if finding.BlockID != nil && strings.HasPrefix(string(*finding.BlockID), "kafkaSource-") {
			sources[string(*finding.BlockID)] = finding
		}
	}
	if len(sources) != 2 {
		t.Fatalf("want the shifted and the new source stage in conflict, got %+v", file.Findings)
	}
	shifted := sources["kafkaSource-1"]
	if shifted.Reason != ConflictReasonUnmatched ||
		shifted.Graph["topic"] != "orders.in" || shifted.Source["topic"] != "orders.other" {
		t.Errorf("the shifted stage is %+v, want it unmatched with orders.in in the graph and orders.other in the source", shifted)
	}
	added := sources["kafkaSource-2"]
	if added.Reason != ConflictReasonUnmatched || added.Graph != nil || added.Source["topic"] != "orders.in" {
		t.Errorf("the stage with the new id is %+v, want it unmatched with orders.in in the source alone", added)
	}
	if !report.Blocked {
		t.Fatal("an unresolved conflict blocks the pipeline")
	}
}

// TestAnEditNextToAnOpaqueBlockWarnsAndLeavesItsBytesAlone: the helper
// function is a block the tool cannot read. A change to the stage beside it
// warns that it may affect it — never blocks, never silently — and no path
// here rewrites or deletes its text, which is asserted byte for byte on disk.
func TestAnEditNextToAnOpaqueBlockWarnsAndLeavesItsBytesAlone(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.editSource(t, conflictSourceWith("orders.changed"))
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	warnings := findingsOf(file, ConflictOutcomeWarning)
	if len(warnings) == 0 {
		t.Fatalf("want an opaque-adjacency warning, got %+v", file.Findings)
	}
	for _, warning := range warnings {
		if warning.Reason != ConflictReasonOpaqueAdjacent || warning.OpaqueBlockID == nil {
			t.Errorf("a warning names its opaque block: %+v", warning)
		}
		if warning.Graph != nil || warning.Source != nil {
			t.Errorf("an adjacency warning carries no versions: %+v", warning)
		}
	}
	if report.Blocked {
		t.Fatal("a warning blocks nothing")
	}
	onDisk, err := os.ReadFile(filepath.Join(tree.dir, filepath.FromSlash(conflictSourcePath)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), conflictHelper) {
		t.Fatal("the opaque block's source text is no longer byte for byte what it was")
	}

	// Resolving a neighbouring stage either way leaves it alone too.
	for _, choice := range []ConflictChoice{ConflictChoiceKeepGraph, ConflictChoiceKeepSource} {
		tree.editSource(t, conflictSourceWith("ordrés."+string(choice)))
		conflicted := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
		for _, finding := range findingsOf(conflicted, ConflictOutcomeConflict) {
			tree.resolve(t, blockIDOf(finding), choice)
		}
		kept, err := os.ReadFile(filepath.Join(tree.dir, filepath.FromSlash(conflictSourcePath)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(kept), conflictHelper) {
			t.Fatalf("%s rewrote the opaque block's source text", choice)
		}
	}
}

// TestAParseFailureKeepsTheLastGoodGraphAndRecovers: a file that no longer
// parses is reported as such with the parser's own warnings, the graph is
// never emptied and never auto-updated from a failed parse, the apply is
// blocked while it lasts, and a clean reparse at the next trigger recovers.
func TestAParseFailureKeepsTheLastGoodGraphAndRecovers(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	revision := tree.stage(t, workcopy.Change{Path: "src/helper.go", Text: []byte("package main\n")})

	tree.editSource(t, conflictBrokenSource)
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	if file.State != ConflictFileStateParseFailed || len(file.Messages) == 0 {
		t.Fatalf("want a parseFailed file with the parser's warnings, got %+v", file)
	}
	if len(findingsOf(file, ConflictOutcomeParseFailed)) != 1 || len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 {
		t.Fatalf("a failed parse updates nothing and reports itself: %+v", file.Findings)
	}
	if !report.Blocked {
		t.Fatal("a parse failure blocks the apply")
	}
	conflictFailureOf(t, tree.apply(t, revision), ConflictErrorKindConflict)

	// The last good state is still there: the file reads as it did before,
	// so the recovered compare finds the snapshot's own stages equal and
	// reports nothing rather than everything.
	tree.editSource(t, conflictSourceWith("orders.in"))
	recovered := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file = oneFile(t, recovered)
	if file.State != ConflictFileStateParsed || len(file.Findings) != 0 || len(file.Messages) != 0 {
		t.Fatalf("a clean reparse recovers, got %+v", file)
	}
	if recovered.Blocked {
		t.Fatal("a recovered pipeline is not blocked")
	}

	// A stage edited while the file did not parse: the graph's version stood
	// through the failure, so the clean reparse auto-updates from it.
	tree.editSource(t, conflictBrokenSource)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	tree.editSource(t, conflictSourceWith("orders.changed"))
	file = oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	updated := findingsOf(file, ConflictOutcomeAutoUpdated)
	if len(updated) != 1 || updated[0].Graph["topic"] != "orders.in" || updated[0].Source["topic"] != "orders.changed" {
		t.Fatalf("want the graph's version to survive the failure and auto-update, got %+v", file.Findings)
	}
}

// TestATrackedFileThatIsGoneKeepsTheLastGoodGraph: a file removed behind the
// agent's back is a pipeline-level finding with no block id, the graph is
// kept, and the apply is blocked.
func TestATrackedFileThatIsGoneKeepsTheLastGoodGraph(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	if err := os.Remove(filepath.Join(tree.dir, filepath.FromSlash(conflictSourcePath))); err != nil {
		t.Fatal(err)
	}
	report := reportOfAnswer(t, tree.query(t, ""))
	file := oneFile(t, report)
	if file.State != ConflictFileStateMissing || file.Sha256 != nil || !report.Blocked {
		t.Fatalf("want a missing file blocking the pipeline, got %+v", file)
	}
	found := findingsOf(file, ConflictOutcomeParseFailed)
	if len(found) != 1 || found[0].Reason != ConflictReasonMissing || found[0].BlockID != nil {
		t.Fatalf("a pipeline-level finding carries no block id: %+v", file.Findings)
	}
}

// TestTheConcurrentWriterRaceConflictsAndAppliesNothing is the race the issue
// names, proved by sequential route calls with an external edit between them:
// the tool stages a change, a concurrent writer edits the same file, and the
// apply is answered with a conflict before workcopy.Apply is reached. Nothing
// is written, the staged change is still staged, and neither version is lost.
func TestTheConcurrentWriterRaceConflictsAndAppliesNothing(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	revision := tree.stage(t, workcopy.Change{Path: conflictSourcePath, Text: []byte(conflictSourceWith("orders.staged"))})
	tree.editSource(t, conflictSourceWith("ordrés.external"))
	before := sourcetest.Snapshot(t, tree.root)

	failure := conflictFailureOf(t, tree.apply(t, revision), ConflictErrorKindConflict)
	if failure.Report == nil || !failure.Report.Blocked {
		t.Fatalf("the gate's answer carries the blocked report, got %+v", failure)
	}
	sameTree(t, tree.root, before)

	// Neither version is lost: the external writer's bytes are still on disk,
	// and the staged change is still staged under the revision the stage
	// returned.
	onDisk, err := os.ReadFile(filepath.Join(tree.dir, filepath.FromSlash(conflictSourcePath)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(onDisk), "ordrés.external") {
		t.Fatal("the external writer's version is gone from the project")
	}
	// The review carries a file's base and staged text only when it is ready
	// (#43): with the project file changed since the stage it reads changed
	// and carries neither, so the staged edit is asserted file by file here.
	review := tree.review(t)
	if review.Revision == nil || string(*review.Revision) != revision || len(review.Files) != 1 {
		t.Fatalf("the staged change is gone from the review: %+v", review)
	}
	staged := review.Files[0]
	if string(staged.Path) != conflictSourcePath || staged.Change != WorkcopyChangeModified ||
		staged.State != WorkcopyStateChanged || staged.StagedText != nil {
		t.Fatalf("want the staged file modified and changed under it, got %+v", staged)
	}
	// With the base bytes put back the file is ready again, and the review
	// then carries the staged text itself: the refused apply lost nothing.
	tree.editSource(t, conflictSourceWith("orders.in"))
	review = tree.review(t)
	if review.Revision == nil || string(*review.Revision) != revision || len(review.Files) != 1 {
		t.Fatalf("the staged change is gone from the review: %+v", review)
	}
	if ready := review.Files[0]; ready.State != WorkcopyStateReady || ready.StagedText == nil ||
		*ready.StagedText != conflictSourceWith("orders.staged") {
		t.Fatalf("want the staged text in the review, got %+v", ready)
	}
}

// review answers the pipeline's working-copy review through its route.
func (tree *conflictTree) review(t *testing.T) WorkcopyReview {
	t.Helper()
	answer := tree.server.do(t, tree.server.allowed("/api/workcopies/review?root="+tree.root+"&directory=orders"))
	if answer.Status != http.StatusOK {
		t.Fatalf("want 200 with a review, got %s", answer)
	}
	var review WorkcopyReview
	if err := json.Unmarshal([]byte(answer.Body), &review); err != nil {
		t.Fatal(err)
	}
	return review
}

// discard drops what is staged through the discard route.
func (tree *conflictTree) discard(t *testing.T, revision string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"root": tree.root, "directory": "orders", "revision": revision})
	if err != nil {
		t.Fatal(err)
	}
	if answer := tree.post(t, "/api/workcopies/discard", string(body)); answer.Status != http.StatusOK {
		t.Fatalf("the discard answered %s", answer)
	}
}

// topicConflict answers the conflict finding whose graph side reads one topic
// and whose source side reads another, or fails the test.
func topicConflict(t *testing.T, file ConflictFile, graph, source string) ConflictFinding {
	t.Helper()
	for _, finding := range findingsOf(file, ConflictOutcomeConflict) {
		if finding.Graph["topic"] == graph && finding.Source["topic"] == source {
			return finding
		}
	}
	t.Fatalf("want a conflict with graph %s and source %s, got %+v", graph, source, file.Findings)
	return ConflictFinding{}
}

// TestConflictsAReadableConcurrentEditIsAConflictAndAppliesNothing: a staged
// change and an external edit to the same file are two edits, even when the
// external one maps reliably. The source's version is not taken while the
// file has a staged change, so the stage is a stagedChange conflict carrying
// both versions, the apply is refused with the report and nothing is written,
// and the staged change stays staged. A resolution clears the conflict and
// leaves #43's own drift check to refuse the apply; a discard lets the next
// query take the source.
func TestConflictsAReadableConcurrentEditIsAConflictAndAppliesNothing(t *testing.T) {
	setUp := func(t *testing.T) (*conflictTree, string) {
		tree := newConflictTree(t, nil)
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		revision := tree.stage(t, workcopy.Change{Path: conflictSourcePath, Text: []byte(conflictSourceWith("orders.staged"))})
		tree.editSource(t, conflictSourceWith("orders.external"))
		return tree, revision
	}
	refused := func(t *testing.T, tree *conflictTree, revision string) {
		t.Helper()
		before := sourcetest.Snapshot(t, tree.root)
		failure := conflictFailureOf(t, tree.apply(t, revision), ConflictErrorKindConflict)
		if failure.Report == nil || !failure.Report.Blocked {
			t.Fatalf("the gate's answer carries the blocked report, got %+v", failure)
		}
		finding := topicConflict(t, oneFile(t, *failure.Report), "orders.in", "orders.external")
		if finding.Reason != ConflictReasonStagedChange || finding.Message != conflicts.Messages[conflicts.ReasonStagedChange] {
			t.Fatalf("want the stagedChange reason and its sentence, got %+v", finding)
		}
		sameTree(t, tree.root, before)
		review := tree.review(t)
		if review.Revision == nil || string(*review.Revision) != revision || len(review.Files) != 1 ||
			string(review.Files[0].Path) != conflictSourcePath {
			t.Fatalf("the staged change is gone from the review: %+v", review)
		}
	}

	t.Run("applied straight after the edit", func(t *testing.T) {
		tree, revision := setUp(t)
		refused(t, tree, revision)
	})

	t.Run("queried between the edit and the apply", func(t *testing.T) {
		tree, revision := setUp(t)
		report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
		file := oneFile(t, report)
		if !report.Blocked || len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 {
			t.Fatalf("an edit under a staged change must not auto-update: %+v", file.Findings)
		}
		topicConflict(t, file, "orders.in", "orders.external")
		refused(t, tree, revision)
	})

	for _, choice := range []ConflictChoice{ConflictChoiceKeepSource, ConflictChoiceKeepGraph} {
		t.Run("resolved with "+string(choice), func(t *testing.T) {
			tree, revision := setUp(t)
			file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
			tree.resolveEvery(t, file, choice)
			if report := reportOfAnswer(t, tree.query(t, "")); report.Blocked {
				t.Fatalf("a resolved pipeline is still blocked: %+v", report.Files)
			}
			before := sourcetest.Snapshot(t, tree.root)
			failure := workcopyFailureOf(t, tree.apply(t, revision), WorkcopyErrorKindDrift)
			if len(failure.Drift) != 1 || string(failure.Drift[0].Path) != conflictSourcePath {
				t.Fatalf("want drift naming src/main.go, got %+v", failure.Drift)
			}
			sameTree(t, tree.root, before)
		})
	}

	t.Run("discarded", func(t *testing.T) {
		tree, revision := setUp(t)
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		tree.discard(t, revision)
		report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
		file := oneFile(t, report)
		updated := findingsOf(file, ConflictOutcomeAutoUpdated)
		if report.Blocked || len(updated) != 1 || updated[0].Source["topic"] != "orders.external" {
			t.Fatalf("with nothing staged the edit auto-updates: %+v", file.Findings)
		}
	})
}

// TestAResolvedConflictLetsTheApplyThrough: with the conflict resolved the
// gate passes and #43's own apply runs on its own terms. The staged file here
// is not the source the conflict was about, so #43's file-level drift does not
// also stop it, which is what makes the gate's own effect visible.
func TestAResolvedConflictLetsTheApplyThrough(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	revision := tree.stage(t, workcopy.Change{Path: "src/helper.go", Text: []byte("package main\n")})

	tree.editSource(t, conflictSourceWith("ordrés.in"))
	blocked := conflictFailureOf(t, tree.apply(t, revision), ConflictErrorKindConflict)
	if blocked.Report == nil {
		t.Fatal("the gate's answer carries the report")
	}

	file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	resolvedAny := false
	for _, finding := range findingsOf(file, ConflictOutcomeConflict) {
		answer := tree.resolve(t, blockIDOf(finding), ConflictChoiceKeepSource)
		if answer.Status != http.StatusOK {
			t.Fatalf("the resolve answered %s", answer)
		}
		if err := conflictSchemas(t).resolved.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
			t.Fatalf("the resolve answer is not valid against the schema: %v\n%s", err, answer.Body)
		}
		resolvedAny = true
	}
	if !resolvedAny {
		t.Fatal("there was no conflict to resolve, so this test asserts nothing")
	}
	if reportOfAnswer(t, tree.query(t, "")).Blocked {
		t.Fatal("a resolved pipeline is no longer blocked")
	}

	answer := tree.apply(t, revision)
	if answer.Status != http.StatusOK {
		t.Fatalf("the apply answered %s", answer)
	}
	written, err := os.ReadFile(filepath.Join(tree.dir, "src", "helper.go"))
	if err != nil || string(written) != "package main\n" {
		t.Fatalf("the staged file was not applied: %v %q", err, written)
	}
}

// TestKeepGraphDoesNotReportTheSameDivergenceAgain: a kept graph version is
// the standing version and the source it was resolved against is settled, so
// the same divergence does not come back; a later change to that stage in the
// source is a fresh conflict.
func TestKeepGraphDoesNotReportTheSameDivergenceAgain(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.editSource(t, conflictSourceWith("ordrés.in"))
	file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	found := findingsOf(file, ConflictOutcomeConflict)
	if len(found) == 0 {
		t.Fatal("there was no conflict to keep, so this test asserts nothing")
	}
	// A stage only the source has holds no graph version to keep, so
	// keepGraph is refused for it and the source's is taken instead.
	for _, finding := range found {
		choice := ConflictChoiceKeepGraph
		if finding.Graph == nil {
			choice = ConflictChoiceKeepSource
		}
		if answer := tree.resolve(t, blockIDOf(finding), choice); answer.Status != http.StatusOK {
			t.Fatalf("the resolve answered %s", answer)
		}
	}
	settled := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	if settled.Blocked || len(oneFile(t, settled).Findings) != 0 {
		t.Fatalf("a settled divergence reported again: %+v", settled)
	}

	// The source changes again: a fresh conflict, not a silent overwrite.
	tree.editSource(t, conflictSourceWith("orders.again"))
	fresh := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	freshFile := oneFile(t, fresh)
	if len(findingsOf(freshFile, ConflictOutcomeConflict)) == 0 || !fresh.Blocked {
		t.Fatalf("a later source change is a fresh conflict, got %+v", freshFile.Findings)
	}
	for _, finding := range findingsOf(freshFile, ConflictOutcomeConflict) {
		if finding.Reason == ConflictReasonKeptGraph && finding.Graph["topic"] != "orders.in" {
			t.Errorf("the standing graph version is %+v, want the one that was kept", finding.Graph)
		}
	}
}

// TestAResolveNamingNoConflictIsRefusedWhole: a resolve applies every one of
// its resolutions or applies none, so one naming a stage the report holds no
// conflict for is notFound and records nothing, even beside one that names a
// standing conflict.
func TestAResolveNamingNoConflictIsRefusedWhole(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	conflictFailureOf(t, tree.resolve(t, "kafkaSource-1", ConflictChoiceKeepGraph), ConflictErrorKindNotFound)

	tree.editSource(t, conflictSourceWith("ordrés.in"))
	file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	found := findingsOf(file, ConflictOutcomeConflict)
	if len(found) == 0 {
		t.Fatal("there was no conflict, so this test asserts nothing")
	}
	body, err := json.Marshal(map[string]any{
		"root": tree.root, "directory": "orders",
		"resolutions": []any{
			map[string]any{"path": conflictSourcePath, "blockId": blockIDOf(found[0]), "choice": "keepSource"},
			map[string]any{"path": conflictSourcePath, "blockId": "filter-9", "choice": "keepSource"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	conflictFailureOf(t, tree.post(t, "/api/pipelines/conflicts/resolve", string(body)), ConflictErrorKindNotFound)
	if !reportOfAnswer(t, tree.query(t, "")).Blocked {
		t.Fatal("a refused resolve resolved something after all")
	}
}

// TestAResolveNamingNoStandingConflictIsNotFound: a resolve naming a stage
// the standing report holds no conflict for is well formed, so it is not
// invalid; it names something that is not there, which is notFound. Nothing
// is resolved and nothing on disk changes. The same body, once that stage is
// a standing conflict, resolves.
func TestAResolveNamingNoStandingConflictIsNotFound(t *testing.T) {
	// A probe tree finds which stage the external edit makes a conflict, so
	// the body below names a real stage of this source and not a guess.
	probe := newConflictTree(t, nil)
	reportOfAnswer(t, probe.query(t, conflictSourcePath))
	probe.editSource(t, conflictSourceWith("ordrés.in"))
	found := findingsOf(oneFile(t, reportOfAnswer(t, probe.query(t, conflictSourcePath))), ConflictOutcomeConflict)
	if len(found) == 0 || blockIDOf(found[0]) == "" {
		t.Fatal("the edit made no stage conflict, so this test asserts nothing")
	}
	blockID := blockIDOf(found[0])

	tree := newConflictTree(t, nil)
	standing := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	if standing.Blocked {
		t.Fatalf("a first derivation finds nothing: %+v", standing)
	}
	before := sourcetest.Snapshot(t, tree.root)
	conflictFailureOf(t, tree.resolve(t, blockID, ConflictChoiceKeepSource), ConflictErrorKindNotFound)
	sameTree(t, tree.root, before)
	if after := reportOfAnswer(t, tree.query(t, "")); after.Blocked || len(oneFile(t, after).Findings) != 0 {
		t.Fatalf("a refused resolve changed the report: %+v", after)
	}

	tree.editSource(t, conflictSourceWith("ordrés.in"))
	if !reportOfAnswer(t, tree.query(t, conflictSourcePath)).Blocked {
		t.Fatal("the edit is a standing conflict")
	}
	answer := tree.resolve(t, blockID, ConflictChoiceKeepSource)
	if answer.Status != http.StatusOK {
		t.Fatalf("the same body naming a standing conflict answered %s", answer)
	}
	if err := conflictSchemas(t).resolved.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the resolve answer is not valid against the schema: %v\n%s", err, answer.Body)
	}
}

// TestTheConflictChecksRefuseTheLocationFirst: the resolve and the apply
// gate open the pipeline before they look at what is tracked, so a location
// the catalog refuses answers its own kind, never a missing conflict or an
// empty report. The gate answers it in the apply route's own working-copy
// shape, with that route's sentence, so the apply route has one sentence per
// kind whichever check refused the location first. Nothing is written.
func TestTheConflictChecksRefuseTheLocationFirst(t *testing.T) {
	tree := newConflictTree(t, nil)
	before := sourcetest.Snapshot(t, tree.root)
	resolution := []any{map[string]any{"path": conflictSourcePath, "blockId": "kafkaSource-1", "choice": "keepSource"}}
	for _, kase := range []struct {
		name, root, directory string
		conflictKind          ConflictErrorKind
		workcopyKind          WorkcopyErrorKind
	}{
		{"a root that is not authorized", tree.home, "code", ConflictErrorKindNotAuthorized, WorkcopyErrorKindNotAuthorized},
		{"a directory that is no pipeline", tree.root, "nowhere", ConflictErrorKindNotFound, WorkcopyErrorKindNotFound},
		{"a directory with a NUL", tree.root, "ord\u0000ers", ConflictErrorKindInvalid, WorkcopyErrorKindInvalid},
	} {
		t.Run(kase.name, func(t *testing.T) {
			resolve := mustJSON(t, map[string]any{"root": kase.root, "directory": kase.directory, "resolutions": resolution})
			conflictFailureOf(t, tree.post(t, "/api/pipelines/conflicts/resolve", resolve), kase.conflictKind)
			apply := mustJSON(t, map[string]any{"root": kase.root, "directory": kase.directory, "revision": strings.Repeat("0", 32)})
			workcopyFailureOf(t, tree.post(t, "/api/workcopies/apply", apply), kase.workcopyKind)
		})
	}
	sameTree(t, tree.root, before)
}

// TestAPipelineWhoseLanguageHasNoParserIsUnavailable is the path #40's parser
// would have answered before it landed, and the one any later language
// answers until its parser is wired here. The query with no path answers it
// too, though nothing was derived: the check opens the pipeline before it
// looks at what is tracked.
func TestAPipelineWhoseLanguageHasNoParserIsUnavailable(t *testing.T) {
	tree := newConflictTree(t, []conflicts.LanguageParser{
		{Language: pipeline.LanguagePython, Parser: pythonparser.New(parser.Options{})},
	})
	conflictFailureOf(t, tree.query(t, conflictSourcePath), ConflictErrorKindUnavailable)
	conflictFailureOf(t, tree.query(t, ""), ConflictErrorKindUnavailable)
}

// TestTheConflictRoutesRefuseWhatTheyShould is the rejection matrix for the
// query and the resolve body. Everything the location and the path mean
// against the disk is the catalog's answer, passed through by kind.
func TestTheConflictRoutesRefuseWhatTheyShould(t *testing.T) {
	tree := newConflictTree(t, nil)
	before := sourcetest.Snapshot(t, tree.root)

	for _, kase := range []struct {
		name, target string
		kind         ConflictErrorKind
	}{
		{"no root", "/api/pipelines/conflicts", ConflictErrorKindInvalid},
		{"empty root", "/api/pipelines/conflicts?root=", ConflictErrorKindInvalid},
		{"empty directory", "/api/pipelines/conflicts?root=" + tree.root + "&directory=", ConflictErrorKindInvalid},
		{"empty path", "/api/pipelines/conflicts?root=" + tree.root + "&directory=orders&path=", ConflictErrorKindInvalid},
		{"an unknown parameter", "/api/pipelines/conflicts?root=" + tree.root + "&directory=orders&depth=1", ConflictErrorKindInvalid},
		{"root twice", "/api/pipelines/conflicts?root=" + tree.root + "&root=" + tree.root, ConflictErrorKindInvalid},
		{"a traversing path", "/api/pipelines/conflicts?root=" + tree.root + "&directory=orders&path=../x.go", ConflictErrorKindInvalid},
		{"pipeline.yaml", "/api/pipelines/conflicts?root=" + tree.root + "&directory=orders&path=pipeline.yaml", ConflictErrorKindReserved},
		{"a generated file", "/api/pipelines/conflicts?root=" + tree.root + "&directory=orders&path=generated/main.go", ConflictErrorKindGenerated},
		{"a file that is not there", "/api/pipelines/conflicts?root=" + tree.root + "&directory=orders&path=src/none.go", ConflictErrorKindNotFound},
		{"a directory that is no pipeline", "/api/pipelines/conflicts?root=" + tree.root + "&directory=nowhere&path=" + conflictSourcePath, ConflictErrorKindNotFound},
		{"a root that is not authorized", "/api/pipelines/conflicts?root=" + tree.home + "&directory=orders&path=" + conflictSourcePath, ConflictErrorKindNotAuthorized},
		{"a directory that is no pipeline, with no path", "/api/pipelines/conflicts?root=" + tree.root + "&directory=nowhere", ConflictErrorKindNotFound},
		{"a root that is not authorized, with no path", "/api/pipelines/conflicts?root=" + tree.home + "&directory=orders", ConflictErrorKindNotAuthorized},
	} {
		t.Run("query/"+kase.name, func(t *testing.T) {
			conflictFailureOf(t, tree.server.do(t, tree.server.allowed(kase.target)), kase.kind)
		})
	}

	valid := map[string]any{"root": tree.root, "directory": "orders",
		"resolutions": []any{map[string]any{"path": conflictSourcePath, "blockId": "kafkaSource-1", "choice": "keepGraph"}}}
	for _, kase := range []struct {
		name, body, contentType string
	}{
		{"not JSON", "not json", "application/json"},
		{"another content type", mustJSON(t, valid), "text/plain"},
		{"no root", `{"resolutions":[{"path":"src/main.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`, "application/json"},
		{"no resolutions", `{"root":"` + tree.root + `"}`, "application/json"},
		{"empty resolutions", `{"root":"` + tree.root + `","resolutions":[]}`, "application/json"},
		{"root twice", `{"root":"a","root":"` + tree.root + `","resolutions":[]}`, "application/json"},
		{"an unknown field", `{"root":"` + tree.root + `","resolutions":[],"force":true}`, "application/json"},
		{"an unknown resolution field", `{"root":"` + tree.root + `","resolutions":[{"path":"src/main.go","blockId":"kafkaSource-1","choice":"keepGraph","why":"x"}]}`, "application/json"},
		{"a missing resolution field", `{"root":"` + tree.root + `","resolutions":[{"path":"src/main.go","blockId":"kafkaSource-1"}]}`, "application/json"},
		{"an unknown choice", `{"root":"` + tree.root + `","resolutions":[{"path":"src/main.go","blockId":"kafkaSource-1","choice":"merge"}]}`, "application/json"},
		{"an empty block id", `{"root":"` + tree.root + `","resolutions":[{"path":"src/main.go","blockId":"","choice":"keepGraph"}]}`, "application/json"},
		{"a control character in a path", `{"root":"` + tree.root + `","resolutions":[{"path":"src/\u0001.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`, "application/json"},
		{"a lone surrogate", `{"root":"` + tree.root + `","resolutions":[{"path":"src/\ud800.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`, "application/json"},
		{"a resolution twice", `{"root":"` + tree.root + `","resolutions":[{"path":"src/main.go","blockId":"kafkaSource-1","choice":"keepGraph"},{"path":"src/main.go","blockId":"kafkaSource-1","choice":"keepSource"}]}`, "application/json"},
		{"something after the object", mustJSON(t, valid) + "{}", "application/json"},
		{"a body over the cap", `{"root":"` + tree.root + `","resolutions":[{"path":"src/` + strings.Repeat("a", maxConflictsRequestBytes) + `.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`, "application/json"},
		{"a body that is not UTF-8", `{"root":"` + tree.root + `","resolutions":[{"path":"src/` + "\xff" + `.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`, "application/json"},
		{"a key in another case", `{"Root":"` + tree.root + `","resolutions":[{"path":"src/main.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`, "application/json"},
		{"an empty root", `{"root":"","resolutions":[{"path":"src/main.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`, "application/json"},
		{"an empty directory", `{"root":"` + tree.root + `","directory":"","resolutions":[{"path":"src/main.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`, "application/json"},
		{"resolutions that is not an array", `{"root":"` + tree.root + `","resolutions":{"path":"src/main.go","blockId":"kafkaSource-1","choice":"keepGraph"}}`, "application/json"},
		{"a member of the wrong type", `{"root":"` + tree.root + `","resolutions":["src/main.go"]}`, "application/json"},
	} {
		t.Run("resolve/"+kase.name, func(t *testing.T) {
			want := tree.server.allowed("/api/pipelines/conflicts/resolve")
			want.method = http.MethodPost
			want.body = kase.body
			want.headers = http.Header{"Content-Type": {kase.contentType}}
			conflictFailureOf(t, tree.server.do(t, want), ConflictErrorKindInvalid)
		})
	}
	// A path that is odd but printable is well formed: it names no standing
	// conflict, which is notFound, not invalid.
	t.Run("resolve/an odd but printable path", func(t *testing.T) {
		odd := mustJSON(t, map[string]any{"root": tree.root, "directory": "orders",
			"resolutions": []any{map[string]any{"path": "src/ ünï cødé ☃ (1).go", "blockId": "kafkaSource-1", "choice": "keepSource"}}})
		conflictFailureOf(t, tree.post(t, "/api/pipelines/conflicts/resolve", odd), ConflictErrorKindNotFound)
	})
	sameTree(t, tree.root, before)
}

// TestTheConflictRoutesAreTheUniformRejectionWithNoService: a nil service is
// the uniform rejection, like every other.
func TestTheConflictRoutesAreTheUniformRejectionWithNoService(t *testing.T) {
	server := startServer(t, Options{})
	for _, pattern := range []string{conflictsQueryPattern, conflictsResolvePattern} {
		method, path := methodAndPathOf(t, pattern)
		want := server.allowed(path)
		want.method = method
		if method == http.MethodPost {
			want.body = `{"root":"/x","resolutions":[{"path":"a.go","blockId":"kafkaSource-1","choice":"keepGraph"}]}`
			want.headers = http.Header{"Content-Type": {"application/json"}}
		}
		if answer := server.do(t, want); answer.Status != http.StatusNotFound {
			t.Errorf("%s with no service answered %s", pattern, answer)
		}
	}
}

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// conflictBrokenSource is a Go source the parser refuses.
const conflictBrokenSource = "package main\n\nfunc main() { this is not Go\n"

// TestConflictsAFileThatFailedToParseFirstIsEstablishedByItsFirstCleanReparse:
// a file whose very first derivation does not parse has no good state to keep,
// so its first clean reparse establishes the snapshot, as a first derivation
// does, rather than comparing against an empty one and reporting every stage
// as unmatched.
func TestConflictsAFileThatFailedToParseFirstIsEstablishedByItsFirstCleanReparse(t *testing.T) {
	tree := newConflictTree(t, nil)
	tree.editSource(t, conflictBrokenSource)

	broken := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, broken)
	if file.State != ConflictFileStateParseFailed || !broken.Blocked {
		t.Fatalf("want a parseFailed file blocking the pipeline, got %+v", broken)
	}
	if found := findingsOf(file, ConflictOutcomeParseFailed); len(found) != 1 || len(file.Findings) != 1 {
		t.Fatalf("want one parseFailed finding, got %+v", file.Findings)
	}

	tree.editSource(t, conflictSourceWith("orders.in"))
	clean := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file = oneFile(t, clean)
	if file.State != ConflictFileStateParsed || file.Sha256 == nil || clean.Blocked {
		t.Fatalf("want a parsed file that blocks nothing, got %+v", clean)
	}
	if len(file.Findings) != 0 {
		t.Fatalf("the first clean parse establishes the snapshot and finds nothing, got %+v", file.Findings)
	}
}

// conflictImports is a Go file's package clause and imports: one opaque block,
// so a file of only this holds no stage.
const conflictImports = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n"

// conflictNoStage is a Go file the mapping makes no stage of: a Go file always
// maps to at least one block, because the mapping makes an opaque block of any
// gap holding code, so this is the nearest a Go file comes to zero blocks.
const conflictNoStage = conflictImports + "\nvar _ = context.Background\n"

// conflictOneStage is conflictNoStage with one kafkaSource added.
const conflictOneStage = conflictImports + "\nfunc main() {\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(\"orders.other\"), kgo.ConsumerGroup(\"kpv\"))\n" +
	"\t_ = client\n\t_ = context.Background\n}\n"

// TestConflictsAFileRemovedAndRestoredByteIdenticalFindsNothing: a tracked
// file that is gone keeps its last good stages, so the same bytes put back
// compare equal and report nothing, and the stages are still the graph's.
func TestConflictsAFileRemovedAndRestoredByteIdenticalFindsNothing(t *testing.T) {
	tree := newConflictTree(t, nil)
	first := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	if err := os.Remove(filepath.Join(tree.dir, filepath.FromSlash(conflictSourcePath))); err != nil {
		t.Fatal(err)
	}
	if gone := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath))); gone.State != ConflictFileStateMissing {
		t.Fatalf("want a missing file, got %+v", gone)
	}

	tree.editSource(t, conflictSourceWith("orders.in"))
	restored := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, restored)
	if file.State != ConflictFileStateParsed || len(file.Findings) != 0 || restored.Blocked {
		t.Fatalf("a byte-identical restore finds nothing, got %+v", restored)
	}
	if file.Sha256 == nil || first.Sha256 == nil || *file.Sha256 != *first.Sha256 {
		t.Fatalf("the restored file's hash is %v, want %v", file.Sha256, first.Sha256)
	}

	// The stages were retained: an edit now compares against the graph's
	// version from before the file was gone.
	tree.editSource(t, conflictSourceWith("orders.changed"))
	file = oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	updated := findingsOf(file, ConflictOutcomeAutoUpdated)
	if len(updated) != 1 || updated[0].Graph["topic"] != "orders.in" {
		t.Fatalf("want the retained stage to auto-update from orders.in, got %+v", file.Findings)
	}
}

// TestConflictsAStageAddedToAFileThatHeldNoneIsAnUnmatchedConflict: a stage
// the graph never had fails closed into a conflict carrying only the source
// version, and nothing is synchronized.
func TestConflictsAStageAddedToAFileThatHeldNoneIsAnUnmatchedConflict(t *testing.T) {
	tree := newConflictTree(t, nil)
	tree.editSource(t, conflictNoStage)
	if file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath))); file.State != ConflictFileStateParsed || len(file.Findings) != 0 {
		t.Fatalf("the first clean file is established with nothing found, got %+v", file)
	}

	tree.editSource(t, conflictOneStage)
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	var added []ConflictFinding
	for _, finding := range findingsOf(file, ConflictOutcomeConflict) {
		if blockIDOf(finding) == "kafkaSource-1" {
			added = append(added, finding)
		}
	}
	if len(added) != 1 || added[0].Reason != ConflictReasonUnmatched || added[0].Graph != nil || added[0].Source["topic"] != "orders.other" {
		t.Fatalf("want one unmatched conflict carrying only the added stage's source version, got %+v", file.Findings)
	}
	if len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 || !report.Blocked {
		t.Fatalf("an added stage is synchronized on no guess and blocks the pipeline, got %+v", report)
	}
}

// TestConflictsAFileThatStillDoesNotParseIsNeverAConflict: a file that has
// never parsed has no stages to compare, so changed bytes that still do not
// parse are the one parseFailed finding again and never a conflict.
func TestConflictsAFileThatStillDoesNotParseIsNeverAConflict(t *testing.T) {
	tree := newConflictTree(t, nil)
	tree.editSource(t, conflictBrokenSource)
	first := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))

	tree.editSource(t, "package main\n\nfunc main() { this is still not Go\n")
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	if file.State != ConflictFileStateParseFailed || len(file.Findings) != 1 || len(findingsOf(file, ConflictOutcomeParseFailed)) != 1 {
		t.Fatalf("want the one parseFailed finding, got %+v", file)
	}
	if file.Sha256 == nil || first.Sha256 == nil || *file.Sha256 == *first.Sha256 || !report.Blocked {
		t.Fatalf("want the new bytes' hash and a blocked pipeline, got %+v", report)
	}
}

// TestConflictsASourceOverTheSizeCapIsRefusedAndSoIsTheApply: a read failure
// other than a gone file is not a finding but the read's own kind, at the
// query and at the apply gate alike, so the gate refuses the apply on it
// rather than letting it through, and nothing is written.
func TestConflictsASourceOverTheSizeCapIsRefusedAndSoIsTheApply(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	revision := tree.stage(t, workcopy.Change{Path: "src/helper.go", Text: []byte("package main\n")})

	tree.editSource(t, "package main\n\n//"+strings.Repeat("x", catalog.MaxFileSize-16)+"\n")
	before := sourcetest.Snapshot(t, tree.root)
	conflictFailureOf(t, tree.query(t, conflictSourcePath), ConflictErrorKindTooLarge)
	conflictFailureOf(t, tree.apply(t, revision), ConflictErrorKindTooLarge)
	sameTree(t, tree.root, before)
}

// TestConflictsAResolveActsOnTheSourceTheLastTriggerRead: a resolution carries
// no hash, so it acts on the snapshot as the last trigger left it. A source
// changed after the report and before the resolve is not settled unseen: the
// next trigger reports it as a fresh conflict against the version resolved.
func TestConflictsAResolveActsOnTheSourceTheLastTriggerRead(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.editSource(t, strings.Replace(conflictSourceWith("orders.in"), "'!'", "'?'", 1))
	file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	found := findingsOf(file, ConflictOutcomeConflict)
	if len(found) != 1 || found[0].Reason != ConflictReasonUnreliableSource {
		t.Fatalf("want one conflict on the edited opaque helper, got %+v", file.Findings)
	}
	shown, _ := found[0].Source["sha256"].(string)

	// The source changes again with no trigger, and the user resolves what
	// they were shown.
	tree.editSource(t, strings.Replace(conflictSourceWith("orders.in"), "'!'", "'#'", 1))
	resolved := tree.resolve(t, blockIDOf(found[0]), ConflictChoiceKeepSource)
	if resolved.Status != http.StatusOK {
		t.Fatalf("the resolve answered %s", resolved)
	}

	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	again := findingsOf(oneFile(t, report), ConflictOutcomeConflict)
	if len(again) != 1 || blockIDOf(again[0]) != blockIDOf(found[0]) || !report.Blocked {
		t.Fatalf("want a fresh conflict on the same stage, got %+v", again)
	}
	if again[0].Graph["sha256"] != shown || again[0].Source["sha256"] == shown {
		t.Fatalf("want the graph at the version resolved and the source at the new one, got %+v", again[0])
	}
}

// TestConflictsKeepGraphOnAStageOnlyTheSourceHasIsRefused: the graph holds no
// version of an added stage, so keepGraph has nothing to keep; it would
// silence the finding while the graph never gains the block and let the apply
// through. It is refused, the conflict stands, and keepSource takes it.
func TestConflictsKeepGraphOnAStageOnlyTheSourceHasIsRefused(t *testing.T) {
	tree := newConflictTree(t, nil)
	tree.editSource(t, conflictNoStage)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	revision := tree.stage(t, workcopy.Change{Path: "src/helper.go", Text: []byte("package main\n")})
	tree.editSource(t, conflictOneStage)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	conflictFailureOf(t, tree.resolve(t, "kafkaSource-1", ConflictChoiceKeepGraph), ConflictErrorKindInvalid)
	file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	standing := false
	for _, finding := range findingsOf(file, ConflictOutcomeConflict) {
		standing = standing || blockIDOf(finding) == "kafkaSource-1"
	}
	if !standing {
		t.Fatalf("a refused keepGraph resolved the added stage after all: %+v", file.Findings)
	}
	before := sourcetest.Snapshot(t, tree.root)
	conflictFailureOf(t, tree.apply(t, revision), ConflictErrorKindConflict)
	sameTree(t, tree.root, before)

	if answer := tree.resolve(t, "kafkaSource-1", ConflictChoiceKeepSource); answer.Status != http.StatusOK {
		t.Fatalf("keepSource on an added stage answered %s", answer)
	}
}

// conflictBrokenPipeline is a pipeline.yaml that is there and fails the
// pipeline schema, so catalog.Open answers it as unreadable.
const conflictBrokenPipeline = "id: orders\nlanguage: nope\n"

// conflictUnreadableSentence is unreadable's one sentence, written out here
// because it has to be true for a pipeline.yaml that does not load as much as
// for a source file the agent may not read.
const conflictUnreadableSentence = "the agent cannot read the pipeline or its source file"

// TestConflictsAPipelineThatDoesNotOpenIsUnreadableAndBlocksTheApply: a
// pipeline.yaml that does not load is the catalog's unreadable, and that is
// what every conflict route answers for it — the query with and without a
// path, the resolve and the apply gate, which answers it in the ConflictError
// shape — never io, never a 500 and never an empty report. A gate that cannot
// judge must not wave an apply through, tracked files or not. With the valid
// pipeline.yaml back, the same calls answer as they did before.
func TestConflictsAPipelineThatDoesNotOpenIsUnreadableAndBlocksTheApply(t *testing.T) {
	for _, kase := range []struct {
		name  string
		track bool
	}{{"a tracked file", true}, {"nothing tracked", false}} {
		t.Run(kase.name, func(t *testing.T) {
			tree := newConflictTree(t, nil)
			if kase.track {
				reportOfAnswer(t, tree.query(t, conflictSourcePath))
			}
			revision := tree.stage(t, workcopy.Change{Path: "src/helper.go", Text: []byte("package main\n")})
			tree.write(t, "pipeline.yaml", conflictBrokenPipeline)
			before := sourcetest.Snapshot(t, tree.root)
			for name, answer := range map[string]response{
				"the query with no path": tree.query(t, ""),
				"the query with a path":  tree.query(t, conflictSourcePath),
				"the resolve":            tree.resolve(t, "kafkaSource-1", ConflictChoiceKeepSource),
				"the apply gate":         tree.apply(t, revision),
			} {
				if answer.Status >= http.StatusInternalServerError {
					t.Fatalf("%s answered %s", name, answer)
				}
				failure := conflictFailureOf(t, answer, ConflictErrorKindUnreadable)
				if failure.Message != conflictUnreadableSentence {
					t.Fatalf("%s answered the sentence %q, want %q", name, failure.Message, conflictUnreadableSentence)
				}
			}
			sameTree(t, tree.root, before)

			tree.write(t, "pipeline.yaml", goPipelineYAML)
			standing := reportOfAnswer(t, tree.query(t, ""))
			if standing.Blocked || len(standing.Files) != map[bool]int{true: 1, false: 0}[kase.track] {
				t.Fatalf("the restored pipeline's report is %+v", standing)
			}
			if file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath))); len(file.Findings) != 0 {
				t.Fatalf("the restored pipeline found %+v", file.Findings)
			}
			conflictFailureOf(t, tree.resolve(t, "kafkaSource-1", ConflictChoiceKeepSource), ConflictErrorKindNotFound)
			if answer := tree.apply(t, revision); answer.Status != http.StatusOK {
				t.Fatalf("the apply on the restored pipeline answered %s", answer)
			}
		})
	}
}

// TestConflictsTheApplyGateRefusesALocationAsTheApplyDoes: the gate opens the
// pipeline before workcopy.Apply runs, so it is the first to see a bad
// location, and it answers it exactly as the apply route answers it without
// the gate (#43's WorkcopyError shape and sentence, D-2). Each case stages a
// change at the pipeline and then breaks the location, so #43's own apply,
// which checks the staged revision before it looks at the location
// (workcopy.Apply), reaches the location too; the same request is then sent
// to the server with the conflicts service and to one without it over the
// same tree, and the two answers are byte-identical. The query and the resolve
// answer the same kind for the same location in their own words (D-1).
//
// A directory holding a NUL can never hold a staged copy, so without the gate
// #43 answers it changed (no copy at that revision); with the gate it is the
// location's own invalid, in the WorkcopyError shape. That one difference is
// pinned as such rather than hidden.
func TestConflictsTheApplyGateRefusesALocationAsTheApplyDoes(t *testing.T) {
	cases := []struct {
		name string
		// breakIt runs after the stage and answers the location sent.
		breakIt func(t *testing.T, tree *conflictTree) (root, directory string)
		kind    WorkcopyErrorKind
		reason  WorkcopyRootReason
		// ungated is what the apply without the gate answers when it is not
		// the same answer.
		ungated WorkcopyErrorKind
	}{
		{name: "a directory with a NUL", kind: WorkcopyErrorKindInvalid, ungated: WorkcopyErrorKindChanged,
			breakIt: func(_ *testing.T, tree *conflictTree) (string, string) { return tree.root, "ord\u0000ers" }},
		{name: "a root outside the roots", kind: WorkcopyErrorKindNotAuthorized,
			breakIt: func(t *testing.T, tree *conflictTree) (string, string) {
				if _, err := tree.options.Roots.Revoke(tree.root); err != nil {
					t.Fatal(err)
				}
				return tree.root, "orders"
			}},
		{name: "the root renamed away", kind: WorkcopyErrorKindRootUnavailable, reason: WorkcopyRootReasonNotFound,
			breakIt: func(t *testing.T, tree *conflictTree) (string, string) {
				if err := os.Rename(tree.root, tree.root+".moved"); err != nil {
					t.Fatal(err)
				}
				return tree.root, "orders"
			}},
		{name: "a directory that is no pipeline", kind: WorkcopyErrorKindNotFound,
			breakIt: func(t *testing.T, tree *conflictTree) (string, string) {
				if err := os.Remove(filepath.Join(tree.dir, "pipeline.yaml")); err != nil {
					t.Fatal(err)
				}
				return tree.root, "orders"
			}},
		{name: "an empty root", kind: WorkcopyErrorKindInvalid,
			breakIt: func(*testing.T, *conflictTree) (string, string) { return "", "orders" }},
	}
	for _, kase := range cases {
		t.Run(kase.name, func(t *testing.T) {
			tree := newConflictTree(t, nil)
			ungated := tree.options
			ungated.Conflicts = nil
			plain := startServer(t, ungated)
			reportOfAnswer(t, tree.query(t, conflictSourcePath))
			revision := tree.stage(t, workcopy.Change{Path: "src/helper.go", Text: []byte("package main\n")})
			root, directory := kase.breakIt(t, tree)
			send := func(server *testServer, path string, body map[string]any) response {
				want := server.allowed(path)
				want.method = http.MethodPost
				want.body = mustJSON(t, body)
				want.headers = http.Header{"Content-Type": {"application/json"}}
				return server.do(t, want)
			}
			apply := map[string]any{"root": root, "directory": directory, "revision": revision}

			gated := send(tree.server, "/api/workcopies/apply", apply)
			bare := send(plain, "/api/workcopies/apply", apply)
			failure := workcopyFailureOf(t, gated, kase.kind)
			if kase.reason != "" && (failure.Reason == nil || *failure.Reason != kase.reason) {
				t.Fatalf("want the root's reason %s, got %+v", kase.reason, failure)
			}
			if kase.ungated != "" {
				workcopyFailureOf(t, bare, kase.ungated)
			} else if gated.Status != bare.Status || gated.Body != bare.Body {
				t.Fatalf("the gate answers %s, the apply without it %s", gated, bare)
			}

			query := tree.server.do(t, tree.server.allowed("/api/pipelines/conflicts?"+url.Values{
				"root": {root}, "directory": {directory}}.Encode()))
			resolve := send(tree.server, "/api/pipelines/conflicts/resolve", map[string]any{"root": root, "directory": directory,
				"resolutions": []any{map[string]any{"path": conflictSourcePath, "blockId": "kafkaSource-1", "choice": "keepSource"}}})
			for name, answer := range map[string]response{"the query": query, "the resolve": resolve} {
				got := conflictFailureOf(t, answer, ConflictErrorKind(kase.kind))
				if kase.reason != "" && (got.Reason == nil || string(*got.Reason) != string(kase.reason)) {
					t.Fatalf("%s: want the root's reason %s, got %+v", name, kase.reason, got)
				}
			}
		})
	}
}

// conflictConsumers is a Go file with one recognized consumer per topic, in
// order, so a test can insert, delete or move a stage of one type.
func conflictConsumers(topics ...string) string {
	source := conflictImports
	for index, topic := range topics {
		source += fmt.Sprintf("\nfunc consume%d(ctx context.Context) {\n\tclient, _ := kgo.NewClient(kgo.ConsumeTopics(%q), kgo.ConsumerGroup(\"kpv\"))\n\tclient.PollFetches(ctx)\n}\n", index, topic)
	}
	return source
}

// TestConflictsAMovedStageIsNeverAutoUpdated: a block id is a type and an
// ordinal, so a stage inserted before another takes its id, and deleting one
// stage while adding another leaves the same ids on different stages. Either
// way an auto-update would take one stage's configuration from another, so
// both are conflicts. Two stages that each changed in place still update.
func TestConflictsAMovedStageIsNeverAutoUpdated(t *testing.T) {
	for _, kase := range []struct {
		name          string
		before, after []string
		moved         bool
	}{
		{"inserted before", []string{"a.in"}, []string{"x.in", "a.in"}, true},
		{"first deleted", []string{"a.in", "b.in"}, []string{"b.in"}, true},
		{"one deleted and one added", []string{"a.in", "b.in"}, []string{"b.in", "c.in"}, true},
		{"swapped", []string{"a.in", "b.in"}, []string{"b.in", "a.in"}, true},
		{"both edited in place", []string{"a.in", "b.in"}, []string{"x.in", "y.in"}, false},
		{"one edited to match the other", []string{"a.in", "b.in"}, []string{"b.in", "b.in"}, false},
	} {
		t.Run(kase.name, func(t *testing.T) {
			tree := newConflictTree(t, nil)
			tree.editSource(t, conflictConsumers(kase.before...))
			reportOfAnswer(t, tree.query(t, conflictSourcePath))
			tree.editSource(t, conflictConsumers(kase.after...))
			report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
			file := oneFile(t, report)
			updated := len(findingsOf(file, ConflictOutcomeAutoUpdated))
			if kase.moved && (updated != 0 || !report.Blocked) {
				t.Fatalf("a moved stage must be a conflict and never an auto-update: %+v", file.Findings)
			}
			if !kase.moved && (updated == 0 || report.Blocked) {
				t.Fatalf("a stage edited in place must auto-update: %+v", file.Findings)
			}
		})
	}
}

// conflictReasons is each block id's conflict reasons in a file, so a test
// can hold them to staying the same from one trigger to the next.
func conflictReasons(file ConflictFile) map[string][]ConflictReason {
	out := map[string][]ConflictReason{}
	for _, finding := range findingsOf(file, ConflictOutcomeConflict) {
		out[blockIDOf(finding)] = append(out[blockIDOf(finding)], finding.Reason)
	}
	return out
}

// resolveEvery resolves every conflict the file holds with one choice.
func (tree *conflictTree) resolveEvery(t *testing.T, file ConflictFile, choice ConflictChoice) {
	t.Helper()
	if len(findingsOf(file, ConflictOutcomeConflict)) == 0 {
		t.Fatalf("there was no conflict to resolve, so this test asserts nothing: %+v", file.Findings)
	}
	for _, finding := range findingsOf(file, ConflictOutcomeConflict) {
		if answer := tree.resolve(t, blockIDOf(finding), choice); answer.Status != http.StatusOK {
			t.Fatalf("the resolve of %s answered %s", blockIDOf(finding), answer)
		}
	}
}

// TestConflictsAnUnmatchedStageStaysAConflictAtEveryTrigger: a stage that
// moved is a conflict until it is resolved or its two sides read the same
// again. The first query stores the source it read, so the next one no
// longer sees the move from that reading alone; the stage keeps its
// unmatched mark instead, every later trigger reports it with the same
// reason, and the apply stays blocked. Only a resolution lets it through.
func TestConflictsAnUnmatchedStageStaysAConflictAtEveryTrigger(t *testing.T) {
	for _, kase := range []struct {
		name          string
		before, after []string
	}{
		{"inserted before", []string{"a.in"}, []string{"x.in", "a.in"}},
		{"first deleted", []string{"a.in", "b.in"}, []string{"b.in"}},
		{"one deleted and one added", []string{"a.in", "b.in"}, []string{"b.in", "c.in"}},
		{"swapped", []string{"a.in", "b.in"}, []string{"b.in", "a.in"}},
	} {
		t.Run(kase.name, func(t *testing.T) {
			tree := newConflictTree(t, nil)
			tree.editSource(t, conflictConsumers(kase.before...))
			reportOfAnswer(t, tree.query(t, conflictSourcePath))
			revision := tree.stage(t, workcopy.Change{Path: "src/extra.go", Text: []byte("package main\n")})
			tree.editSource(t, conflictConsumers(kase.after...))

			var first map[string][]ConflictReason
			var file ConflictFile
			for trigger := 1; trigger <= 3; trigger++ {
				report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
				file = oneFile(t, report)
				if !report.Blocked || len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 {
					t.Fatalf("query %d: a moved stage must stay a conflict and never auto-update: %+v", trigger, file.Findings)
				}
				reasons := conflictReasons(file)
				if trigger == 1 {
					first = reasons
					continue
				}
				if fmt.Sprint(reasons) != fmt.Sprint(first) {
					t.Fatalf("query %d changed the reasons from %v to %v", trigger, first, reasons)
				}
			}

			before := sourcetest.Snapshot(t, tree.root)
			conflictFailureOf(t, tree.apply(t, revision), ConflictErrorKindConflict)
			sameTree(t, tree.root, before)

			tree.resolveEvery(t, file, ConflictChoiceKeepSource)
			if report := reportOfAnswer(t, tree.query(t, conflictSourcePath)); report.Blocked {
				t.Fatalf("a resolved pipeline is still blocked: %+v", report.Files)
			}
			if answer := tree.apply(t, revision); answer.Status != http.StatusOK {
				t.Fatalf("the apply answered %s", answer)
			}
		})
	}

	t.Run("one of two swapped stages resolved", func(t *testing.T) {
		tree := newConflictTree(t, nil)
		tree.editSource(t, conflictConsumers("a.in", "b.in"))
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		tree.editSource(t, conflictConsumers("b.in", "a.in"))
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		if answer := tree.resolve(t, "kafkaSource-1", ConflictChoiceKeepSource); answer.Status != http.StatusOK {
			t.Fatalf("the resolve answered %s", answer)
		}
		report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
		reasons := conflictReasons(oneFile(t, report))
		if !report.Blocked || len(reasons) != 1 || fmt.Sprint(reasons["kafkaSource-2"]) != "[unmatched]" {
			t.Fatalf("want the other swapped stage still an unmatched conflict, got %v", reasons)
		}
	})
}

// TestConflictsTheSnapshotIsSessionStateRebuiltFromDisk: a snapshot lives in
// this process only. Forget drops a pipeline's, so a check finds nothing
// tracked and the next derivation rebuilds the snapshot from the file as it
// now reads, with no finding for an edit made before it; a second store over
// the same catalog, which is what an agent restart is, starts empty too.
func TestConflictsTheSnapshotIsSessionStateRebuiltFromDisk(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	tree.editSource(t, conflictSourceWith("orders.changed"))

	tree.store.Forget(tree.location)
	if forgotten := reportOfAnswer(t, tree.query(t, "")); len(forgotten.Files) != 0 || forgotten.Blocked {
		t.Fatalf("a forgotten pipeline lists no file, got %+v", forgotten)
	}
	rebuilt := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	if rebuilt.State != ConflictFileStateParsed || len(rebuilt.Findings) != 0 {
		t.Fatalf("the rebuilt snapshot finds nothing by definition, got %+v", rebuilt)
	}
	// The new baseline is the file as it read at the rebuild, not as it
	// read before Forget: changing it back is an edit from orders.changed.
	tree.editSource(t, conflictSourceWith("orders.in"))
	updated := findingsOf(oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath))), ConflictOutcomeAutoUpdated)
	if len(updated) != 1 || updated[0].Graph["topic"] != "orders.changed" || updated[0].Source["topic"] != "orders.in" {
		t.Fatalf("want the rebuilt baseline orders.changed, got %+v", updated)
	}

	restarted, err := conflicts.New(tree.options.Pipelines,
		[]conflicts.LanguageParser{{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})}}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	options := tree.options
	options.Conflicts = restarted
	server := startServer(t, options)
	answer := server.do(t, server.allowed("/api/pipelines/conflicts?root="+tree.root+"&directory=orders"))
	if fresh := reportOfAnswer(t, answer); len(fresh.Files) != 0 || fresh.Blocked {
		t.Fatalf("a second store over the same catalog starts empty, got %+v", fresh)
	}
}

// TestConflictsTheCheckReparsesEveryTrackedFile: a query without a path is
// the check every tracked file goes through, not only the first, so an edit
// to the second file in path order is found there, and the file nobody
// edited reports nothing.
func TestConflictsTheCheckReparsesEveryTrackedFile(t *testing.T) {
	tree := newConflictTree(t, nil)
	tree.write(t, "src/a.go", conflictConsumers("a.in"))
	reportOfAnswer(t, tree.query(t, "src/a.go"))
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.editSource(t, conflictSourceWith("orders.changed"))
	report := reportOfAnswer(t, tree.query(t, ""))
	if len(report.Files) != 2 || report.Files[0].Path != "src/a.go" || report.Files[1].Path != conflictSourcePath {
		t.Fatalf("want src/a.go then src/main.go, got %+v", report.Files)
	}
	if len(report.Files[0].Findings) != 0 {
		t.Fatalf("the file nobody edited reports nothing, got %+v", report.Files[0].Findings)
	}
	updated := findingsOf(report.Files[1], ConflictOutcomeAutoUpdated)
	if len(updated) != 1 || updated[0].Source["topic"] != "orders.changed" {
		t.Fatalf("the check reparsed the edited file, want its auto-update, got %+v", report.Files[1].Findings)
	}
}

// TestConflictsAnUpdateSeenByTheApplyIsReportedAtTheNextQuery: the apply's
// pre-check compares but takes no update, because nobody is shown what it
// found when the apply goes through. The next query reports the update once,
// takes it, and the one after has nothing left to report.
func TestConflictsAnUpdateSeenByTheApplyIsReportedAtTheNextQuery(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	revision := tree.stage(t, workcopy.Change{Path: "src/extra.go", Text: []byte("package main\n")})
	tree.editSource(t, conflictSourceWith("orders.changed"))
	if answer := tree.apply(t, revision); answer.Status != http.StatusOK {
		t.Fatalf("the apply answered %s", answer)
	}

	file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	updated := findingsOf(file, ConflictOutcomeAutoUpdated)
	if len(updated) != 1 || updated[0].Graph["topic"] != "orders.in" || updated[0].Source["topic"] != "orders.changed" {
		t.Fatalf("the query after the apply reports the update once, got %+v", file.Findings)
	}
	if file := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath))); len(file.Findings) != 0 {
		t.Fatalf("the update was taken at the query that reported it, got %+v", file.Findings)
	}
}

// TestConflictsACheckStoppedByAnErrorLosesNoUpdate: a check that stops at a
// file it may not read answers the error and takes no update from the files
// it compared before it, so the next check that runs through reports them.
func TestConflictsACheckStoppedByAnErrorLosesNoUpdate(t *testing.T) {
	tree := newConflictTree(t, nil)
	tree.write(t, "src/a.go", conflictConsumers("a.in"))
	reportOfAnswer(t, tree.query(t, "src/a.go"))
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.write(t, "src/a.go", conflictConsumers("a.changed"))
	main := filepath.Join(tree.dir, filepath.FromSlash(conflictSourcePath))
	if err := os.Remove(main); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(tree.dir, "src", "a.go"), main); err != nil {
		t.Fatal(err)
	}
	conflictFailureOf(t, tree.query(t, ""), ConflictErrorKindLink)

	if err := os.Remove(main); err != nil {
		t.Fatal(err)
	}
	tree.editSource(t, conflictSourceWith("orders.in"))
	report := reportOfAnswer(t, tree.query(t, ""))
	if len(report.Files) != 2 || report.Files[0].Path != "src/a.go" {
		t.Fatalf("want src/a.go then src/main.go, got %+v", report.Files)
	}
	updated := findingsOf(report.Files[0], ConflictOutcomeAutoUpdated)
	if len(updated) != 1 || updated[0].Graph["topic"] != "a.in" || updated[0].Source["topic"] != "a.changed" {
		t.Fatalf("the update the stopped check compared is reported now, got %+v", report.Files[0].Findings)
	}
}

// TestConflictsASwapBackAfterThePrecheckIsAConflict: after the apply's
// pre-check the graph and the last read source differ, because the pre-check
// took no update. Stages that then read what another stage's graph holds
// moved, even when they share nothing with the source the pre-check read, and
// the file fails closed.
func TestConflictsASwapBackAfterThePrecheckIsAConflict(t *testing.T) {
	tree := newConflictTree(t, nil)
	tree.editSource(t, conflictConsumers("a.in", "b.in"))
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	revision := tree.stage(t, workcopy.Change{Path: "src/extra.go", Text: []byte("package main\n")})
	tree.editSource(t, conflictConsumers("x.in", "y.in"))
	if answer := tree.apply(t, revision); answer.Status != http.StatusOK {
		t.Fatalf("the apply answered %s", answer)
	}

	tree.editSource(t, conflictConsumers("b.in", "a.in"))
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	if !report.Blocked || len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 {
		t.Fatalf("stages swapped against the graph must be conflicts, got %+v", file.Findings)
	}
}

// savePipeline opens the pipeline and saves it back with one filter step
// added, as an edit in the graph would, through the pipeline routes.
func (tree *conflictTree) savePipeline(t *testing.T) response {
	t.Helper()
	document := documentFrom(t, tree.server.do(t, tree.server.allowed(openPath(url.Values{"root": {tree.root}, "directory": {"orders"}}))))
	want := tree.server.allowed("/api/pipelines")
	want.method = http.MethodPut
	want.body = saveBody(t, document, document.Sha256, aFilterStep)
	want.headers = http.Header{"Content-Type": {"application/json"}}
	return tree.server.do(t, want)
}

// writeSourceRoute writes the tracked source through PUT
// /api/pipelines/source, the way the user repairs a file from the tool.
func (tree *conflictTree) writeSourceRoute(t *testing.T, text string) response {
	t.Helper()
	current, err := os.ReadFile(filepath.Join(tree.dir, filepath.FromSlash(conflictSourcePath)))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(current)
	body, err := json.Marshal(map[string]any{
		"root": tree.root, "directory": "orders", "path": conflictSourcePath, "text": text,
		"expectedSha256": hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := tree.server.allowed("/api/pipelines/source")
	want.method = http.MethodPut
	want.body = string(body)
	want.headers = http.Header{"Content-Type": {"application/json"}}
	return tree.server.do(t, want)
}

// TestConflictsAFileThatDoesNotParseBlocksTheSaveAndNotTheRepair: while a
// tracked source does not parse the graph is its last good state, so a save
// of the graph is refused with the report and pipeline.yaml keeps its bytes.
// The source write stays open, because it is how the file is repaired, and
// once it parses the save goes through. A standing conflict does not block a
// save, and neither does a parser that could not run at all, which says
// nothing about the file.
func TestConflictsAFileThatDoesNotParseBlocksTheSaveAndNotTheRepair(t *testing.T) {
	t.Run("a file that does not parse", func(t *testing.T) {
		tree := newConflictTree(t, nil)
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		tree.editSource(t, conflictSourceWith("orders.in")+"\nfunc broken( {\n")

		yaml := filepath.Join(tree.dir, "pipeline.yaml")
		before, err := os.ReadFile(yaml)
		if err != nil {
			t.Fatal(err)
		}
		failure := conflictFailureOf(t, tree.savePipeline(t), ConflictErrorKindConflict)
		if failure.Report == nil || oneFile(t, *failure.Report).State != ConflictFileStateParseFailed {
			t.Fatalf("want the report with the file that does not parse, got %+v", failure.Report)
		}
		if after, err := os.ReadFile(yaml); err != nil || string(after) != string(before) {
			t.Fatalf("a refused save wrote pipeline.yaml: %v", err)
		}

		if answer := tree.writeSourceRoute(t, conflictSourceWith("orders.in")); answer.Status != http.StatusOK {
			t.Fatalf("the repair through the source route answered %s", answer)
		}
		savedFrom(t, tree.savePipeline(t))
	})

	t.Run("a standing conflict", func(t *testing.T) {
		tree := newConflictTree(t, nil)
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		tree.editSource(t, conflictSourceWith("ordrés.in"))
		if report := reportOfAnswer(t, tree.query(t, conflictSourcePath)); !report.Blocked {
			t.Fatalf("want a standing conflict, got %+v", report.Files)
		}
		savedFrom(t, tree.savePipeline(t))
	})

	t.Run("a parser that cannot run", func(t *testing.T) {
		tree := newConflictTree(t, []conflicts.LanguageParser{{Language: pipeline.LanguageGo, Parser: parser.InProcess(
			func(context.Context, []byte) ([]byte, error) { return nil, errors.New("the stub harness failed") },
			parser.Options{},
		)}})
		report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
		if file := oneFile(t, report); file.State != ConflictFileStateParseFailed {
			t.Fatalf("want the harness failure as a parse failure, got %+v", file)
		}
		savedFrom(t, tree.savePipeline(t))
	})
}

// TestConflictsAnUnreadableTrackedFileDoesNotOpenTheSaveGate: the save's
// pre-check visits every tracked file, so a file it cannot read, which
// answers a fault, never hides another that does not parse, whichever sorts
// first. A file that cannot be read blocks nothing by itself, and a file that
// did not parse and is now a link no longer blocks either, because what the
// parser refused is not what is on disk. The apply gate still answers the
// file it cannot read.
func TestConflictsAnUnreadableTrackedFileDoesNotOpenTheSaveGate(t *testing.T) {
	const otherPath = "src/a.go"
	broken := "\nfunc broken( {\n"
	// track answers a tree with src/a.go and src/main.go tracked through the
	// query route while both are good, and a good src/target.go, tracked by
	// nothing, for a link to point at.
	track := func(t *testing.T) *conflictTree {
		t.Helper()
		tree := newConflictTree(t, nil)
		tree.write(t, otherPath, conflictConsumers("a.in"))
		tree.write(t, "src/target.go", conflictConsumers("target.in"))
		reportOfAnswer(t, tree.query(t, otherPath))
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		return tree
	}
	link := func(t *testing.T, tree *conflictTree, path string) {
		t.Helper()
		at := filepath.Join(tree.dir, filepath.FromSlash(path))
		if err := os.Remove(at); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(tree.dir, "src", "target.go"), at); err != nil {
			t.Fatal(err)
		}
	}
	// refused asserts the save answers conflict with the report naming path
	// as parseFailed, and that pipeline.yaml keeps its bytes.
	refused := func(t *testing.T, tree *conflictTree, path string) {
		t.Helper()
		yaml := filepath.Join(tree.dir, "pipeline.yaml")
		before, err := os.ReadFile(yaml)
		if err != nil {
			t.Fatal(err)
		}
		failure := conflictFailureOf(t, tree.savePipeline(t), ConflictErrorKindConflict)
		if failure.Report == nil {
			t.Fatal("the refused save carries no report")
		}
		found := false
		for _, file := range failure.Report.Files {
			if string(file.Path) == path && file.State == ConflictFileStateParseFailed {
				found = true
			}
		}
		if !found {
			t.Fatalf("want %s as parseFailed in the report, got %+v", path, failure.Report.Files)
		}
		if after, err := os.ReadFile(yaml); err != nil || string(after) != string(before) {
			t.Fatalf("a refused save wrote pipeline.yaml: %v", err)
		}
	}

	t.Run("the unreadable file sorts last", func(t *testing.T) {
		tree := track(t)
		tree.write(t, otherPath, conflictConsumers("a.in")+broken)
		link(t, tree, conflictSourcePath)
		refused(t, tree, otherPath)
	})

	t.Run("the unreadable file sorts first", func(t *testing.T) {
		tree := track(t)
		link(t, tree, otherPath)
		tree.editSource(t, conflictSourceWith("orders.in")+broken)
		refused(t, tree, conflictSourcePath)
	})

	t.Run("the repair opens the save", func(t *testing.T) {
		tree := track(t)
		link(t, tree, otherPath)
		tree.editSource(t, conflictSourceWith("orders.in")+broken)
		refused(t, tree, conflictSourcePath)

		if answer := tree.writeSourceRoute(t, conflictSourceWith("orders.in")); answer.Status != http.StatusOK {
			t.Fatalf("the repair through the source route answered %s", answer)
		}
		savedFrom(t, tree.savePipeline(t))
	})

	t.Run("an unreadable file alone", func(t *testing.T) {
		tree := track(t)
		link(t, tree, otherPath)
		savedFrom(t, tree.savePipeline(t))
	})

	t.Run("a file that did not parse becomes a link", func(t *testing.T) {
		tree := track(t)
		tree.write(t, otherPath, conflictConsumers("a.in")+broken)
		refused(t, tree, otherPath)

		link(t, tree, otherPath)
		savedFrom(t, tree.savePipeline(t))
	})

	t.Run("the apply still answers the unreadable file", func(t *testing.T) {
		tree := track(t)
		revision := tree.stage(t, workcopy.Change{Path: "src/extra.go", Text: []byte("package main\n")})
		tree.write(t, otherPath, conflictConsumers("a.in")+broken)
		link(t, tree, conflictSourcePath)

		before := sourcetest.Snapshot(t, tree.root)
		conflictFailureOf(t, tree.apply(t, revision), ConflictErrorKindLink)
		sameTree(t, tree.root, before)
	})
}

// TestConflictsAnOpaqueStageThatBecomesTypedIsNeverAutoUpdated is the other
// direction of TestAStageThatBecomesOpaqueIsAConflictWithBothVersions: a stage
// the graph only holds as opaque code becomes a typed block, which takes a new
// id and renumbers the opaque blocks after it. Nothing of that is a reliable
// match on both sides, so nothing is auto-updated and every difference is a
// conflict.
func TestConflictsAnOpaqueStageThatBecomesTypedIsNeverAutoUpdated(t *testing.T) {
	tree := newConflictTree(t, nil)
	tree.editSource(t, conflictSourceWith("ordrés.in"))
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.editSource(t, conflictSourceWith("orders.in"))
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	if len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 || !report.Blocked {
		t.Fatalf("an opaque stage that becomes typed is never auto-updated, got %+v", file.Findings)
	}
	byID := map[string]ConflictFinding{}
	for _, finding := range findingsOf(file, ConflictOutcomeConflict) {
		byID[blockIDOf(finding)] = finding
	}
	want := map[string]ConflictReason{
		"kafkaSource-1":     ConflictReasonUnmatched,
		"unsupportedCode-2": ConflictReasonUnreliableSource,
		"unsupportedCode-3": ConflictReasonUnreliableSource,
		"unsupportedCode-4": ConflictReasonUnmatched,
	}
	if len(byID) != len(want) {
		t.Fatalf("want conflicts for %v, got %+v", want, file.Findings)
	}
	for id, reason := range want {
		if finding, ok := byID[id]; !ok || finding.Reason != reason {
			t.Errorf("want %s %s, got %+v", id, reason, byID[id])
		}
	}
	if typed := byID["kafkaSource-1"]; typed.Graph != nil || typed.Source["topic"] != "orders.in" {
		t.Fatalf("the typed stage carries a source side only, got %+v", typed)
	}
}

// TestConflictsConcurrentTriggersAreSerialized: the store holds one mutex for
// the whole of each trigger, so queries, checks and resolves on one pipeline
// arriving at once never see a half-updated snapshot. Every query and check
// answers 200, every conflict is resolved exactly once, and a resolve that
// came second is notFound because the first already took it. It runs under
// -race; TestTheConcurrentWriterRaceConflictsAndAppliesNothing is the
// sequential race the issue names and stays as it is.
func TestConflictsConcurrentTriggersAreSerialized(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	tree.editSource(t, conflictSourceWith("ordrés.in"))
	ids := []string{}
	for _, finding := range findingsOf(oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath))), ConflictOutcomeConflict) {
		ids = append(ids, blockIDOf(finding))
	}
	if len(ids) == 0 {
		t.Fatal("there was no conflict to resolve, so this test asserts nothing")
	}

	const rounds = 4
	var group sync.WaitGroup
	var mutex sync.Mutex
	resolvedOnce := map[string]int{}
	unexpected := []string{}
	note := func(what string, answer response) {
		mutex.Lock()
		defer mutex.Unlock()
		unexpected = append(unexpected, what+": "+answer.String())
	}
	for round := 0; round < rounds; round++ {
		group.Add(2)
		go func() {
			defer group.Done()
			if answer := tree.query(t, conflictSourcePath); answer.Status != http.StatusOK {
				note("query", answer)
			}
		}()
		go func() {
			defer group.Done()
			if answer := tree.query(t, ""); answer.Status != http.StatusOK {
				note("check", answer)
			}
		}()
		for _, id := range ids {
			group.Add(1)
			go func() {
				defer group.Done()
				answer := tree.resolve(t, id, ConflictChoiceKeepSource)
				switch answer.Status {
				case http.StatusOK:
					mutex.Lock()
					resolvedOnce[id]++
					mutex.Unlock()
				case http.StatusNotFound:
				default:
					note("resolve "+id, answer)
				}
			}()
		}
	}
	group.Wait()
	if len(unexpected) != 0 {
		t.Fatalf("want only 200s and, for a repeated resolve, 404s; got %v", unexpected)
	}
	for _, id := range ids {
		if resolvedOnce[id] != 1 {
			t.Errorf("%s was resolved %d times, want exactly once", id, resolvedOnce[id])
		}
	}
	if settled := reportOfAnswer(t, tree.query(t, "")); settled.Blocked {
		t.Fatalf("every conflict was resolved, so nothing blocks: %+v", settled)
	}
}

// TestConflictsFileLevelDriftStaysItsOwnKindAfterResolution: the conflict
// gate is a stage-level compare and #43's drift check is a file-level one.
// With every stage conflict resolved the gate passes, and an external edit to
// a staged file is still #43's drift, in #43's shape, naming the file; nothing
// is applied.
func TestConflictsFileLevelDriftStaysItsOwnKindAfterResolution(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	revision := tree.stage(t, workcopy.Change{Path: conflictSourcePath, Text: []byte(conflictSourceWith("orders.staged"))})
	tree.editSource(t, conflictSourceWith("ordrés.external"))

	found := findingsOf(oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath))), ConflictOutcomeConflict)
	if len(found) == 0 {
		t.Fatal("there was no conflict to resolve, so this test asserts nothing")
	}
	for _, finding := range found {
		if answer := tree.resolve(t, blockIDOf(finding), ConflictChoiceKeepSource); answer.Status != http.StatusOK {
			t.Fatalf("the resolve answered %s", answer)
		}
	}
	if reportOfAnswer(t, tree.query(t, "")).Blocked {
		t.Fatal("a resolved pipeline is no longer blocked")
	}

	before := sourcetest.Snapshot(t, tree.root)
	failure := workcopyFailureOf(t, tree.apply(t, revision), WorkcopyErrorKindDrift)
	if len(failure.Drift) != 1 || string(failure.Drift[0].Path) != conflictSourcePath || failure.Drift[0].Now != WorkcopyStateChanged {
		t.Fatalf("want drift naming src/main.go as changed, got %+v", failure.Drift)
	}
	sameTree(t, tree.root, before)
}

// TestConflictsNothingOnTheResolvePathWritesToTheProject: a resolve records a
// choice in session state and writes nothing, whichever choice it is, and
// the project is snapshotted byte for byte around each one. Only the apply
// writes, and then only the staged file: the opaque helper's text is intact.
func TestConflictsNothingOnTheResolvePathWritesToTheProject(t *testing.T) {
	for _, choice := range []ConflictChoice{ConflictChoiceKeepGraph, ConflictChoiceKeepSource} {
		t.Run(string(choice), func(t *testing.T) {
			tree := newConflictTree(t, nil)
			reportOfAnswer(t, tree.query(t, conflictSourcePath))
			revision := tree.stage(t, workcopy.Change{Path: "src/extra.go", Text: []byte("package main\n")})
			tree.editSource(t, conflictSourceWith("ordrés.in"))
			found := findingsOf(oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath))), ConflictOutcomeConflict)
			if len(found) == 0 {
				t.Fatal("there was no conflict to resolve, so this test asserts nothing")
			}

			before := sourcetest.Snapshot(t, tree.root)
			for _, finding := range found {
				// keepGraph has nothing to keep for a stage only the source
				// has, so that one stage takes the source in either case.
				use := choice
				if finding.Graph == nil {
					use = ConflictChoiceKeepSource
				}
				if answer := tree.resolve(t, blockIDOf(finding), use); answer.Status != http.StatusOK {
					t.Fatalf("the resolve answered %s", answer)
				}
				sameTree(t, tree.root, before)
			}

			if answer := tree.apply(t, revision); answer.Status != http.StatusOK {
				t.Fatalf("the apply answered %s", answer)
			}
			after := sourcetest.Snapshot(t, tree.root)
			staged := filepath.Join("orders", "src", "extra.go")
			if _, ok := after[staged]; !ok {
				t.Fatalf("the staged file was not applied: %v", after)
			}
			delete(after, staged)
			if !maps.Equal(after, before) {
				t.Fatal("the apply wrote more than the staged file")
			}
			onDisk, err := os.ReadFile(filepath.Join(tree.dir, filepath.FromSlash(conflictSourcePath)))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(onDisk), conflictHelper) {
				t.Fatal("the opaque helper's text is no longer byte for byte what it was")
			}
		})
	}
}

// TestConflictsReportsAndLogsCarryNoFileBytes: an opaque stage's version is
// the hash of its text, never the text, and neither the store nor the routes
// log a byte of a file. A marker inside an opaque function is in no answer —
// the query, the resolve or the apply gate's — and in no log line.
//
// A syntax error is answered as what the Go parser expected and the line, with
// none of the file's text: not the token it stopped at, not a raw string over
// several lines, and nothing in the logs.
func TestConflictsReportsAndLogsCarryNoFileBytes(t *testing.T) {
	// withLoggedStore swaps the tree's store for one whose log is captured,
	// served by a new server; the routes then log to tree.server.logs.
	withLoggedStore := func(t *testing.T) (*conflictTree, *sourcetest.LockedBuffer) {
		tree := newConflictTree(t, nil)
		logs := &sourcetest.LockedBuffer{}
		store, err := conflicts.New(tree.options.Pipelines,
			[]conflicts.LanguageParser{{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})}},
			slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		if err != nil {
			t.Fatal(err)
		}
		tree.store, tree.options.Conflicts = store, store
		tree.server = startServer(t, tree.options)
		return tree, logs
	}
	noneOf := func(t *testing.T, where, text string, markers ...string) {
		t.Helper()
		for _, marker := range markers {
			if strings.Contains(text, marker) {
				t.Fatalf("%s carries %s: %s", where, marker, text)
			}
		}
	}
	withHelperLine := func(source, line string) string {
		return strings.Replace(source, "\treturn append(value, '!')\n", "\t// "+line+"\n\treturn append(value, '!')\n", 1)
	}

	t.Run("an opaque function", func(t *testing.T) {
		tree, logs := withLoggedStore(t)
		tree.editSource(t, withHelperLine(conflictSourceWith("orders.in"), "MARKERa1b one opaque line"))
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		revision := tree.stage(t, workcopy.Change{Path: "src/extra.go", Text: []byte("package main\n")})
		tree.editSource(t, withHelperLine(conflictSourceWith("orders.in"), "MARKERq7z another opaque line"))

		query := tree.query(t, conflictSourcePath)
		found := findingsOf(oneFile(t, reportOfAnswer(t, query)), ConflictOutcomeConflict)
		if len(found) != 1 || found[0].Reason != ConflictReasonUnreliableSource {
			t.Fatalf("want one conflict on the edited opaque helper, got %+v", found)
		}
		gate := tree.apply(t, revision)
		conflictFailureOf(t, gate, ConflictErrorKindConflict)
		check := tree.query(t, "")
		resolve := tree.resolve(t, blockIDOf(found[0]), ConflictChoiceKeepSource)
		if resolve.Status != http.StatusOK {
			t.Fatalf("the resolve answered %s", resolve)
		}
		markers := []string{"MARKERa1b", "MARKERq7z", "opaque line", "append(value"}
		for name, answer := range map[string]response{"the query": query, "the check": check, "the apply gate": gate, "the resolve": resolve} {
			noneOf(t, name, answer.Body, markers...)
		}
		noneOf(t, "the store's log", logs.String(), markers...)
		noneOf(t, "the routes' log", tree.server.logs.String(), markers...)
	})

	t.Run("a syntax error", func(t *testing.T) {
		tree, logs := withLoggedStore(t)
		reportOfAnswer(t, tree.query(t, conflictSourcePath))
		revision := tree.stage(t, workcopy.Change{Path: "src/extra.go", Text: []byte("package main\n")})
		tree.editSource(t, "`MARKERq7z\nSURROUNDq7z`\n"+withHelperLine(conflictSourceWith("orders.in"), "OPAQUEq7z"))

		query := tree.query(t, conflictSourcePath)
		file := oneFile(t, reportOfAnswer(t, query))
		if file.State != ConflictFileStateParseFailed {
			t.Fatalf("want a parseFailed file, got %+v", file)
		}
		const want = "expected 'package' (line 1)"
		if len(file.Messages) != 1 || file.Messages[0] != want {
			t.Fatalf("want the parser's one message %q, got %q", want, file.Messages)
		}
		gate := tree.apply(t, revision)
		conflictFailureOf(t, gate, ConflictErrorKindConflict)
		check := tree.query(t, "")
		markers := []string{"MARKERq7z", "SURROUNDq7z", "OPAQUEq7z", "append(value"}
		for name, answer := range map[string]response{"the query": query, "the check": check, "the apply gate": gate} {
			noneOf(t, name, answer.Body, markers...)
		}
		noneOf(t, "the store's log", logs.String(), markers...)
		noneOf(t, "the routes' log", tree.server.logs.String(), markers...)
	})
}

// TestConflictsAGoPipelineIsParsedInProcess: the Go parser runs in this
// process, so a Go pipeline needs no program on PATH. With PATH empty every
// route answers 200 from a real parse and none answers unavailable.
func TestConflictsAGoPipelineIsParsedInProcess(t *testing.T) {
	tree := newConflictTree(t, nil)
	t.Setenv("PATH", "")

	established := oneFile(t, reportOfAnswer(t, tree.query(t, conflictSourcePath)))
	if established.State != ConflictFileStateParsed {
		t.Fatalf("want a parsed file, got %+v", established)
	}
	tree.editSource(t, conflictSourceWith("ordrés.in"))
	report := reportOfAnswer(t, tree.query(t, ""))
	found := findingsOf(oneFile(t, report), ConflictOutcomeConflict)
	if len(found) == 0 || !report.Blocked {
		t.Fatalf("the check reparsed the edit, want conflicts, got %+v", report)
	}
	for _, finding := range found {
		if answer := tree.resolve(t, blockIDOf(finding), ConflictChoiceKeepSource); answer.Status != http.StatusOK {
			t.Fatalf("the resolve answered %s", answer)
		}
	}
	if settled := reportOfAnswer(t, tree.query(t, conflictSourcePath)); settled.Blocked {
		t.Fatalf("a resolved pipeline is not blocked, got %+v", settled)
	}
}
