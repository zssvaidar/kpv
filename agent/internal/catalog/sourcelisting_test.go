// Listing a pipeline directory's files (#91): one directory at a time,
// through the pins, with dot-led names left out and nothing read from any
// file in it.

package catalog

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

func TestASourceListingListsOneDirectoryAtATime(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	dir := filepath.Join(root, "orders")

	write(t, filepath.Join(dir, "A.py"), "A\n")
	write(t, filepath.Join(dir, "b.py"), "bee\n")
	write(t, filepath.Join(dir, "Zeta.py"), "z\n")
	write(t, filepath.Join(dir, "generated", "main.py"), "# generated\n")
	write(t, filepath.Join(dir, "Generated", "other.py"), "# generated\n")
	write(t, filepath.Join(dir, "src", "pipeline.yaml"), "x: 1\n")
	write(t, filepath.Join(dir, "kpv-messages.json"), "{}")
	write(t, filepath.Join(dir, "Kpv-Messages.JSON"), "{}")
	write(t, filepath.Join(dir, "src", "kpv-messages.json"), "{}")
	write(t, filepath.Join(dir, "src", "generated", "mine.py"), "mine\n")
	write(t, filepath.Join(dir, ".env"), "SECRET=1\n")
	write(t, filepath.Join(dir, ".gitignore"), ".env\n")
	write(t, filepath.Join(dir, ".hidden", "a.py"), "a\n")
	if err := os.Symlink(filepath.Join(dir, "src", "main.py"), filepath.Join(dir, "link.py")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "src"), filepath.Join(dir, "dir-link")); err != nil {
		t.Fatal(err)
	}
	// A file nobody may read is still listed by name and size: listing
	// reads nothing from any file, and the FIFO proves none of it was
	// opened, which would block.
	write(t, filepath.Join(dir, "unreadable.py"), "cannot read this\n")
	if err := os.Chmod(filepath.Join(dir, "unreadable.py"), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(dir, "unreadable.py"), 0o644) })
	// The snapshot reads every file, which a FIFO would block, so it is
	// taken before the FIFO is made and compared after it is removed.
	before := sourcetest.Snapshot(t, dir)
	mkfifo(t, filepath.Join(dir, "pipe"))

	listing, err := w.catalog.ListSourceFiles(orders, "")
	if err != nil {
		t.Fatalf("list the pipeline directory: %v", err)
	}
	if err := os.Remove(filepath.Join(dir, "pipe")); err != nil {
		t.Fatal(err)
	}
	if after := sourcetest.Snapshot(t, dir); !reflect.DeepEqual(before, after) {
		t.Errorf("listing changed the disk")
	}
	if listing.Location != orders || listing.Path != "" || listing.Truncated || listing.HiddenCount != 3 {
		t.Errorf("the listing's frame is %+v, want hiddenCount 3 and not truncated", listing)
	}
	pipelineSize := int64(len(valid("orders")))
	want := []SourceFileEntry{
		{Name: "A.py", Kind: SourceEntryFile, Size: 2, HasSize: true},
		{Name: "Generated", Kind: SourceEntryDirectory, Generated: true},
		{Name: "Kpv-Messages.JSON", Kind: SourceEntryFile, Size: 2, HasSize: true, Reserved: true},
		{Name: "Zeta.py", Kind: SourceEntryFile, Size: 2, HasSize: true},
		{Name: "b.py", Kind: SourceEntryFile, Size: 4, HasSize: true},
		{Name: "dir-link", Kind: SourceEntryLink},
		{Name: "generated", Kind: SourceEntryDirectory, Generated: true},
		{Name: "kpv-messages.json", Kind: SourceEntryFile, Size: 2, HasSize: true, Reserved: true},
		{Name: "link.py", Kind: SourceEntryLink},
		{Name: "pipe", Kind: SourceEntryOther},
		{Name: "pipeline.yaml", Kind: SourceEntryFile, Size: pipelineSize, HasSize: true, Reserved: true},
		{Name: "src", Kind: SourceEntryDirectory},
		{Name: "unreadable.py", Kind: SourceEntryFile, Size: int64(len("cannot read this\n")), HasSize: true},
	}
	if !reflect.DeepEqual(listing.Entries, want) {
		t.Errorf("the entries are\n%+v\nwant\n%+v", listing.Entries, want)
	}

	// One directory down: src/pipeline.yaml is an ordinary file there,
	// a generated directory under src/ is the user's own, and the
	// pipeline.yaml at the top is not in this listing at all.
	src, err := w.catalog.ListSourceFiles(orders, "src")
	if err != nil {
		t.Fatalf("list src: %v", err)
	}
	wantSrc := []SourceFileEntry{
		{Name: "generated", Kind: SourceEntryDirectory},
		{Name: "kpv-messages.json", Kind: SourceEntryFile, Size: 2, HasSize: true},
		{Name: "main.py", Kind: SourceEntryFile, Size: int64(len("print('hi')\n")), HasSize: true},
		{Name: "pipeline.yaml", Kind: SourceEntryFile, Size: int64(len("x: 1\n")), HasSize: true},
	}
	if src.Path != "src" || src.HiddenCount != 0 || !reflect.DeepEqual(src.Entries, wantSrc) {
		t.Errorf("listing src is %+v", src)
	}
	// Under generated/, ignoring letter case, every entry is generated.
	for _, path := range []string{"generated", "Generated"} {
		under, err := w.catalog.ListSourceFiles(orders, path)
		if err != nil {
			t.Fatalf("list %s: %v", path, err)
		}
		for _, entry := range under.Entries {
			if !entry.Generated || entry.Reserved {
				t.Errorf("%s: %+v is not marked generated", path, entry)
			}
		}
		if len(under.Entries) != 1 {
			t.Errorf("%s lists %+v", path, under.Entries)
		}
	}
	// A root that is itself the pipeline lists with no directory.
	single := w.root("single")
	pipelineAt(t, single, "", "single")
	write(t, filepath.Join(single, "a.py"), "a\n")
	one, err := w.catalog.ListSourceFiles(Location{Root: single}, "")
	if err != nil {
		t.Fatalf("list a root pipeline: %v", err)
	}
	if one.Directory != "" || len(one.Entries) != 2 || !one.Entries[1].Reserved {
		t.Errorf("a root pipeline lists as %+v", one)
	}
}

func TestASourceListingRefusesWhatASourceReadRefuses(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	dir := filepath.Join(root, "orders")
	pipelineAt(t, root, "billing", "billing")
	mkdir(t, filepath.Join(root, "plain"))
	pipelineAt(t, root, ".hidden", "hidden")
	write(t, filepath.Join(dir, "a.py"), "a\n")
	if err := os.Symlink(filepath.Join(dir, "src"), filepath.Join(dir, "dir-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "billing"), filepath.Join(root, "pipeline-link")); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, filepath.Join(dir, "pipe"))

	for _, path := range []string{
		".", "..", "src/../x", "src/./sub", "src//sub", "src/", ".env", "src/.env",
		`src\sub`, "src/\x00sub", "/etc", strings.Repeat("a", maxSourcePath+1),
	} {
		if _, err := w.catalog.ListSourceFiles(orders, path); sourceKind(t, err) != KindInvalid {
			t.Errorf("path %q: %v, want invalid", path, err)
		}
	}
	// An invalid path is refused before the root is looked at, as for a
	// source read.
	elsewhere := Location{Root: filepath.Join(w.home, "elsewhere"), Directory: "x"}
	if _, err := w.catalog.ListSourceFiles(elsewhere, "src/../x"); sourceKind(t, err) != KindInvalid {
		t.Errorf("an invalid path in an unauthorized root: %v", err)
	}
	for _, location := range []Location{{}, {Root: ""}, {Root: root, Directory: "a/b"}, {Root: root, Directory: ".."}} {
		if _, err := w.catalog.ListSourceFiles(location, ""); sourceKind(t, err) != KindInvalid {
			t.Errorf("%+v: %v, want invalid", location, err)
		}
	}

	for name, test := range map[string]struct {
		location Location
		path     string
		want     ErrorKind
	}{
		"a file":                        {orders, "src/main.py", KindNotDirectory},
		"pipeline.yaml itself":          {orders, "pipeline.yaml", KindNotDirectory},
		"a FIFO":                        {orders, "pipe", KindNotDirectory},
		"a file where a directory is":   {orders, "a.py/sub", KindNotDirectory},
		"a missing directory":           {orders, "gone", KindNotFound},
		"a missing nested directory":    {orders, "src/gone", KindNotFound},
		"a directory link":              {orders, "dir-link", KindLink},
		"under a directory link":        {orders, "dir-link/sub", KindLink},
		"a pipeline directory link":     {Location{Root: root, Directory: "pipeline-link"}, "", KindLink},
		"a directory with no pipeline":  {Location{Root: root, Directory: "plain"}, "", KindNotFound},
		"a missing pipeline":            {Location{Root: root, Directory: "gone"}, "", KindNotFound},
		"a hidden pipeline":             {Location{Root: root, Directory: ".hidden"}, "", KindNotFound},
		"a root that is not a pipeline": {Location{Root: root}, "orders", KindNotFound},
		"an unauthorized root":          {elsewhere, "", KindNotAuthorized},
	} {
		if _, err := w.catalog.ListSourceFiles(test.location, test.path); sourceKind(t, err) != test.want {
			t.Errorf("%s: %v, want %s", name, err, test.want)
		}
	}
}

func TestASourceListingInAnUnavailableRootAnswersAsOpenDoes(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	if err := os.Rename(root, root+"-moved"); err != nil {
		t.Fatal(err)
	}
	_, openErr := w.catalog.Open(orders)
	_, err := w.catalog.ListSourceFiles(orders, "src")
	if sourceKind(t, err) != KindRootUnavailable || !reflect.DeepEqual(err, openErr) {
		t.Errorf("an unavailable root lists as %v, opens as %v", err, openErr)
	}
	if _, err := w.roots.Revoke(root); err != nil {
		t.Fatal(err)
	}
	if _, err := w.catalog.ListSourceFiles(orders, ""); sourceKind(t, err) != KindNotAuthorized {
		t.Errorf("a revoked root: %v", err)
	}
}

func TestASourceListingTruncatesPastMaxListingRatherThanFailing(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	dir := filepath.Join(root, "orders", "many")
	mkdir(t, dir)
	for i := 0; i < projectfs.MaxListing+5; i++ {
		write(t, filepath.Join(dir, fmt.Sprintf("f%04d.py", i)), "x\n")
	}
	// Two dot-led names inside the examined page are counted, not listed.
	write(t, filepath.Join(dir, ".env"), "SECRET=1\n")
	listing, err := w.catalog.ListSourceFiles(orders, "many")
	if err != nil {
		t.Fatalf("list a directory over the cap: %v", err)
	}
	if !listing.Truncated || len(listing.Entries) > projectfs.MaxListing {
		t.Errorf("truncated=%v with %d entries", listing.Truncated, len(listing.Entries))
	}
	for i := 1; i < len(listing.Entries); i++ {
		if listing.Entries[i-1].Name >= listing.Entries[i].Name {
			t.Fatalf("entries not in byte order at %d: %+v", i, listing.Entries)
		}
	}
	for _, entry := range listing.Entries {
		if strings.HasPrefix(entry.Name, ".") {
			t.Errorf("a dot-led entry was listed: %+v", entry)
		}
	}
}

// A directory swapped for a link after it was looked at, even one leading
// inside the root, is never listed through.
func TestADirectorySwappedForALinkWhileItIsPinnedIsNotListedThrough(t *testing.T) {
	t.Parallel()
	w, root, orders := sourceWorld(t)
	pipelineAt(t, root, "billing", "billing")
	write(t, filepath.Join(root, "billing", "src", "main.py"), "print('hi')\n")
	src := filepath.Join(root, "orders", "src")
	w.catalog.hook.beforeSourcePin = func(name string) {
		if name != "src" {
			return
		}
		if err := os.Rename(src, src+"-moved"); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(filepath.Join(root, "billing", "src"), src); err != nil {
			t.Error(err)
		}
	}
	if _, err := w.catalog.ListSourceFiles(orders, "src"); sourceKind(t, err) != KindLink {
		t.Errorf("a listing through a swapped directory: %v", err)
	}
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(src+"-moved", src); err != nil {
		t.Fatal(err)
	}
	w.catalog.hook.beforeSourcePin = nil
	before := sourcetest.Snapshot(t, filepath.Join(root, "billing"))
	if _, err := w.catalog.ListSourceFiles(orders, "src"); err != nil {
		t.Errorf("listing the restored directory: %v", err)
	}
	if after := sourcetest.Snapshot(t, filepath.Join(root, "billing")); !reflect.DeepEqual(before, after) {
		t.Errorf("the listing reached the link's target")
	}
}

func TestAnUnreadableListedDirectoryIsUnreadable(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	w, root, orders := sourceWorld(t)
	src := filepath.Join(root, "orders", "src")
	// Searchable but not readable: it pins, and reading it is refused.
	if err := os.Chmod(src, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(src, 0o755) })
	if _, err := w.catalog.ListSourceFiles(orders, "src"); sourceKind(t, err) != KindUnreadable {
		t.Errorf("an unreadable directory: %v", err)
	}
	// Readable but not searchable is unreadable too, as pinOne answers.
	if err := os.Chmod(src, 0o444); err != nil {
		t.Fatal(err)
	}
	if _, err := w.catalog.ListSourceFiles(orders, "src"); sourceKind(t, err) != KindUnreadable {
		t.Errorf("an unsearchable directory: %v", err)
	}
}
