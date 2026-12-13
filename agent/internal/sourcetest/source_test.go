// Structural test: this package is test-only. It reads the module's
// non-test source, because a production import of it is not observable
// from behaviour.

package sourcetest

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestOnlyTestFilesImportThisPackage(t *testing.T) {
	t.Parallel()
	self := "github.com/zssvaidar/kpv/agent/internal/sourcetest"
	err := filepath.WalkDir("../..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		for _, imported := range ImportPaths(t, File(t, path)) {
			if imported == self {
				t.Errorf("%s imports sourcetest; only _test.go files may", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
