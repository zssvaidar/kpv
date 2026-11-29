// Structural tests: casetest is pure and test-only. They read the source,
// because an import is not observable from behaviour.

package casetest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/zssvaidar/kpv/agent"

func fileImports(t *testing.T, path string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, spec := range file.Imports {
		imported, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, imported)
	}
	return out
}

func TestThisPackageIsPure(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/pipeline": true, module + "/internal/runtimecontract": true,
		module + "/internal/expression": true, module + "/internal/codegen": true,
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	sources := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		sources++
		for _, path := range fileImports(t, name) {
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
	if sources == 0 {
		t.Fatal("no non-test source found")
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
		for _, imported := range fileImports(t, path) {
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
