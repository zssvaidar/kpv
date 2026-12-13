package process

import (
	"bytes"
	"strings"
	"sync"
)

// byteWriter is the part of io.Writer lineWriter forwards to, spelled
// here so this file needs no import the boundary allowlist does not
// already carry (internal/projectfs/boundary_test.go).
type byteWriter interface {
	Write([]byte) (int, error)
}

// LineSink receives one line of a streaming run's output, without its
// trailing newline (a trailing carriage return is dropped with it). A
// final line the child wrote without a newline is delivered when the run
// ends. The sink is called from the goroutines copying the child's stdout
// and stderr, so it must be safe for concurrent use across streams, and it
// must not block: a blocked sink is backpressure on the pipe, and the
// child stalls behind it exactly as it would behind a full pipe. Deploy's
// sink (#32, slice 2) redacts, buffers and publishes non-blockingly, so a
// slow or absent page can never stall a build beyond pipe buffering.
type LineSink func(stream Stream, line string)

// Stream names which of a streaming run's outputs a line came from.
type Stream string

// The streams a LineSink is called with.
const (
	StreamStdout Stream = "stdout"
	StreamStderr Stream = "stderr"
)

// maxStreamingLineBytes bounds how much of one line the line writer holds
// before delivering it. Bytes past it up to the line's newline are counted
// (by the writer this one forwards to, so the stdout cap still applies)
// and dropped: a child writing one endless line cannot grow this writer
// without bound, and the caller truncates lines again for display
// (deploy's own cap, after redaction).
const maxStreamingLineBytes = 1 << 20

// lineWriter splits one output stream into lines for a LineSink while
// forwarding every byte to the writer execute has always used (the capped
// stdout buffer, the retained stderr buffer), so a streaming run's caps,
// kills and retained bytes are the non-streaming run's, unchanged. It is
// the streaming variant's only addition to the shared execute core.
type lineWriter struct {
	next    byteWriter
	sink    LineSink
	stream  Stream
	stopped func() bool

	mu         sync.Mutex
	partial    []byte
	discarding bool
}

func (w *lineWriter) Write(p []byte) (int, error) {
	n := len(p)
	// Forward first: the underlying writer owns the byte cap, and its
	// overflow (which cancels the run) must be visible before any line
	// from this chunk is delivered.
	_, _ = w.next.Write(p)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped != nil && w.stopped() {
		w.partial = w.partial[:0]
		w.discarding = false
		return n, nil
	}
	for len(p) > 0 {
		segment := p
		newline := false
		if i := bytes.IndexByte(p, '\n'); i >= 0 {
			segment = p[:i]
			p = p[i+1:]
			newline = true
		} else {
			p = nil
		}
		if !w.discarding && len(segment) > 0 {
			room := maxStreamingLineBytes - len(w.partial)
			if len(segment) > room {
				w.partial = append(w.partial, segment[:room]...)
				w.discarding = true
			} else {
				w.partial = append(w.partial, segment...)
			}
		}
		if newline {
			w.emitLocked()
		}
	}
	return n, nil
}

func (w *lineWriter) emitLocked() {
	if w.stopped != nil && w.stopped() {
		w.partial = w.partial[:0]
		w.discarding = false
		return
	}
	line := strings.TrimSuffix(string(w.partial), "\r")
	w.partial = w.partial[:0]
	w.discarding = false
	w.sink(w.stream, line)
}

// flush delivers a partial final line without a newline, at the run's end.
func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.emitLocked()
	}
}
