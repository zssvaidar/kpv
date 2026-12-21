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
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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
	server          *testServer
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
	tree.copies = copies
	tree.location = catalog.Location{Root: tree.root, Directory: "orders"}
	tree.server = startServer(t, Options{
		Browser: browser, Roots: roots, Pipelines: pipelines, Workcopies: copies, Conflicts: store,
	})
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
// ordinal, so an inserted stage renumbers it. Matching by id would then be a
// guessed match, so nothing is auto-updated and every differing stage is a
// conflict carrying both versions.
func TestAnInsertionThatShiftsTheOrdinalsFailsClosed(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))

	tree.editSource(t, strings.Replace(conflictSourceWith("orders.in"),
		"func main() {", "func other() {\n\tkgo.NewClient(kgo.ConsumeTopics(\"orders.other\"), kgo.ConsumerGroup(\"kpv\"))\n}\n\nfunc main() {", 1))
	report := reportOfAnswer(t, tree.query(t, conflictSourcePath))
	file := oneFile(t, report)
	if len(findingsOf(file, ConflictOutcomeAutoUpdated)) != 0 {
		t.Fatalf("a shifted ordinal must never auto-update: %+v", file.Findings)
	}
	found := findingsOf(file, ConflictOutcomeConflict)
	if len(found) == 0 {
		t.Fatalf("want conflicts for the shifted stages, got %+v", file.Findings)
	}
	for _, finding := range found {
		if finding.Reason != ConflictReasonUnmatched && finding.Reason != ConflictReasonUnreliableSource &&
			finding.Reason != ConflictReasonUnreliableGraph {
			t.Errorf("a shifted stage is unmatched or unreliable, got %s", finding.Reason)
		}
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

	tree.editSource(t, "package main\n\nfunc main() { this is not Go\n")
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
	for _, finding := range found {
		if answer := tree.resolve(t, blockIDOf(finding), ConflictChoiceKeepGraph); answer.Status != http.StatusOK {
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
// conflict for is invalid and records nothing.
func TestAResolveNamingNoConflictIsRefusedWhole(t *testing.T) {
	tree := newConflictTree(t, nil)
	reportOfAnswer(t, tree.query(t, conflictSourcePath))
	conflictFailureOf(t, tree.resolve(t, "kafkaSource-1", ConflictChoiceKeepGraph), ConflictErrorKindInvalid)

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
	conflictFailureOf(t, tree.post(t, "/api/pipelines/conflicts/resolve", string(body)), ConflictErrorKindInvalid)
	if !reportOfAnswer(t, tree.query(t, "")).Blocked {
		t.Fatal("a refused resolve resolved something after all")
	}
}

// TestAPipelineWhoseLanguageHasNoParserIsUnavailable is the path #40's parser
// would have answered before it landed, and the one any later language
// answers until its parser is wired here.
func TestAPipelineWhoseLanguageHasNoParserIsUnavailable(t *testing.T) {
	tree := newConflictTree(t, []conflicts.LanguageParser{
		{Language: pipeline.LanguagePython, Parser: pythonparser.New(parser.Options{})},
	})
	conflictFailureOf(t, tree.query(t, conflictSourcePath), ConflictErrorKindUnavailable)
	if report := reportOfAnswer(t, tree.query(t, "")); len(report.Files) != 0 || report.Blocked {
		t.Fatalf("nothing was derived, so the report is empty: %+v", report)
	}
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
	} {
		t.Run("resolve/"+kase.name, func(t *testing.T) {
			want := tree.server.allowed("/api/pipelines/conflicts/resolve")
			want.method = http.MethodPost
			want.body = kase.body
			want.headers = http.Header{"Content-Type": {kase.contentType}}
			conflictFailureOf(t, tree.server.do(t, want), ConflictErrorKindInvalid)
		})
	}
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
