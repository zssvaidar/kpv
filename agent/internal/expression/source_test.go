// Structural test: the language is a leaf. Every package may parse and
// render with it, so it imports nothing from the agent and nothing but the
// standard library, and no file, process or network package.

package expression_test

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestTheLanguageImportsOnlyTheStandardLibrary(t *testing.T) {
	t.Parallel()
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
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			first, _, _ := strings.Cut(path, "/")
			switch {
			case strings.Contains(first, "."):
				t.Errorf("%s imports %s; internal/expression imports nothing from the agent and only the standard library", name, path)
			case path == "os", path == "io/fs", path == "io/ioutil", path == "path/filepath", path == "embed",
				path == "os/exec", path == "syscall", path == "net", path == "plugin", path == "unsafe",
				strings.HasPrefix(path, "net/"):
				t.Errorf("%s imports %s; the language reads no file, starts no process and serves nothing", name, path)
			}
		}
	}
	if sources == 0 {
		t.Fatal("no non-test source found, so this test is looking at the wrong directory")
	}
}
