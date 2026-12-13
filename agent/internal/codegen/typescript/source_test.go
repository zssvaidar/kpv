// Structural test: what the generator may use. It reads the non-test
// source, because an import is not observable from behaviour.

package typescript

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageImportsOnlyCodegenPipelineRuntimecontractAndExpression(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/codegen": true, module + "/internal/pipeline": true,
		module + "/internal/runtimecontract": true, module + "/internal/expression": true,
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			found[path] = true
			first, _, _ := strings.Cut(path, "/")
			switch {
			case strings.HasPrefix(path, module) && !allowed[path]:
				t.Errorf("%s imports %s", name, path)
			case !strings.HasPrefix(path, module) && strings.Contains(first, "."):
				t.Errorf("%s imports %s, which is not the standard library", name, path)
			case path == "os", path == "path/filepath", path == "os/exec", path == "syscall", path == "io/fs":
				t.Errorf("%s imports %s; the generator is pure and codegen.Run writes", name, path)
			}
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("no source imports %s, so this test is looking at the wrong thing", path)
		}
	}
}
