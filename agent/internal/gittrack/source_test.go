// Structural tests: what this package may use. They read the non-test
// source, because an import is not observable from behaviour.

package gittrack

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/zssvaidar/kpv/agent"

func imports(t *testing.T, directory string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	parsed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(directory, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		parsed++
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			out[path] = true
		}
	}
	if parsed == 0 {
		t.Fatalf("no source files in %s", directory)
	}
	return out
}

// The index is read in process through the guard: from the agent only
// internal/projectfs, the standard library otherwise, and nothing that
// reaches a file or starts a process by itself.
func TestThisPackageImportsOnlyProjectfsFromTheAgentAndNoFilesystemOrProcessPackage(t *testing.T) {
	t.Parallel()
	found := imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && path != module+"/internal/projectfs" {
			t.Errorf("internal/gittrack imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/gittrack imports %s, which is not the standard library", path)
		}
		switch {
		case path == "os", path == "path/filepath", path == "io/ioutil", path == "os/exec", path == "syscall",
			path == "plugin", path == "net", strings.HasPrefix(path, "net/"):
			t.Errorf("internal/gittrack imports %s; its filesystem access is the guard's and it starts nothing", path)
		}
	}
	if !found[module+"/internal/projectfs"] {
		t.Error("internal/gittrack no longer imports internal/projectfs, so this test is looking at the wrong thing")
	}
}

func TestThePackagesBelowItDoNotImportIt(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"../projectfs", "../pipeline", "../secrets", "../codegen", "../channel"} {
		if imports(t, directory)[module+"/internal/gittrack"] {
			t.Errorf("%s imports internal/gittrack", directory)
		}
	}
}
