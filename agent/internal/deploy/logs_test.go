// Container log streaming (#34, slice 1): the ring's builder-pinned
// bounds at its own surface, and the follower's real lifecycle through
// the fake docker on PATH and a recording LogPublisher. None of these is
// parallel: the harness sets HOME and PATH for the whole process.

package deploy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
)

// logRecordingPublisher records both deploy and log events. Implementing
// both is what SetPublisher's type assertion needs to wire the log seam.
type logRecordingPublisher struct {
	mu       sync.Mutex
	events   []LogEvent
	pipes    []string
	statuses []RuntimeStatus
	// unwatched makes Subscribed answer false for every pipeline; by
	// default every pipeline has a subscriber.
	unwatched bool
}

func (p *logRecordingPublisher) PublishDeploy(string, Event) {}

func (p *logRecordingPublisher) Subscribed(string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.unwatched
}

// PublishStatus records under the mutex: the runtime status tick calls it
// from its own goroutine while a test reads statusCount.
func (p *logRecordingPublisher) PublishStatus(_ string, status RuntimeStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.statuses = append(p.statuses, status)
}

func (p *logRecordingPublisher) statusCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.statuses)
}

func (p *logRecordingPublisher) PublishLog(pipelineID string, event LogEvent) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cloned := event
	cloned.Lines = append([]LogLine(nil), event.Lines...)
	p.events = append(p.events, cloned)
	p.pipes = append(p.pipes, pipelineID)
}

func (p *logRecordingPublisher) snap() []LogEvent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]LogEvent(nil), p.events...)
}

func (p *logRecordingPublisher) pipesSnap() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.pipes...)
}

func (tree *deployTree) writeLogsLines(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.home, "logs-lines"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (tree *deployTree) setLogsMode(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.home, "fake-logs-mode"), []byte(mode), 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitLogs polls the store's snapshot until condition holds, failing with
// the last snapshot after a generous ceiling.
func waitLogs(t *testing.T, tree *deployTree, location catalog.Location, what string, condition func(*LogsSnapshot) bool) *LogsSnapshot {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last *LogsSnapshot
	var err error
	for {
		last, err = tree.deploy.Logs(location)
		if err == nil && condition(last) {
			return last
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; last snapshot %+v err %v", what, last, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitLogEvents(t *testing.T, publisher *logRecordingPublisher, what string, condition func([]LogEvent) bool) []LogEvent {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		events := publisher.snap()
		if condition(events) {
			return events
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s; events %+v", what, events)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// startedLogTree builds the standard fake-docker tree with one pipeline
// and a recording publisher wired before anything deploys.
func startedLogTree(t *testing.T) (*deployTree, *logRecordingPublisher) {
	t.Helper()
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	publisher := &logRecordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	return tree, publisher
}

func TestLogRingBoundsAndSnapshotIsolation(t *testing.T) {
	t.Parallel()
	ring := newLogRing("log-0123456789abcdef")
	for i := 0; i < logRingMaxLines+5; i++ {
		ring.append(logStreamOut, "line")
	}
	snap := ring.snapshot(true)
	if snap.Generation != "log-0123456789abcdef" {
		t.Errorf("snapshot generation is %q", snap.Generation)
	}
	if len(snap.Lines) != logRingMaxLines {
		t.Fatalf("ring holds %d lines, want %d", len(snap.Lines), logRingMaxLines)
	}
	if snap.FirstSeq != 6 || snap.LastSeq != int64(logRingMaxLines+5) || snap.DroppedBefore != 5 {
		t.Errorf("after %d appends: first %d last %d dropped %d, want 6/%d/5",
			logRingMaxLines+5, snap.FirstSeq, snap.LastSeq, snap.DroppedBefore, logRingMaxLines+5)
	}
	for i, line := range snap.Lines {
		if line.Seq != int64(i+6) {
			t.Fatalf("line %d has seq %d, want %d", i, line.Seq, i+6)
		}
	}
	if snap.Ended != "" || !snap.Following {
		t.Errorf("a live snapshot is following=%v ended=%q, want true/empty", snap.Following, snap.Ended)
	}

	// Snapshot isolation: mutating the returned slice does not reach the ring.
	snap.Lines[0].Text = "mutated"
	again := ring.snapshot(true)
	if again.Lines[0].Text != "line" {
		t.Errorf("mutating a snapshot changed the ring: %q", again.Lines[0].Text)
	}

	// Byte bound: 4 KiB lines bind before the line count, exactly at 256.
	big := newLogRing("g")
	text := strings.Repeat("x", logLineMaxBytes)
	for i := 0; i < 300; i++ {
		big.append(logStreamOut, text)
	}
	bsnap := big.snapshot(true)
	if len(bsnap.Lines) != 256 {
		t.Fatalf("byte-bound ring holds %d lines, want 256", len(bsnap.Lines))
	}
	if bsnap.FirstSeq != 45 || bsnap.LastSeq != 300 || bsnap.DroppedBefore != 44 {
		t.Errorf("byte-bound ring counters first %d last %d dropped %d, want 45/300/44",
			bsnap.FirstSeq, bsnap.LastSeq, bsnap.DroppedBefore)
	}
	bytes := 0
	for _, line := range bsnap.Lines {
		bytes += len(line.Text)
	}
	if bytes > logRingMaxBytes {
		t.Errorf("ring retains %d bytes, want at most %d", bytes, logRingMaxBytes)
	}

	// Ended is recorded once, returned with the last seq, and surfaced
	// only when the follower is no longer live.
	if got := big.setEnded(logReasonFailed); got != 300 {
		t.Errorf("setEnded answered last seq %d, want 300", got)
	}
	big.setEnded(logReasonStopped)
	ended := big.snapshot(false)
	if ended.Ended != logReasonFailed || ended.Following {
		t.Errorf("ended snapshot is following=%v ended=%q, want false/failed", ended.Following, ended.Ended)
	}
	if live := big.snapshot(true); live.Ended != "" {
		t.Errorf("a live snapshot carries ended %q, want empty", live.Ended)
	}
}

func TestLogGenerationFormatAndLineTruncation(t *testing.T) {
	t.Parallel()
	pattern := regexp.MustCompile(`^log-[0-9a-f]{16}$`)
	first, second := mintGenerationID(), mintGenerationID()
	if !pattern.MatchString(first) || !pattern.MatchString(second) {
		t.Fatalf("generation ids %q and %q do not match log- plus 16 lowercase hex", first, second)
	}
	if first == second {
		t.Errorf("two generations were minted equal: %q", first)
	}

	short := "short line"
	if got := truncateLogLine(short); got != short {
		t.Errorf("truncateLogLine changed a short line to %q", got)
	}
	long := strings.Repeat("x", logLineMaxBytes+500)
	cut := truncateLogLine(long)
	if cut != strings.Repeat("x", logLineMaxBytes)+truncationMarker {
		t.Errorf("ASCII truncation length %d, suffix %q; want 4096 bytes plus the marker",
			len(cut), cut[max(0, len(cut)-20):])
	}
	// A multi-byte rune straddling the cut is not split.
	multi := "a" + strings.Repeat("é", 3000)
	mcut := truncateLogLine(multi)
	if !utf8.ValidString(mcut) || !strings.HasSuffix(mcut, truncationMarker) {
		t.Errorf("multi-byte truncation is not valid UTF-8 ending in the marker: valid=%v tail=%q",
			utf8.ValidString(mcut), mcut[max(0, len(mcut)-20):])
	}
	if len(mcut) > logLineMaxBytes+len(truncationMarker) {
		t.Errorf("multi-byte truncation is %d bytes, want at most %d", len(mcut), logLineMaxBytes+len(truncationMarker))
	}
}

func TestDeployStartsFollowerAndPublishesLinesAndStoppedAtClose(t *testing.T) {
	tree, publisher := startedLogTree(t)
	tree.writeLogsLines(t, "first line\nsecond line\nthird line\n")

	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	snap := waitLogs(t, tree, tree.location(), "three followed lines", func(s *LogsSnapshot) bool {
		return s.Following && len(s.Lines) == 3
	})
	if !regexp.MustCompile(`^log-[0-9a-f]{16}$`).MatchString(snap.Generation) {
		t.Errorf("generation is %q, want log- plus 16 hex", snap.Generation)
	}
	if snap.Ended != "" {
		t.Errorf("a following snapshot carries ended %q, want empty", snap.Ended)
	}
	if snap.LastSeq != 3 || snap.FirstSeq != 1 || snap.DroppedBefore != 0 {
		t.Errorf("snapshot counters first %d last %d dropped %d, want 1/3/0",
			snap.FirstSeq, snap.LastSeq, snap.DroppedBefore)
	}
	for i, want := range []string{"first line", "second line", "third line"} {
		line := snap.Lines[i]
		if line.Seq != int64(i+1) || line.Stream != logStreamOut || line.Text != want {
			t.Errorf("line %d is %+v, want seq %d out %q", i, line, i+1, want)
		}
	}

	// The follower's exact argv, using the same project as the up.
	calls := tree.dockerCalls(t)
	wantArgv := "compose -f generated/compose.yaml -p " + tree.project() + " logs --follow --no-color --no-log-prefix --tail=0"
	if !strings.Contains(calls, wantArgv) {
		t.Errorf("the logs follower never ran %q; calls:\n%s", wantArgv, calls)
	}

	// Lines are published with the ring's generation and seqs; there is no
	// top-level seq on a lines event.
	events := waitLogEvents(t, publisher, "the three lines to publish", func(events []LogEvent) bool {
		n := 0
		for _, event := range events {
			if event.Event == logEventLines && event.Generation == snap.Generation {
				n += len(event.Lines)
			}
		}
		return n >= 3
	})
	seen := map[int64]string{}
	for _, event := range events {
		if event.Generation != snap.Generation {
			continue
		}
		switch event.Event {
		case logEventLines:
			if event.Seq != 0 || event.Reason != "" {
				t.Errorf("a lines event carries seq=%d reason=%q, want neither", event.Seq, event.Reason)
			}
			for _, line := range event.Lines {
				seen[line.Seq] = line.Text
			}
		}
	}
	for seq, want := range map[int64]string{1: "first line", 2: "second line", 3: "third line"} {
		if seen[seq] != want {
			t.Errorf("published seq %d is %q, want %q", seq, seen[seq], want)
		}
	}
	for _, pipe := range publisher.pipesSnap() {
		if pipe != "orders" {
			t.Errorf("a log event was published for pipeline %q, want the model id orders", pipe)
		}
	}

	// Store.Close stops the follower with reason stopped, publishes ended
	// once with the last seq, and keeps the ring and its reason queryable.
	tree.deploy.Close()
	tree.deploy.Close()
	snap = waitLogs(t, tree, tree.location(), "the stopped snapshot", func(s *LogsSnapshot) bool {
		return !s.Following && s.Ended == logReasonStopped
	})
	if len(snap.Lines) != 3 || snap.LastSeq != 3 || snap.Generation == "" {
		t.Errorf("after Close the ring is %+v, want the three lines retained", snap)
	}
	events = publisher.snap()
	endedCount := 0
	for _, event := range events {
		if event.Event == logEventEnded && event.Generation == snap.Generation {
			endedCount++
			if event.Reason != logReasonStopped || event.Seq != 3 {
				t.Errorf("ended event is %+v, want stopped at seq 3", event)
			}
		}
	}
	if endedCount != 1 {
		t.Errorf("saw %d ended events after Close, want exactly 1", endedCount)
	}
}

// The one Store.Close ends both background halves together: the runtime
// status tick (#35) stops publishing and the log follower (#34) ends
// stopped, with exactly one ended event. A second Close returns.
func TestCloseStopsTheStatusTickAndTheFollowerTogether(t *testing.T) {
	tree, publisher := startedLogTree(t)
	tree.writeLogsLines(t, "only line\n")
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")
	tree.deploy.interval = 15 * time.Millisecond
	tree.deploy.Start()

	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	waitLogs(t, tree, tree.location(), "the follower to follow its line", func(s *LogsSnapshot) bool {
		return s.Following && len(s.Lines) == 1
	})
	waitFor(t, "one published status", 3*time.Second, func() bool {
		return publisher.statusCount() >= 1
	})

	tree.deploy.Close()
	snap, err := tree.deploy.Logs(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Following || snap.Ended != logReasonStopped {
		t.Errorf("after Close the snapshot is following=%v ended=%q, want not following and stopped", snap.Following, snap.Ended)
	}
	endedCount := 0
	for _, event := range publisher.snap() {
		if event.Event == logEventEnded {
			endedCount++
		}
	}
	if endedCount != 1 {
		t.Errorf("saw %d ended events after Close, want exactly 1", endedCount)
	}

	countAtClose := publisher.statusCount()
	tree.setPs(t, psObject("exited", intPtr(0), false)+"\n")
	time.Sleep(80 * time.Millisecond)
	if got := publisher.statusCount(); got != countAtClose {
		t.Errorf("the closed tick published %d more statuses", got-countAtClose)
	}

	tree.deploy.Close()
}

// A deploy after Close still runs its up, but no follower starts: Close
// marks the store closed under the lock startFollower checks.
func TestNoFollowerStartsAfterClose(t *testing.T) {
	tree, _ := startedLogTree(t)
	tree.deploy.Close()

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if got := stepOf(t, report, StepUp); got.Status != StatusOK {
		t.Fatalf("up after Close is %s, want ok (%+v)", got.Status, report.Steps)
	}
	snap, err := tree.deploy.Logs(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Generation != "" || snap.Following {
		t.Errorf("after Close the snapshot is %+v, want no generation and not following", snap)
	}
	if calls := tree.dockerCalls(t); strings.Contains(calls, " logs ") {
		t.Errorf("a logs follower ran after Close; calls:\n%s", calls)
	}
}

// A deploy blocked at validation (#36) never reaches the stop before its
// up, so the running follower keeps its generation and keeps following.
func TestADeployBlockedByValidationLeavesTheFollowerRunning(t *testing.T) {
	tree, publisher := startedLogTree(t)
	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	before := waitLogs(t, tree, tree.location(), "the follower to follow", func(s *LogsSnapshot) bool {
		return s.Following && s.Generation != ""
	})

	blocked := deployPipelineYAML("src-conn", "dst-conn") + `processingSteps:
  - id: enrich
    type: customCode
    configuration:
      entrypoint: enrich
`
	if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(blocked), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemValidationFailed {
		t.Fatalf("problem is %+v, want validationFailed", report.Problem)
	}
	after, err := tree.deploy.Logs(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if after.Generation != before.Generation || !after.Following {
		t.Errorf("after the blocked deploy the snapshot is generation %q following=%v, want %q still following",
			after.Generation, after.Following, before.Generation)
	}
	for _, event := range publisher.snap() {
		if event.Event == logEventEnded {
			t.Errorf("the blocked deploy published an ended event %+v", event)
		}
	}
}

func TestDeployLogFollowerRedactsTruncatesAndNeverLogsLines(t *testing.T) {
	const canary = "s3cr3t-log-canary-4f7a91"
	tree := saslTree(t, canary)
	publisher := &logRecordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	if err := os.WriteFile(filepath.Join(tree.home, "logs-lines"), []byte(
		"password="+canary+"\n"+
			"keepme user-code-secret-stays-here!\n"+
			strings.Repeat("z", 2000)+canary+strings.Repeat("y", 4000)+"\n"+
			"tail-marker\n",
	), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	snap := waitLogs(t, tree, tree.location(), "four redacted lines", func(s *LogsSnapshot) bool {
		return len(s.Lines) >= 4
	})
	encoded, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), canary) {
		t.Errorf("the snapshot carries the credential: %s", encoded[:min(len(encoded), 300)])
	}
	if strings.Contains(tree.logs.String(), canary) {
		t.Errorf("an agent log line carries the credential:\n%s", tree.logs.String())
	}
	if strings.Contains(tree.logs.String(), "tail-marker") || strings.Contains(tree.logs.String(), "user-code-secret-stays-here!") {
		t.Errorf("an agent log line carries log content:\n%s", tree.logs.String())
	}
	if !strings.Contains(snap.Lines[0].Text, "[redacted]") {
		t.Errorf("line 1 is %q, want the credential replaced with [redacted]", snap.Lines[0].Text)
	}
	// The claim is limited to the resolved credential values: a value the
	// user set in their own code is not redacted.
	if snap.Lines[1].Text != "keepme user-code-secret-stays-here!" {
		t.Errorf("line 2 is %q, want the user's own value untouched", snap.Lines[1].Text)
	}
	truncated := snap.Lines[2].Text
	if !strings.HasSuffix(truncated, truncationMarker) {
		t.Errorf("line 3 does not end in the truncation marker: %q", truncated[max(0, len(truncated)-30):])
	}
	if len(truncated) > logLineMaxBytes+len(truncationMarker) {
		t.Errorf("line 3 is %d bytes, want at most %d", len(truncated), logLineMaxBytes+len(truncationMarker))
	}
	if strings.Contains(truncated, canary) {
		t.Errorf("line 3 carries the credential after truncation")
	}
	if snap.Lines[3].Text != "tail-marker" {
		t.Errorf("line 4 is %q, want the line after the long one intact", snap.Lines[3].Text)
	}

	events := waitLogEvents(t, publisher, "the redacted lines to publish", func(events []LogEvent) bool {
		n := 0
		for _, event := range events {
			if event.Event == logEventLines {
				n += len(event.Lines)
			}
		}
		return n >= 4
	})
	published, _ := json.Marshal(events)
	if strings.Contains(string(published), canary) {
		t.Errorf("published log events carry the credential")
	}
}

func TestDeployLogFollowerEndsStoppedOnCleanExitAndFailedOnError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mode   string
		reason string
	}{
		{"clean exit", "exit", logReasonStopped},
		{"process failure", "fail", logReasonFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tree, publisher := startedLogTree(t)
			tree.writeLogsLines(t, "started-line\n")
			tree.setLogsMode(t, tc.mode)

			if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
				t.Fatal(err)
			}
			snap := waitLogs(t, tree, tree.location(), "the follower to end "+tc.reason, func(s *LogsSnapshot) bool {
				return !s.Following && s.Ended == tc.reason
			})
			if snap.Generation == "" || snap.LastSeq != int64(len(snap.Lines)) || len(snap.Lines) < 1 {
				t.Errorf("ended snapshot is %+v, want a retained generation with its lines", snap)
			}
			if tc.mode == "fail" {
				sawErr := false
				for _, line := range snap.Lines {
					if line.Stream == logStreamErr && strings.Contains(line.Text, "planted-logs-fail") {
						sawErr = true
					}
				}
				if !sawErr {
					t.Errorf("failed follower snapshot %+v does not hold the stderr line labelled err", snap)
				}
			}
			events := waitLogEvents(t, publisher, "the ended event", func(events []LogEvent) bool {
				for _, event := range events {
					if event.Event == logEventEnded && event.Generation == snap.Generation {
						return true
					}
				}
				return false
			})
			for _, event := range events {
				if event.Event == logEventEnded && event.Generation == snap.Generation {
					if event.Reason != tc.reason || event.Seq != snap.LastSeq {
						t.Errorf("ended event is %+v, want reason %s at seq %d", event, tc.reason, snap.LastSeq)
					}
				}
			}
		})
	}
}

func TestDeployLogFollowerReplacedOnReDeployAndFailedUpKeepsOldRing(t *testing.T) {
	tree, publisher := startedLogTree(t)
	tree.writeLogsLines(t, "first-run-line\n")

	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	first := waitLogs(t, tree, tree.location(), "the first follower's line", func(s *LogsSnapshot) bool {
		return s.Following && len(s.Lines) == 1 && s.Lines[0].Text == "first-run-line"
	})

	// A second deploy stops the first follower as replaced before its up.
	// When that up fails, no new follower starts and the old ring stays
	// queryable with its ended reason retained.
	tree.setMode(t, "fail")
	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if stepOf(t, report, StepUp).Status != StatusFailed {
		t.Fatalf("second deploy up is %s, want failed", stepOf(t, report, StepUp).Status)
	}
	failed := waitLogs(t, tree, tree.location(), "the old ring ended replaced", func(s *LogsSnapshot) bool {
		return !s.Following && s.Ended == logReasonReplaced
	})
	if failed.Generation != first.Generation || len(failed.Lines) != 1 || failed.Lines[0].Text != "first-run-line" {
		t.Errorf("after a failed re-deploy the snapshot is %+v, want the first generation's retained ring", failed)
	}
	events := waitLogEvents(t, publisher, "the old generation's replaced event", func(events []LogEvent) bool {
		for _, event := range events {
			if event.Event == logEventEnded && event.Generation == first.Generation && event.Reason == logReasonReplaced {
				return true
			}
		}
		return false
	})
	for _, event := range events {
		if event.Event == logEventEnded && event.Generation == first.Generation && event.Seq != first.LastSeq {
			t.Errorf("replaced ended event seq is %d, want the old last seq %d", event.Seq, first.LastSeq)
		}
	}

	// A successful re-deploy mints a new generation and a fresh ring.
	tree.setMode(t, "ok")
	tree.writeLogsLines(t, "second-run-line\n")
	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	second := waitLogs(t, tree, tree.location(), "the new generation with its line", func(s *LogsSnapshot) bool {
		return s.Following && s.Generation != first.Generation && len(s.Lines) == 1 && s.Lines[0].Text == "second-run-line"
	})
	if second.LastSeq != 1 || second.FirstSeq != 1 || second.DroppedBefore != 0 {
		t.Errorf("a fresh ring has first %d last %d dropped %d, want 1/1/0",
			second.FirstSeq, second.LastSeq, second.DroppedBefore)
	}
	if second.Ended != "" {
		t.Errorf("new following generation carries ended %q", second.Ended)
	}
}

func TestDeployFailedUpStartsNoFollowerAndLogsIsEmpty(t *testing.T) {
	tree, publisher := startedLogTree(t)
	tree.writeLogsLines(t, "should-not-run\n")
	tree.setMode(t, "fail")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if stepOf(t, report, StepUp).Status != StatusFailed {
		t.Fatalf("up is %s, want failed", stepOf(t, report, StepUp).Status)
	}
	snap, err := tree.deploy.Logs(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Generation != "" || snap.Following || snap.Ended != "" || snap.LastSeq != 0 ||
		snap.FirstSeq != 0 || snap.DroppedBefore != 0 || len(snap.Lines) != 0 {
		t.Errorf("before any follower the snapshot is %+v, want an empty snapshot with no generation", snap)
	}
	if snap.Lines == nil {
		t.Error("the empty snapshot's lines is nil, want an empty slice that marshals as []")
	}
	if events := publisher.snap(); len(events) != 0 {
		t.Errorf("a failed first up published log events: %+v", events)
	}
	if strings.Contains(tree.dockerCalls(t), " logs ") {
		t.Errorf("a failed first up started a logs follower:\n%s", tree.dockerCalls(t))
	}
}

func TestDeployLogFollowerCoalescesPublishesBoundedAndKeepsAllInRing(t *testing.T) {
	tree, publisher := startedLogTree(t)
	var lines strings.Builder
	for i := 0; i < 500; i++ {
		lines.WriteString("burst-log-line-")
		lines.WriteString(strings.Repeat("a", i%7))
		lines.WriteString("\n")
	}
	tree.writeLogsLines(t, lines.String())

	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	snap := waitLogs(t, tree, tree.location(), "all 500 lines in the ring", func(s *LogsSnapshot) bool {
		return s.LastSeq == 500 && len(s.Lines) == 500
	})
	if snap.FirstSeq != 1 || snap.DroppedBefore != 0 {
		t.Errorf("ring counters first %d dropped %d, want 1/0", snap.FirstSeq, snap.DroppedBefore)
	}
	// Give the coalescing loop a moment to publish everything it will.
	time.Sleep(3 * logPublishInterval)
	events := publisher.snap()
	seen := map[int64]string{}
	total := 0
	for _, event := range events {
		if event.Event != logEventLines {
			continue
		}
		if len(event.Lines) > logPublishBatch {
			t.Errorf("a lines event carries %d lines, want at most the batch bound %d", len(event.Lines), logPublishBatch)
		}
		for _, line := range event.Lines {
			total++
			seen[line.Seq] = line.Text
		}
	}
	if total == 0 || total > 500 {
		t.Fatalf("published %d lines, want between 1 and all 500", total)
	}
	for seq, text := range seen {
		if seq < 1 || seq > 500 {
			t.Fatalf("published seq %d is outside 1..500", seq)
		}
		want := "burst-log-line-" + strings.Repeat("a", int(seq-1)%7)
		if text != want {
			t.Errorf("published seq %d is %q, want %q", seq, text, want)
		}
	}
}

// TestLogFollowerFlushCapIsPerWindow exercises the coalescing window
// directly so the cap is deterministic rather than a race with a 100 ms
// timer: at most logPublishCap lines publish per interval, excess is not
// published (the ring keeps it, the reader sees a gap), and a new interval
// starts a fresh budget.
func TestLogFollowerFlushCapIsPerWindow(t *testing.T) {
	t.Parallel()
	publisher := &logRecordingPublisher{}
	f := &follower{generation: "log-00000000000000aa", pipelineID: "orders", publisher: publisher}

	// 50 pending at a time, as the sink flushes at the batch bound.
	appendPending := func(from int) {
		for i := 0; i < logPublishBatch; i++ {
			f.pending = append(f.pending, LogLine{Seq: int64(from + i), Stream: logStreamOut, Text: "x"})
		}
	}
	base := time.Unix(1000, 0)
	published := 0
	for round := 0; round < 6; round++ {
		appendPending(published + 1)
		f.flushLocked(base.Add(time.Duration(round) * time.Millisecond))
		events := publisher.snap()
		got := 0
		for _, event := range events {
			got += len(event.Lines)
		}
		published = got
		want := min((round+1)*logPublishBatch, logPublishCap)
		if published != want {
			t.Fatalf("round %d published %d lines in one interval, want %d", round, published, want)
		}
		if len(f.pending) != 0 {
			t.Fatalf("round %d left %d pending lines, want none after a flush attempt", round, len(f.pending))
		}
	}
	// A new interval resets the budget and publishes the next batch.
	appendPending(1000)
	f.flushLocked(base.Add(logPublishInterval))
	events := publisher.snap()
	last := events[len(events)-1]
	if len(last.Lines) != logPublishBatch || last.Lines[0].Seq != 1000 {
		t.Errorf("new interval event is %+v, want the next %d pending lines", last, logPublishBatch)
	}
}
