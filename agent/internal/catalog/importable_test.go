// Importable directories (#96, slice B): which directories under a root an
// import may start from — those holding no pipeline.yaml — and pinning one
// for detection and reading. A directory holding one is a listed pipeline,
// never imported.

package catalog

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// importableDirectories is the directory names in root, in list order.
func importableDirectories(root ImportableRoot) []string {
	out := []string{}
	for _, found := range root.Directories {
		out = append(out, found.Directory)
	}
	return out
}

// importableListed is the one importable root at path in a list.
func importableListed(t *testing.T, list ImportableList, path string) ImportableRoot {
	t.Helper()
	for _, root := range list.Roots {
		if root.Path == path {
			return root
		}
	}
	t.Fatalf("root %s is not in the importable list %+v", path, list)
	return ImportableRoot{}
}

func TestTheImportableListShowsTheRootAndDirectoriesHoldingNoPipelineYAML(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	write(t, filepath.Join(root, "orders", "main.py"), "import confluent_kafka\n")
	write(t, filepath.Join(root, "billing", FileName), valid("billing"))
	write(t, filepath.Join(root, ".hidden", "main.py"), "import confluent_kafka\n")
	write(t, filepath.Join(root, "notes.txt"), "a file")
	if err := os.Symlink(filepath.Join(root, "orders"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}

	before := sourcetest.Snapshot(t, w.home)
	got := importableListed(t, w.catalog.ListImportable(), root)
	if after := sourcetest.Snapshot(t, w.home); !reflect.DeepEqual(before, after) {
		t.Fatalf("listing changed the disk:\nbefore %v\nafter  %v", before, after)
	}
	if !got.Available || got.Reason != "" || got.Truncated || got.SkippedLinks != 1 {
		t.Fatalf("the root is %+v", got)
	}
	// The root itself first (it holds no pipeline.yaml), then the one
	// subdirectory holding none: the pipeline, the dot directory, the link
	// and the file are not listed.
	if want := []string{"", "orders"}; !reflect.DeepEqual(importableDirectories(got), want) {
		t.Fatalf("listed %v, want %v", importableDirectories(got), want)
	}
}

func TestARootThatIsAPipelineHasNoImportableDirectories(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("single")
	write(t, filepath.Join(root, FileName), valid("single"))
	write(t, filepath.Join(root, "inside", "main.py"), "import confluent_kafka\n")

	got := importableListed(t, w.catalog.ListImportable(), root)
	if !got.Available || len(got.Directories) != 0 {
		t.Fatalf("the root is %+v, want available with no directories", got)
	}
}

func TestAnUnavailableRootListsNoImportableDirectoriesButItsReason(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("gone")
	write(t, filepath.Join(root, "orders", "main.py"), "print(1)\n")
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}

	got := importableListed(t, w.catalog.ListImportable(), root)
	if got.Available || got.Reason != "notFound" || len(got.Directories) != 0 {
		t.Fatalf("the root is %+v, want unavailable notFound with no directories", got)
	}
}

func TestPinImportablePinsTheRootAndADirectoryInsideIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	write(t, filepath.Join(root, "orders", "main.py"), "import confluent_kafka\n")

	before := sourcetest.Snapshot(t, w.home)
	atRoot, err := w.catalog.PinImportable(Location{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if atRoot.Path().Real() != root {
		t.Errorf("the root pin is %s, want %s", atRoot.Path().Real(), root)
	}
	if err := atRoot.Close(); err != nil {
		t.Fatal(err)
	}
	inOrders, err := w.catalog.PinImportable(Location{Root: root, Directory: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, "orders"); inOrders.Path().Real() != want {
		t.Errorf("the orders pin is %s, want %s", inOrders.Path().Real(), want)
	}
	if err := inOrders.Close(); err != nil {
		t.Fatal(err)
	}
	if after := sourcetest.Snapshot(t, w.home); !reflect.DeepEqual(before, after) {
		t.Fatalf("pinning changed the disk:\nbefore %v\nafter  %v", before, after)
	}
}

func TestPinImportableRefusesWhatTheListWouldNotShow(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	write(t, filepath.Join(root, "orders", "main.py"), "import confluent_kafka\n")
	write(t, filepath.Join(root, "billing", FileName), valid("billing"))
	write(t, filepath.Join(root, ".hidden", FileName), valid("hidden"))
	if err := os.Symlink(filepath.Join(root, "orders"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	pipelineRoot := w.root("single")
	write(t, filepath.Join(pipelineRoot, FileName), valid("single"))
	write(t, filepath.Join(pipelineRoot, "inside", "main.py"), "import confluent_kafka\n")

	cases := []struct {
		name     string
		location Location
		want     ErrorKind
	}{
		{"no root", Location{}, KindInvalid},
		{"slash in the directory", Location{Root: root, Directory: "a/b"}, KindInvalid},
		{"dot dot", Location{Root: root, Directory: ".."}, KindInvalid},
		{"a root that is not stored", Location{Root: filepath.Join(w.home, "elsewhere")}, KindNotAuthorized},
		{"a missing directory", Location{Root: root, Directory: "missing"}, KindNotFound},
		{"a dot directory", Location{Root: root, Directory: ".hidden"}, KindNotFound},
		{"a directory in a pipeline root", Location{Root: pipelineRoot, Directory: "inside"}, KindNotFound},
		{"a directory holding pipeline.yaml", Location{Root: root, Directory: "billing"}, KindRootIsPipeline},
		{"the pipeline root itself", Location{Root: pipelineRoot}, KindRootIsPipeline},
		{"a link", Location{Root: root, Directory: "linked"}, KindLink},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			before := sourcetest.Snapshot(t, w.home)
			pin, err := w.catalog.PinImportable(test.location)
			if pin != nil {
				_ = pin.Close()
				t.Fatalf("pinned %+v, want %s", test.location, test.want)
			}
			if got := KindOf(err); got != test.want {
				t.Fatalf("PinImportable(%+v) answered %s (%v), want %s", test.location, got, err, test.want)
			}
			if after := sourcetest.Snapshot(t, w.home); !reflect.DeepEqual(before, after) {
				t.Fatalf("a refused pin changed the disk:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}
