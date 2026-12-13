package sourcetest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// recordingTB stands in for a *testing.T where a reader's failure is the
// thing being checked: Helper does nothing and Fatal records instead of
// stopping the test.
type recordingTB struct {
	testing.TB
	fatal string
}

func (r *recordingTB) Helper() {}

func (r *recordingTB) Fatal(args ...any) { r.fatal = fmt.Sprint(args...) }

func (r *recordingTB) Fatalf(format string, args ...any) {
	r.fatal = fmt.Sprintf(format, args...)
}

func plant(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	write := func(name, source string) {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "package planted\n\nimport (\n\t\"fmt\"\n\t\"os\"\n)\n\nvar _, _ = fmt.Sprint, os.Args\n")
	write("b_test.go", "package planted\n\nimport \"strings\"\n\nvar _ = strings.Contains\n")
	write("sub/c.go", "package sub\n\nimport \"io\"\n\nvar _ = io.EOF\n")
	return directory
}

func TestImportsReadsOnlyTheNonTestFilesInTheDirectory(t *testing.T) {
	t.Parallel()
	found := Imports(t, plant(t))
	if len(found) != 2 || !found["fmt"] || !found["os"] {
		t.Fatalf("imports are %v, want fmt and os only: no _test.go file, no subdirectory", found)
	}
}

func TestFilesReadsOnlyTheNonTestFilesUnlessAskedOtherwise(t *testing.T) {
	t.Parallel()
	directory := plant(t)
	_, files := Files(t, directory)
	if len(files) != 1 || files["a.go"] == nil {
		t.Fatalf("files are %v, want a.go only", keys(files))
	}
	if got := ImportPaths(t, files["a.go"]); len(got) != 2 || got[0] != "fmt" || got[1] != "os" {
		t.Fatalf("a.go's imports are %v, want [fmt os] as written", got)
	}
	_, all := FilesIncludingTests(t, directory)
	if len(all) != 2 || all["b_test.go"] == nil {
		t.Fatalf("files including tests are %v, want a.go and b_test.go", keys(all))
	}
	if got := ImportPaths(t, File(t, filepath.Join(directory, "sub", "c.go"))); len(got) != 1 || got[0] != "io" {
		t.Fatalf("the subdirectory file's imports are %v, want [io]", got)
	}
}

func TestAnEmptyDirectoryFailsRatherThanScanningNothing(t *testing.T) {
	t.Parallel()
	fake := &recordingTB{}
	Imports(fake, t.TempDir())
	if fake.fatal == "" {
		t.Fatal("a directory with no non-test source was scanned without failing")
	}
}

func keys[V any](files map[string]V) []string {
	out := make([]string, 0, len(files))
	for name := range files {
		out = append(out, name)
	}
	return out
}
