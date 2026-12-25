// Runtime status (#35, slice 1) through the deploy service's real
// surfaces: the catalog, the guard, the real DockerComposePs template
// entry and the fake docker on PATH (deploy_test.go's harness) with
// canned compose ps JSON, the operation-record seam, the change-only
// publisher and the derivation tick. None of these is parallel: the
// harness sets HOME and PATH for the whole process.

package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen/compose"
	"github.com/zssvaidar/kpv/agent/internal/prereq"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

func intPtr(value int) *int { return &value }

// psObject is one compose ps -a --format json line. OOMKilled is accepted
// where a canned fixture supplies it even though Compose v5 does not
// emit it (deploy/CLAUDE.md states the limit).
func psObject(state string, exitCode *int, oomKilled bool) string {
	out := `{"Name":"orders-up-1","State":"` + state + `"`
	if exitCode != nil {
		out += `,"ExitCode":` + strconv.Itoa(*exitCode)
	}
	if oomKilled {
		out += `,"OOMKilled":true`
	}
	return out + "}"
}

func runtimeTree(t *testing.T) *deployTree {
	t.Helper()
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	return tree
}

func writeGeneratedCompose(t *testing.T, tree *deployTree) {
	t.Helper()
	dir := filepath.Join(tree.pipe, "generated")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte("services: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runtimeStatusOf(t *testing.T, tree *deployTree) RuntimeStatus {
	t.Helper()
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	runtime := status.Runtime
	if runtime.DerivedAt.IsZero() {
		t.Fatalf("the status carries no derivedAt: %+v", runtime)
	}
	if age := time.Since(runtime.DerivedAt); age < 0 || age > time.Minute {
		t.Errorf("derivedAt %v is not fresh (age %v)", runtime.DerivedAt, age)
	}
	if runtime.Reason != "" && runtime.State != StateUnknown {
		t.Errorf("reason %q rides a %q state, want unknown only", runtime.Reason, runtime.State)
	}
	if runtime.ExitCode != nil && runtime.State != StateFailed && runtime.State != StateStopped {
		t.Errorf("exitCode %d rides a %q state, want failed or stopped", *runtime.ExitCode, runtime.State)
	}
	return runtime
}

func TestRuntimeStatusDerivationMatrix(t *testing.T) {
	type runtimeCase struct {
		setup      func(t *testing.T, tree *deployTree)
		noDocker   bool
		wantState  RuntimeState
		wantReason StatusReason
		wantExit   *int
	}
	cases := []struct {
		name string
		tc   runtimeCase
	}{
		{
			name: "running",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("running", intPtr(0), false)+"\n") },
				wantState: StateRunning,
			},
		},
		{
			name: "restarting",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("restarting", nil, false)+"\n") },
				wantState: StateRestarting,
			},
		},
		{
			name: "exited-zero-is-stopped-with-exit-code",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("exited", intPtr(0), false)+"\n") },
				wantState: StateStopped,
				wantExit:  intPtr(0),
			},
		},
		{
			name: "exited-nonzero-is-failed-with-exit-code",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("exited", intPtr(7), false)+"\n") },
				wantState: StateFailed,
				wantExit:  intPtr(7),
			},
		},
		{
			name: "oom-killed-is-failed",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("exited", intPtr(137), true)+"\n") },
				wantState: StateFailed,
				wantExit:  intPtr(137),
			},
		},
		{
			name: "oom-killed-with-zero-code-is-failed",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("exited", intPtr(0), true)+"\n") },
				wantState: StateFailed,
				wantExit:  intPtr(0),
			},
		},
		{
			name: "paused-is-unknown",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("paused", nil, false)+"\n") },
				wantState: StateUnknown,
			},
		},
		{
			name: "created-is-unknown",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("created", nil, false)+"\n") },
				wantState: StateUnknown,
			},
		},
		{
			name: "dead-is-unknown",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, psObject("dead", nil, false)+"\n") },
				wantState: StateUnknown,
			},
		},
		{
			name: "several-agreeing-containers-keep-the-state",
			tc: runtimeCase{
				setup: func(t *testing.T, tree *deployTree) {
					tree.setPs(t, psObject("running", intPtr(0), false)+"\n"+`{"Name":"orders-up-2","State":"running","ExitCode":0}`+"\n")
				},
				wantState: StateRunning,
			},
		},
		{
			name: "disagreeing-containers-are-unknown",
			tc: runtimeCase{
				setup: func(t *testing.T, tree *deployTree) {
					tree.setPs(t, psObject("running", intPtr(0), false)+"\n"+`{"Name":"orders-up-2","State":"exited","ExitCode":0}`+"\n")
				},
				wantState: StateUnknown,
			},
		},
		{
			name: "array-output-running",
			tc: runtimeCase{
				setup: func(t *testing.T, tree *deployTree) {
					tree.setPs(t, `[`+psObject("running", intPtr(0), false)+`]`+"\n")
				},
				wantState: StateRunning,
			},
		},
		{
			name: "malformed-ps-json-is-unknown-no-reason",
			tc: runtimeCase{
				setup:     func(t *testing.T, tree *deployTree) { tree.setPs(t, "{not json\n") },
				wantState: StateUnknown,
			},
		},
		{
			name: "no-container-no-record-no-compose-is-never-deployed",
			tc: runtimeCase{
				wantState: StateNeverDeployed,
			},
		},
		{
			name: "no-container-with-down-record-is-stopped",
			tc: runtimeCase{
				setup: func(_ *testing.T, tree *deployTree) {
					tree.deploy.RecordOperation(tree.location(), OperationDown, true)
				},
				wantState: StateStopped,
			},
		},
		{
			name: "no-container-with-failed-recreate-record-is-stopped",
			tc: runtimeCase{
				setup: func(_ *testing.T, tree *deployTree) {
					tree.deploy.RecordOperation(tree.location(), OperationRecreate, false)
				},
				wantState: StateStopped,
			},
		},
		{
			name: "no-container-with-generated-compose-is-stopped",
			tc: runtimeCase{
				setup: func(t *testing.T, tree *deployTree) {
					writeGeneratedCompose(t, tree)
				},
				wantState: StateStopped,
			},
		},
		{
			name: "docker-not-installed-is-unknown-not-installed",
			tc: runtimeCase{
				noDocker:   true,
				wantState:  StateUnknown,
				wantReason: ReasonNotInstalled,
			},
		},
		{
			name: "ps-daemon-error-is-unknown-daemon-unreachable",
			tc: runtimeCase{
				setup:      func(t *testing.T, tree *deployTree) { tree.setMode(t, "psdaemon") },
				wantState:  StateUnknown,
				wantReason: ReasonDaemonUnreachable,
			},
		},
		{
			name: "record-does-not-coerce-a-daemon-error-to-stopped",
			tc: runtimeCase{
				setup: func(_ *testing.T, tree *deployTree) {
					tree.deploy.RecordOperation(tree.location(), OperationDown, true)
					tree.setMode(t, "psdaemon")
				},
				wantState:  StateUnknown,
				wantReason: ReasonDaemonUnreachable,
			},
		},
		{
			name: "ps-permission-error-is-unknown-permission-denied",
			tc: runtimeCase{
				setup:      func(t *testing.T, tree *deployTree) { tree.setMode(t, "pspermission") },
				wantState:  StateUnknown,
				wantReason: ReasonPermissionDenied,
			},
		},
		{
			name: "prereq-daemon-report-is-unknown-daemon-unreachable",
			tc: runtimeCase{
				setup:      func(t *testing.T, tree *deployTree) { tree.setMode(t, "prereqdaemon") },
				wantState:  StateUnknown,
				wantReason: ReasonDaemonUnreachable,
			},
		},
		{
			name: "prereq-failed-report-is-unknown-failed",
			tc: runtimeCase{
				setup:      func(t *testing.T, tree *deployTree) { tree.setMode(t, "allfail") },
				wantState:  StateUnknown,
				wantReason: ReasonFailed,
			},
		},
		{
			name: "ps-failure-with-docker-available-and-compose-present-is-unknown-no-reason",
			tc: runtimeCase{
				setup: func(t *testing.T, tree *deployTree) {
					writeGeneratedCompose(t, tree)
					tree.setMode(t, "psfail")
				},
				wantState: StateUnknown,
			},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			tree := newDeployTree(t, fakeDockerfile)
			tree.plaintextConnections(t)
			tree.writePipeline(t, "src-conn", "dst-conn")
			if test.tc.noDocker {
				t.Setenv("PATH", t.TempDir())
			} else {
				tree.fakeDockerOnPath(t)
			}
			if test.tc.setup != nil {
				test.tc.setup(t, tree)
			}
			got := runtimeStatusOf(t, tree)
			if got.State != test.tc.wantState {
				t.Errorf("state is %q, want %q", got.State, test.tc.wantState)
			}
			if got.Reason != test.tc.wantReason {
				t.Errorf("reason is %q, want %q", got.Reason, test.tc.wantReason)
			}
			switch {
			case got.ExitCode == nil && test.tc.wantExit == nil:
			case got.ExitCode == nil || test.tc.wantExit == nil:
				t.Errorf("exitCode is %v, want %v", got.ExitCode, test.tc.wantExit)
			case *got.ExitCode != *test.tc.wantExit:
				t.Errorf("exitCode is %d, want %d", *got.ExitCode, *test.tc.wantExit)
			}
		})
	}
}

func TestStatusReasonMappingCoversEveryPrereqKind(t *testing.T) {
	cases := map[prereq.Kind]StatusReason{
		prereq.KindAvailable:         "",
		prereq.KindNotInstalled:      ReasonNotInstalled,
		prereq.KindDaemonUnreachable: ReasonDaemonUnreachable,
		prereq.KindPermissionDenied:  ReasonPermissionDenied,
		prereq.KindFailed:            ReasonFailed,
		prereq.KindTimedOut:          ReasonTimedOut,
		prereq.KindUnsupported:       ReasonUnsupported,
	}
	for kind, want := range cases {
		if got := statusReasonFor(kind); got != want {
			t.Errorf("statusReasonFor(%q) = %q, want %q", kind, got, want)
		}
	}
}

func TestRuntimeStatusDerivationCanceledPsIsUnknownTimedOut(t *testing.T) {
	tree := runtimeTree(t)
	document, err := tree.pipelines.Open(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := tree.deploy.deriveStatus(ctx, tree.location(), document)
	if got.State != StateUnknown || got.Reason != ReasonTimedOut || got.ExitCode != nil {
		t.Errorf("canceled ps derivation is %+v, want unknown with reason timedOut", got)
	}
}

func TestRuntimeStatusDerivationGuardRefusalIsUnknownNoReason(t *testing.T) {
	tree := runtimeTree(t)
	document, err := tree.pipelines.Open(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	outside := *document
	outside.Dir = "/etc"
	got := tree.deploy.deriveStatus(context.Background(), tree.location(), &outside)
	if got.State != StateUnknown || got.Reason != "" || got.ExitCode != nil {
		t.Errorf("guard refusal derivation is %+v, want unknown without reason", got)
	}
}

func TestRuntimeStatusPublishesOnlyChanges(t *testing.T) {
	tree := runtimeTree(t)
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")

	for i := 0; i < 2; i++ {
		if got := runtimeStatusOf(t, tree); got.State != StateRunning {
			t.Fatalf("status %d is %+v, want running", i, got)
		}
	}
	published := publisher.statusSnapshot()
	if len(published) != 1 || published[0].pipelineID != "orders" || published[0].status.State != StateRunning {
		t.Fatalf("steady running published %+v, want one running status for orders", published)
	}

	steps := []struct {
		ps        string
		wantState RuntimeState
		wantExit  *int
	}{
		{ps: psObject("exited", intPtr(7), false) + "\n", wantState: StateFailed, wantExit: intPtr(7)},
		{ps: psObject("exited", intPtr(5), false) + "\n", wantState: StateFailed, wantExit: intPtr(5)},
		{ps: psObject("exited", intPtr(0), false) + "\n", wantState: StateStopped, wantExit: intPtr(0)},
		{ps: psObject("running", intPtr(0), false) + "\n", wantState: StateRunning},
	}
	for i, step := range steps {
		tree.setPs(t, step.ps)
		for attempt := 0; attempt < 2; attempt++ {
			got := runtimeStatusOf(t, tree)
			if got.State != step.wantState {
				t.Fatalf("step %d status %d state is %q, want %q", i, attempt, got.State, step.wantState)
			}
			if (got.ExitCode == nil) != (step.wantExit == nil) || (got.ExitCode != nil && *got.ExitCode != *step.wantExit) {
				t.Fatalf("step %d status %d exitCode is %v, want %v", i, attempt, got.ExitCode, step.wantExit)
			}
		}
		published = publisher.statusSnapshot()
		if len(published) != i+2 {
			t.Fatalf("after step %d published %d statuses, want %d: %+v", i, len(published), i+2, published)
		}
		last := published[len(published)-1]
		if last.status.State != step.wantState || (last.status.ExitCode == nil) != (step.wantExit == nil) {
			t.Errorf("step %d published %+v, want %q exit %v", i, last.status, step.wantState, step.wantExit)
		}
	}
}

func waitFor(t *testing.T, what string, deadline time.Duration, condition func() bool) {
	t.Helper()
	until := time.Now().Add(deadline)
	for !condition() {
		if time.Now().After(until) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRuntimeStatusTickPublishesOnChangeAndStopsOnClose(t *testing.T) {
	tree := runtimeTree(t)
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")
	// Put the location on the derivation tick the way a status query or
	// deploy outcome does, with no publisher yet.
	if got := runtimeStatusOf(t, tree); got.State != StateRunning {
		t.Fatalf("initial status is %+v, want running", got)
	}
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	tree.deploy.interval = 15 * time.Millisecond
	tree.deploy.Start()
	defer tree.deploy.Close()

	waitFor(t, "the first tick's running status", 3*time.Second, func() bool {
		return len(publisher.statusSnapshot()) >= 1
	})
	time.Sleep(120 * time.Millisecond)
	if got := publisher.statusSnapshot(); len(got) != 1 || got[0].status.State != StateRunning {
		t.Fatalf("steady running ticked into %+v, want one published running status", got)
	}

	tree.setPs(t, psObject("exited", intPtr(0), false)+"\n")
	waitFor(t, "the stopped status", 3*time.Second, func() bool {
		published := publisher.statusSnapshot()
		return len(published) >= 2 && published[len(published)-1].status.State == StateStopped
	})
	time.Sleep(100 * time.Millisecond)
	published := publisher.statusSnapshot()
	if len(published) != 2 {
		t.Fatalf("steady stopped ticked into %d published statuses, want 2: %+v", len(published), published)
	}
	if published[1].status.ExitCode == nil || *published[1].status.ExitCode != 0 {
		t.Errorf("the stopped status carries exitCode %v, want 0", published[1].status.ExitCode)
	}

	tree.deploy.Close()
	countAtClose := len(publisher.statusSnapshot())
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")
	time.Sleep(80 * time.Millisecond)
	if got := len(publisher.statusSnapshot()); got != countAtClose {
		t.Errorf("the closed tick published %d more statuses", got-countAtClose)
	}
}

func TestRuntimeStatusDerivationWritesNothingAndMutatesNoComposeProject(t *testing.T) {
	tree := runtimeTree(t)
	writeGeneratedCompose(t, tree)
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")
	// The tick derives only for a pipeline someone receives, so it needs a
	// publisher whose Subscribed answers true (recordingPublisher's default).
	tree.deploy.SetPublisher(&recordingPublisher{})
	before := sourcetest.Snapshot(t, tree.pipe)
	tree.clearCalls(t)

	if got := runtimeStatusOf(t, tree); got.State != StateRunning {
		t.Fatalf("on-demand status is %+v, want running", got)
	}
	statusCalls := tree.dockerCalls(t)
	tree.clearCalls(t)
	tree.deploy.statusTick(context.Background())
	tickCalls := tree.dockerCalls(t)
	if !strings.Contains(tickCalls, " ps -a --format json") {
		t.Fatalf("the tick itself ran no compose ps; its calls:\n%s", tickCalls)
	}

	sameSnapshot(t, "runtime status derivation", before, sourcetest.Snapshot(t, tree.pipe))
	calls := statusCalls + tickCalls
	if calls == "" {
		t.Fatal("derivation recorded no compose ps call")
	}
	for _, line := range strings.Split(strings.TrimSpace(calls), "\n") {
		if !strings.Contains(line, " ps -a --format json") {
			t.Errorf("a derivation tick ran docker %q, want only the read-only ps entry", line)
		}
		if strings.Contains(line, " up ") || strings.Contains(line, " down ") {
			t.Errorf("a derivation tick mutated the compose project: %q", line)
		}
	}
}

func TestDeployOutcomesWriteOperationRecords(t *testing.T) {
	tree := runtimeTree(t)
	// Fake compose ps reports no container throughout.
	if got := runtimeStatusOf(t, tree); got.State != StateNeverDeployed {
		t.Fatalf("before any deploy status is %+v, want neverDeployed", got)
	}
	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("the deploy failed: %+v", report)
	}
	// The container ps reports nothing, but the successful up left a
	// record: stopped, distinct from never-deployed.
	if got := runtimeStatusOf(t, tree); got.State != StateStopped {
		t.Fatalf("after a deploy whose container is gone status is %+v, want stopped", got)
	}

	// A failed build's cleanup down also writes a record; with no
	// container left it is stopped too, never neverDeployed.
	tree.setMode(t, "fail")
	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	if got := runtimeStatusOf(t, tree); got.State != StateStopped {
		t.Fatalf("after a failed build's cleanup status is %+v, want stopped", got)
	}
	tree.muLockedRecords(t)
}

// muLockedRecords checks the record the failed build's cleanup down wrote
// through the real Deploy path (the up failed, then cleanup ran).
func (tree *deployTree) muLockedRecords(t *testing.T) {
	t.Helper()
	tree.deploy.mu.Lock()
	defer tree.deploy.mu.Unlock()
	record, ok := tree.deploy.records[tree.location()]
	if !ok || !record.hasOperation || record.operation != OperationDown || !record.succeeded {
		t.Fatalf("record after a failed build's cleanup is %+v, want a successful down record", record)
	}
}

// psCalls is the recorded docker calls that are compose ps runs.
func psCalls(calls string) []string {
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(calls), "\n") {
		if strings.Contains(line, " ps -a --format json") {
			out = append(out, line)
		}
	}
	return out
}

// hasRecord reports whether the store holds a record for location.
func (tree *deployTree) hasRecord(location catalog.Location) bool {
	tree.deploy.mu.Lock()
	defer tree.deploy.mu.Unlock()
	_, ok := tree.deploy.records[location]
	return ok
}

func TestRuntimeStatusTickSkipsAPipelineNobodyWatches(t *testing.T) {
	tree := runtimeTree(t)
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	publisher.setSubscribed("orders", false)
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")

	// A status request records the location and its pipeline id.
	if got := runtimeStatusOf(t, tree); got.State != StateRunning {
		t.Fatalf("status is %+v, want running", got)
	}
	tree.setPs(t, psObject("exited", intPtr(0), false)+"\n")
	tree.clearCalls(t)
	for i := 0; i < 3; i++ {
		tree.deploy.statusTick(context.Background())
	}
	if calls := tree.dockerCalls(t); calls != "" {
		t.Fatalf("ticks over a pipeline nobody watches ran docker:\n%s", calls)
	}
	if got := publisher.statusSnapshot(); len(got) != 1 {
		t.Fatalf("ticks over a pipeline nobody watches published %+v, want only the status request's", got)
	}

	publisher.setSubscribed("orders", true)
	tree.deploy.statusTick(context.Background())
	calls := tree.dockerCalls(t)
	if ps := psCalls(calls); len(ps) != 1 || strings.Count(strings.TrimSpace(calls), "\n") != 0 {
		t.Fatalf("the tick after a subscribe ran %q, want exactly one compose ps", calls)
	}
	published := publisher.statusSnapshot()
	if len(published) != 2 || published[1].pipelineID != "orders" || published[1].status.State != StateStopped {
		t.Fatalf("the tick after a subscribe published %+v, want the changed stopped state second", published)
	}
}

func TestRuntimeStatusTickDerivesOnlyTheWatchedPipeline(t *testing.T) {
	tree := runtimeTree(t)
	billingDir := filepath.Join(tree.root, "billing")
	if err := os.MkdirAll(billingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	billingYAML := strings.Replace(deployPipelineYAML("src-conn", "dst-conn"), "id: orders\n", "id: billing\n", 1)
	if err := os.WriteFile(filepath.Join(billingDir, "pipeline.yaml"), []byte(billingYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	billing := catalog.Location{Root: tree.root, Directory: "billing"}
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	publisher.setSubscribed("billing", false)
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")

	for _, location := range []catalog.Location{tree.location(), billing} {
		if _, err := tree.deploy.Status(context.Background(), location); err != nil {
			t.Fatalf("Status(%s): %v", location.Directory, err)
		}
	}
	tree.clearCalls(t)
	tree.deploy.statusTick(context.Background())

	ps := psCalls(tree.dockerCalls(t))
	if len(ps) != 1 {
		t.Fatalf("the tick ran %d compose ps, want one for the watched pipeline: %q", len(ps), ps)
	}
	if !strings.Contains(ps[0], " -p "+tree.project()+" ") {
		t.Errorf("the tick derived %q, want the watched orders project %s", ps[0], tree.project())
	}
	if unwatched := compose.ProjectName(tree.root, "billing", "billing"); strings.Contains(ps[0], unwatched) {
		t.Errorf("the tick derived the unwatched billing project: %q", ps[0])
	}
}

func TestAStatusRequestAfterUnwatchedTicksStillTellsStoppedFromNeverDeployed(t *testing.T) {
	tree := runtimeTree(t)
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	publisher.setSubscribed("orders", false)
	// No container and no generated compose file: only the record tells
	// stopped from neverDeployed.
	tree.deploy.RecordOperation(tree.location(), OperationDown, true)
	if got := runtimeStatusOf(t, tree); got.State != StateStopped {
		t.Fatalf("status after a recorded down is %+v, want stopped", got)
	}
	tree.clearCalls(t)
	for i := 0; i < 3; i++ {
		tree.deploy.statusTick(context.Background())
	}
	if calls := tree.dockerCalls(t); calls != "" {
		t.Fatalf("ticks over a pipeline nobody watches ran docker:\n%s", calls)
	}
	if !tree.hasRecord(tree.location()) {
		t.Fatal("the record was removed by ticks nobody watched")
	}
	if got := runtimeStatusOf(t, tree); got.State != StateStopped {
		t.Fatalf("status after unwatched ticks is %+v, want stopped, not neverDeployed", got)
	}
}

func TestStatusRequestsWhileNobodyWatchesAreEachNoted(t *testing.T) {
	tree := runtimeTree(t)
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	publisher.setSubscribed("orders", false)

	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")
	if got := runtimeStatusOf(t, tree); got.State != StateRunning {
		t.Fatalf("first status is %+v, want running", got)
	}
	tree.setPs(t, psObject("exited", intPtr(7), false)+"\n")
	tree.deploy.statusTick(context.Background())
	between := runtimeStatusOf(t, tree)
	if between.State != StateFailed || between.ExitCode == nil || *between.ExitCode != 7 {
		t.Fatalf("status in between is %+v, want failed with exit 7", between)
	}
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")
	tree.deploy.statusTick(context.Background())
	after := runtimeStatusOf(t, tree)
	if after.State != StateRunning {
		t.Fatalf("status after is %+v, want running", after)
	}

	published := publisher.statusSnapshot()
	if len(published) != 3 {
		t.Fatalf("published %+v, want running, failed, running: each status request noted", published)
	}
	if published[1].status.State != StateFailed {
		t.Errorf("the request in between published %+v, want failed", published[1].status)
	}
	if last := published[len(published)-1].status; !sameRuntime(last, after) {
		t.Errorf("last published %+v is not the last answer %+v", last, after)
	}
}

func TestACancelledStatusRequestRecordsAndPublishesNothing(t *testing.T) {
	tree := runtimeTree(t)
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	tree.setPs(t, psObject("running", intPtr(0), false)+"\n")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	status, err := tree.deploy.Status(ctx, tree.location())
	if status != nil || KindOf(err) != KindIO {
		t.Fatalf("a cancelled status answered (%+v, %v), want (nil, io)", status, err)
	}
	if got := publisher.statusSnapshot(); len(got) != 0 {
		t.Fatalf("a cancelled status published %+v, want nothing", got)
	}
	if tree.hasRecord(tree.location()) {
		t.Fatal("a cancelled status added a record")
	}

	if got := runtimeStatusOf(t, tree); got.State != StateRunning {
		t.Fatalf("the next status is %+v, want running", got)
	}
	published := publisher.statusSnapshot()
	if len(published) != 1 || published[0].status.State != StateRunning {
		t.Fatalf("the next status published %+v, want the real running state", published)
	}
}

// startSleepingDeploy starts a deploy whose up sleeps and waits until the
// up has started, returning the channel its answer arrives on.
func startSleepingDeploy(t *testing.T, tree *deployTree) <-chan error {
	t.Helper()
	tree.setMode(t, "sleep")
	done := make(chan error, 1)
	go func() {
		_, err := tree.deploy.Deploy(context.Background(), tree.location())
		done <- err
	}()
	waitFor(t, "the up to start", 15*time.Second, func() bool {
		return strings.Contains(tree.dockerCalls(t), " up -d --build")
	})
	return done
}

func TestCancelWithACancelledContextStillCancelsTheRunningDeploy(t *testing.T) {
	tree := runtimeTree(t)
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	done := startSleepingDeploy(t, tree)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	snapshot, err := tree.deploy.Cancel(ctx, tree.location())
	if err != nil {
		t.Fatalf("cancel with a cancelled context: %v", err)
	}
	if !snapshot.Running || snapshot.DeployID == "" {
		t.Fatalf("cancel answered %+v, want the running deploy as it stood", snapshot)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the cancelled deploy answered an error, want its report: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the deploy was not cancelled")
	}
	events := publisher.snapshot()
	last := events[len(events)-1]
	if last.Event != eventFinished || last.Report == nil || last.Report.Problem == nil || last.Report.Problem.ProcessKind != "canceled" {
		t.Fatalf("last event is %+v, want finished with the cancelled up", last)
	}
}

func TestStatusAndCancelAnswersAlwaysCarryDerivedAt(t *testing.T) {
	tree := runtimeTree(t)
	tree.deploy.SetPublisher(&recordingPublisher{})
	check := func(what string, runtime RuntimeStatus) {
		t.Helper()
		if runtime.DerivedAt.IsZero() {
			t.Errorf("%s answered %+v with a zero derivedAt", what, runtime)
		}
	}

	for _, mode := range []string{"ok", "psdaemon", "psfail"} {
		tree.setMode(t, mode)
		status, err := tree.deploy.Status(context.Background(), tree.location())
		if err != nil {
			t.Fatalf("Status in mode %s: %v", mode, err)
		}
		check("Status in mode "+mode, status.Runtime)
	}

	for _, cancelled := range []bool{false, true} {
		done := startSleepingDeploy(t, tree)
		ctx, cancel := context.WithCancel(context.Background())
		if cancelled {
			cancel()
		}
		snapshot, err := tree.deploy.Cancel(ctx, tree.location())
		cancel()
		if err != nil {
			t.Fatalf("Cancel (cancelled context %v): %v", cancelled, err)
		}
		check("Cancel", snapshot.Runtime)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("the cancelled deploy answered an error, want its report: %v", err)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the cancelled deploy never finished")
		}
		tree.clearCalls(t)
	}

	// The deploys generated compose.yaml, so a failing ps is now unknown.
	tree.setMode(t, "psfail")
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	check("Status with ps failing beside a compose file", status.Runtime)
}
