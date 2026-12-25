// Structural tests: which packages this one may use, and which may use it.
// They read the non-test source, because an import is not observable from
// behaviour.

package conflicts

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// Conflicts imports the catalog (the guarded source reads and the opened
// pipeline's language), mapping (the remap at every trigger), parser (the
// harness its values run in and the unparseable status) and pipeline (the
// mapped pipeline and its language words), and nothing else in the agent. The
// parsers themselves arrive as values from cmd/agent, so no parser package is
// imported here, no file is reached except through the catalog's guarded
// reads, and nothing in it can write.
func TestThisPackageImportsOnlyItsServices(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/catalog":  true,
		module + "/internal/mapping":  true,
		module + "/internal/parser":   true,
		module + "/internal/pipeline": true,
		// projectfs only for the root's reason kind, which rides an error;
		// nothing here opens a path itself.
		module + "/internal/projectfs": true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/conflicts imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/conflicts imports %s, which is not the standard library", path)
		}
		switch path {
		case "os", "io/fs", "io/ioutil", "path/filepath", "os/exec", "syscall", "embed", "net", "net/http":
			t.Errorf("internal/conflicts imports %s; it reaches files only through the catalog's guarded reads and processes only through the parser harness", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/conflicts no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

// Nothing below this package imports it, and internal/workcopy in particular
// does not: the apply gate is a pre-check in internal/httpapi, so there is no
// workcopy -> conflicts import and workcopy itself is unchanged by #44.
func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, lower := range []string{
		"projectfs", "pipeline", "catalog", "mapping", "parser", "detect", "prereq",
		"pythonparser", "tsparser", "goparser", "channel", "connections", "workcopy",
		"generated", "deploy", "importer", "codegen", "sample", "replay", "probe",
	} {
		if sourcetest.Imports(t, filepath.Join("..", lower))[module+"/internal/conflicts"] {
			t.Errorf("internal/%s imports internal/conflicts", lower)
		}
	}
	// httpapi holds the service: it must import it, or the test above is
	// looking at the wrong thing.
	if !sourcetest.Imports(t, filepath.Join("..", "httpapi"))[module+"/internal/conflicts"] {
		t.Error("internal/httpapi does not import internal/conflicts, so the conflict routes and the apply gate are not wired through this package")
	}
}
