//go:build unix

package projectfs

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// A FIFO already at the name when OpenForRead describes it comes back at
// once, as the FIFO it is: opening it for reading without O_NONBLOCK would
// wait for a writer that this test, like a caller, never becomes. The
// caller decides what a non-regular file means, by Stat on what came back.
func TestOpenForReadOpensAFIFOWithoutBlockingOnAWriter(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	pipe := f.in("inside", "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Fatal(err)
	}
	pinned := pinOf(t, allowed(t, f.guard, f.in("inside"), f.in("inside")))
	file, err := pinned.Path().Join("pipe")
	if err != nil {
		t.Fatal(err)
	}
	opened := make(chan *os.File, 1)
	go func() {
		got, _ := file.OpenForRead()
		opened <- got
	}()
	select {
	case got := <-opened:
		if got == nil {
			t.Fatal("the FIFO was refused, want it opened as the FIFO it is")
		}
		info, err := got.Stat()
		_ = got.Close()
		if err != nil || info.Mode().IsRegular() {
			t.Errorf("the FIFO opened as %v (%v), want not regular", info, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OpenForRead on a FIFO with no writer did not return within 2s")
	}
}

// A FIFO swapped in between OpenForRead's description and its open is
// refused as KindNotRegularFile at once, not handed out and not waited on.
func TestOpenForReadRefusesAFIFOSwappedInBetweenTheDescriptionAndTheOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	pinned := pinOf(t, allowed(t, f.guard, f.in("inside"), f.in("inside")))
	file, err := pinned.Path().Join("ok.txt")
	if err != nil {
		t.Fatal(err)
	}
	at := f.in("inside", "ok.txt")
	opened, err := file.openForRead(func() {
		if err := os.Remove(at); err != nil {
			t.Error(err)
		}
		if err := syscall.Mkfifo(at, 0o644); err != nil {
			t.Error(err)
		}
	})
	if opened != nil {
		_ = opened.Close()
		t.Fatal("the swapped-in FIFO was handed out")
	}
	if KindOf(err) != KindNotRegularFile {
		t.Errorf("refused as %v (%v), want notRegularFile", KindOf(err), err)
	}
}
