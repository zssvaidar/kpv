// Structural tests: what this package may use, and where a credential may be
// revealed. They read the non-test source, because an import is not
// observable from behaviour.

package connectionenv

import (
	"go/ast"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// From the agent only the connection store (#24), the .env writes (#23) and
// the variable table (#89); the standard library otherwise, and nothing that
// reaches a file, starts a process or talks to the network by itself: every
// file access is the secrets package's, through the guard (#6).
func TestThisPackageImportsOnlyConnectionsSecretsAndTheContract(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/connections":     true,
		module + "/internal/secrets":         true,
		module + "/internal/runtimecontract": true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/connectionenv imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/connectionenv imports %s, which is not the standard library", path)
		}
		switch {
		case path == "os", path == "path/filepath", path == "path", path == "io/fs", path == "io/ioutil",
			path == "os/exec", path == "syscall", path == "embed", path == "plugin", path == "net",
			strings.HasPrefix(path, "net/"):
			t.Errorf("internal/connectionenv imports %s; it reaches no file, starts nothing and opens no connection", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/connectionenv no longer imports %s, so these tests look at the wrong thing", path)
		}
	}
}

// The packages below it do not import it, and neither does the HTTP surface:
// deploy (#32) is its caller, and no route serves it.
func TestThePackagesBelowItDoNotImportIt(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{
		"../projectfs", "../pipeline", "../secrets", "../connections", "../catalog",
		"../codegen", "../channel", "../httpapi", "../runtimecontract",
	} {
		if sourcetest.Imports(t, directory)[module+"/internal/connectionenv"] {
			t.Errorf("%s imports internal/connectionenv", directory)
		}
	}
}

// A credential is taken apart in one file only, value.go, and only to see
// whether it fits in one variable and to encode it. Everything else carries
// it as a secrets.Secret, which the .env write is the next reader of.
func TestOnlyValueGoRevealsACredential(t *testing.T) {
	t.Parallel()
	callers := map[string][]string{}
	_, files := sourcetest.Files(t, ".")
	for name, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			function, ok := node.(*ast.FuncDecl)
			if !ok {
				return true
			}
			ast.Inspect(function, func(inner ast.Node) bool {
				if selector, ok := inner.(*ast.SelectorExpr); ok && selector.Sel.Name == "Reveal" {
					callers[name] = append(callers[name], function.Name.Name)
				}
				return true
			})
			return false
		})
	}
	for file, functions := range callers {
		if file != "value.go" {
			t.Errorf("Reveal is called from %s, in %v; only value.go may", file, functions)
		}
	}
	if len(callers["value.go"]) == 0 {
		t.Error("nothing in value.go calls Reveal, so this test looks at the wrong thing")
	}
}
