// Structural tests: which packages this one may use, and which may use
// it. They read the non-test source, because an import is not observable
// from behaviour.

package generated

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageImportsOnlyCatalogCodegenPipelineAndProjectfs(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/catalog":   true,
		module + "/internal/codegen":   true,
		module + "/internal/pipeline":  true,
		module + "/internal/projectfs": true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/generated imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/generated imports %s, which is not the standard library", path)
		}
		switch path {
		case "os", "path/filepath", "io/fs", "io/ioutil", "os/exec", "syscall":
			t.Errorf("internal/generated imports %s; its filesystem access is the guard's, through catalog and codegen", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/generated no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, lower := range []string{"projectfs", "pipeline", "catalog", "codegen", "channel", "connections", "workcopy"} {
		if sourcetest.Imports(t, filepath.Join("..", lower))[module+"/internal/generated"] {
			t.Errorf("internal/%s imports internal/generated", lower)
		}
	}
	// httpapi holds the service: it must import it, or the test above is
	// looking at the wrong thing.
	if !sourcetest.Imports(t, filepath.Join("..", "httpapi"))[module+"/internal/generated"] {
		t.Error("internal/httpapi does not import internal/generated, so the routes are not wired through this package")
	}
}
