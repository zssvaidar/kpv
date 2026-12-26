// Structural tests: which packages this one may use, which may use it, and
// that it is the one package besides internal/workcopy that stages an
// import. They read the non-test source, because an import or a call is not
// observable from behaviour.

package importedit

import (
	"go/ast"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// Importedit joins the importer (only an offered entry point is read and
// mapped), conflicts (the gate, the record of a staged edit and the resolve's
// writer), workcopy (staging), writeback (the edit itself), the catalog (a
// plan's file is read through its guarded read), parser (the harness its
// parsers run in) and pipeline (the mapped pipeline and its language words),
// and projectfs for the root's reason kind only. The parsers arrive as values
// from cmd/agent, so no parser package is imported, and no file, process or
// network package is either: every file is reached through the catalog, the
// importer and the working copy.
func TestThisPackageImportsOnlyItsServices(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/catalog":   true,
		module + "/internal/conflicts": true,
		module + "/internal/importer":  true,
		module + "/internal/parser":    true,
		module + "/internal/pipeline":  true,
		module + "/internal/workcopy":  true,
		module + "/internal/writeback": true,
		// projectfs only for the root's reason kind, which rides an error.
		module + "/internal/projectfs": true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/importedit imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/importedit imports %s, which is not the standard library", path)
		}
		switch path {
		case "os", "io/fs", "io/ioutil", "path/filepath", "embed", "os/exec", "syscall", "net", "net/http":
			t.Errorf("internal/importedit imports %s; it reaches files only through the catalog, the importer and the working copy, and processes only through the parser harness", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/importedit no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

// agentPackages is every package directory under internal/, nested ones
// included.
func agentPackages(t *testing.T) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir("..", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			return nil
		}
		matches, _ := filepath.Glob(filepath.Join(path, "*.go"))
		if len(matches) > 0 {
			out = append(out, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNoOtherPackageImportsThisOne(t *testing.T) {
	t.Parallel()
	for _, directory := range agentPackages(t) {
		name := filepath.ToSlash(filepath.Clean(directory))
		if name == "../importedit" || name == "../httpapi" {
			continue
		}
		if sourcetest.Imports(t, directory)[module+"/internal/importedit"] {
			t.Errorf("%s imports internal/importedit; only internal/httpapi and cmd/agent may", name)
		}
	}
}

// StageImported is named by internal/workcopy, which defines it, and by this
// package, and by no other non-test file in the agent.
func TestThisIsTheOnlyPackageThatStagesAnImport(t *testing.T) {
	t.Parallel()
	named := map[string]bool{}
	for _, directory := range append(agentPackages(t), filepath.Join("..", "..", "cmd", "agent")) {
		_, files := sourcetest.Files(t, directory)
		for _, file := range files {
			ast.Inspect(file, func(node ast.Node) bool {
				if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "StageImported" {
					named[filepath.ToSlash(filepath.Clean(directory))] = true
				}
				return true
			})
		}
	}
	if !named["../importedit"] {
		t.Error("internal/importedit does not name StageImported, so this test is looking at the wrong thing")
	}
	for directory := range named {
		if directory != "../importedit" && directory != "../workcopy" {
			t.Errorf("%s names StageImported; only internal/importedit stages an import", directory)
		}
	}
}
