package deploy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/process"
)

// Container log streaming (#34, slice 1): one follower per pipeline
// location, owned by the deploy service. A successful up starts a
// follower; the next Deploy stops it (reason replaced) before its own up;
// cleanup-down and Close stop it (reason stopped); its own process exit is
// stopped on exit 0 and failed otherwise. The follower's output is
// redacted at source, capped, kept in a bounded in-memory ring and
// published as channel log events; nothing is persisted.
//
// Builder-pinned bounds (held by the tests in logs_test.go):
//
//   - logRingMaxLines (1000) and logRingMaxBytes (1 MiB of line text),
//     whichever binds first: the oldest retained line is evicted from the
//     front until both hold. droppedBefore counts evicted lines.
//   - logLineMaxBytes (4096): a line is truncated after redaction, on a
//     rune boundary, with truncationMarker appended.
//   - publish coalescing: pending lines flush every logPublishInterval
//     (100 ms) or at logPublishBatch (50) lines; at most logPublishCap
//     (200) lines are published per interval. Lines past the cap stay in
//     the ring but are not published, so a reader sees a seq gap (and
//     the snapshot has the lines); a burst never floods the hub's client
//     queue.
const (
	logRingMaxLines     = 1000
	logRingMaxBytes     = 1 << 20
	logLineMaxBytes     = 4096
	logPublishInterval  = 100 * time.Millisecond
	logPublishBatch     = 50
	logPublishCap       = 200
	followerStopTimeout = 5 * time.Second
)

// Channel log event names and ended reasons (schema/channel.schema.json's
// log payload contract).
const (
	logEventLines = "lines"
	logEventEnded = "ended"

	logReasonStopped  = "stopped"
	logReasonReplaced = "replaced"
	logReasonFailed   = "failed"
)

// Stream labels in log payloads and snapshots. Compose merges the
// containers' stdout and stderr onto its own stdout (probed; see
// deploy/CLAUDE.md), so in practice every line is out; both labels stay
// in the schema.
const (
	logStreamOut = "out"
	logStreamErr = "err"
)

// LogLine is one retained log line in wire shape.
type LogLine struct {
	Seq    int64
	Stream string
	Text   string
}

// LogEvent is one channel log event, handed to LogPublisher. Lines
// carries event "lines"; Seq and Reason carry event "ended" (Seq is the
// generation's last seq, 0 if none).
type LogEvent struct {
	Event      string
	Generation string
	Lines      []LogLine
	Seq        int64
	Reason     string
}

// LogPublisher receives log events for one pipeline. It is separate from
// Publisher so existing deploy publishers need not implement it. It must
// not block and must be safe for concurrent use.
type LogPublisher interface {
	PublishLog(pipelineID string, event LogEvent)
}

// LogsSnapshot is a pipeline's log state for the snapshot query.
type LogsSnapshot struct {
	Generation    string
	Following     bool
	Ended         string
	LastSeq       int64
	FirstSeq      int64
	DroppedBefore int64
	Lines         []LogLine
}

// logRing is one generation's bounded line buffer. Its mutex guards the
// ring; seq is assigned per line in arrival order under it.
type logRing struct {
	mu            sync.Mutex
	generation    string
	slots         [logRingMaxLines]LogLine
	head          int
	count         int
	bytes         int
	lastSeq       int64
	droppedBefore int64
	ended         string
}

func newLogRing(generation string) *logRing {
	return &logRing{generation: generation}
}

// append stores one already-redacted, already-truncated line and answers
// the line with its assigned seq. It evicts the oldest lines from the
// front until both caps hold.
func (r *logRing) append(stream, text string) LogLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastSeq++
	line := LogLine{Seq: r.lastSeq, Stream: stream, Text: text}
	if r.count == logRingMaxLines {
		r.evictOldestLocked()
	}
	r.slots[(r.head+r.count)%logRingMaxLines] = line
	r.count++
	r.bytes += len(text)
	for r.count > 0 && r.bytes > logRingMaxBytes {
		r.evictOldestLocked()
	}
	return line
}

func (r *logRing) evictOldestLocked() {
	oldest := r.slots[r.head]
	r.bytes -= len(oldest.Text)
	r.slots[r.head] = LogLine{}
	r.head = (r.head + 1) % logRingMaxLines
	r.count--
	r.droppedBefore++
}

// setEnded records why the generation ended and answers its last seq.
func (r *logRing) setEnded(reason string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended == "" {
		r.ended = reason
	}
	return r.lastSeq
}

// snapshot copies the current ring and counters; following is the
// caller's view of whether the follower is still live. The returned
// lines are a fresh slice, isolated from later appends or evictions.
func (r *logRing) snapshot(following bool) LogsSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := LogsSnapshot{
		Generation:    r.generation,
		Following:     following,
		LastSeq:       r.lastSeq,
		DroppedBefore: r.droppedBefore,
		Lines:         make([]LogLine, 0, r.count),
	}
	if !following && r.generation != "" {
		out.Ended = r.ended
	}
	for i := 0; i < r.count; i++ {
		out.Lines = append(out.Lines, r.slots[(r.head+i)%logRingMaxLines])
	}
	if len(out.Lines) > 0 {
		out.FirstSeq = out.Lines[0].Seq
	}
	return out
}

func mintGenerationID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// As mintDeployID: a broken crypto/rand is a platform fault, not
		// a reason to fail a deploy's follower start.
		return "log-0000000000000000"
	}
	return "log-" + hex.EncodeToString(b[:])
}

// truncateLogLine caps one already-redacted log line at logLineMaxBytes
// on a rune boundary, marking the cut.
func truncateLogLine(line string) string {
	return truncateTo(line, logLineMaxBytes)
}

// follower is one pipeline location's current (or last) log follower: its
// generation, cancel and done, its ring, and its publish buffer. Store.mu
// guards the map; follower.mu guards everything below except the immutable
// generation, pipelineID, ring pointer, publisher and channels.
type follower struct {
	generation string
	pipelineID string
	ring       *logRing
	publisher  LogPublisher
	cancel     context.CancelFunc
	done       chan struct{}

	mu              sync.Mutex
	pending         []LogLine
	windowStart     time.Time
	windowPublished int
	requestedReason string
	finishing       bool
	finished        bool
	stopFlush       chan struct{}
	flushStopped    chan struct{}
}

func newFollower(generation, pipelineID string, publisher LogPublisher) *follower {
	f := &follower{
		generation:   generation,
		pipelineID:   pipelineID,
		ring:         newLogRing(generation),
		publisher:    publisher,
		done:         make(chan struct{}),
		stopFlush:    make(chan struct{}),
		flushStopped: make(chan struct{}),
	}
	go f.flushLoop()
	return f
}

func (f *follower) flushLoop() {
	defer close(f.flushStopped)
	ticker := time.NewTicker(logPublishInterval)
	defer ticker.Stop()
	for {
		select {
		case <-f.stopFlush:
			return
		case <-ticker.C:
			f.mu.Lock()
			if !f.finished {
				f.flushLocked(time.Now())
			}
			f.mu.Unlock()
		}
	}
}

// sink is the process line sink: redact first, then truncate, then append
// to the ring and (when a publisher is wired) queue for coalesced
// publishing. Nothing unredacted is retained or published.
func (f *follower) sink(redactor func(string) string) process.LineSink {
	return func(stream process.Stream, line string) {
		if redactor != nil {
			line = redactor(line)
		}
		text := truncateLogLine(line)
		wire := logStreamOut
		if stream == process.StreamStderr {
			wire = logStreamErr
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.finished {
			return
		}
		ln := f.ring.append(wire, text)
		if f.publisher == nil {
			return
		}
		f.pending = append(f.pending, ln)
		if len(f.pending) >= logPublishBatch {
			f.flushLocked(time.Now())
		}
	}
}

// flushLocked publishes buffered lines in one event, at most
// logPublishCap per logPublishInterval window. Lines past the cap stay in
// the ring and are dropped from the publish path.
func (f *follower) flushLocked(now time.Time) {
	if len(f.pending) == 0 || f.publisher == nil {
		return
	}
	if f.windowStart.IsZero() || now.Sub(f.windowStart) >= logPublishInterval {
		f.windowStart = now
		f.windowPublished = 0
	}
	batch := f.pending
	f.pending = nil
	remaining := logPublishCap - f.windowPublished
	if remaining <= 0 {
		return
	}
	if len(batch) > remaining {
		batch = batch[:remaining]
	}
	f.windowPublished += len(batch)
	f.publisher.PublishLog(f.pipelineID, LogEvent{
		Event: logEventLines, Generation: f.generation, Lines: batch,
	})
}

func (f *follower) requestStop(reason string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.finished || f.finishing {
		return
	}
	if f.requestedReason == "" {
		f.requestedReason = reason
	}
}

// stopReason takes the requested reason when one was given, otherwise
// classifies the process outcome, and marks the follower finishing so a
// stop request racing natural exit cannot rewrite why it ended.
func (f *follower) stopReason(err error) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finishing = true
	if f.requestedReason != "" {
		return f.requestedReason
	}
	if err != nil {
		return logReasonFailed
	}
	return logReasonStopped
}

func (f *follower) finish(reason string) {
	f.mu.Lock()
	if f.finished {
		f.mu.Unlock()
		return
	}
	f.flushLocked(time.Now())
	lastSeq := f.ring.setEnded(reason)
	if f.publisher != nil {
		f.publisher.PublishLog(f.pipelineID, LogEvent{
			Event: logEventEnded, Generation: f.generation, Seq: lastSeq, Reason: reason,
		})
	}
	f.finished = true
	f.mu.Unlock()
	close(f.stopFlush)
	<-f.flushStopped
	close(f.done)
}

func (f *follower) snapshot() LogsSnapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ring.snapshot(!f.finished)
}

// startFollower starts a follower for a successful up's pipeline, with a
// new generation and a fresh ring. It refuses to replace a record whose
// goroutine is still live (single flight; logged by kind only) rather
// than run two readers for one location. It starts nothing once the
// store is closed, checked under the same lock that adds the follower, so
// Close either sees the follower and stops it or prevents it.
func (s *Store) startFollower(location catalog.Location, found *located) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.logger.Debug("a log follower was not started because the store is closed")
		return
	}
	if existing, ok := s.followers[location]; ok {
		select {
		case <-existing.done:
		default:
			s.mu.Unlock()
			s.logger.Debug("a log follower was not started", "kind", string(KindBusy))
			return
		}
	}
	rec := newFollower(mintGenerationID(), string(found.document.Pipeline.ID), s.logPublisher)
	ctx, cancel := context.WithCancel(s.baseCtx)
	rec.cancel = cancel
	s.followers[location] = rec
	s.mu.Unlock()

	redactor := s.environment.Redactor(found.plan)
	go s.runFollower(ctx, rec, found, redactor)
}

func (s *Store) runFollower(ctx context.Context, rec *follower, found *located, redactor func(string) string) {
	_, err := process.RunComposeFollowing(ctx, found.project, found.document.Dir, rec.sink(redactor))
	reason := rec.stopReason(err)
	if err != nil {
		s.logger.Debug("a log follower ended", "reason", reason, "kind", string(process.KindOf(err)))
	} else {
		s.logger.Debug("a log follower ended", "reason", reason)
	}
	rec.finish(reason)
}

// stopFollower asks the location's follower to stop with reason and waits
// bounded for its goroutine. With no follower, or one already finished,
// it changes nothing: the old ring and its ended reason stay retained.
func (s *Store) stopFollower(location catalog.Location, reason string) {
	s.mu.Lock()
	rec, ok := s.followers[location]
	s.mu.Unlock()
	if !ok {
		return
	}
	rec.requestStop(reason)
	rec.cancel()
	timer := time.NewTimer(followerStopTimeout)
	defer timer.Stop()
	select {
	case <-rec.done:
	case <-timer.C:
		s.logger.Debug("a log follower did not stop in time", "reason", reason)
	}
}

// Logs answers the snapshot query for location: the pipeline is opened so
// wrong, unauthorized and unavailable roots map as a deploy's location
// failures do, then the current or last follower's ring answers. Before
// any follower has run for the location, the answer is an empty snapshot
// with no generation. Opening writes nothing and needs no generator wired.
func (s *Store) Logs(location catalog.Location) (*LogsSnapshot, error) {
	if _, err := s.catalog.Open(location); err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("a logs snapshot was not opened", "kind", string(fault.Kind))
		return nil, fault
	}
	s.mu.Lock()
	rec, ok := s.followers[location]
	s.mu.Unlock()
	if !ok {
		return &LogsSnapshot{Lines: []LogLine{}}, nil
	}
	snapshot := rec.snapshot()
	return &snapshot, nil
}
