//go:build unix

package catalog

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// swapToFIFO replaces pipeline.yaml in dir with a named pipe nobody
// writes to. Opening it for reading in the ordinary way waits for a
// writer forever, so every surface below runs inside within's bound: were
// the open to block, the test would fail in 2 seconds naming the surface
// rather than hang the suite (#80).
func swapToFIFO(t *testing.T, dir string) {
	t.Helper()
	at := filepath.Join(dir, FileName)
	if err := os.Remove(at); err != nil {
		t.Error(err)
	}
	if err := syscall.Mkfifo(at, 0o644); err != nil {
		t.Error(err)
	}
}

func TestAFIFOSwappedInForPipelineYAMLBetweenTheDescriptionAndTheOpenIsNotRegularAndDoesNotBlock(t *testing.T) {
	t.Parallel()
	surfaces := map[string]func(t *testing.T, w *world, root, dir string){
		"List": func(t *testing.T, w *world, root, _ string) { swappedList(t, w, root, UnreadableNotRegularFile) },
		"Open": func(t *testing.T, w *world, root, _ string) { swappedOpen(t, w, root, UnreadableNotRegularFile) },
		"Load": func(t *testing.T, w *world, _, dir string) { swappedLoad(t, w, dir, UnreadableNotRegularFile) },
	}
	for name, run := range surfaces {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, root, dir := swapWorld(t, swapToFIFO)
			within(t, name, 2*time.Second, func() { run(t, w, root, dir) })
		})
	}
}
