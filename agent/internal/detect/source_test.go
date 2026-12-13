// Structural tests: what this package may use. They read the non-test
// source, because an import is not observable from behaviour.

package detect

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// Every read goes through the guard: from the agent only internal/projectfs
// and internal/manifests (so not internal/process), the standard library
// otherwise, nothing that reaches a file or starts a process by itself, and
// no logger: the package logs nothing.
func TestThisPackageImportsOnlyProjectfsAndManifestsFromTheAgentAndNoFilesystemProcessOrLogPackage(t *testing.T) {
	t.Parallel()
	found := sourcetest.Imports(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && path != module+"/internal/projectfs" && path != module+"/internal/manifests" {
			t.Errorf("internal/detect imports %s", path)
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/detect imports %s, which is not the standard library", path)
		}
		switch {
		case path == "os", path == "path/filepath", path == "io/ioutil", path == "os/exec", path == "syscall",
			path == "plugin", path == "net", strings.HasPrefix(path, "net/"), path == "log", path == "log/slog",
			path == module+"/internal/process":
			t.Errorf("internal/detect imports %s; its filesystem access is the guard's, it starts nothing and logs nothing", path)
		}
	}
	for _, want := range []string{"/internal/projectfs", "/internal/manifests"} {
		if !found[module+want] {
			t.Errorf("internal/detect no longer imports %s, so this test is looking at the wrong thing", want[1:])
		}
	}
}

// No route serves the report until #96, so internal/httpapi does not import
// it either.
func TestThePackagesBelowItAndTheRoutesDoNotImportIt(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"../projectfs", "../manifests", "../pipeline", "../codegen", "../channel", "../httpapi"} {
		if sourcetest.Imports(t, directory)[module+"/internal/detect"] {
			t.Errorf("%s imports internal/detect", directory)
		}
	}
}
