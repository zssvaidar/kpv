// Structural test: the mapping is a pure transform. Purity is not observable
// from behaviour, so this package's imports are what show it: from the agent
// only internal/parser and internal/pipeline, and no file, process or HTTP
// package.

package mapping

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestTheMappingIsAPureTransform(t *testing.T) {
	t.Parallel()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{module + "/internal/parser": true, module + "/internal/pipeline": true}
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
			if strings.HasPrefix(path, module) && !allowed[path] {
				t.Errorf("%s imports %s; internal/mapping imports only internal/parser and internal/pipeline from the agent", name, path)
			}
			switch {
			case path == "os", path == "io/fs", path == "io/ioutil", path == "path/filepath", path == "embed",
				path == "os/exec", path == "syscall", path == "net", path == "plugin",
				strings.HasPrefix(path, "net/"), strings.HasPrefix(path, "golang.org/x/sys"):
				t.Errorf("%s imports %s; the mapping reads no file, starts no process and serves nothing", name, path)
			}
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/mapping no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}
