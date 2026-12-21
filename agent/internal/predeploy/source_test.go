// Structural test: which packages this one may use, and which may use
// it. The pre-deploy validation is a pure check over an opened pipeline
// document: it imports the pipeline validator and the standard library
// only, and reaches no file, process or network package.

package predeploy

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageImportsOnlyThePipelineValidator(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/pipeline": true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/predeploy imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/predeploy imports %s, which is not the standard library", path)
		}
		switch path {
		case "os", "path/filepath", "io/fs", "io/ioutil", "os/exec", "syscall", "embed", "net", "net/http", "plugin", "unsafe":
			t.Errorf("internal/predeploy imports %s; validation reads nothing, starts nothing and serves nothing", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/predeploy no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, lower := range []string{
		"projectfs", "pipeline", "catalog", "codegen", "channel", "connections",
		"connectionenv", "prereq", "process", "secrets", "workcopy", "httpapi",
	} {
		if sourcetest.Imports(t, filepath.Join("..", lower))[module+"/internal/predeploy"] {
			t.Errorf("internal/%s imports internal/predeploy", lower)
		}
	}
}
