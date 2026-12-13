// Structural test: the contract is a leaf. Every package may use its
// constants, so it imports nothing from the agent and nothing but the
// standard library, and no file, process or network package.

package runtimecontract

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

func TestTheContractImportsOnlyTheStandardLibrary(t *testing.T) {
	t.Parallel()
	_, files := sourcetest.Files(t, ".")
	for name, file := range files {
		for _, path := range sourcetest.ImportPaths(t, file) {
			first, _, _ := strings.Cut(path, "/")
			switch {
			case strings.Contains(first, "."):
				t.Errorf("%s imports %s; internal/runtimecontract imports nothing from the agent and only the standard library", name, path)
			case path == "os", path == "io/fs", path == "io/ioutil", path == "path/filepath", path == "embed",
				path == "os/exec", path == "syscall", path == "net", path == "plugin", path == "unsafe",
				strings.HasPrefix(path, "net/"):
				t.Errorf("%s imports %s; the contract reads no file, starts no process and serves nothing", name, path)
			}
		}
	}
}
