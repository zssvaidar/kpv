// Saving an opened pipeline's edits back to its pipeline.yaml (#78): what is
// written, what is refused, and the sweep of leftover temporary files.

package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// opened is a pipeline at root/directory, opened, with its document.
func opened(t *testing.T, w *world, root, directory, id string) *Document {
	t.Helper()
	pipelineAt(t, root, directory, id)
	document, err := w.catalog.Open(Location{Root: root, Directory: directory})
	if err != nil {
		t.Fatalf("open %s/%s: %v", root, directory, err)
	}
	return document
}

// edited is the document's JSON with one filter step added, as the graph
// would hand it back.
func edited(t *testing.T, document *Document) []byte {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal(document.JSON, &object); err != nil {
		t.Fatal(err)
	}
	object["processingSteps"] = []any{map[string]any{
		"id":            "drop-test",
		"type":          "filter",
		"configuration": map[string]any{"expression": `payload.kind != "test"`},
	}}
	out, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestASaveWritesTheEditedPipelineAndAnswersItsNewHash(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")

	sum, err := w.catalog.Save(SaveRequest{
		Location: document.Location, Pipeline: edited(t, document), ExpectedSHA256: document.SHA256,
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	file := filepath.Join(root, "orders", FileName)
	written := read(t, file)
	if digest([]byte(written)) != sum {
		t.Errorf("the answered hash %s is not that of the file", sum)
	}
	// The bytes are internal/pipeline's rendering of the model, not the JSON.
	model, _, err := pipeline.ParseYAML([]byte(written))
	if err != nil {
		t.Fatalf("the written file does not load: %v", err)
	}
	if len(model.ProcessingSteps) != 1 {
		t.Errorf("the written pipeline has %d steps: %s", len(model.ProcessingSteps), written)
	}
	// The next open answers the hash the save did, and the next save with the
	// old hash is refused.
	again, err := w.catalog.Open(document.Location)
	if err != nil || again.SHA256 != sum {
		t.Errorf("after the save the open answers %v %v", again, err)
	}
	_, err = w.catalog.Save(SaveRequest{
		Location: document.Location, Pipeline: edited(t, document), ExpectedSHA256: document.SHA256,
	})
	if kindOf(t, err) != KindChanged {
		t.Errorf("a second save with the hash the first replaced: %v", err)
	}
}

func TestASaveKeepsAnExistingFilesModeAndTouchesNothingElse(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")
	write(t, filepath.Join(root, "orders", "notes.txt"), "kept\n")
	file := filepath.Join(root, "orders", FileName)
	if err := os.Chmod(file, 0o640); err != nil {
		t.Fatal(err)
	}
	before := sourcetest.Snapshot(t, root)

	if _, err := w.catalog.Save(SaveRequest{
		Location: document.Location, Pipeline: document.JSON, ExpectedSHA256: document.SHA256,
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("pipeline.yaml is %v, want the mode it had", info.Mode().Perm())
	}
	after := sourcetest.Snapshot(t, root)
	for path, was := range before {
		if path == filepath.Join("orders", FileName) {
			continue
		}
		if after[path] != was {
			t.Errorf("%s changed: %q became %q", path, was, after[path])
		}
	}
	if len(after) != len(before) {
		t.Errorf("the save left %d paths, there were %d: %v", len(after), len(before), after)
	}
}

func TestASaveOfARootThatIsThePipelineWritesItsOwnFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("single")
	write(t, filepath.Join(root, FileName), valid("single"))
	document, err := w.catalog.Open(Location{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	sum, err := w.catalog.Save(SaveRequest{
		Location: Location{Root: root}, Pipeline: edited(t, document), ExpectedSHA256: document.SHA256,
	})
	if err != nil {
		t.Fatalf("save the root pipeline: %v", err)
	}
	if digest([]byte(read(t, filepath.Join(root, FileName)))) != sum {
		t.Error("the root's pipeline.yaml does not hold what was saved")
	}
}

func TestASaveOfAFileThatChangedSinceItWasOpenedWritesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")
	file := filepath.Join(root, "orders", FileName)

	for _, now := range []struct {
		name, content string
	}{
		{"edited by hand into another valid pipeline", valid("orders-renamed")},
		{"hand-edited into something the schema refuses", "id: orders\nlanguage: python\n"},
		{"hand-edited into something that is not YAML", "id: [orders\n"},
		{"not UTF-8 any more", "id: \xff\xfe\n"},
	} {
		write(t, file, now.content)
		fault, ok := saveFault(t, w, document, edited(t, document))
		if !ok {
			continue
		}
		if fault.Kind != KindChanged {
			t.Errorf("a file %s is %s, want changed", now.name, fault.Kind)
		}
		if fault.SHA256 != digest([]byte(now.content)) {
			t.Errorf("a file %s answers the hash %q, want the one it has now", now.name, fault.SHA256)
		}
		if read(t, file) != now.content {
			t.Errorf("a file %s was written over", now.name)
		}
	}
}

// saveFault saves the document's pipeline and returns the *Error, failing the
// test when the save succeeded.
func saveFault(t *testing.T, w *world, document *Document, document2 []byte) (*Error, bool) {
	t.Helper()
	_, err := w.catalog.Save(SaveRequest{
		Location: document.Location, Pipeline: document2, ExpectedSHA256: document.SHA256,
	})
	if err == nil {
		t.Error("the save wrote, want a refusal")
		return nil, false
	}
	fault, ok := err.(*Error)
	if !ok {
		t.Fatalf("the failure is %T: %v", err, err)
	}
	return fault, true
}

func TestASaveOfAPipelineThatIsNoLongerThereOrReadableWritesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")

	// Removed.
	gone := opened(t, w, root, "gone", "gone")
	if err := os.RemoveAll(filepath.Join(root, "gone")); err != nil {
		t.Fatal(err)
	}
	if fault, ok := saveFault(t, w, gone, gone.JSON); ok && fault.Kind != KindNotFound {
		t.Errorf("a removed pipeline is %s, want notFound", fault.Kind)
	}

	// Only pipeline.yaml removed, the directory still there.
	empty := opened(t, w, root, "empty", "empty")
	if err := os.Remove(filepath.Join(root, "empty", FileName)); err != nil {
		t.Fatal(err)
	}
	if fault, ok := saveFault(t, w, empty, empty.JSON); ok && fault.Kind != KindNotFound {
		t.Errorf("a directory without pipeline.yaml is %s, want notFound", fault.Kind)
	}

	// pipeline.yaml replaced by a symbolic link, which is never written
	// through.
	linked := opened(t, w, root, "linked", "linked")
	elsewhere := filepath.Join(root, "linked", "elsewhere.yaml")
	write(t, elsewhere, valid("elsewhere"))
	if err := os.Remove(filepath.Join(root, "linked", FileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(root, "linked", FileName)); err != nil {
		t.Fatal(err)
	}
	fault, ok := saveFault(t, w, linked, linked.JSON)
	if ok && (fault.Kind != KindUnreadable || fault.Unreadable.Kind != UnreadableLink) {
		t.Errorf("a pipeline.yaml that is a link is %s/%v, want unreadable/link", fault.Kind, fault.Unreadable)
	}
	if read(t, elsewhere) != valid("elsewhere") {
		t.Error("the link's target was written through")
	}

	// A directory the agent cannot search, as the list and the open report it.
	closed := opened(t, w, root, "closed", "closed")
	if err := os.Chmod(filepath.Join(root, "closed"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(root, "closed"), 0o755) })
	if fault, ok := saveFault(t, w, closed, closed.JSON); ok && fault.Kind != KindUnreadable {
		t.Errorf("a directory that cannot be searched is %s, want unreadable", fault.Kind)
	}
}

func TestASaveIntoARootThatIsUnavailableOrRevokedWritesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")
	before := read(t, filepath.Join(root, "orders", FileName))

	if _, err := w.roots.Revoke(root); err != nil {
		t.Fatal(err)
	}
	if fault, ok := saveFault(t, w, document, edited(t, document)); ok && fault.Kind != KindNotAuthorized {
		t.Errorf("a revoked root is %s, want notAuthorized", fault.Kind)
	}
	if read(t, filepath.Join(root, "orders", FileName)) != before {
		t.Error("a save into a revoked root wrote")
	}

	// A root that is stored and gone answers rootUnavailable with its reason.
	other := w.root("other")
	away := opened(t, w, other, "orders", "orders")
	if err := os.RemoveAll(other); err != nil {
		t.Fatal(err)
	}
	fault, ok := saveFault(t, w, away, away.JSON)
	if ok && (fault.Kind != KindRootUnavailable || fault.Reason != projectfs.KindNotFound) {
		t.Errorf("a root that is gone is %s/%s, want rootUnavailable/notFound", fault.Kind, fault.Reason)
	}
}

func TestASaveOfAPipelineTheSchemaRefusesWritesNothingAndSaysWhere(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")
	file := filepath.Join(root, "orders", FileName)
	before := read(t, file)

	for _, c := range []struct {
		name, body string
	}{
		{"a topic the pattern refuses", strings.Replace(string(document.JSON), `"in.v1"`, `"not a topic"`, 1)},
		{"no runtime configuration", `{"id":"orders","language":"python","source":{"id":"in","type":"kafkaSource","topic":"in.v1"},` +
			`"destination":{"id":"out","type":"kafkaDestination","topic":"out.v1"}}`},
		{"not a pipeline at all", `{"nothing":"here"}`},
		{"an empty object", `{}`},
	} {
		fault, ok := saveFault(t, w, document, []byte(c.body))
		if !ok {
			continue
		}
		if fault.Kind != KindInvalid {
			t.Errorf("%s is %s, want invalid", c.name, fault.Kind)
		}
		if len(fault.Problems) == 0 {
			t.Errorf("%s says nothing about where it fails", c.name)
		}
		for _, problem := range fault.Problems {
			if problem.Message == "" {
				t.Errorf("%s has a problem with no message: %+v", c.name, problem)
			}
		}
	}
	// A request that is not a save at all.
	for _, c := range []struct {
		name    string
		request SaveRequest
	}{
		{"no pipeline", SaveRequest{Location: document.Location, ExpectedSHA256: document.SHA256}},
		{"no hash", SaveRequest{Location: document.Location, Pipeline: document.JSON}},
		{"no root", SaveRequest{Location: Location{Directory: "orders"}, Pipeline: document.JSON, ExpectedSHA256: document.SHA256}},
		{"a directory that is a path", SaveRequest{Location: Location{Root: root, Directory: "a/b"}, Pipeline: document.JSON, ExpectedSHA256: document.SHA256}},
		{"a directory that is ..", SaveRequest{Location: Location{Root: root, Directory: ".."}, Pipeline: document.JSON, ExpectedSHA256: document.SHA256}},
	} {
		if _, err := w.catalog.Save(c.request); kindOf(t, err) != KindInvalid {
			t.Errorf("%s is %v, want invalid", c.name, err)
		}
	}
	if read(t, file) != before {
		t.Error("a refused save wrote")
	}
}

func TestASaveOfAPipelineOverTheFileSizeLimitWritesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")
	before := read(t, filepath.Join(root, "orders", FileName))

	// Enough custom-code steps, each naming a long symbol, that the rendered
	// YAML is over 1 MiB.
	var object map[string]any
	if err := json.Unmarshal(document.JSON, &object); err != nil {
		t.Fatal(err)
	}
	steps := make([]any, 0, 12)
	for index := 0; index < 12; index++ {
		steps = append(steps, map[string]any{
			"id":            "step-" + strconv.Itoa(index),
			"type":          "customCode",
			"configuration": map[string]any{"entrypoint": "handle"},
			"customCode": map[string]any{
				"path": "src/step" + strconv.Itoa(index) + ".py", "symbol": strings.Repeat("s", 100_000),
			},
		})
	}
	object["processingSteps"] = steps
	body, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if fault, ok := saveFault(t, w, document, body); ok && fault.Kind != KindTooLarge {
		t.Errorf("a pipeline over 1 MiB rendered is %s, want tooLarge", fault.Kind)
	}
	if read(t, filepath.Join(root, "orders", FileName)) != before {
		t.Error("an oversized save wrote")
	}
}

func TestTheNextSaveSweepsLeftoverTemporaryFilesAndNothingElse(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")
	dir := filepath.Join(root, "orders")

	// Two leftovers of a write that could not clean up after itself, and
	// names a sweep must not touch.
	write(t, filepath.Join(dir, temporaryPrefix+"0123456789abcdef"), "half written")
	write(t, filepath.Join(dir, temporaryPrefix+"fedcba9876543210"), "")
	write(t, filepath.Join(dir, ".pipeline.yaml.tmp"), "not a temporary of a write")
	write(t, filepath.Join(dir, "src", "app.py"), "print()\n")
	write(t, filepath.Join(dir, ".env"), "KPV=1\n")
	mkdir(t, filepath.Join(dir, temporaryPrefix+"adirectory"))
	if err := os.Symlink(filepath.Join(dir, "src", "app.py"), filepath.Join(dir, temporaryPrefix+"alink")); err != nil {
		t.Fatal(err)
	}
	// The list never removes them.
	w.catalog.List()
	if _, err := os.Lstat(filepath.Join(dir, temporaryPrefix+"0123456789abcdef")); err != nil {
		t.Errorf("the list removed a temporary file: %v", err)
	}

	if _, err := w.catalog.Save(SaveRequest{
		Location: document.Location, Pipeline: edited(t, document), ExpectedSHA256: document.SHA256,
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	left := map[string]bool{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		left[entry.Name()] = true
	}
	for _, name := range []string{temporaryPrefix + "0123456789abcdef", temporaryPrefix + "fedcba9876543210"} {
		if left[name] {
			t.Errorf("%s is still there after a save", name)
		}
	}
	for _, name := range []string{FileName, ".pipeline.yaml.tmp", "src", ".env", temporaryPrefix + "adirectory", temporaryPrefix + "alink"} {
		if !left[name] {
			t.Errorf("the sweep removed %s", name)
		}
	}
	if read(t, filepath.Join(dir, "src", "app.py")) != "print()\n" {
		t.Error("the sweep wrote through the link it left")
	}
}

func TestARefusedSaveSweepsNothing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")
	leftover := filepath.Join(root, "orders", temporaryPrefix+"0123456789abcdef")
	write(t, leftover, "half written")

	if _, err := w.catalog.Save(SaveRequest{
		Location: document.Location, Pipeline: document.JSON, ExpectedSHA256: digest([]byte("something else")),
	}); kindOf(t, err) != KindChanged {
		t.Fatalf("a save with another hash: %v", err)
	}
	if _, err := os.Lstat(leftover); err != nil {
		t.Errorf("a refused save swept: %v", err)
	}
}

func TestConcurrentSavesOfOnePipelineLeaveOneWholeFile(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	document := opened(t, w, root, "orders", "orders")

	var wait sync.WaitGroup
	results := make([]error, 8)
	for index := range results {
		wait.Add(1)
		go func(at int) {
			defer wait.Done()
			_, results[at] = w.catalog.Save(SaveRequest{
				Location: document.Location, Pipeline: edited(t, document), ExpectedSHA256: document.SHA256,
			})
		}(index)
	}
	wait.Wait()
	wrote := 0
	for _, err := range results {
		switch {
		case err == nil:
			wrote++
		case kindOf(t, err) != KindChanged:
			t.Errorf("a concurrent save answered %v, want changed", err)
		}
	}
	if wrote != 1 {
		t.Errorf("%d of 8 concurrent saves with the same hash wrote, want 1", wrote)
	}
	if _, _, err := pipeline.ParseYAML([]byte(read(t, filepath.Join(root, "orders", FileName)))); err != nil {
		t.Errorf("the file left behind does not load: %v", err)
	}
}

func TestTheSameEditSavesTheSameBytesEveryTime(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	first := opened(t, w, root, "a", "orders")
	second := opened(t, w, root, "b", "orders")
	body := edited(t, first)

	one, err := w.catalog.Save(SaveRequest{Location: first.Location, Pipeline: body, ExpectedSHA256: first.SHA256})
	if err != nil {
		t.Fatal(err)
	}
	two, err := w.catalog.Save(SaveRequest{Location: second.Location, Pipeline: body, ExpectedSHA256: second.SHA256})
	if err != nil {
		t.Fatal(err)
	}
	if one != two {
		t.Errorf("the same pipeline saved as %s and %s", one, two)
	}
}
