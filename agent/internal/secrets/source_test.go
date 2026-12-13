// Structural tests: which packages this one may use, and which may use it.
// They read the non-test source, because an import is not observable from
// behaviour.

package secrets

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestThisPackageImportsOnlyProjectfsFromTheAgentAndNoFilesystemPackage(t *testing.T) {
	t.Parallel()
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && path != module+"/internal/projectfs" {
			t.Errorf("internal/secrets imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/secrets imports %s, which is not the standard library", path)
		}
		if path == "os" || path == "path/filepath" || path == "os/exec" || path == "syscall" {
			t.Errorf("internal/secrets imports %s; its filesystem access is the guard's", path)
		}
	}
	if !found[module+"/internal/projectfs"] {
		t.Error("internal/secrets no longer imports internal/projectfs, so this test is looking at the wrong thing")
	}
}

func TestThePackagesBelowItDoNotImportIt(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"../projectfs", "../pipeline", "../codegen", "../channel"} {
		if sourcetest.Imports(t, directory)[module+"/internal/secrets"] {
			t.Errorf("%s imports internal/secrets", directory)
		}
	}
}
