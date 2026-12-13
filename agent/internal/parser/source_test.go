// Structural test: the harness takes bytes and never a path. No behaviour
// shows that, so this package's imports do.

package parser

import (
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

func TestTheHarnessTakesBytesAndNeverAPath(t *testing.T) {
	t.Parallel()
	_, files := sourcetest.Files(t, ".")
	importsProcess := false
	for name, file := range files {
		for _, path := range sourcetest.ImportPaths(t, file) {
			switch {
			case path == "os", path == "path/filepath", path == "io/fs", path == "io/ioutil":
				t.Errorf("%s imports %s; the harness is handed bytes the caller read through the path guard, never a path", name, path)
			case path == "github.com/zssvaidar/kpv/agent/internal/process":
				importsProcess = true
			case strings.HasPrefix(path, "github.com/zssvaidar/kpv/"):
				t.Errorf("%s imports %s; internal/parser imports no agent package but internal/process", name, path)
			}
		}
	}
	if len(files) < 3 || !importsProcess {
		t.Fatalf("parsed %d files and saw internal/process imported: %v; this test is looking at the wrong thing", len(files), importsProcess)
	}
}
