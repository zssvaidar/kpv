// Structural tests: which packages this one may use, which may use it, and
// that no HTTP route stages. They read the non-test source, because an
// import or a call is not observable from behaviour.

package workcopy

import (
	"go/ast"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageImportsOnlyCatalogAndProjectfsFromTheAgent(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{module + "/internal/catalog": true, module + "/internal/projectfs": true}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/workcopy imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/workcopy imports %s, which is not the standard library", path)
		}
		switch path {
		case "os", "path/filepath", "io/fs", "io/ioutil", "os/exec", "syscall":
			t.Errorf("internal/workcopy imports %s; its filesystem access is projectfs's and catalog's", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/workcopy no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, lower := range []string{"projectfs", "pipeline", "catalog", "codegen", "secrets", "channel", "connections", "process", "parser"} {
		if sourcetest.Imports(t, filepath.Join("..", lower))[module+"/internal/workcopy"] {
			t.Errorf("internal/%s imports internal/workcopy", lower)
		}
	}
}

// Staging is an in-process method that internal/importedit calls (#97) and
// #77 will; no HTTP route stages, the import edit route included, which
// calls that service. internal/httpapi may hold a *workcopy.Store to list, review,
// apply, restore and discard, but no selector in it names Stage or
// StageImported.
func TestHttpapiCallsNoStagingMethod(t *testing.T) {
	t.Parallel()
	httpapi := filepath.Join("..", "httpapi")
	if !sourcetest.Imports(t, httpapi)[module+"/internal/workcopy"] {
		t.Fatal("internal/httpapi does not import internal/workcopy, so this test is looking at the wrong thing")
	}
	_, files := sourcetest.Files(t, httpapi)
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.SelectorExpr:
				if node.Sel.Name == "Stage" || node.Sel.Name == "StageImported" {
					t.Errorf("internal/httpapi names %s, a staging method: no route stages", node.Sel.Name)
				}
			case *ast.Ident:
				if node.Name == "Stage" || node.Name == "StageImported" {
					t.Errorf("internal/httpapi names %s: no route stages", node.Name)
				}
			}
			return true
		})
	}
}
