package deploy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/process"
)

// Streaming (#32, slice 2): a deploy, a stop or a recreate publishes its
// progress as deploy events while it runs, and keeps enough state for the
// status query a late subscriber reconciles from (the channel has no
// replay). The builder-pinned bounds, held by the burst and tail tests:
//
//   - coalesceInterval (100ms) and coalesceLineCap (20 lines): output is
//     buffered and flushed as one output event per interval or cap, so a
//     fast build log cannot fill the hub's 64-message client queue
//     (channel.DefaultOutboundBuffer) and disconnect a reading page.
//   - tailBound (200 lines): the status query's tail and each step's
//     report output keep the last 200 lines of a run, the same bound in
//     both places.
//   - maxLineBytes (1024): a line longer than this is truncated, after
//     redaction, with truncationMarker appended.
//
// The sink is non-blocking by construction: it redacts, truncates,
// appends to the buffers (a mutex held for the append only) and
// publishes through the Publisher, whose contract is the hub's — never
// blocks. A page that cannot keep up is disconnected by the hub, not
// waited for, and the build is never stalled behind it.
const (
	coalesceInterval = 100 * time.Millisecond
	coalesceLineCap  = 20
	tailBound        = 200
	maxLineBytes     = 1024
	truncationMarker = "…[truncated]"
)

// Event kinds and step states on the channel (schema/channel.schema.json's
// deploy payload contract, deploy/CLAUDE.md).
const (
	eventStarted  = "started"
	eventStep     = "step"
	eventOutput   = "output"
	eventFinished = "finished"

	statusRunning = "running"
)

// Event is one operation's progress event, handed to the Publisher. httpapi
// backs the Publisher with the channel hub and turns Report into the
// wire shape (deployReportOf), so this package never spells the channel
// envelope. Seq is assigned by the session, monotonic per run from 1.
type Event struct {
	Event    string
	DeployID string
	Seq      int64
	Step     StepName
	Status   string
	Stream   string
	Lines    []string
	Report   *Report
}

// Publisher receives deploy events and runtime status changes for one
// pipeline. It must not block (the hub's Publish is its model) and must be
// safe for concurrent use.
type Publisher interface {
	PublishDeploy(pipelineID string, event Event)
	PublishStatus(pipelineID string, status RuntimeStatus)
	// Subscribed reports whether anyone receives this pipeline's messages
	// now. It must not block. The status tick asks it right before each
	// derivation and skips a pipeline nobody watches.
	Subscribed(pipelineID string) bool
}

// Status is a pipeline's deploy state for the status query: the running
// operation's id, step and redacted tail, or the last finished report
// with its tail, or neither before any. It does not say which operation
// is running.
type Status struct {
	Running  bool
	DeployID string
	Step     StepName
	Tail     []string
	Report   *Report
	Runtime  RuntimeStatus
}

// runState is one location's deploy state for the status query and the
// cancel route: the running operation's cancel func while it runs, then its
// finished report and tail. Guarded by Store.mu.
type runState struct {
	deployID   string
	pipelineID string
	cancel     context.CancelFunc
	running    bool
	step       StepName
	tail       []string
	report     *Report
}

func mintDeployID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failing is a broken platform, not a deploy
		// outcome: an all-zero id is still unique enough not to collide
		// with a real one in practice, and refusing here would fail
		// every deploy on a hiccup this package cannot report.
		return "deploy-0000000000000000"
	}
	return "deploy-" + hex.EncodeToString(b[:])
}

// acquire claims location's single flight (#32, slice 2), the one claim a
// deploy, a stop and a recreate share, and derives the run's context from
// the caller's: cancelling the request cancels the run, and the cancel
// route cancels it through the stored func. A second claim while one
// runs is KindBusy before anything is looked at. first is the
// operation's first step.
func (s *Store) acquire(ctx context.Context, location catalog.Location, first StepName) (context.Context, *runState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if current, ok := s.states[location]; ok && current.running {
		return nil, nil, &Error{Kind: KindBusy}
	}
	runCtx, cancel := context.WithCancel(ctx)
	// The step starts at the operation's first, prerequisites or a
	// stop's down: between the claim and the first
	// step event the status query already answers running, and a
	// running status carries its step exactly while running (the
	// schema's pairing), never a running status with no step.
	state := &runState{deployID: mintDeployID(), cancel: cancel, running: true, step: first, tail: []string{}}
	s.states[location] = state
	return runCtx, state, nil
}

// release ends a run's flight: its context is cancelled (the cleanup
// down runs under its own fresh context, never this one) and, on a
// pre-report failure path that never finished, the state stops reading
// as running with no report.
func (s *Store) release(location catalog.Location, state *runState) {
	state.cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.states[location] == state && state.running {
		state.running = false
	}
}

// Status answers the status query for location: the pipeline is opened
// so wrong, unauthorized and unavailable roots map exactly as a deploy's
// location failures do, the runtime state is derived on demand under the
// caller's ctx and noted (publishing only a change), and the in-memory
// deploy state says the rest. A caller that has gone away by the end of
// the derivation is answered KindIO and nothing is recorded or published,
// so a derivation its cancel cut short never becomes the published state.
// Opening writes nothing and needs no generator wired.
func (s *Store) Status(ctx context.Context, location catalog.Location) (*Status, error) {
	document, err := s.catalog.Open(location)
	if err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("a deploy status was not opened", "kind", string(fault.Kind))
		return nil, fault
	}
	runtime := s.deriveStatus(ctx, location, document)
	if ctx.Err() != nil {
		s.logger.Debug("a deploy status was cancelled by its caller", "kind", string(KindIO))
		return nil, &Error{Kind: KindIO}
	}
	s.noteStatus(location, string(document.Pipeline.ID), runtime)
	s.mu.Lock()
	defer s.mu.Unlock()
	state, known := s.states[location]
	if !known {
		return &Status{Tail: []string{}, Runtime: runtime}, nil
	}
	status := &Status{DeployID: state.deployID, Tail: append([]string{}, state.tail...), Runtime: runtime}
	if state.running {
		status.Running = true
		status.Step = state.step
		return status, nil
	}
	if state.report != nil {
		status.Report = state.report
		return status, nil
	}
	return status, nil
}

// Cancel cancels the operation running at location, if any — a deploy, a
// stop or a recreate — and answers its status as it stood: the running
// operation's context is cancelled first, whatever ctx says, the cleanup
// down after a cancelled up then runs fresh (slice 1's path) and the
// finished event and report carry the outcome — cancel itself claims
// nothing. ctx only bounds the runtime derivation that follows, whose
// answer is not noted or published. With nothing running it is
// KindNotFound (after the location is settled, so a wrong root still
// answers its own kind), and nothing is done.
func (s *Store) Cancel(ctx context.Context, location catalog.Location) (*Status, error) {
	s.mu.Lock()
	state, known := s.states[location]
	running := known && state.running
	var snapshot *Status
	var cancel context.CancelFunc
	if running {
		snapshot = &Status{
			Running: true, DeployID: state.deployID, Step: state.step,
			Tail: append([]string{}, state.tail...),
		}
		cancel = state.cancel
	}
	s.mu.Unlock()
	if running {
		cancel()
		snapshot.Runtime = s.deriveForLocation(ctx, location)
		s.logger.Debug("a running deploy, stop or recreate was cancelled", "step", string(snapshot.Step))
		return snapshot, nil
	}
	if _, err := s.catalog.Open(location); err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("a deploy cancel was not opened", "kind", string(fault.Kind))
		return nil, fault
	}
	return nil, &Error{Kind: KindNotFound}
}

type pendingLine struct {
	step   StepName
	stream string
	line   string
}

// session is one run's publishing state: the sequence, the coalescing
// buffer and one output tail for each step that ran compose. Its mutex serializes the
// sink (called from process's two copying goroutines), the flush timer
// and the step events, which is what makes seq order the arrival order.
type session struct {
	store      *Store
	location   catalog.Location
	pipelineID string
	deployID   string

	mu      sync.Mutex
	seq     int64
	pending []pendingLine
	tails   map[StepName][]string
	done    chan struct{}
}

func newSession(store *Store, location catalog.Location, state *runState) *session {
	sess := &session{
		store: store, location: location, pipelineID: state.pipelineID,
		deployID: state.deployID, tails: map[StepName][]string{}, done: make(chan struct{}),
	}
	go sess.flushLoop()
	return sess
}

func (sess *session) close() { close(sess.done) }

func (sess *session) flushLoop() {
	ticker := time.NewTicker(coalesceInterval)
	defer ticker.Stop()
	for {
		select {
		case <-sess.done:
			return
		case <-ticker.C:
			sess.mu.Lock()
			sess.flushLocked()
			sess.mu.Unlock()
		}
	}
}

// publishLocked assigns the next seq and hands the event over. The
// publisher must not block (hub.Publish's contract); it is called with
// the session mutex held so events reach it in seq order.
func (sess *session) publishLocked(event Event) {
	sess.seq++
	event.DeployID = sess.deployID
	event.Seq = sess.seq
	if sess.store.publisher != nil {
		sess.store.publisher.PublishDeploy(sess.pipelineID, event)
	}
}

func (sess *session) emitStarted() {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.publishLocked(Event{Event: eventStarted})
}

// emitStep flushes any pending output (it belongs to earlier steps),
// records the current step for the status query, and publishes the step
// event with state running, ok, failed or skipped.
func (sess *session) emitStep(step StepName, status string) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	sess.flushLocked()
	sess.store.mu.Lock()
	if state, ok := sess.store.states[sess.location]; ok {
		state.step = step
	}
	sess.store.mu.Unlock()
	sess.publishLocked(Event{Event: eventStep, Step: step, Status: status})
}

// finish flushes and publishes the finished event carrying the final
// report, then stores that report as the location's last — the status
// query answers it from then on — and answers it, exactly as the POST
// will.
func (sess *session) finish(report *Report) *Report {
	sess.mu.Lock()
	sess.flushLocked()
	sess.publishLocked(Event{Event: eventFinished, Report: report})
	sess.mu.Unlock()
	sess.store.mu.Lock()
	if state, ok := sess.store.states[sess.location]; ok {
		state.report = report
		state.running = false
	}
	sess.store.mu.Unlock()
	return report
}

// sinkFor is the line sink for one step's compose runs: redact first
// (connectionenv.Redact over the one line — passwords hold no line
// feed and TLS material travels base64 into .env, and Redact is
// line-aware for the multi-line PEM texts behind the base64, each of
// whose lines is a redactable value, so a PEM echoed line by line is
// replaced line by line), then truncate, then retain in the step's
// tail and the run's tail, then buffer for coalesced publishing.
// Nothing unredacted is published, retained or logged: redaction
// precedes coalescing, both tails and the report built from them.
func (sess *session) sinkFor(step StepName, plan connectionenv.Plan) process.LineSink {
	return func(stream process.Stream, line string) {
		redacted := truncateLine(sess.store.environment.Redact(plan, line))
		sess.mu.Lock()
		defer sess.mu.Unlock()
		sess.pending = append(sess.pending, pendingLine{step: step, stream: string(stream), line: redacted})
		sess.tails[step] = appendBounded(sess.tails[step], redacted)
		sess.store.mu.Lock()
		if state, ok := sess.store.states[sess.location]; ok {
			state.tail = appendBounded(state.tail, redacted)
		}
		sess.store.mu.Unlock()
		if len(sess.pending) >= coalesceLineCap {
			sess.flushLocked()
		}
	}
}

// flushLocked publishes the buffered output as one event per run of
// consecutive lines from the same step and stream, in arrival order.
func (sess *session) flushLocked() {
	if len(sess.pending) == 0 {
		return
	}
	pending := sess.pending
	sess.pending = nil
	for i := 0; i < len(pending); {
		j := i + 1
		for j < len(pending) && pending[j].step == pending[i].step && pending[j].stream == pending[i].stream {
			j++
		}
		lines := make([]string, 0, j-i)
		for _, line := range pending[i:j] {
			lines = append(lines, line.line)
		}
		sess.publishLocked(Event{
			Event: eventOutput, Step: pending[i].step,
			Stream: pending[i].stream, Lines: lines,
		})
		i = j
	}
}

// stepOutput is one step's report output: its bounded tail joined as
// lines, empty when the run wrote nothing.
func (sess *session) stepOutput(step StepName) string {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	tail := sess.tails[step]
	if len(tail) == 0 {
		return ""
	}
	out := ""
	for _, line := range tail {
		out += line + "\n"
	}
	return out
}

func appendBounded(tail []string, line string) []string {
	tail = append(tail, line)
	if len(tail) > tailBound {
		tail = append([]string{}, tail[len(tail)-tailBound:]...)
	}
	return tail
}

// truncateLine caps one already-redacted line at maxLineBytes on a rune
// boundary, marking the cut.
func truncateLine(line string) string {
	return truncateTo(line, maxLineBytes)
}

// truncateTo caps one already-redacted line at max bytes on a rune
// boundary, marking the cut. Deploy's build tail uses maxLineBytes; the
// log ring uses logLineMaxBytes (#34).
func truncateTo(line string, limit int) string {
	if len(line) <= limit {
		return line
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(line[cut]) {
		cut--
	}
	return line[:cut] + truncationMarker
}
