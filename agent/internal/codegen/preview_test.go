// Preview's edges that the HTTP route cannot reach with the Python
// generator: a generated side that is not text, a disk side over the cap,
// and an orphan replaced by a directory. The route-level behaviour (hashes
// and texts against fixture bytes, through the real generator) is held in
// internal/httpapi/generated_test.go.

package codegen

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func previewOK(t *testing.T, p *project, generators ...Generator) []PreviewFile {
	t.Helper()
	files, err := Preview(context.Background(), p.dir, model("orders"), generators...)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	return files
}

func previewed(t *testing.T, files []PreviewFile, path string) PreviewFile {
	t.Helper()
	for _, file := range files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("%q is not previewed in %+v", path, files)
	return PreviewFile{}
}

func TestPreviewShowsConflictsWithTheDiskHashAndBothTexts(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{
		"a.txt":     "gen a\n",
		"clean.txt": "gen clean\n",
	}))
	write(t, p.generated("a.txt"), "my edit\n")
	write(t, p.generated("b.txt"), "mine b\n")
	if err := os.MkdirAll(p.generated("dirfile.txt"), 0o755); err != nil {
		t.Fatal(err)
	}

	before := p.whole(t)
	files := previewOK(t, p, emitting(map[string]string{
		"a.txt":       "gen a2\n",
		"b.txt":       "gen b\n",
		"clean.txt":   "gen clean\n",
		"dirfile.txt": "gen dir\n",
		"new.txt":     "gen new\n",
	}))
	sameSnapshot(t, "the tree after a preview", before, p.whole(t))

	if len(files) != 3 {
		t.Fatalf("previewed %+v, want the three conflicts", files)
	}
	modified := previewed(t, files, "a.txt")
	if modified.Status != StatusModified || modified.ExpectedSHA256 != hashOf([]byte("my edit\n")) ||
		modified.DiskText == nil || *modified.DiskText != "my edit\n" ||
		modified.GeneratedText == nil || *modified.GeneratedText != "gen a2\n" {
		t.Errorf("modified previewed as %+v", modified)
	}
	unowned := previewed(t, files, "b.txt")
	if unowned.Status != StatusUnowned || unowned.ExpectedSHA256 != hashOf([]byte("mine b\n")) ||
		unowned.DiskText == nil || *unowned.DiskText != "mine b\n" ||
		unowned.GeneratedText == nil || *unowned.GeneratedText != "gen b\n" {
		t.Errorf("unowned previewed as %+v", unowned)
	}
	notRegular := previewed(t, files, "dirfile.txt")
	if notRegular.Status != StatusNotRegularFile || notRegular.ExpectedSHA256 != "" ||
		notRegular.DiskText != nil || notRegular.GeneratedText != nil {
		t.Errorf("a directory previewed as %+v, want no hash and no texts", notRegular)
	}
	for i := 1; i < len(files); i++ {
		if files[i-1].Path >= files[i].Path {
			t.Fatalf("the preview is not sorted by path: %+v", files)
		}
	}
}

func TestPreviewOrphansAndIneligibleTexts(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{
		"keep.txt": "keep\n",
		"old.txt":  "old gen\n",
	}))
	big := strings.Repeat("x", maxPreviewTextBytes+1)
	write(t, p.generated("bin.txt"), "\xff\xfe binary")
	write(t, p.generated("big.txt"), big)
	write(t, p.generated("genbin.txt"), "mine\n")

	files := previewOK(t, p, emitting(map[string]string{
		"keep.txt":   "keep\n",
		"bin.txt":    "gen bin\n",
		"big.txt":    "gen big\n",
		"genbin.txt": "\xff\xfe generated",
	}))

	orphan := previewed(t, files, "old.txt")
	if orphan.Status != StatusOrphaned || orphan.ExpectedSHA256 != hashOf([]byte("old gen\n")) ||
		orphan.DiskText == nil || *orphan.DiskText != "old gen\n" || orphan.GeneratedText != nil {
		t.Errorf("orphan previewed as %+v, want its hash and disk text only", orphan)
	}
	for path, want := range map[string]string{
		"bin.txt":    "\xff\xfe binary",
		"big.txt":    big,
		"genbin.txt": "mine\n",
	} {
		file := previewed(t, files, path)
		if file.Status != StatusUnowned || file.ExpectedSHA256 != hashOf([]byte(want)) ||
			file.DiskText != nil || file.GeneratedText != nil {
			t.Errorf("%s previewed as %+v, want unowned with its hash and no texts", path, file)
		}
	}
}

func TestPreviewAnOrphanReplacedByADirectoryHasNoHash(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{
		"keep.txt": "keep\n",
		"old.txt":  "old gen\n",
	}))
	if err := os.Remove(p.generated("old.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.generated("old.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := previewOK(t, p, emitting(map[string]string{"keep.txt": "keep\n"}))
	orphan := previewed(t, files, "old.txt")
	if orphan.Status != StatusOrphaned || orphan.ExpectedSHA256 != "" ||
		orphan.DiskText != nil || orphan.GeneratedText != nil {
		t.Errorf("a directory orphan previewed as %+v, want orphaned with nothing to act on", orphan)
	}
}

func TestPreviewWritesNothingAndReportsTheManifestProblem(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	before := p.whole(t)
	if files := previewOK(t, p, emitting(map[string]string{"a.txt": "gen\n"})); len(files) != 0 {
		t.Fatalf("a first preview with nothing on disk showed %+v", files)
	}
	sameSnapshot(t, "the tree after a preview with no generated/", before, p.whole(t))
	if exists(p.generated()) {
		t.Fatal("a preview created generated/")
	}

	write(t, p.generated(ManifestName), "{\"version\":2,\"files\":[]}\n")
	if _, err := Preview(context.Background(), p.dir, model("orders"), emitting(map[string]string{"a.txt": "gen\n"})); err == nil {
		t.Fatal("a preview over a version 2 manifest succeeded")
	} else {
		var failure *Error
		if !errors.As(err, &failure) || failure.Problem.Kind != ProblemManifestUnknownVersion {
			t.Fatalf("want manifestUnknownVersion, got %v", err)
		}
	}
}
