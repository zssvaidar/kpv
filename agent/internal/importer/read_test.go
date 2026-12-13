// The candidate read, at its own surface: a file detection would never
// offer — over the source limit, not text, a link — still answers its kind
// here, because the file rejected after detection (grown, swapped) is read
// again before it is parsed and must be refused whole. These kinds are
// unreachable through Import, whose fresh detection only offers readable
// files under the limit; the read is the logic no feature test can reach.

package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/detect"
)

func TestReadCandidateReadsANestedFileExactly(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "src", "main.py"), "print('x')\n")
	pin, err := w.catalog.PinImportable(catalog.Location{Root: root, Directory: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pin.Close() }()
	data, fault := readCandidate(pin.Path(), "src/main.py")
	if fault != nil {
		t.Fatalf("readCandidate answered %v", fault)
	}
	if string(data) != "print('x')\n" {
		t.Fatalf("read %q, want the file's exact bytes", data)
	}
}

func TestReadCandidateRefusesTheFilesDetectionWouldNotOffer(t *testing.T) {
	t.Parallel()
	w := newWorld(t, realParsers())
	root := w.root("code")
	writeFile(t, filepath.Join(root, "orders", "big.py"), strings.Repeat("x", detect.MaxSourceSize+1))
	writeFile(t, filepath.Join(root, "orders", "binary.py"), "not \xff text")
	writeFile(t, filepath.Join(root, "orders", "nul.py"), "a\x00b")
	writeFile(t, filepath.Join(root, "orders", "real.py"), "print('x')\n")
	if err := os.Symlink(filepath.Join(root, "orders", "real.py"), filepath.Join(root, "orders", "link.py")); err != nil {
		t.Fatal(err)
	}
	pin, err := w.catalog.PinImportable(catalog.Location{Root: root, Directory: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pin.Close() }()

	cases := []struct {
		path string
		kind ErrorKind
	}{
		{"big.py", KindTooLarge},
		{"binary.py", KindNotText},
		{"nul.py", KindNotText},
		{"missing.py", KindNotFound},
		{"link.py", KindIO},
		{"../orders/real.py", KindInvalid},
		{"src//main.py", KindInvalid},
		{"./real.py", KindInvalid},
		{"", KindInvalid},
	}
	for _, test := range cases {
		if _, fault := readCandidate(pin.Path(), test.path); fault == nil || fault.Kind != test.kind {
			t.Errorf("readCandidate(%q) answered %v, want %s", test.path, fault, test.kind)
		}
	}
}
