// Structural tests: what this package may use. They read the non-test
// source, because an import is not observable from behaviour.

package manifests

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// Every read goes through the guard: from the agent only internal/projectfs
// (so not internal/process), the standard library otherwise, nothing that
// reaches a file or starts a process by itself, and no logger: the package
// logs nothing.
func TestThisPackageImportsOnlyProjectfsFromTheAgentAndNoFilesystemProcessOrLogPackage(t *testing.T) {
	t.Parallel()
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && path != module+"/internal/projectfs" {
			t.Errorf("internal/manifests imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/manifests imports %s, which is not the standard library", path)
		}
		switch {
		case path == "os", path == "path/filepath", path == "io/ioutil", path == "os/exec", path == "syscall",
			path == "plugin", path == "net", strings.HasPrefix(path, "net/"), path == "log", path == "log/slog",
			path == module+"/internal/process":
			t.Errorf("internal/manifests imports %s; its filesystem access is the guard's, it starts nothing and logs nothing", path)
		}
	}
	if !found[module+"/internal/projectfs"] {
		t.Error("internal/manifests no longer imports internal/projectfs, so this test is looking at the wrong thing")
	}
}

func TestThePackagesBelowItDoNotImportIt(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"../projectfs", "../pipeline", "../codegen", "../channel"} {
		if sourcetest.Imports(t, directory)[module+"/internal/manifests"] {
			t.Errorf("%s imports internal/manifests", directory)
		}
	}
}
