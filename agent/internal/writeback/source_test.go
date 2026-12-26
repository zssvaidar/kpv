// Structural test: the write-back is a pure transform over bytes. Purity is
// not observable from behaviour, so this package's imports are what show it:
// from the agent only internal/mapping, internal/parser and
// internal/pipeline, and no file, process or network package.

package writeback

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

func TestTheWriteBackIsAPureTransform(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{
		module + "/internal/mapping":  true,
		module + "/internal/parser":   true,
		module + "/internal/pipeline": true,
	}
	found := map[string]bool{}
	_, files := sourcetest.Files(t, ".")
	for name, file := range files {
		for _, path := range sourcetest.ImportPaths(t, file) {
			found[path] = true
			if strings.HasPrefix(path, module) && !allowed[path] {
				t.Errorf("%s imports %s; internal/writeback imports only internal/mapping, internal/parser and internal/pipeline from the agent", name, path)
			}
			switch {
			case path == "os", path == "io/fs", path == "io/ioutil", path == "path/filepath", path == "embed",
				path == "os/exec", path == "syscall", path == "net", path == "plugin", path == "go/build", path == "go/importer",
				strings.HasPrefix(path, "net/"), strings.HasPrefix(path, "golang.org/x/sys"):
				t.Errorf("%s imports %s; the write-back reads no file, starts no process, builds nothing and serves nothing", name, path)
			}
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/writeback no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}
