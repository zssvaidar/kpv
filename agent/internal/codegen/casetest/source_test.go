// Structural tests: casetest is pure and test-only. They read the source,
// because an import is not observable from behaviour.

package casetest

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageIsPure(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/pipeline": true, module + "/internal/runtimecontract": true,
		module + "/internal/expression": true, module + "/internal/codegen": true,
	}
	_, files := sourcetest.Files(t, ".")
	for name, file := range files {
		for _, path := range sourcetest.ImportPaths(t, file) {
			first, _, _ := strings.Cut(path, "/")
			switch {
			case strings.HasPrefix(path, module) && !allowed[path]:
				t.Errorf("%s imports %s", name, path)
			case !strings.HasPrefix(path, module) && strings.Contains(first, "."):
				t.Errorf("%s imports %s, which is not the standard library", name, path)
			case path == "os", path == "os/exec", path == "path/filepath", path == "io/fs",
				path == "io/ioutil", path == "syscall", path == "embed", path == "net" || strings.HasPrefix(path, "net/"):
				t.Errorf("%s imports %s; casetest is handed the case files' bytes and runs nothing", name, path)
			}
		}
	}
}

func TestOnlyTestFilesImportThisPackage(t *testing.T) {
	t.Parallel()
	self := module + "/internal/codegen/casetest"
	err := filepath.WalkDir("../../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		for _, imported := range sourcetest.ImportPaths(t, sourcetest.File(t, path)) {
			if imported == self {
				t.Errorf("%s imports casetest; only _test.go files may", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
