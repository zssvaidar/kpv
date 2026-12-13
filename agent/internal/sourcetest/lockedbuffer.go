package sourcetest

import (
	"bytes"
	"io"
	"sync"
)

// LockedBuffer is a goroutine-safe byte sink for a test's logs or a child
// process's output: code under test logs from its own goroutines, and a
// plain bytes.Buffer would race. The zero value is ready to use. String
// is everything written, through Write and through Second, in that
// order; Bytes is a copy of the same bytes, for a caller that needs the
// bytes without holding the lock.
type LockedBuffer struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	second bytes.Buffer
}

func (b *LockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// Second is a second sink sharing b's lock, for a test that logs the
// same records through two handlers (text and JSON) and searches both
// encodings as one string. What is written here follows everything
// written through Write in String and Bytes, rather than interleaving
// with it record by record.
func (b *LockedBuffer) Second() io.Writer {
	return secondSink{b: b}
}

type secondSink struct{ b *LockedBuffer }

func (s secondSink) Write(p []byte) (int, error) {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	return s.b.second.Write(p)
}

func (b *LockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String() + b.second.String()
}

// Bytes is a copy of everything written, the bytes form of String for
// a caller that compares or searches bytes rather than text.
func (b *LockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := append([]byte(nil), b.buf.Bytes()...)
	return append(out, b.second.Bytes()...)
}
