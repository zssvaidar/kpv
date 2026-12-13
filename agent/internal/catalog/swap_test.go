package catalog

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The swap tests for #80: pipeline.yaml is a regular file when readIn
// describes it, and is swapped in the Catalog's beforePipelineOpen hook —
// after that description, right before the open — for something else
// entirely. Each surface that reads pipeline.yaml (List, Open, Load) is
// driven for real, through a Catalog over a scratch home, and the swap is
// made once per surface, so nothing is answered from a swap made by an
// earlier surface's call. The sibling file beside pipeline.yaml holds a
// valid pipeline of its own ("sibling"): a read that followed a link to
// it would answer that pipeline, which is how a test knows nothing was
// read through the swap.

// swapWorld sets up one pipeline ("orders") with a valid sibling file
// beside its pipeline.yaml, and a one-shot hook that swaps pipeline.yaml
// in at dir, the pinned directory readIn is about to open it in.
func swapWorld(t *testing.T, swap func(t *testing.T, dir string)) (*world, string, string) {
	t.Helper()
	w := newWorld(t)
	root := w.root("code")
	dir := filepath.Join(root, "orders")
	pipelineAt(t, root, "orders", "orders")
	write(t, filepath.Join(dir, "sibling.yaml"), valid("sibling"))
	swapped := false
	w.catalog.hook.beforePipelineOpen = func(at string) {
		if swapped {
			return
		}
		swapped = true
		swap(t, at)
	}
	return w, root, dir
}

// swapToLink replaces pipeline.yaml in dir with a link to the sibling
// file in the same directory: a regular file inside the very directory
// the pin holds, which is the case the pin alone cannot refuse.
func swapToLink(t *testing.T, dir string) {
	t.Helper()
	at := filepath.Join(dir, FileName)
	if err := os.Remove(at); err != nil {
		t.Error(err)
	}
	if err := os.Symlink("sibling.yaml", at); err != nil {
		t.Error(err)
	}
}

func swappedList(t *testing.T, w *world, root string, want UnreadableKind) {
	t.Helper()
	found := entry(t, listed(t, w.catalog.List(), root), "orders")
	if found.Unreadable == nil || found.Unreadable.Kind != want {
		t.Fatalf("listed as %+v, want unreadable %s", found.Unreadable, want)
	}
	if found.ID != "" || found.Pipeline != nil {
		t.Errorf("the entry carries %q, want nothing read from the swapped-in file", found.ID)
	}
}

func swappedOpen(t *testing.T, w *world, root string, want UnreadableKind) {
	t.Helper()
	document, err := w.catalog.Open(Location{Root: root, Directory: "orders"})
	fault, ok := err.(*Error)
	if document != nil || !ok || fault.Kind != KindUnreadable || fault.Unreadable == nil || fault.Unreadable.Kind != want {
		t.Fatalf("opened as %+v, %v; want unreadable %s with no document", document, err, want)
	}
}

// swappedLoad drives Load itself. Load takes no Catalog, so no hook can
// be held for it the way List and Open hold theirs; load is Load with the
// hook threaded through, and is handed the Catalog's, set by swapWorld.
// That is the same readIn Load runs, with the swap at the same moment.
func swappedLoad(t *testing.T, w *world, dir string, want UnreadableKind) {
	t.Helper()
	resolved, err := w.guard.Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	model, _, err := load(resolved, w.catalog.hook.beforePipelineOpen)
	fault, ok := err.(*Error)
	if model != nil || !ok || fault.Kind != KindUnreadable || fault.Unreadable == nil || fault.Unreadable.Kind != want {
		t.Fatalf("loaded as %+v, %v; want unreadable %s with no pipeline", model, err, want)
	}
}

func TestALinkSwappedInForPipelineYAMLBetweenTheDescriptionAndTheOpenIsLinkAndTheSiblingIsNeverRead(t *testing.T) {
	t.Parallel()
	surfaces := map[string]func(t *testing.T, w *world, root, dir string){
		"List": func(t *testing.T, w *world, root, _ string) { swappedList(t, w, root, UnreadableLink) },
		"Open": func(t *testing.T, w *world, root, _ string) { swappedOpen(t, w, root, UnreadableLink) },
		"Load": func(t *testing.T, w *world, _, dir string) { swappedLoad(t, w, dir, UnreadableLink) },
	}
	for name, run := range surfaces {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, root, dir := swapWorld(t, swapToLink)
			run(t, w, root, dir)
		})
	}
}

// within runs fn in a goroutine and fails the test if it does not finish
// within bound, so a blocking open is a failure in 2 seconds rather than
// a hung suite. fn's writes are read only after done closes, which is
// after fn's writes happen.
func within(t *testing.T, what string, bound time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(bound):
		t.Fatalf("%s did not finish within %s", what, bound)
	}
}
