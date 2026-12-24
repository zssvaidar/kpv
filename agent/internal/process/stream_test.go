//go:build unix

// RunComposeStreaming (#32, slice 2): the streaming variant at its real
// surfaces. The execute-direct tests run the fake child (this test binary
// again, fake_test.go) through ForTest programs with limits the compose
// entries' fixed caps cannot reach in a test, including the stdout-cap
// kill mid-stream; the entry-point test runs the fake docker script
// compose_test.go installs. Run's own tests (run_test.go) hold the
// non-streaming behaviour this variant must not change.

package process

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type lineRecorder struct {
	mu    sync.Mutex
	lines map[Stream][]string
}

func newLineRecorder() *lineRecorder {
	return &lineRecorder{lines: map[Stream][]string{}}
}

func (r *lineRecorder) sink() LineSink {
	return func(stream Stream, line string) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.lines[stream] = append(r.lines[stream], line)
	}
}

func (r *lineRecorder) of(stream Stream) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines[stream]...)
}

func fakeProgram(t *testing.T, limits Limits, mode ...string) Program {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	return ForTest(self, append([]string{"kpv-fake-child"}, mode...), nil, limits)
}

func equalLines(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestStreamingDeliversLinesPerStreamAndFlushesPartials(t *testing.T) {
	recorder := newLineRecorder()
	program := fakeProgram(t, Limits{Timeout: 10 * time.Second, MaxStdout: 1 << 20}, "lines")
	out, err := execute(context.Background(), program, program.args, "/", nil, recorder.sink())
	if err != nil {
		t.Fatalf("streaming run: %v", err)
	}
	if got := recorder.of(StreamStdout); !equalLines(got, []string{"out-1", "out-2", "out-tail"}) {
		t.Errorf("stdout lines are %q, want out-1, out-2 and the flushed partial out-tail", got)
	}
	if got := recorder.of(StreamStderr); !equalLines(got, []string{"err-1", "err-2", "err-tail"}) {
		t.Errorf("stderr lines are %q, want err-1, err-2 and the flushed partial err-tail", got)
	}
	// Streaming forwards every byte to the same buffers execute always
	// used: the captured answer is the non-streaming run's.
	if string(out.Stdout) != "out-1\nout-2\nout-tail" {
		t.Errorf("captured stdout is %q, want the full stream", out.Stdout)
	}
	if string(out.Stderr) != "err-1\nerr-2\nerr-tail" {
		t.Errorf("retained stderr is %q, want the full stream", out.Stderr)
	}
}

func TestStreamingStdoutCapKillsMidStream(t *testing.T) {
	recorder := newLineRecorder()
	program := fakeProgram(t, Limits{Timeout: 10 * time.Second, MaxStdout: 8192}, "flood")
	_, err := execute(context.Background(), program, program.args, "/", nil, recorder.sink())
	if KindOf(err) != KindOutputTooLarge {
		t.Fatalf("kind is %s (%v), want outputTooLarge", KindOf(err), err)
	}
	// The flood never writes a newline, and the cap kill discards the
	// partial line rather than delivering it.
	if got := recorder.of(StreamStdout); len(got) != 0 {
		t.Errorf("stdout lines delivered past the cap: %q", got)
	}
}

func TestStreamingCancelDeliversPriorLineAndEndsTheRun(t *testing.T) {
	recorder := newLineRecorder()
	program := fakeProgram(t, Limits{Timeout: time.Minute, MaxStdout: 1 << 20}, "line-then-sleep")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := execute(ctx, program, program.args, "/", nil, recorder.sink())
		done <- err
	}()
	deadline := time.Now().Add(10 * time.Second)
	for len(recorder.of(StreamStdout)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the line before the sleep never arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if KindOf(err) != KindCanceled {
			t.Fatalf("kind is %s (%v), want canceled (group kill ends the sleep)", KindOf(err), err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the canceled streaming run did not end")
	}
	if got := recorder.of(StreamStdout); !equalLines(got, []string{"before-cancel"}) {
		t.Errorf("stdout lines are %q, want the one line written before the sleep", got)
	}
}

func TestRunComposeStreamingValidatesExactlyLikeRunCompose(t *testing.T) {
	dir := fakeDocker(t)
	sink := func(Stream, string) {}
	for _, project := range []string{"../x", "-leading-dash", "Uppercase", strings.Repeat("a", maxProjectLength+1)} {
		if _, err := RunComposeStreaming(context.Background(), DockerComposeUp, project, dir, sink); KindOf(err) != KindInvalidArgument {
			t.Errorf("project %q: kind is %s, want invalidArgument", project, KindOf(err))
		}
	}
	for _, bad := range []string{"relative", dir + "\x00x"} {
		if _, err := RunComposeStreaming(context.Background(), DockerComposeUp, "orders-abc123", bad, sink); KindOf(err) != KindInvalidArgument {
			t.Errorf("dir %q: kind is %s, want invalidArgument", bad, KindOf(err))
		}
	}
	if _, err := RunComposeStreaming(context.Background(), DockerComposeUp, "orders-abc123", dir, nil); KindOf(err) != KindInvalidArgument {
		t.Errorf("nil sink: kind is %s, want invalidArgument", KindOf(err))
	}
	for _, name := range []Name{DockerInfo, PythonParser, "noSuchProgram"} {
		if _, err := RunComposeStreaming(context.Background(), name, "orders-abc123", dir, sink); KindOf(err) != KindInvalidArgument {
			t.Errorf("name %q: kind is %s, want invalidArgument", name, KindOf(err))
		}
	}
	if calls := dockerCalls(t, dir); calls != "" {
		t.Errorf("a refused streaming run started docker anyway: %s", calls)
	}

	recorder := newLineRecorder()
	if _, err := RunComposeStreaming(context.Background(), DockerComposeUp, "orders-abc123", dir, recorder.sink()); err != nil {
		t.Fatal(err)
	}
	if got := recorder.of(StreamStdout); !equalLines(got, []string{"fake-out"}) {
		t.Errorf("stdout lines are %q, want the fake docker's one line", got)
	}
	if got := recorder.of(StreamStderr); !equalLines(got, []string{"fake-err"}) {
		t.Errorf("stderr lines are %q, want the fake docker's one line", got)
	}
}

func TestFollowingDiscardsStdoutWithoutCapKill(t *testing.T) {
	recorder := newLineRecorder()
	program := fakeProgram(t, Limits{Timeout: 10 * time.Second, MaxStdout: 1, Follow: true}, "lines")
	out, err := execute(context.Background(), program, program.args, "/", nil, recorder.sink())
	if err != nil {
		t.Fatalf("following run: %v", err)
	}
	if len(out.Stdout) != 0 {
		t.Errorf("following run retained stdout %q, want none", out.Stdout)
	}
	if string(out.Stderr) != "err-1\nerr-2\nerr-tail" {
		t.Errorf("retained stderr is %q, want the full stream", out.Stderr)
	}
	if got := recorder.of(StreamStdout); !equalLines(got, []string{"out-1", "out-2", "out-tail"}) {
		t.Errorf("stdout lines are %q, want all three even past MaxStdout=1", got)
	}
	if got := recorder.of(StreamStderr); !equalLines(got, []string{"err-1", "err-2", "err-tail"}) {
		t.Errorf("stderr lines are %q, want the full stream", got)
	}
}

func TestFollowingEndsAtItsTimeout(t *testing.T) {
	recorder := newLineRecorder()
	program := fakeProgram(t, Limits{Timeout: 200 * time.Millisecond, MaxStdout: 1 << 20, Follow: true}, "line-then-sleep")
	_, err := execute(context.Background(), program, program.args, "/", nil, recorder.sink())
	if KindOf(err) != KindTimedOut {
		t.Fatalf("kind is %s (%v), want timedOut", KindOf(err), err)
	}
	if got := recorder.of(StreamStdout); !equalLines(got, []string{"before-cancel"}) {
		t.Errorf("stdout lines are %q, want the one line written before the sleep", got)
	}
}
