// Structural tests: what this package may use. They read the non-test
// source, because an import is not observable from behaviour.

package gittrack

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// The index is read in process through the guard: from the agent only
// internal/projectfs, the standard library otherwise, and nothing that
// reaches a file or starts a process by itself.
func TestThisPackageImportsOnlyProjectfsFromTheAgentAndNoFilesystemOrProcessPackage(t *testing.T) {
	t.Parallel()
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && path != module+"/internal/projectfs" {
			t.Errorf("internal/gittrack imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/gittrack imports %s, which is not the standard library", path)
		}
		switch {
		case path == "os", path == "path/filepath", path == "io/ioutil", path == "os/exec", path == "syscall",
			path == "plugin", path == "net", strings.HasPrefix(path, "net/"):
			t.Errorf("internal/gittrack imports %s; its filesystem access is the guard's and it starts nothing", path)
		}
	}
	if !found[module+"/internal/projectfs"] {
		t.Error("internal/gittrack no longer imports internal/projectfs, so this test is looking at the wrong thing")
	}
}

func TestThePackagesBelowItDoNotImportIt(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"../projectfs", "../pipeline", "../secrets", "../codegen", "../channel"} {
		if sourcetest.Imports(t, directory)[module+"/internal/gittrack"] {
			t.Errorf("%s imports internal/gittrack", directory)
		}
	}
}
