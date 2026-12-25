// Structural tests: which packages this one may use, and which may use
// it. They read the non-test source, because an import is not observable
// from behaviour.

package deploy

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// Deploy imports the codegen framework only, never a generator package:
// the runtime, image and compose generators arrive as values from
// cmd/agent, and compose's ProjectName as a ProjectNamer func. Likewise
// it imports the parser harness, never a parser package: the parsers
// validation runs arrive as values from cmd/agent. It
// reaches no filesystem of its own (catalog, codegen, connectionenv and
// the guard do), and starts nothing but process's table entries.
func TestThisPackageImportsOnlyTheFrameworkAndItsServices(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/catalog":       true,
		module + "/internal/codegen":       true,
		module + "/internal/connectionenv": true,
		module + "/internal/parser":        true,
		module + "/internal/pipeline":      true,
		module + "/internal/predeploy":     true,
		module + "/internal/prereq":        true,
		module + "/internal/process":       true,
		module + "/internal/projectfs":     true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/deploy imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/deploy imports %s, which is not the standard library", path)
		}
		switch path {
		case module + "/internal/pythonparser", module + "/internal/tsparser", module + "/internal/goparser":
			t.Errorf("internal/deploy imports %s; the parsers arrive as values from cmd/agent", path)
		case "os", "path/filepath", "io/fs", "io/ioutil", "os/exec", "syscall", "embed":
			t.Errorf("internal/deploy imports %s; deploy reaches files only through the guard and codegen, and processes only through internal/process", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/deploy no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, lower := range []string{"projectfs", "pipeline", "catalog", "codegen", "channel", "connections", "connectionenv", "prereq", "process", "secrets", "workcopy"} {
		if sourcetest.Imports(t, filepath.Join("..", lower))[module+"/internal/deploy"] {
			t.Errorf("internal/%s imports internal/deploy", lower)
		}
	}
	// httpapi holds the service: it must import it, or the test above is
	// looking at the wrong thing.
	if !sourcetest.Imports(t, filepath.Join("..", "httpapi"))[module+"/internal/deploy"] {
		t.Error("internal/httpapi does not import internal/deploy, so the deploy route is not wired through this package")
	}
}
