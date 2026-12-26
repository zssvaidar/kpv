// Down and Recreate (#33) through the same real surfaces as
// deploy_test.go: the fake docker on PATH, the real process entry point,
// connectionenv write, codegen.Run and compose generator. What a real
// Compose does with the same calls is the gated suite in docker_test.go.
// None of these is parallel: the harness sets HOME and PATH for the
// whole process.

package deploy

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// deployAndLogPublisher records deploy events and log events together:
// a stop and a recreate are asserted on both.
type deployAndLogPublisher struct {
	*recordingPublisher
	logs *logRecordingPublisher
}

func (p deployAndLogPublisher) PublishLog(pipelineID string, event LogEvent) {
	p.logs.PublishLog(pipelineID, event)
}

// newStopTree is the standard fake-docker tree with one pipeline, a
// publisher for both event kinds, and one log line for a follower to
// print once it runs.
func newStopTree(t *testing.T) (*deployTree, deployAndLogPublisher) {
	t.Helper()
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	tree.writeLogsLines(t, "a container line\n")
	publisher := deployAndLogPublisher{recordingPublisher: &recordingPublisher{}, logs: &logRecordingPublisher{}}
	tree.deploy.SetPublisher(publisher)
	return tree, publisher
}

// deployed deploys the tree's pipeline cleanly, waits until its log
// follower has printed its line (so the follower's docker call is
// already recorded), forgets the docker calls so far, and answers the
// log generation.
func deployed(t *testing.T, tree *deployTree) string {
	t.Helper()
	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("the deploy did not complete cleanly: %+v, steps %+v", report.Problem, report.Steps)
	}
	snap := waitLogs(t, tree, tree.location(), "the deployed container's line", func(s *LogsSnapshot) bool {
		return s.Following && len(s.Lines) == 1
	})
	tree.clearCalls(t)
	return snap.Generation
}

func (tree *deployTree) composeCall(command string) string {
	return "compose -f generated/compose.yaml -p " + tree.project() + " " + command
}

// upsAndDowns is the compose up and down calls so far, in order.
func upsAndDowns(t *testing.T, tree *deployTree) []string {
	t.Helper()
	var calls []string
	for _, call := range strings.Split(tree.dockerCalls(t), "\n") {
		switch call {
		case tree.composeCall("up -d --build"):
			calls = append(calls, "up")
		case tree.composeCall("down"):
			calls = append(calls, "down")
		}
	}
	return calls
}

// stepWords is a report's rows as step:status, in order.
func stepWords(report *Report) []string {
	words := make([]string, 0, len(report.Steps))
	for _, step := range report.Steps {
		words = append(words, string(step.Step)+":"+string(step.Status))
	}
	return words
}

func wantSteps(t *testing.T, report *Report, want ...string) {
	t.Helper()
	if got := stepWords(report); !slices.Equal(got, want) {
		t.Fatalf("the report's steps are %v, want %v (problem %+v)", got, want, report.Problem)
	}
	if report.Findings == nil {
		t.Error("the report's findings are nil, want a list")
	}
}

func wantProblem(t *testing.T, report *Report, kind ProblemKind, processKind string) {
	t.Helper()
	if report.Problem == nil || report.Problem.Kind != kind || report.Problem.ProcessKind != processKind {
		t.Fatalf("problem is %+v, want %s/%s", report.Problem, kind, processKind)
	}
}

func wantState(t *testing.T, tree *deployTree, want RuntimeState) {
	t.Helper()
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Runtime.State != want {
		t.Errorf("runtime is %+v, want %s", status.Runtime, want)
	}
}

func mustDown(t *testing.T, tree *deployTree) *Report {
	t.Helper()
	report, err := tree.deploy.Down(context.Background(), tree.location())
	if err != nil {
		t.Fatalf("a stop answered an error, want its report: %v", err)
	}
	return report
}

func mustRecreate(t *testing.T, tree *deployTree) *Report {
	t.Helper()
	report, err := tree.deploy.Recreate(context.Background(), tree.location())
	if err != nil {
		t.Fatalf("a recreate answered an error, want its report: %v", err)
	}
	return report
}

// operation is one of the store's three operations, bound to a store.
type operation func(context.Context, catalog.Location) (*Report, error)

type outcome struct {
	report *Report
	err    error
}

// start runs one operation in the background.
func start(ctx context.Context, tree *deployTree, run operation) <-chan outcome {
	done := make(chan outcome, 1)
	go func() {
		report, err := run(ctx, tree.location())
		done <- outcome{report, err}
	}()
	return done
}

func finished(t *testing.T, done <-chan outcome) *Report {
	t.Helper()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatalf("the operation answered an error, want its report: %v", got.err)
		}
		return got.report
	case <-time.After(20 * time.Second):
		t.Fatal("the operation did not return")
		return nil
	}
}

// waitCall polls until the fake docker recorded call.
func waitCall(t *testing.T, tree *deployTree, call string) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !slices.Contains(strings.Split(tree.dockerCalls(t), "\n"), call) {
		if time.Now().After(deadline) {
			t.Fatalf("docker was never called with %q; calls:\n%s", call, tree.dockerCalls(t))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// wantEvents holds one run's events to seq order from 1, started first
// and finished last with the answered report.
func wantEvents(t *testing.T, events []Event, report *Report) {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("the run published no events")
	}
	for i, event := range events {
		if event.Seq != int64(i+1) || event.DeployID != events[0].DeployID {
			t.Fatalf("event %d is seq %d of %q, want seq %d of one run", i, event.Seq, event.DeployID, i+1)
		}
	}
	if events[0].Event != eventStarted {
		t.Errorf("the first event is %+v, want started", events[0])
	}
	if last := events[len(events)-1]; last.Event != eventFinished || last.Report != report {
		t.Errorf("the last event is %+v, want finished with the answered report", last)
	}
}

func stepEvents(events []Event) []string {
	var words []string
	for _, event := range events {
		if event.Event == eventStep {
			words = append(words, string(event.Step)+":"+event.Status)
		}
	}
	return words
}

func TestDownStopsThePipelineAndKeepsItsFiles(t *testing.T) {
	tree, publisher := newStopTree(t)
	generation := deployed(t, tree)
	before := sourcetest.Snapshot(t, tree.pipe)
	earlier := len(publisher.snapshot())

	report := mustDown(t, tree)
	// The whole of what docker was asked: the down, and no probe.
	if got, want := tree.dockerCalls(t), tree.composeCall("down")+"\n"; got != want {
		t.Errorf("a stop called docker with\n%swant\n%s", got, want)
	}
	wantSteps(t, report, "down:ok")
	if report.Problem != nil || len(report.Findings) != 0 {
		t.Errorf("a clean stop answered problem %+v and findings %+v", report.Problem, report.Findings)
	}
	if out := report.Steps[0].Output; out != "fake-down-ok\n" {
		t.Errorf("the down's output is %q, want the fake's stdout", out)
	}
	sameSnapshot(t, "a stop", before, sourcetest.Snapshot(t, tree.pipe))

	events := publisher.snapshot()[earlier:]
	wantEvents(t, events, report)
	if got, want := stepEvents(events), []string{"down:running", "down:ok"}; !slices.Equal(got, want) {
		t.Errorf("the stop's step events are %v, want %v", got, want)
	}
	if lines := outputLines(events); !slices.Equal(lines, []string{"fake-down-ok"}) {
		t.Errorf("the stop's output events are %v", lines)
	}

	snap, err := tree.deploy.Logs(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Following || snap.Ended != logReasonStopped || snap.Generation != generation || len(snap.Lines) != 1 {
		t.Errorf("the log after a stop is %+v, want generation %s ended stopped with its line kept", snap, generation)
	}
	wantState(t, tree, StateStopped)
}

func TestDownWithNothingToStopSucceeds(t *testing.T) {
	t.Run("already stopped", func(t *testing.T) {
		tree, _ := newStopTree(t)
		deployed(t, tree)
		mustDown(t, tree)
		again := mustDown(t, tree)
		wantSteps(t, again, "down:ok")
		if again.Problem != nil {
			t.Errorf("a second stop answered %+v", again.Problem)
		}
		wantState(t, tree, StateStopped)
	})
	t.Run("never deployed", func(t *testing.T) {
		tree, publisher := newStopTree(t)
		before := sourcetest.Snapshot(t, tree.pipe)
		report := mustDown(t, tree)
		if calls := tree.dockerCalls(t); calls != "" {
			t.Errorf("a stop of a never-deployed pipeline called docker:\n%s", calls)
		}
		wantSteps(t, report, "down:ok")
		if report.Problem != nil || report.Steps[0].Output != "" {
			t.Errorf("the stop answered %+v, want ok with no output", report)
		}
		wantEvents(t, publisher.snapshot(), report)
		sameSnapshot(t, "a stop of a never-deployed pipeline", before, sourcetest.Snapshot(t, tree.pipe))
		wantState(t, tree, StateNeverDeployed)
	})
	t.Run("never deployed and no docker", func(t *testing.T) {
		tree, _ := newStopTree(t)
		path := os.Getenv("PATH")
		t.Setenv("PATH", t.TempDir())
		report := mustDown(t, tree)
		wantSteps(t, report, "down:ok")
		if report.Problem != nil || report.Steps[0].Output != "" {
			t.Errorf("the stop answered %+v, want ok with no output", report)
		}
		// The status needs docker again to answer at all.
		t.Setenv("PATH", path)
		wantState(t, tree, StateNeverDeployed)
	})
}

// This agent started a container and its compose file was deleted since:
// the stop must not call that stopped without having stopped it.
func TestDownRunsWhenTheComposeFileIsGoneButAContainerMayRun(t *testing.T) {
	tree, _ := newStopTree(t)
	deployed(t, tree)
	if err := os.Remove(filepath.Join(tree.pipe, "generated", "compose.yaml")); err != nil {
		t.Fatal(err)
	}
	// What a real down does without its file: it fails.
	tree.setMode(t, "faildown")
	for _, which := range []string{"first", "second"} {
		tree.clearCalls(t)
		report := mustDown(t, tree)
		wantSteps(t, report, "down:failed")
		wantProblem(t, report, ProblemDownFailed, "exited")
		if got := upsAndDowns(t, tree); !slices.Equal(got, []string{"down"}) {
			t.Errorf("the %s stop ran %v, want one down", which, got)
		}
	}
	tree.setMode(t, "ok")
	tree.clearCalls(t)
	wantSteps(t, mustDown(t, tree), "down:ok")
	if got := upsAndDowns(t, tree); !slices.Equal(got, []string{"down"}) {
		t.Errorf("the stop that could work ran %v, want one down", got)
	}
	// Now a down has succeeded, so there is certainly nothing to stop.
	tree.clearCalls(t)
	report := mustDown(t, tree)
	wantSteps(t, report, "down:ok")
	if calls := tree.dockerCalls(t); calls != "" || report.Steps[0].Output != "" {
		t.Errorf("a stop after a successful one called docker %q and answered output %q, want neither", calls, report.Steps[0].Output)
	}
}

func TestDownWorksWhenThePipelineCouldNotBeDeployed(t *testing.T) {
	clean := deployPipelineYAML("src-conn", "dst-conn")
	for name, yaml := range map[string]string{
		"a validation error":           clean + "processingSteps:\n  - id: enrich\n    type: customCode\n    configuration:\n      entrypoint: enrich\n",
		"a connection that is gone":    deployPipelineYAML("no-such-connection", "dst-conn"),
		"a language with no generator": strings.Replace(clean, "language: python", "language: typescript", 1),
	} {
		t.Run(name, func(t *testing.T) {
			tree, _ := newStopTree(t)
			deployed(t, tree)
			if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			if report, err := tree.deploy.Deploy(context.Background(), tree.location()); err == nil && report.Problem == nil {
				t.Fatalf("the pipeline still deploys, so this proves nothing: %v", stepWords(report))
			}
			tree.clearCalls(t)
			before := sourcetest.Snapshot(t, tree.pipe)

			report := mustDown(t, tree)
			wantSteps(t, report, "down:ok")
			if report.Problem != nil || len(report.Findings) != 0 {
				t.Errorf("the stop answered problem %+v and findings %+v, want neither", report.Problem, report.Findings)
			}
			if got, want := tree.dockerCalls(t), tree.composeCall("down")+"\n"; got != want {
				t.Errorf("the stop called docker with\n%swant\n%s", got, want)
			}
			sameSnapshot(t, "a stop", before, sourcetest.Snapshot(t, tree.pipe))
		})
	}
}

func TestDownFailureSaysTheContainerMayStillRun(t *testing.T) {
	tree, _ := newStopTree(t)
	deployed(t, tree)
	tree.setMode(t, "faildown")
	tree.setPs(t, `{"Name":"orders-1","State":"running","ExitCode":0}`)

	report := mustDown(t, tree)
	wantSteps(t, report, "down:failed")
	wantProblem(t, report, ProblemDownFailed, "exited")
	if out := report.Steps[0].Output; !strings.Contains(out, "planted-down-boom") {
		t.Errorf("the down's output is %q, want its planted failure", out)
	}
	wantState(t, tree, StateRunning)
}

func TestRecreateRunsDownThenUp(t *testing.T) {
	tree, publisher := newStopTree(t)
	generation := deployed(t, tree)
	earlier := len(publisher.snapshot())

	report := mustRecreate(t, tree)
	wantSteps(t, report, "prerequisites:ok", "validation:ok", "environment:ok", "generate:ok", "down:ok", "up:ok", "cleanup:skipped")
	if report.Problem != nil || len(report.Findings) != 0 {
		t.Errorf("a clean recreate answered problem %+v and findings %+v", report.Problem, report.Findings)
	}
	if out := stepOf(t, report, StepDown).Output; out != "fake-down-ok\n" {
		t.Errorf("the down's output is %q, want its own run's alone", out)
	}
	if out := stepOf(t, report, StepUp).Output; out != "fake-up-ok\n" {
		t.Errorf("the up's output is %q, want its own run's alone", out)
	}
	if got := upsAndDowns(t, tree); !slices.Equal(got, []string{"down", "up"}) {
		t.Errorf("a recreate ran %v, want down then up", got)
	}
	if calls := tree.dockerCalls(t); strings.Contains(calls, "--force-recreate") {
		t.Errorf("a recreate used --force-recreate:\n%s", calls)
	}

	events := publisher.snapshot()[earlier:]
	wantEvents(t, events, report)
	want := []string{
		"prerequisites:running", "prerequisites:ok", "validation:running", "validation:ok",
		"environment:running", "environment:ok", "generate:running", "generate:ok",
		"down:running", "down:ok", "up:running", "up:ok", "cleanup:skipped",
	}
	if got := stepEvents(events); !slices.Equal(got, want) {
		t.Errorf("the recreate's step events are %v, want %v", got, want)
	}

	ended := waitLogEvents(t, publisher.logs, "the old generation to end", func(events []LogEvent) bool {
		return slices.ContainsFunc(events, func(e LogEvent) bool { return e.Event == logEventEnded && e.Generation == generation })
	})
	for _, event := range ended {
		if event.Event == logEventEnded && event.Generation == generation && event.Reason != logReasonReplaced {
			t.Errorf("the old generation ended %q, want replaced", event.Reason)
		}
	}
	waitLogs(t, tree, tree.location(), "a new generation that follows", func(s *LogsSnapshot) bool {
		return s.Following && s.Generation != generation && len(s.Lines) == 1
	})
}

func TestRecreateOfANeverDeployedPipelineIsAFirstDeploy(t *testing.T) {
	tree, _ := newStopTree(t)
	report := mustRecreate(t, tree)
	wantSteps(t, report, "prerequisites:ok", "validation:ok", "environment:ok", "generate:ok", "down:ok", "up:ok", "cleanup:skipped")
	if got := upsAndDowns(t, tree); !slices.Equal(got, []string{"down", "up"}) {
		t.Errorf("the recreate ran %v, want down then up", got)
	}
	for _, path := range []string{".env", "generated/compose.yaml", "generated/runtime.txt"} {
		if _, err := os.Lstat(filepath.Join(tree.pipe, path)); err != nil {
			t.Errorf("%s was not written: %v", path, err)
		}
	}
	waitLogs(t, tree, tree.location(), "the first generation", func(s *LogsSnapshot) bool { return s.Following })
}

func TestRecreateThatFailsBeforeTheDownLeavesTheContainerAlone(t *testing.T) {
	cases := []struct {
		name  string
		spoil func(t *testing.T, tree *deployTree)
		kind  ProblemKind
		steps []string
	}{
		{"validation", func(t *testing.T, tree *deployTree) {
			yaml := deployPipelineYAML("src-conn", "dst-conn") + "processingSteps:\n  - id: enrich\n    type: customCode\n    configuration:\n      entrypoint: enrich\n"
			if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(yaml), 0o644); err != nil {
				t.Fatal(err)
			}
		}, ProblemValidationFailed, []string{"prerequisites:ok", "validation:failed", "environment:skipped", "generate:skipped", "down:skipped", "up:skipped", "cleanup:skipped"}},
		{"environment", func(t *testing.T, tree *deployTree) {
			appendUserLine(t, tree.pipe, "KPV_SOURCE_BOOTSTRAP_SERVERS=mine")
		}, ProblemEnvironmentRefused, []string{"prerequisites:ok", "validation:ok", "environment:failed", "generate:skipped", "down:skipped", "up:skipped", "cleanup:skipped"}},
		{"conflicts", func(t *testing.T, tree *deployTree) {
			if err := os.WriteFile(filepath.Join(tree.pipe, "generated", "runtime.txt"), []byte("my hand edit\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, ProblemConflicts, []string{"prerequisites:ok", "validation:ok", "environment:ok", "generate:failed", "down:skipped", "up:skipped", "cleanup:skipped"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree, publisher := newStopTree(t)
			generation := deployed(t, tree)
			tree.setPs(t, `{"Name":"orders-1","State":"running","ExitCode":0}`)
			c.spoil(t, tree)
			earlier := len(publisher.snapshot())

			report := mustRecreate(t, tree)
			wantSteps(t, report, c.steps...)
			wantProblem(t, report, c.kind, "")
			if c.kind == ProblemEnvironmentRefused && (report.Problem.Variable != "KPV_SOURCE_BOOTSTRAP_SERVERS" ||
				report.Problem.BlockID != "source" || report.Problem.Connection != "src-conn") {
				t.Errorf("problem is %+v, want the variable, block source and connection src-conn", report.Problem)
			}
			if got := upsAndDowns(t, tree); len(got) != 0 {
				t.Errorf("the recreate ran %v, want neither a down nor an up", got)
			}
			events := publisher.snapshot()[earlier:]
			wantEvents(t, events, report)
			if got := stepEvents(events); !slices.Equal(got[len(got)-3:], []string{"down:skipped", "up:skipped", "cleanup:skipped"}) {
				t.Errorf("the recreate's step events are %v, want its last three skipped", got)
			}
			snap, err := tree.deploy.Logs(tree.location())
			if err != nil {
				t.Fatal(err)
			}
			if !snap.Following || snap.Generation != generation {
				t.Errorf("the log is %+v, want generation %s still followed", snap, generation)
			}
			wantState(t, tree, StateRunning)
		})
	}
}

func TestRecreateWhoseDownFailsStartsNothing(t *testing.T) {
	tree, publisher := newStopTree(t)
	deployed(t, tree)
	tree.setMode(t, "faildown")
	tree.setPs(t, `{"Name":"orders-1","State":"running","ExitCode":0}`)
	earlier := len(publisher.snapshot())

	report := mustRecreate(t, tree)
	wantSteps(t, report, "prerequisites:ok", "validation:ok", "environment:ok", "generate:ok", "down:failed", "up:skipped", "cleanup:skipped")
	wantProblem(t, report, ProblemDownFailed, "exited")
	if out := stepOf(t, report, StepDown).Output; !strings.Contains(out, "planted-down-boom") {
		t.Errorf("the down's output is %q, want its planted failure", out)
	}
	if got := upsAndDowns(t, tree); !slices.Equal(got, []string{"down"}) {
		t.Errorf("the recreate ran %v, want one down and no up", got)
	}
	wantEvents(t, publisher.snapshot()[earlier:], report)
	wantState(t, tree, StateRunning)
}

func TestRecreateWhoseBuildFailsEndsStopped(t *testing.T) {
	tree, _ := newStopTree(t)
	deployed(t, tree)
	tree.setMode(t, "fail")

	report := mustRecreate(t, tree)
	wantSteps(t, report, "prerequisites:ok", "validation:ok", "environment:ok", "generate:ok", "down:ok", "up:failed", "cleanup:ok")
	wantProblem(t, report, ProblemUpFailed, "exited")
	if out := stepOf(t, report, StepUp).Output; !strings.Contains(out, "planted-boom") {
		t.Errorf("the up's output is %q, want the planted build failure", out)
	}
	if got := upsAndDowns(t, tree); !slices.Equal(got, []string{"down", "up", "down"}) {
		t.Errorf("the recreate ran %v, want down, up and the cleanup down", got)
	}
	if snap, err := tree.deploy.Logs(tree.location()); err != nil || snap.Following {
		t.Errorf("a log is followed after a failed recreate: %+v, %v", snap, err)
	}
	wantState(t, tree, StateStopped)
}

func TestOneOperationPerPipelineAtATime(t *testing.T) {
	for _, first := range []struct {
		name, mode, call string
		step             StepName
		run              func(*Store) operation
	}{
		{"deploy", "sleep", "up -d --build", StepUp, func(s *Store) operation { return s.Deploy }},
		{"down", "sleepdown", "down", StepDown, func(s *Store) operation { return s.Down }},
		{"recreate", "sleepdown", "down", StepDown, func(s *Store) operation { return s.Recreate }},
	} {
		t.Run(first.name, func(t *testing.T) {
			tree, _ := newStopTree(t)
			deployed(t, tree)
			tree.setMode(t, first.mode)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := start(ctx, tree, first.run(tree.deploy))
			waitCall(t, tree, tree.composeCall(first.call))
			calls := tree.dockerCalls(t)
			before, err := tree.deploy.Status(context.Background(), tree.location())
			if err != nil {
				t.Fatal(err)
			}

			for name, run := range map[string]operation{
				"deploy": tree.deploy.Deploy, "down": tree.deploy.Down, "recreate": tree.deploy.Recreate,
			} {
				if report, err := run(context.Background(), tree.location()); report != nil || KindOf(err) != KindBusy {
					t.Errorf("a %s during the %s answered (%v, %v), want (nil, busy)", name, first.name, report, err)
				}
			}
			after, err := tree.deploy.Status(context.Background(), tree.location())
			if err != nil {
				t.Fatal(err)
			}
			if !after.Running || after.DeployID != before.DeployID || after.Step != first.step {
				t.Errorf("the running %s went from %+v to %+v, want it unaffected at %s", first.name, before, after, first.step)
			}
			// The two status queries are the only docker calls since.
			started := strings.ReplaceAll(strings.TrimPrefix(tree.dockerCalls(t), calls), tree.composeCall("ps -a --format json")+"\n", "")
			if started != "" {
				t.Errorf("a refused operation started docker:\n%s", started)
			}
			select {
			case got := <-done:
				t.Fatalf("the running %s ended while others were refused: %+v, %v", first.name, got.report, got.err)
			default:
			}
			cancel()
			if report := finished(t, done); report.Problem == nil || report.Problem.ProcessKind != "canceled" {
				t.Errorf("the %s ended with %+v, want only its own cancel to end it", first.name, report.Problem)
			}
		})
	}
}

func TestCancelDuringAStopAndARecreate(t *testing.T) {
	throughCancel := func(t *testing.T, tree *deployTree, _ context.CancelFunc, step StepName) {
		t.Helper()
		status, err := tree.deploy.Cancel(context.Background(), tree.location())
		if err != nil {
			t.Fatalf("cancel: %v", err)
		}
		if !status.Running || status.Step != step {
			t.Errorf("the cancel answered %+v, want the run as it stood at %s", status, step)
		}
	}
	// A page that goes away cancels its own request's context.
	throughRequest := func(_ *testing.T, _ *deployTree, cancel context.CancelFunc, _ StepName) { cancel() }
	before := []string{"prerequisites:ok", "validation:ok", "environment:ok", "generate:ok"}
	for _, c := range []struct {
		name, mode, call string
		step             StepName
		run              func(*Store) operation
		cancel           func(*testing.T, *deployTree, context.CancelFunc, StepName)
		steps            []string
		kind             ProblemKind
		calls            []string
	}{
		{"a stop in its down", "sleepdown", "down", StepDown, func(s *Store) operation { return s.Down },
			throughCancel, []string{"down:failed"}, ProblemDownFailed, []string{"down"}},
		{"a recreate in its down", "sleepdown", "down", StepDown, func(s *Store) operation { return s.Recreate },
			throughRequest, append(slices.Clone(before), "down:failed", "up:skipped", "cleanup:skipped"), ProblemDownFailed, []string{"down"}},
		{"a recreate in its up", "sleep", "up -d --build", StepUp, func(s *Store) operation { return s.Recreate },
			throughCancel, append(slices.Clone(before), "down:ok", "up:failed", "cleanup:ok"), ProblemUpFailed, []string{"down", "up", "down"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tree, _ := newStopTree(t)
			deployed(t, tree)
			tree.setMode(t, c.mode)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := start(ctx, tree, c.run(tree.deploy))
			waitCall(t, tree, tree.composeCall(c.call))
			c.cancel(t, tree, cancel, c.step)

			report := finished(t, done)
			wantSteps(t, report, c.steps...)
			wantProblem(t, report, c.kind, "canceled")
			if got := upsAndDowns(t, tree); !slices.Equal(got, c.calls) {
				t.Errorf("docker ran %v, want %v", got, c.calls)
			}

			tree.setMode(t, "ok")
			wantSteps(t, mustDown(t, tree), "down:ok")
		})
	}
}

func TestARunningStopReadsAsTheDownStep(t *testing.T) {
	tree, _ := newStopTree(t)
	deployed(t, tree)
	tree.setMode(t, "sleepdown")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := start(ctx, tree, tree.deploy.Down)
	waitCall(t, tree, tree.composeCall("down"))
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || status.Step != StepDown || status.DeployID == "" || status.Report != nil {
		t.Errorf("status during a stop is %+v, want running at down with its id and no report", status)
	}
	cancel()
	report := finished(t, done)
	status, err = tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Running || status.Report != report {
		t.Errorf("status after the stop is %+v, want its finished report", status)
	}
}

func TestStopAndRecreateNeverShowACredential(t *testing.T) {
	const canary = "canary-password-9f27d1"
	tree := saslTree(t, canary)
	// The service logs at debug, which the tree's logger drops: this test
	// is about what those lines say.
	tree.deploy.logger = slog.New(slog.NewTextHandler(tree.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	if report, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil || report.Problem != nil {
		t.Fatalf("the deploy did not complete cleanly: %+v, %v", report, err)
	}
	if envText := readFile(t, filepath.Join(tree.pipe, ".env")); !strings.Contains(envText, canary) {
		t.Fatal("the .env does not hold the password, so echoing it proves nothing")
	}
	tree.setMode(t, "echoenvdown")

	for name, run := range map[string]operation{"stop": tree.deploy.Down, "recreate": tree.deploy.Recreate} {
		report, err := run(context.Background(), tree.location())
		if err != nil {
			t.Fatal(err)
		}
		if out := stepOf(t, report, StepDown).Output; !strings.Contains(out, "[redacted]") {
			t.Errorf("the %s's down output holds no [redacted], so nothing was echoed or nothing replaced", name)
		}
		status, err := tree.deploy.Status(context.Background(), tree.location())
		if err != nil {
			t.Fatal(err)
		}
		if len(status.Tail) == 0 {
			t.Errorf("the %s left an empty status tail, so the tail proves nothing", name)
		}
		for surface, value := range map[string]any{"report": report, "events": publisher.snapshot(), "status": status} {
			encoded, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), canary) {
				t.Errorf("the %s's %s carries the password", name, surface)
			}
		}
	}
	logs := tree.logs.String()
	for _, want := range []string{"a pipeline was stopped", "a pipeline was recreated"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the agent log does not hold %q, so its lines were not captured", want)
		}
	}
	if strings.Contains(logs, canary) || strings.Contains(logs, "[redacted]") {
		t.Error("the agent log carries the password or a line of output")
	}
}
