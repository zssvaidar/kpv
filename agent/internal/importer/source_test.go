// Structural tests: which packages this one may use, and which may use
// it. They read the non-test source, because an import is not observable
// from behaviour.

package importer

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// Import imports the catalog (listing and pinning importable
// directories), detect (the report), mapping (the mapped pipeline),
// parser (the harness its values run in), pipeline (the mapped
// pipeline's language words), prereq (an unavailable parser program's
// sentence) and projectfs (the pinned reads), and nothing else in the
// agent. The parsers themselves arrive as values from cmd/agent, so no
// parser package is imported here, and no file is reached except through
// the catalog's pin and projectfs paths.
func TestThisPackageImportsOnlyItsServices(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/catalog":   true,
		module + "/internal/detect":    true,
		module + "/internal/mapping":   true,
		module + "/internal/parser":    true,
		module + "/internal/pipeline":  true,
		module + "/internal/prereq":    true,
		module + "/internal/projectfs": true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/importer imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/importer imports %s, which is not the standard library", path)
		}
		switch path {
		case "os", "path/filepath", "io/ioutil", "os/exec", "syscall", "embed":
			t.Errorf("internal/importer imports %s; import reaches files only through the catalog's pins and projectfs, and processes only through the parser harness", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/importer no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, lower := range []string{"projectfs", "pipeline", "catalog", "detect", "mapping", "parser", "prereq", "pythonparser", "tsparser", "goparser", "channel", "connections", "workcopy", "generated", "deploy"} {
		if sourcetest.Imports(t, filepath.Join("..", lower))[module+"/internal/importer"] {
			t.Errorf("internal/%s imports internal/importer", lower)
		}
	}
	// httpapi holds the service: it must import it, or the test above is
	// looking at the wrong thing.
	if !sourcetest.Imports(t, filepath.Join("..", "httpapi"))[module+"/internal/importer"] {
		t.Error("internal/httpapi does not import internal/importer, so the import routes are not wired through this package")
	}
}
