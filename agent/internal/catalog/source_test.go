// Structural tests: which packages this one may use, and which may use it.
// They read the non-test source, because an import is not observable from
// behaviour.

package catalog

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageImportsOnlyProjectfsPipelineGittrackAndSecretsFromTheAgent(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/projectfs": true, module + "/internal/pipeline": true, module + "/internal/gittrack": true,
		module + "/internal/secrets": true,
	}
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && !allowed[path] {
			t.Errorf("internal/catalog imports %s", path)
		}
		// The standard library only, apart from the agent packages above.
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/catalog imports %s, which is not the standard library", path)
		}
		// Every filesystem operation goes through the guard.
		if path == "os" || path == "path/filepath" || path == "os/exec" || path == "syscall" {
			t.Errorf("internal/catalog imports %s; its filesystem access is the guard's", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/catalog no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

// The packages below catalog do not reach up into it, and the HTTP API may
// hold a catalog but the codegen and secrets packages, which are handed a
// pipeline directory by their caller, do not look one up themselves.
func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"../projectfs", "../pipeline", "../codegen", "../secrets", "../channel", "../gittrack"} {
		if sourcetest.Imports(t, directory)[module+"/internal/catalog"] {
			t.Errorf("%s imports internal/catalog", directory)
		}
	}
}
