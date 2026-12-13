package sourcetest

import (
	"fmt"
	"sync"
	"testing"
)

func TestLockedBufferStringIsTheFirstSinkThenTheSecond(t *testing.T) {
	t.Parallel()
	var b LockedBuffer
	if _, err := b.Write([]byte("text\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprint(b.Second(), "json\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Write([]byte("more text\n")); err != nil {
		t.Fatal(err)
	}
	if got, want := b.String(), "text\nmore text\njson\n"; got != want {
		t.Fatalf("String is %q, want %q", got, want)
	}
	if got, want := string(b.Bytes()), "text\nmore text\njson\n"; got != want {
		t.Fatalf("Bytes is %q, want %q", got, want)
	}
}

func TestLockedBufferBytesIsACopy(t *testing.T) {
	t.Parallel()
	var b LockedBuffer
	_, _ = b.Write([]byte("abc"))
	got := b.Bytes()
	got[0] = 'x'
	if b.String() != "abc" {
		t.Fatalf("mutating Bytes changed the buffer: %q", b.String())
	}
}

func TestLockedBufferTakesConcurrentWritesAndReads(t *testing.T) {
	t.Parallel()
	var b LockedBuffer
	const writers = 8
	var wg sync.WaitGroup
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_, _ = fmt.Fprintf(&b, "line %d\n", i)
				_ = b.String()
				_ = b.Bytes()
			}
		}()
	}
	wg.Wait()
	if got := len(b.String()); got != writers*50*len("line 0\n") {
		t.Fatalf("the buffer holds %d bytes, want every line", got)
	}
}
