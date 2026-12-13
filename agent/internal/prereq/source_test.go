// Structural test: internal/prereq reaches a process only through
// internal/process and never touches the filesystem, and no route package
// imports it yet (#111).

package prereq

import (
	"go/ast"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const thisPackage = "github.com/zssvaidar/kpv/agent/internal/prereq"

// importsOf answers every import of the .go files in dir, by file name.
func importsOf(t *testing.T, dir string, tests bool) map[string][]string {
	t.Helper()
	var files map[string]*ast.File
	if tests {
		_, files = sourcetest.FilesIncludingTests(t, dir)
	} else {
		_, files = sourcetest.Files(t, dir)
	}
	out := map[string][]string{}
	for name, file := range files {
		out[name] = sourcetest.ImportPaths(t, file)
	}
	return out
}

func TestPrereqImportsOnlyInternalProcess(t *testing.T) {
	t.Parallel()
	files := importsOf(t, ".", false)
	importsProcess := false
	for name, imports := range files {
		for _, path := range imports {
			switch {
			case path == "os", path == "path/filepath", path == "io/fs", path == "io/ioutil", path == "os/exec", path == "syscall":
				t.Errorf("%s imports %s; internal/prereq reaches a process only through internal/process and no file at all", name, path)
			case path == "github.com/zssvaidar/kpv/agent/internal/process":
				importsProcess = true
			case strings.HasPrefix(path, "github.com/zssvaidar/kpv/"):
				t.Errorf("%s imports %s; internal/prereq imports no agent package but internal/process", name, path)
			}
		}
	}
	if len(files) == 0 || !importsProcess {
		t.Fatalf("read %d files and saw internal/process imported: %v; this test is looking at the wrong thing", len(files), importsProcess)
	}
}

func TestNoRoutePackageImportsPrereq(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"../httpapi", "../channel"} {
		files := importsOf(t, dir, true)
		if len(files) == 0 {
			t.Fatalf("read no files in %s; this test is looking at the wrong thing", dir)
		}
		for name, imports := range files {
			for _, path := range imports {
				if path == thisPackage {
					t.Errorf("%s/%s imports internal/prereq; no route serves the report until #111", dir, name)
				}
			}
		}
	}
}
