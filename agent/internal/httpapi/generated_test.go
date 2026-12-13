// The generated-files preview and resolve endpoints (#70, slice 2),
// against a real server, a real catalog, the real Python generator wired
// through the real generated service, and a real tree in a scratch home:
// a hand-edited generated file, an unowned file, a manifest-listed
// orphan, a directory and a symlink at generated paths. The hashes and
// generated texts are asserted against the test's own SHA-256 of the
// fixture bytes and python.New()'s output for the same model, computed
// here — never against the preview's own say-so.

package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	composepkg "github.com/zssvaidar/kpv/agent/internal/codegen/compose"
	imagepkg "github.com/zssvaidar/kpv/agent/internal/codegen/image"
	pythonpkg "github.com/zssvaidar/kpv/agent/internal/codegen/python"
	"github.com/zssvaidar/kpv/agent/internal/generated"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// generatedTree is a scratch home with one authorized root, code/, served
// by a server whose generated service previews and resolves through the
// Python generator pair beside the always-on factory cmd/agent wires:
// compose for the location, then image.
type generatedTree struct {
	home, root string
	roots      *projectfs.Roots
	catalog    *catalog.Catalog
	server     *testServer
}

func newGeneratedTree(t *testing.T) *generatedTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := &generatedTree{home: filepath.Join(base, "home")}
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
	store, err := generated.New(pipelines, guard, []generated.LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: pythonpkg.New()},
	}, func(location catalog.Location) []codegen.Generator {
		return []codegen.Generator{composepkg.NewFor(location.Root, location.Directory), imagepkg.New()}
	}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	tree.roots, tree.catalog = roots, pipelines
	tree.server = startServer(t, Options{Browser: browser, Roots: roots, Pipelines: pipelines, Generated: store})
	return tree
}

// fixtures of the planted tree (orders/generated/).
const (
	handEdit    = "# my hand edit\n"
	unownedText = "# mine, unowned\n"
	orphanText  = "# old orphan\n"
	linkTarget  = "link target bytes\n"
)

func shaOf(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func (tree *generatedTree) pipelinePath(directory string) string {
	return filepath.Join(tree.root, directory, "pipeline.yaml")
}

func (tree *generatedTree) pipeDir(directory string) string {
	return filepath.Join(tree.root, directory)
}

func (tree *generatedTree) genPath(directory, path string) string {
	return filepath.Join(append([]string{tree.pipeDir(directory), "generated"}, strings.Split(path, "/")...)...)
}

// pythonOutputs is what the real Python generator emits for the pipeline
// at directory, computed in-test from the opened model.
func (tree *generatedTree) pythonOutputs(t *testing.T, directory string) map[string]string {
	t.Helper()
	document, err := tree.catalog.Open(catalog.Location{Root: tree.root, Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	files, err := pythonpkg.New().Generate(document.Pipeline)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, file := range files {
		out[file.Path] = string(file.Content)
	}
	return out
}

type manifestEntryJSON struct {
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Orphaned bool   `json:"orphaned,omitempty"`
}

func (tree *generatedTree) writeManifest(t *testing.T, directory string, entries []manifestEntryJSON) {
	t.Helper()
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	body, err := json.Marshal(map[string]any{"version": 1, "files": entries})
	if err != nil {
		t.Fatal(err)
	}
	tree.writeGenerated(t, directory, codegen.ManifestName, string(body)+"\n")
}

func (tree *generatedTree) writeGenerated(t *testing.T, directory, path, text string) {
	t.Helper()
	full := tree.genPath(directory, path)
	mustMkdir(t, filepath.Dir(full))
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// plantGenerated writes the orders pipeline and its generated/ tree:
// pipeline.py hand-edited (modified), __init__.py unowned, __main__.py a
// symlink and kafka_adapter.py a directory (both notRegularFile),
// requirements.txt clean, runtime.py missing (regenerated), old.py an
// orphan. It answers the Python generator's outputs for the model.
func (tree *generatedTree) plantGenerated(t *testing.T) map[string]string {
	t.Helper()
	mustMkdir(t, filepath.Join(tree.pipeDir("orders"), "src"))
	if err := os.WriteFile(tree.pipelinePath("orders"), []byte(minimalPipeline), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree.pipeDir("orders"), "src", "target.txt"), []byte(linkTarget), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree.pipeDir("orders"), "src", "handler.py"), []byte("# user code\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outputs := tree.pythonOutputs(t, "orders")

	tree.writeGenerated(t, "orders", "pipeline.py", handEdit)
	tree.writeGenerated(t, "orders", "__init__.py", unownedText)
	tree.writeGenerated(t, "orders", "requirements.txt", outputs["requirements.txt"])
	tree.writeGenerated(t, "orders", "old.py", orphanText)
	if err := os.MkdirAll(tree.genPath("orders", "kafka_adapter.py"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "src", "target.txt"), tree.genPath("orders", "__main__.py")); err != nil {
		t.Fatal(err)
	}
	tree.writeManifest(t, "orders", []manifestEntryJSON{
		{Path: "old.py", SHA256: shaOf("old gen\n")},
		{Path: "pipeline.py", SHA256: shaOf(outputs["pipeline.py"])},
		{Path: "requirements.txt", SHA256: shaOf(outputs["requirements.txt"])},
		{Path: "runtime.py", SHA256: shaOf(outputs["runtime.py"])},
	})
	return outputs
}

func sameTreeText(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	if snapshotText(before) == snapshotText(after) {
		return
	}
	var differences []string
	for path, description := range before {
		if after[path] != description {
			differences = append(differences, path+": changed")
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			differences = append(differences, path+": appeared")
		}
	}
	sort.Strings(differences)
	t.Fatalf("%s changed:\n%s", what, strings.Join(differences, "\n"))
}

func snapshotText(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + m[k] + "\n")
	}
	return b.String()
}

func (tree *generatedTree) previewQuery(directory string) string {
	return "/api/pipelines/generated/preview?" + url.Values{"root": {tree.root}, "directory": {directory}}.Encode()
}

func (tree *generatedTree) preview(t *testing.T, directory string) response {
	t.Helper()
	return tree.server.do(t, tree.server.allowed(tree.previewQuery(directory)))
}

func previewAnswer(t *testing.T, answer response) GeneratedPreview {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Fatalf("want a 200 preview, got %s", answer)
	}
	if err := generatedSchemas(t).preview.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the preview is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var preview GeneratedPreview
	if err := json.Unmarshal([]byte(answer.Body), &preview); err != nil {
		t.Fatal(err)
	}
	if !generatedPairingsHold(&preview) {
		t.Fatalf("the preview breaks a pairing the schema states: %+v", preview)
	}
	return preview
}

func reportAnswer(t *testing.T, answer response) GeneratedReport {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Fatalf("want a 200 report, got %s", answer)
	}
	if err := generatedSchemas(t).report.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the report is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var report GeneratedReport
	if err := json.Unmarshal([]byte(answer.Body), &report); err != nil {
		t.Fatal(err)
	}
	if !generatedPairingsHold(&report) {
		t.Fatalf("the report breaks a pairing the schema states: %+v", report)
	}
	return report
}

func generatedFailureOf(t *testing.T, answer response, kind GeneratedErrorKind) GeneratedError {
	t.Helper()
	want := generatedFailures[kind]
	if answer.Status != want.status {
		t.Fatalf("want %d for %s, got %s", want.status, kind, answer)
	}
	if err := generatedSchemas(t).failure.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the error is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var failure GeneratedError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != kind || failure.Message != want.message || !generatedPairingsHold(&failure) {
		t.Fatalf("want a %s error with its fixed message, got %+v", kind, failure)
	}
	return failure
}

// resolve sends POST /api/pipelines/generated/resolve with body.
func (tree *generatedTree) resolve(t *testing.T, body string) response {
	t.Helper()
	want := tree.server.allowed("/api/pipelines/generated/resolve")
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {"application/json"}}
	return tree.server.do(t, want)
}

func (tree *generatedTree) resolveBody(t *testing.T, directory, pipelineSHA256 string, choices []any) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"root": tree.root, "directory": directory,
		"pipelineSha256": pipelineSHA256, "choices": choices,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func choice(path, action, sum string) map[string]any {
	c := map[string]any{"path": path, "action": action}
	if sum != "" {
		c["expectedSha256"] = sum
	}
	return c
}

func previewByPath(t *testing.T, preview GeneratedPreview, path string) GeneratedPreviewFile {
	t.Helper()
	for _, file := range preview.Files {
		if string(file.Path) == path {
			return file
		}
	}
	t.Fatalf("%q is not in the preview %+v", path, preview.Files)
	return GeneratedPreviewFile{}
}

func reportByPath(t *testing.T, report GeneratedReport, path string) GeneratedFileReport {
	t.Helper()
	for _, file := range report.Files {
		if string(file.Path) == path {
			return file
		}
	}
	t.Fatalf("%q is not in the report %+v", path, report.Files)
	return GeneratedFileReport{}
}

func textOr(p *string) string {
	if p == nil {
		return "<absent>"
	}
	return *p
}

func TestGeneratedPreviewAndResolveEndToEnd(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	outputs := tree.plantGenerated(t)
	// generatedRel is orders/generated relative to the root, the skip sourcetest.Snapshot takes.
	generatedRel := filepath.Join("orders", "generated")
	outsideBefore := sourcetest.Snapshot(t, tree.root, generatedRel)
	wholeTreeBefore := sourcetest.Snapshot(t, tree.root)

	preview := previewAnswer(t, tree.preview(t, "orders"))
	if preview.Root != tree.root || preview.Directory == nil || *preview.Directory != "orders" {
		t.Fatalf("the preview is addressed as %+v", preview)
	}
	if string(preview.PipelineSha256) != shaOf(minimalPipeline) {
		t.Fatalf("pipelineSha256 is %s, want the test's own hash of pipeline.yaml %s",
			preview.PipelineSha256, shaOf(minimalPipeline))
	}
	sameTreeText(t, "the whole tree after a preview", wholeTreeBefore, sourcetest.Snapshot(t, tree.root))

	wantOrder := []string{"__init__.py", "__main__.py", "kafka_adapter.py", "old.py", "pipeline.py"}
	if len(preview.Files) != len(wantOrder) {
		t.Fatalf("the preview shows %+v, want %v", preview.Files, wantOrder)
	}
	for i, path := range wantOrder {
		if string(preview.Files[i].Path) != path {
			t.Fatalf("file %d is %q, want sorted %q (%+v)", i, preview.Files[i].Path, path, preview.Files)
		}
	}
	initFile := previewByPath(t, preview, "__init__.py")
	if initFile.Status != GeneratedPreviewStatusUnowned ||
		initFile.ExpectedSha256 == nil || string(*initFile.ExpectedSha256) != shaOf(unownedText) ||
		textOr(initFile.DiskText) != unownedText || textOr(initFile.GeneratedText) != outputs["__init__.py"] {
		t.Errorf("the unowned file previews as %+v", initFile)
	}
	modified := previewByPath(t, preview, "pipeline.py")
	if modified.Status != GeneratedPreviewStatusModified ||
		modified.ExpectedSha256 == nil || string(*modified.ExpectedSha256) != shaOf(handEdit) ||
		textOr(modified.DiskText) != handEdit || textOr(modified.GeneratedText) != outputs["pipeline.py"] {
		t.Errorf("the modified file previews as %+v", modified)
	}
	orphan := previewByPath(t, preview, "old.py")
	if orphan.Status != GeneratedPreviewStatusOrphaned ||
		orphan.ExpectedSha256 == nil || string(*orphan.ExpectedSha256) != shaOf(orphanText) ||
		textOr(orphan.DiskText) != orphanText || orphan.GeneratedText != nil {
		t.Errorf("the orphan previews as %+v, want its hash and disk text only", orphan)
	}
	for _, path := range []string{"__main__.py", "kafka_adapter.py"} {
		file := previewByPath(t, preview, path)
		if file.Status != GeneratedPreviewStatusNotRegularFile || file.ExpectedSha256 != nil ||
			file.DiskText != nil || file.GeneratedText != nil {
			t.Errorf("%s previews as %+v, want notRegularFile with neither hash nor texts", path, file)
		}
	}
	if strings.Contains(tree.server.logs.String(), handEdit) || strings.Contains(tree.server.logs.String(), tree.home) {
		t.Errorf("a log line carries a disk text or a path: %s", tree.server.logs.String())
	}

	report := reportAnswer(t, tree.resolve(t, tree.resolveBody(t, "orders", string(preview.PipelineSha256), []any{
		choice("__init__.py", "discard", string(*initFile.ExpectedSha256)),
		choice("old.py", "delete", string(*orphan.ExpectedSha256)),
		choice("pipeline.py", "discard", string(*modified.ExpectedSha256)),
	})))
	if report.Problem == nil || report.Problem.Kind != GeneratedProblemKindConflicts {
		t.Fatalf("the report's problem is %+v, want conflicts for the two not-regular files left", report.Problem)
	}
	for path, want := range map[string]GeneratedStatus{
		"Dockerfile":              GeneratedStatusWritten,
		"Dockerfile.dockerignore": GeneratedStatusWritten,
		"__init__.py":             GeneratedStatusDiscarded,
		"__main__.py":             GeneratedStatusNotRegularFile,
		"kafka_adapter.py":        GeneratedStatusNotRegularFile,
		"old.py":                  GeneratedStatusDeleted,
		"pipeline.py":             GeneratedStatusDiscarded,
		"requirements.txt":        GeneratedStatusUnchanged,
		"runtime.py":              GeneratedStatusRegenerated,
	} {
		if got := reportByPath(t, report, path); got.Status != want {
			t.Errorf("%s is %s in %+v, want %s", path, got.Status, report.Files, want)
		}
	}
	if readText(t, tree.genPath("orders", "pipeline.py")) != outputs["pipeline.py"] ||
		readText(t, tree.genPath("orders", "__init__.py")) != outputs["__init__.py"] ||
		readText(t, tree.genPath("orders", "runtime.py")) != outputs["runtime.py"] {
		t.Error("a discarded or regenerated file does not hold the generated bytes")
	}
	if _, err := os.Lstat(tree.genPath("orders", "old.py")); !os.IsNotExist(err) {
		t.Errorf("the orphan was not deleted (lstat err %v)", err)
	}
	if readText(t, filepath.Join(tree.pipeDir("orders"), "src", "target.txt")) != linkTarget {
		t.Error("the symlink's target changed")
	}
	if info, err := os.Lstat(tree.genPath("orders", "__main__.py")); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("__main__.py is no longer the symlink (%v, %v)", info, err)
	}
	if info, err := os.Lstat(tree.genPath("orders", "kafka_adapter.py")); err != nil || !info.IsDir() {
		t.Errorf("kafka_adapter.py is no longer the directory (%v, %v)", info, err)
	}
	// The manifest describes what landed: discarded recorded with the new
	// hashes, the orphan dropped, the not-regular paths never listed.
	var manifest struct {
		Files []manifestEntryJSON `json:"files"`
	}
	if err := json.Unmarshal([]byte(readText(t, tree.genPath("orders", codegen.ManifestName))), &manifest); err != nil {
		t.Fatal(err)
	}
	byPath := map[string]string{}
	for _, entry := range manifest.Files {
		byPath[entry.Path] = entry.SHA256
	}
	if byPath["pipeline.py"] != shaOf(outputs["pipeline.py"]) || byPath["__init__.py"] != shaOf(outputs["__init__.py"]) {
		t.Errorf("the manifest records the discards wrongly: %+v", manifest.Files)
	}
	if _, gone := byPath["old.py"]; gone {
		t.Errorf("the manifest still lists the deleted orphan: %+v", manifest.Files)
	}
	if _, listed := byPath["kafka_adapter.py"]; listed {
		t.Errorf("the manifest lists the directory: %+v", manifest.Files)
	}
	// The image generator cmd/agent wires beside compose wrote its two
	// files through the route: the manifest hashes are its real output's.
	opened, err := tree.catalog.Open(catalog.Location{Root: tree.root, Directory: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	imageFiles, err := imagepkg.New().Generate(opened.Pipeline)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range imageFiles {
		if byPath[file.Path] != shaOf(string(file.Content)) {
			t.Errorf("the manifest's %s hash is %s, want the image generator's %s", file.Path, byPath[file.Path], shaOf(string(file.Content)))
		}
	}
	sameTreeText(t, "everything outside generated/", outsideBefore, sourcetest.Snapshot(t, tree.root, generatedRel))

	// The plain regenerate: empty choices with the current hash still
	// runs, and the two not-regular files are reported again untouched.
	again := previewAnswer(t, tree.preview(t, "orders"))
	plain := reportAnswer(t, tree.resolve(t, tree.resolveBody(t, "orders", string(again.PipelineSha256), []any{})))
	if plain.Problem == nil || plain.Problem.Kind != GeneratedProblemKindConflicts ||
		reportByPath(t, plain, "__main__.py").Status != GeneratedStatusNotRegularFile {
		t.Errorf("the plain regenerate answered %+v", plain)
	}
}

func TestGeneratedResolveKeepsKeptFilesByteForByte(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	outputs := tree.plantGenerated(t)
	preview := previewAnswer(t, tree.preview(t, "orders"))

	report := reportAnswer(t, tree.resolve(t, tree.resolveBody(t, "orders", string(preview.PipelineSha256), []any{
		choice("pipeline.py", "keep", string(*previewByPath(t, preview, "pipeline.py").ExpectedSha256)),
		choice("old.py", "keep", ""),
	})))
	if report.Problem == nil || report.Problem.Kind != GeneratedProblemKindConflicts {
		t.Fatalf("the report's problem is %+v, want conflicts", report.Problem)
	}
	if got := reportByPath(t, report, "pipeline.py"); got.Status != GeneratedStatusModified {
		t.Errorf("the kept modified file is %s, want modified (reported again)", got.Status)
	}
	if got := reportByPath(t, report, "old.py"); got.Status != GeneratedStatusOrphaned {
		t.Errorf("the kept orphan is %s, want orphaned (reported again)", got.Status)
	}
	if readText(t, tree.genPath("orders", "pipeline.py")) != handEdit ||
		readText(t, tree.genPath("orders", "old.py")) != orphanText ||
		readText(t, tree.genPath("orders", "__init__.py")) != unownedText {
		t.Error("a kept or omitted file changed byte for byte")
	}
	// ...while the unconflicted file is still written, as Resolve does.
	if readText(t, tree.genPath("orders", "runtime.py")) != outputs["runtime.py"] {
		t.Error("the unconflicted runtime.py was not written under a keep")
	}
	// And the next preview reports the kept files again, unchanged.
	next := previewAnswer(t, tree.preview(t, "orders"))
	if previewByPath(t, next, "pipeline.py").Status != GeneratedPreviewStatusModified ||
		previewByPath(t, next, "old.py").Status != GeneratedPreviewStatusOrphaned {
		t.Errorf("the next preview is %+v, want the kept files again", next.Files)
	}
}

func TestGeneratedStaleChoicesAreReportedAgainThroughTheRoute(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	outputs := tree.plantGenerated(t)
	preview := previewAnswer(t, tree.preview(t, "orders"))
	tree.writeGenerated(t, "orders", "pipeline.py", "# edited again\n")

	report := reportAnswer(t, tree.resolve(t, tree.resolveBody(t, "orders", string(preview.PipelineSha256), []any{
		choice("pipeline.py", "discard", string(*previewByPath(t, preview, "pipeline.py").ExpectedSha256)),
		choice("__init__.py", "discard", string(*previewByPath(t, preview, "__init__.py").ExpectedSha256)),
	})))
	stale := reportByPath(t, report, "pipeline.py")
	if stale.Status != GeneratedStatusModified || stale.Reason == nil || *stale.Reason != GeneratedReasonStaleChoice {
		t.Errorf("the stale discard is %+v, want modified with staleChoice", stale)
	}
	if readText(t, tree.genPath("orders", "pipeline.py")) != "# edited again\n" {
		t.Error("the file changed after the preview was overwritten on the stale decision")
	}
	if got := reportByPath(t, report, "__init__.py"); got.Status != GeneratedStatusDiscarded ||
		readText(t, tree.genPath("orders", "__init__.py")) != outputs["__init__.py"] {
		t.Errorf("the sound discard beside the stale one is %+v", got)
	}
}

func TestGeneratedWrongVerbsAreStaleChoices(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	tree.plantGenerated(t)
	preview := previewAnswer(t, tree.preview(t, "orders"))
	zeros := strings.Repeat("0", 64)

	report := reportAnswer(t, tree.resolve(t, tree.resolveBody(t, "orders", string(preview.PipelineSha256), []any{
		choice("old.py", "discard", string(*previewByPath(t, preview, "old.py").ExpectedSha256)),
		choice("pipeline.py", "delete", string(*previewByPath(t, preview, "pipeline.py").ExpectedSha256)),
		choice("__main__.py", "discard", zeros),
		choice("__init__.py", "discard", string(*previewByPath(t, preview, "__init__.py").ExpectedSha256)),
	})))
	for path, want := range map[string]GeneratedStatus{
		"old.py":      GeneratedStatusOrphaned,
		"pipeline.py": GeneratedStatusModified,
		"__main__.py": GeneratedStatusNotRegularFile,
	} {
		got := reportByPath(t, report, path)
		if got.Status != want || got.Reason == nil || *got.Reason != GeneratedReasonStaleChoice {
			t.Errorf("%s is %+v, want %s with staleChoice", path, got, want)
		}
	}
	if readText(t, tree.genPath("orders", "old.py")) != orphanText ||
		readText(t, tree.genPath("orders", "pipeline.py")) != handEdit ||
		readText(t, filepath.Join(tree.pipeDir("orders"), "src", "target.txt")) != linkTarget {
		t.Error("a wrong-verb file was acted on")
	}
	if got := reportByPath(t, report, "__init__.py"); got.Status != GeneratedStatusDiscarded {
		t.Errorf("the sound discard beside the wrong verbs is %+v", got)
	}
}

func TestGeneratedUnknownAndDuplicateChoicesRefuseTheWholeResolve(t *testing.T) {
	t.Parallel()
	// The two cases each get a fresh tree, so "nothing written" is the
	// whole tree byte for byte.
	run := func(t *testing.T, pick func(preview GeneratedPreview) []any) {
		t.Helper()
		tree := newGeneratedTree(t)
		tree.plantGenerated(t)
		before := sourcetest.Snapshot(t, tree.root)
		preview := previewAnswer(t, tree.preview(t, "orders"))
		report := reportAnswer(t, tree.resolve(t, tree.resolveBody(t, "orders", string(preview.PipelineSha256), pick(preview))))
		if report.Problem == nil || report.Problem.Kind != GeneratedProblemKindInvalidChoice {
			t.Fatalf("the report's problem is %+v, want invalidChoice", report.Problem)
		}
		sameTreeText(t, "the tree after a refused choice set", before, sourcetest.Snapshot(t, tree.root))
	}
	zeros := strings.Repeat("0", 64)
	t.Run("an unknown path", func(t *testing.T) {
		t.Parallel()
		run(t, func(GeneratedPreview) []any { return []any{choice("mine.py", "discard", zeros)} })
	})
	t.Run("a duplicate choice", func(t *testing.T) {
		t.Parallel()
		run(t, func(preview GeneratedPreview) []any {
			return []any{
				choice("pipeline.py", "discard", string(*previewByPath(t, preview, "pipeline.py").ExpectedSha256)),
				choice("pipeline.py", "keep", ""),
			}
		})
	})
}

func TestGeneratedPipelineHashMismatchWritesNothing(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	tree.plantGenerated(t)
	preview := previewAnswer(t, tree.preview(t, "orders"))
	if err := os.WriteFile(tree.pipelinePath("orders"), []byte(minimalPipeline+"\n# a comment\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := sourcetest.Snapshot(t, tree.root)
	answer := tree.resolve(t, tree.resolveBody(t, "orders", string(preview.PipelineSha256), []any{
		choice("pipeline.py", "discard", string(*previewByPath(t, preview, "pipeline.py").ExpectedSha256)),
	}))
	generatedFailureOf(t, answer, GeneratedErrorKindChanged)
	sameTreeText(t, "the tree after a changed pipelineSha256", before, sourcetest.Snapshot(t, tree.root))
}

func TestGeneratedUnavailableLanguageAnswersOnBothRoutes(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	typescript := strings.Replace(minimalPipeline, "language: python", "language: typescript", 1)
	mustMkdir(t, filepath.Join(tree.pipeDir("orders"), "src"))
	if err := os.WriteFile(tree.pipelinePath("orders"), []byte(typescript), 0o644); err != nil {
		t.Fatal(err)
	}
	generatedFailureOf(t, tree.preview(t, "orders"), GeneratedErrorKindUnavailable)
	generatedFailureOf(t, tree.resolve(t, tree.resolveBody(t, "orders", shaOf(typescript), []any{})), GeneratedErrorKindUnavailable)
	if _, err := os.Lstat(filepath.Join(tree.pipeDir("orders"), "generated")); !os.IsNotExist(err) {
		t.Errorf("generated/ appeared for a TypeScript pipeline (lstat err %v)", err)
	}
}

func TestGeneratedGeneratorFailureAnswersGeneratorOnBothRoutes(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	// A pipeline the schema accepts whose filter expression the Python
	// generator cannot render: the failure is the generator's, pre-write,
	// so both routes answer generator and nothing is shown or written.
	broken := strings.Replace(minimalPipeline,
		"runtimeConfiguration:",
		"processingSteps:\n  - id: drop\n    type: filter\n    configuration:\n      expression: \"payload.x +\"\nruntimeConfiguration:", 1)
	mustMkdir(t, filepath.Join(tree.pipeDir("orders"), "src"))
	if err := os.WriteFile(tree.pipelinePath("orders"), []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	generatedFailureOf(t, tree.preview(t, "orders"), GeneratedErrorKindGenerator)
	generatedFailureOf(t, tree.resolve(t, tree.resolveBody(t, "orders", shaOf(broken), []any{})), GeneratedErrorKindGenerator)
	if _, err := os.Lstat(filepath.Join(tree.pipeDir("orders"), "generated")); !os.IsNotExist(err) {
		t.Errorf("generated/ appeared for a pipeline the generator refuses (lstat err %v)", err)
	}
}

func TestTheGeneratedRoutesAreBehindTheChecks(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	tree.plantGenerated(t)
	server := tree.server
	previewPath := tree.previewQuery("orders")
	zerosBody := tree.resolveBody(t, "orders", strings.Repeat("0", 64), []any{})

	for name, want := range map[string]request{
		"preview with no token":     {path: previewPath, origins: []string{server.URL()}},
		"preview with a bad token":  {path: previewPath, token: "wrong", origins: []string{server.URL()}},
		"preview with no origin":    {path: previewPath, token: server.Token().Secret()},
		"resolve with no token":     {method: http.MethodPost, path: "/api/pipelines/generated/resolve", origins: []string{server.URL()}, body: zerosBody},
		"resolve with a bad origin": {method: http.MethodPost, path: "/api/pipelines/generated/resolve", token: server.Token().Secret(), origins: []string{"https://evil.example"}, body: zerosBody},
	} {
		answer := server.do(t, want)
		if answer.Status != rejectionStatus || answer.Body != rejectionBody {
			t.Errorf("%s was not rejected: %s", name, answer)
		}
	}
	if answer := server.do(t, server.pageFetch(previewPath)); answer.Status != http.StatusOK {
		t.Errorf("the page's own preview was answered %s", answer)
	}
	// A nil service is the uniform rejection on both routes.
	bare := startServer(t, Options{})
	barePreview := bare.do(t, bare.allowed(previewPath))
	if barePreview.Status != rejectionStatus || barePreview.Body != rejectionBody {
		t.Errorf("a server with no generated service answered the preview with %s", barePreview)
	}
	want := bare.allowed("/api/pipelines/generated/resolve")
	want.method = http.MethodPost
	want.body = zerosBody
	want.headers = http.Header{"Content-Type": {"application/json"}}
	if bareResolve := bare.do(t, want); bareResolve.Status != rejectionStatus || bareResolve.Body != rejectionBody {
		t.Errorf("a server with no generated service answered the resolve with %s", bareResolve)
	}
}

func TestTheGeneratedPreviewQueryTheRoutesWillNotReasonAboutIsInvalid(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	tree.plantGenerated(t)
	for name, query := range map[string]url.Values{
		"no root":            {"directory": {"orders"}},
		"an empty root":      {"root": {""}, "directory": {"orders"}},
		"two roots":          {"root": {tree.root, tree.root}, "directory": {"orders"}},
		"two directories":    {"root": {tree.root}, "directory": {"orders", "orders"}},
		"an empty directory": {"root": {tree.root}, "directory": {""}},
		"a climb":            {"root": {tree.root}, "directory": {".."}},
		"another parameter":  {"root": {tree.root}, "directory": {"orders"}, "follow": {"1"}},
	} {
		t.Run(name, func(t *testing.T) {
			path := "/api/pipelines/generated/preview?" + query.Encode()
			generatedFailureOf(t, tree.server.do(t, tree.server.allowed(path)), GeneratedErrorKindInvalid)
		})
	}
}

func TestGeneratedLocationFailuresAreTheirKinds(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	tree.plantGenerated(t)
	zeros := strings.Repeat("0", 64)

	outside := filepath.Join(tree.home, "outside")
	generatedFailureOf(t, tree.server.do(t, tree.server.allowed(
		"/api/pipelines/generated/preview?"+url.Values{"root": {outside}, "directory": {"orders"}}.Encode())),
		GeneratedErrorKindNotAuthorized)
	body, _ := json.Marshal(map[string]any{"root": outside, "directory": "orders", "pipelineSha256": zeros, "choices": []any{}})
	generatedFailureOf(t, tree.resolve(t, string(body)), GeneratedErrorKindNotAuthorized)

	generatedFailureOf(t, tree.preview(t, "gone"), GeneratedErrorKindNotFound)

	mustMkdir(t, tree.pipeDir("broken"))
	if err := os.WriteFile(tree.pipelinePath("broken"), []byte("id: [}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	generatedFailureOf(t, tree.preview(t, "broken"), GeneratedErrorKindUnreadable)

	// An unavailable root answers as the open route answers it.
	if err := os.Rename(tree.root, tree.root+"-moved"); err != nil {
		t.Fatal(err)
	}
	failure := generatedFailureOf(t, tree.preview(t, "orders"), GeneratedErrorKindRootUnavailable)
	opened := pipelinesFailureOf(t, tree.server.do(t, tree.server.allowed(
		openPath(url.Values{"root": {tree.root}, "directory": {"orders"}}))), PipelinesErrorKindRootUnavailable)
	if failure.Reason == nil || opened.Reason == nil || string(*failure.Reason) != string(*opened.Reason) ||
		failure.Message != opened.Message {
		t.Errorf("an unavailable root previews as %+v and opens as %+v", failure, opened)
	}
}

func TestGeneratedResolveBodiesItWillNotReasonAboutAreInvalid(t *testing.T) {
	t.Parallel()
	tree := newGeneratedTree(t)
	tree.plantGenerated(t)
	preview := previewAnswer(t, tree.preview(t, "orders"))
	sha := string(preview.PipelineSha256)
	path := "/api/pipelines/generated/resolve"
	post := func(body, contentType string) response {
		want := tree.server.allowed(path)
		want.method = http.MethodPost
		want.body = body
		want.headers = http.Header{"Content-Type": {contentType}}
		return tree.server.do(t, want)
	}
	valid := tree.resolveBody(t, "orders", sha, []any{
		choice("pipeline.py", "keep", string(*previewByPath(t, preview, "pipeline.py").ExpectedSha256)),
	})

	for name, body := range map[string]string{
		"not an object":                  `[]`,
		"trailing data":                  valid + `{}`,
		"a duplicate key":                `{"root":"` + tree.root + `","root":"` + tree.root + `","pipelineSha256":"` + sha + `","choices":[]}`,
		"a case-folded key":              `{"Root":"` + tree.root + `","pipelineSha256":"` + sha + `","choices":[]}`,
		"an unknown key":                 strings.Replace(valid, `"choices"`, `"overwriteAll":true,"choices"`, 1),
		"no choices":                     `{"root":"` + tree.root + `","pipelineSha256":"` + sha + `"}`,
		"choices not an array":           "{\"root\":\"" + tree.root + "\",\"pipelineSha256\":\"" + sha + "\",\"choices\":{}}",
		"a malformed pipeline hash":      `{"root":"` + tree.root + `","pipelineSha256":"xyz","choices":[]}`,
		"an empty root":                  `{"root":"","pipelineSha256":"` + sha + `","choices":[]}`,
		"an empty directory":             `{"root":"` + tree.root + `","directory":"","pipelineSha256":"` + sha + `","choices":[]}`,
		"an unknown action":              tree.resolveBody(t, "orders", sha, []any{choice("pipeline.py", "overwriteAll", "")}),
		"a discard with no hash":         tree.resolveBody(t, "orders", sha, []any{choice("pipeline.py", "discard", "")}),
		"a discard with a bad hash":      tree.resolveBody(t, "orders", sha, []any{choice("pipeline.py", "discard", "xyz")}),
		"a keep with a bad hash":         tree.resolveBody(t, "orders", sha, []any{choice("pipeline.py", "keep", "xyz")}),
		"a choice with no path":          tree.resolveBody(t, "orders", sha, []any{map[string]any{"action": "keep"}}),
		"a choice with an empty path":    tree.resolveBody(t, "orders", sha, []any{choice("", "keep", "")}),
		"a choice with an extra key":     tree.resolveBody(t, "orders", sha, []any{map[string]any{"path": "pipeline.py", "action": "keep", "force": true}}),
		"a choice that is not an object": tree.resolveBody(t, "orders", sha, []any{"pipeline.py"}),
		"a non-string path":              `{"root":"` + tree.root + `","pipelineSha256":"` + sha + `","choices":[{"path":3,"action":"keep"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			generatedFailureOf(t, post(body, "application/json"), GeneratedErrorKindInvalid)
		})
	}

	// The Content-Type is the shared prologue's: anything but
	// application/json (a UTF-8 charset aside) never runs.
	generatedFailureOf(t, post(valid, "text/plain"), GeneratedErrorKindInvalid)
	generatedFailureOf(t, post(valid, "application/json; charset=latin1"), GeneratedErrorKindInvalid)

	// Over the cap is invalid without being read further; exactly at it
	// still reads cleanly (spaces after the object are JSON whitespace).
	padded := valid + strings.Repeat(" ", maxGeneratedResolveRequestBytes+1-len(valid))
	generatedFailureOf(t, post(padded, "application/json"), GeneratedErrorKindInvalid)
	exact := valid + strings.Repeat(" ", maxGeneratedResolveRequestBytes-len(valid))
	if answer := post(exact, "application/json"); answer.Status != http.StatusOK {
		t.Errorf("a body of exactly the cap was refused: %s", answer)
	}
}

func TestGeneratedUnreadableTreesAreUnreadable(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(t *testing.T, tree *generatedTree){
		"a manifest that does not parse": func(t *testing.T, tree *generatedTree) {
			tree.writeGenerated(t, "orders", codegen.ManifestName, "not json\n")
		},
		"a manifest of another version": func(t *testing.T, tree *generatedTree) {
			tree.writeGenerated(t, "orders", codegen.ManifestName, "{\"version\":2,\"files\":[]}\n")
		},
		"generated/ as a symlink": func(t *testing.T, tree *generatedTree) {
			dir := filepath.Join(tree.pipeDir("orders"), "generated")
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(tree.pipeDir("orders"), "src"), dir); err != nil {
				t.Fatal(err)
			}
		},
		"generated/ as a regular file": func(t *testing.T, tree *generatedTree) {
			dir := filepath.Join(tree.pipeDir("orders"), "generated")
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(dir, []byte("not a directory\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tree := newGeneratedTree(t)
			tree.plantGenerated(t)
			spoil(t, tree)
			generatedFailureOf(t, tree.preview(t, "orders"), GeneratedErrorKindUnreadable)
			generatedFailureOf(t, tree.resolve(t, tree.resolveBody(t, "orders", shaOf(minimalPipeline), []any{})), GeneratedErrorKindUnreadable)
		})
	}
}

// Every kind the schema names has an answer, valid against the schema and
// carrying no path or text.
func TestEveryGeneratedErrorTheRoutesSendIsValidAndFixed(t *testing.T) {
	t.Parallel()
	schemas := generatedSchemas(t)
	for kind, failure := range generatedFailures {
		recorded := httptest.NewRecorder()
		writeGeneratedError(recorded, &generated.Error{Kind: generated.ErrorKind(kind), Reason: projectfs.KindChanged})
		if recorded.Code != failure.status {
			t.Errorf("%s answered %d, want %d", kind, recorded.Code, failure.status)
		}
		if err := schemas.failure.Validate(decodeDocument(t, recorded.Body.Bytes())); err != nil {
			t.Errorf("the %s error is not valid: %v", kind, err)
		}
		var answer GeneratedError
		if err := json.Unmarshal(recorded.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.Message != failure.message || !generatedPairingsHold(&answer) {
			t.Errorf("%s answered %+v", kind, answer)
		}
	}
	if len(generatedFailures) != len(enumValues_GeneratedErrorKind) {
		t.Errorf("there are %d error kinds with an answer, want the schema's %d", len(generatedFailures), len(enumValues_GeneratedErrorKind))
	}
	for _, kind := range enumValues_GeneratedErrorKind {
		if _, ok := generatedFailures[GeneratedErrorKind(kind.(string))]; !ok {
			t.Errorf("the schema's %s has no answer", kind)
		}
	}
	recorded := httptest.NewRecorder()
	writeGeneratedError(recorded, os.ErrPermission)
	if recorded.Code != http.StatusInternalServerError || strings.Contains(recorded.Body.String(), "permission") {
		t.Errorf("a foreign error answered %d %s", recorded.Code, recorded.Body.String())
	}
}
