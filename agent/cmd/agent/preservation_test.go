//go:build unix

// The preservation suite (#47): integration cases proving the tool
// cannot eat the user's work, beside the security suite (#46) in the same
// package and idiom (real agent packages, real guard-rooted trees under
// t.TempDir()). Run it alone with
//
//	cd agent && go test ./cmd/agent -run '^TestPreservation' -count=1 -v
//
// CI also runs it as the `Preservation suite` step, beside the security
// step, and inside `go test ./...`.
//
// Interruption claims, stated exactly: each generated file is replaced via
// projectfs.Path.WriteAtomically (temp + rename), and the manifest is
// written last describing what landed — so an interruption leaves every file
// at either its previous complete bytes or its new complete bytes, never
// truncated, with a manifest consistent with that. Not claimed: power-loss
// or durability (no fsync guarantee is asserted), atomicity across files (a
// run is not transactional — some files new, some old, manifest says
// which), or agent-process kill timing (rejected as a mechanism: sleeps and
// hope). The interruption case uses only deterministic mechanisms reachable
// from here: a context cancelled inside a wrapper generator, a blocker file
// planted where a later output's parent directory must be, and a directory
// made unwritable between writes (the mechanism codegen's own interrupt
// tests use; the in-package hooks are unavailable here and not needed).
//
// Every fixture tree holds src/blob.bin, every byte value including NUL,
// and every case asserts it byte-identical after every operation (case 5 of
// the brief: one fixture, reused, not a separate case per operation).
//
// Case 6 (preservation_import_test.go) edits the supported stages around the
// opaque blocks of an imported Go, Python and TypeScript source, through the
// real parsers, write-back, staging and apply. It asserts preservation only,
// not a warning for an edit beside an opaque block. Its Python and
// TypeScript cases start python3 and node: without the program they skip on
// a developer's machine and fail in CI.

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	codegengolang "github.com/zssvaidar/kpv/agent/internal/codegen/golang"
	codegenpython "github.com/zssvaidar/kpv/agent/internal/codegen/python"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
)

// preservationBlob is the non-UTF-8 fixture: all 256 byte values, NUL
// included, so an assertion over it cannot pass through any text treatment.
func preservationBlob() []byte {
	blob := make([]byte, 256)
	for i := range blob {
		blob[i] = byte(i)
	}
	return blob
}

// preservationUserCode is the one user source file every fixture holds
// beside the blob. Case 4 stages a change to it.
const preservationUserCode = "def handler(message):\n    return message\n"

// preservationFixture is one guard-rooted pipeline tree on disk: an
// authorized root holding one pipeline directory (pipeline.yaml rendered
// from the model, src/ user files including the blob) and, once generated,
// its generated/ tree. The guard, roots store, catalog and working-copy
// store are the real agent objects over a scratch home, so workcopy apply
// runs its real checks. Nothing here is the real home or config directory.
type preservationFixture struct {
	root      string // the authorized root, real path
	pipe      string // the pipeline directory, root/app
	directory string
	location  catalog.Location
	dir       projectfs.Path // the pipeline directory through the guard

	guard       *projectfs.Guard
	browser     *projectfs.Browser
	pipelines   *catalog.Catalog
	workcopies  *workcopy.Store
	language    string
	blob        []byte
	userCodeRel string // the user source file's path, relative to the pipeline
}

// newPreservationFixture lays out one pipeline for modelJSON (a pipeline
// document the real pipeline parser validates) and authorizes its root.
func newPreservationFixture(t *testing.T, modelJSON []byte) *preservationFixture {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	preservationMkdir(t, home)

	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	storeFile := filepath.Join(home, ".config", "kpv", "roots.json")
	roots, err := projectfs.OpenRoots(browser, storeFile, nil)
	if err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, nil)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := projectfs.OpenPrivateTree(roots, workcopy.TreeName)
	if err != nil {
		t.Fatal(err)
	}
	copies, err := workcopy.New(pipelines, tree, nil)
	if err != nil {
		t.Fatal(err)
	}

	rootCandidate := filepath.Join(home, "project")
	preservationMkdir(t, rootCandidate)
	root, err := roots.Authorize(rootCandidate)
	if err != nil {
		t.Fatal(err)
	}

	model := preservationParseModel(t, modelJSON)
	yaml, err := pipeline.MarshalYAML(model)
	if err != nil {
		t.Fatalf("render pipeline.yaml: %v", err)
	}
	userCodeRel := "src/handler.py"
	if model.Language == pipeline.LanguageGo {
		userCodeRel = "src/handler.go"
	}
	pipe := filepath.Join(root, "app")
	f := &preservationFixture{
		root:        root,
		pipe:        pipe,
		directory:   "app",
		location:    catalog.Location{Root: root, Directory: "app"},
		guard:       guard,
		browser:     browser,
		pipelines:   pipelines,
		workcopies:  copies,
		language:    string(model.Language),
		blob:        preservationBlob(),
		userCodeRel: userCodeRel,
	}
	preservationWrite(t, filepath.Join(pipe, "pipeline.yaml"), yaml)
	preservationWrite(t, filepath.Join(pipe, filepath.FromSlash(userCodeRel)), []byte(preservationUserCode))
	preservationWrite(t, filepath.Join(pipe, "src", "blob.bin"), f.blob)
	preservationWrite(t, filepath.Join(root, "README.md"), []byte("not a pipeline\n"))

	dir, err := guard.Resolve(pipe)
	if err != nil {
		t.Fatal(err)
	}
	f.dir = dir
	return f
}

// generator is the real generator for the fixture's language, as main.go
// wires it: Python (#17) for the core cases, Go (#19) where a case needs
// outputs in subdirectories.
func (f *preservationFixture) generator() codegen.Generator {
	switch f.language {
	case "python":
		return codegenpython.New()
	case "go":
		return codegengolang.New()
	}
	panic("preservation fixture language " + f.language)
}

// run is one real codegen.Run over the fixture with gens (the fixture's
// generator when none are given).
func (f *preservationFixture) run(t *testing.T, model *pipeline.Pipeline, gens ...codegen.Generator) (codegen.Report, error) {
	t.Helper()
	if len(gens) == 0 {
		gens = []codegen.Generator{f.generator()}
	}
	return codegen.Run(context.Background(), f.dir, model, gens...)
}

// runOK is run expecting success.
func (f *preservationFixture) runOK(t *testing.T, model *pipeline.Pipeline, gens ...codegen.Generator) codegen.Report {
	t.Helper()
	report, err := f.run(t, model, gens...)
	if err != nil {
		t.Fatalf("run: %v; report %+v", err, report)
	}
	return report
}

// generatedPath is the absolute path of a file under generated/, named by
// its slash path relative to generated/.
func (f *preservationFixture) generatedPath(rel string) string {
	return filepath.Join(f.pipe, codegen.GeneratedDir, filepath.FromSlash(rel))
}

// pipePath is the absolute path of a file in the pipeline directory, named
// by its slash path relative to it.
func (f *preservationFixture) pipePath(rel string) string {
	return filepath.Join(f.pipe, filepath.FromSlash(rel))
}

func preservationParseModel(t *testing.T, document []byte) *pipeline.Pipeline {
	t.Helper()
	model, _, err := pipeline.Parse(document)
	if err != nil {
		t.Fatalf("the pipeline does not parse: %v", err)
	}
	return model
}

func preservationMkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

func preservationWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	preservationMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func preservationRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func preservationSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// preservationProblem is the problem a run's error carries, checking the
// report holds the same one.
func preservationProblem(t *testing.T, report codegen.Report, err error, want codegen.ProblemKind) codegen.Problem {
	t.Helper()
	var failure *codegen.Error
	if !errors.As(err, &failure) {
		t.Fatalf("want a *codegen.Error, got %v (%+v)", err, report)
	}
	if report.Problem == nil || *report.Problem != failure.Problem {
		t.Fatalf("the report's problem %+v is not the error's %+v", report.Problem, failure.Problem)
	}
	if failure.Problem.Kind != want {
		t.Fatalf("problem kind %s, want %s; report %+v", failure.Problem.Kind, want, report)
	}
	return failure.Problem
}

func preservationStatus(t *testing.T, report codegen.Report, path string) codegen.Status {
	t.Helper()
	for _, file := range report.Files {
		if file.Path == path {
			return file.Status
		}
	}
	t.Fatalf("%q is not in the report %+v", path, report.Files)
	return ""
}

// preservationStatuses is the report as a path-to-status map, for exact
// comparisons of a run's whole answer.
func preservationStatuses(report codegen.Report) map[string]codegen.Status {
	out := map[string]codegen.Status{}
	for _, file := range report.Files {
		out[file.Path] = file.Status
	}
	return out
}

func preservationWantStatuses(t *testing.T, report codegen.Report, want map[string]codegen.Status) {
	t.Helper()
	got := preservationStatuses(report)
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("statuses: got %v, want %v", got, want)
	}
}

// preservationGeneratedContents is what gen emits for model, by path: the
// reference bytes a landed file is compared with, from the real generator.
func preservationGeneratedContents(t *testing.T, gen codegen.Generator, model *pipeline.Pipeline) map[string][]byte {
	t.Helper()
	files, err := gen.Generate(model)
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string][]byte, len(files))
	for _, file := range files {
		out[file.Path] = bytes.Clone(file.Content)
	}
	return out
}

// preservationSnapshot is a whole-tree byte snapshot: map from slash path
// (relative to root) to the file's exact bytes. Directories appear as
// "path/" keys and links as their target, so a created or removed entry
// shows. skipRel, when set, is a slash directory relative to root left out
// entirely (generated/, for the outside snapshot). This is the snapshot
// idiom of codegen's helpers_test.go (sourcetest.Snapshot there) in local
// form: the same shape, written here rather than importing another
// package's test helper across packages.
func preservationSnapshot(t *testing.T, root, skipRel string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if slash == "." {
			return nil
		}
		if skipRel != "" && (slash == skipRel || strings.HasPrefix(slash, skipRel+"/")) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			out[slash] = []byte("symlink\x00" + target)
		case entry.IsDir():
			out[slash+"/"] = nil
		case info.Mode().IsRegular():
			out[slash] = preservationRead(t, path)
		default:
			out[slash] = []byte(info.Mode().String())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// preservationAssertSameTree fails when after differs from before at any
// path not in changed (the files the operation is defined to touch,
// enumerated per case), listing each difference by path and hash.
func preservationAssertSameTree(t *testing.T, what string, before, after map[string][]byte, changed ...string) {
	t.Helper()
	skip := map[string]bool{}
	for _, path := range changed {
		skip[path] = true
	}
	var differences []string
	describe := func(_ string, data []byte, present bool) string {
		if !present {
			return "absent"
		}
		if data == nil {
			return "directory"
		}
		return fmt.Sprintf("%d bytes sha256:%s", len(data), preservationSHA256(data)[:12])
	}
	seen := map[string]bool{}
	for path, data := range before {
		seen[path] = true
		if skip[path] {
			continue
		}
		other, present := after[path]
		if !present || !bytes.Equal(data, other) {
			differences = append(differences, fmt.Sprintf("%s: %s -> %s", path, describe(path, data, true), describe(path, other, present)))
		}
	}
	for path, data := range after {
		if seen[path] || skip[path] {
			continue
		}
		differences = append(differences, fmt.Sprintf("%s: created (%s)", path, describe(path, data, true)))
	}
	sort.Strings(differences)
	if len(differences) > 0 {
		t.Fatalf("%s changed outside its defined set:\n%s", what, strings.Join(differences, "\n"))
	}
}

// whole is a snapshot of the fixture root, generated/ included.
func (f *preservationFixture) whole(t *testing.T) map[string][]byte {
	t.Helper()
	return preservationSnapshot(t, f.root, "")
}

// outside is a snapshot of the fixture root except generated/: pipeline.yaml,
// src/ (the blob included), and the root's own README.md.
func (f *preservationFixture) outside(t *testing.T) map[string][]byte {
	t.Helper()
	return preservationSnapshot(t, f.root, f.directory+"/"+codegen.GeneratedDir)
}

// assertBlob is case 5's assertion, made after every operation in every
// case: the non-UTF-8 fixture byte-identical.
func (f *preservationFixture) assertBlob(t *testing.T) {
	t.Helper()
	got := preservationRead(t, f.pipePath("src/blob.bin"))
	if !bytes.Equal(got, f.blob) {
		t.Fatalf("src/blob.bin changed: sha256 %s, want %s", preservationSHA256(got), preservationSHA256(f.blob))
	}
}

// assertManifestMatchesDisk parses generated/kpv-manifest.json and fails
// unless it is version 1, sorted, duplicate-free, and every entry's hash
// matches the bytes on disk at its path. It is only called in states where
// the manifest is expected to describe the disk exactly (a clean landed
// run, or an interrupted run whose manifest was written last); a
// hand-edited file's entry by design names its generated hash, not the
// edit, and conflict states assert the manifest's bytes unchanged instead.
func (f *preservationFixture) assertManifestMatchesDisk(t *testing.T) {
	t.Helper()
	for _, entry := range f.manifest(t) {
		data := preservationRead(t, f.generatedPath(entry.Path))
		if got := preservationSHA256(data); got != entry.SHA256 {
			t.Fatalf("manifest entry %s hashes %s, disk hashes %s", entry.Path, entry.SHA256, got)
		}
	}
}

type preservationManifestEntry struct {
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Orphaned bool   `json:"orphaned,omitempty"`
}

// manifest parses the fixture's manifest, holding its shape (version,
// sorted, unique paths, hash-shaped entries) to the format codegen writes.
func (f *preservationFixture) manifest(t *testing.T) []preservationManifestEntry {
	t.Helper()
	raw := preservationRead(t, f.generatedPath(codegen.ManifestName))
	var document struct {
		Version int                         `json:"version"`
		Files   []preservationManifestEntry `json:"files"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("the manifest does not parse: %v", err)
	}
	if document.Version != codegen.ManifestVersion {
		t.Fatalf("the manifest's version is %d, want %d", document.Version, codegen.ManifestVersion)
	}
	for i, entry := range document.Files {
		if len(entry.SHA256) != 64 {
			t.Fatalf("manifest entry %s hashes %q, not a SHA-256", entry.Path, entry.SHA256)
		}
		if i > 0 && document.Files[i-1].Path >= entry.Path {
			t.Fatalf("the manifest is not sorted and unique at %s", entry.Path)
		}
	}
	return document.Files
}

// cancellingGenerator wraps a real generator and cancels ctx the moment it
// is invoked, before delegating: the deterministic cancel-during-generation
// seam (case 3). Run checks ctx before each write, so nothing is written.
type cancellingGenerator struct {
	inner  codegen.Generator
	cancel context.CancelFunc
}

func (g cancellingGenerator) Name() string { return g.inner.Name() }

func (g cancellingGenerator) Generate(model *pipeline.Pipeline) ([]codegen.File, error) {
	g.cancel()
	return g.inner.Generate(model)
}

// skipIfRootPortable skips a chmod-based write failure when permission bits
// do not stop this process (root), as codegen's interrupt tests do.
func preservationSkipIfRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("permission bits do not stop root, so the between-writes failure cannot be planted")
	}
}
