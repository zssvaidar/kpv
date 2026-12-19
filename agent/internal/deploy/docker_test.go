// Deploy against a real Docker daemon (#32, gated KPV_TEST_DOCKER):
// the happy build+up of a fixture service, a deliberate build failure
// leaving nothing running, a second deploy staying one container, and a
// cancel mid-build cleaning up. Each test's project name is unique to
// its scratch tree (compose.ProjectName hashes the root), and each
// test removes only its own containers, network and image. The commands
// and versions these were run with are in CLAUDE.md; without the
// variable, every test here skips naming it. No Kafka is involved.

package deploy

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func requireDocker(t *testing.T) {
	t.Helper()
	if os.Getenv("KPV_TEST_DOCKER") == "" {
		t.Skip("KPV_TEST_DOCKER is not set, so the real-docker deploy tests skip (see CLAUDE.md for the commands QA runs them with)")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker on PATH for the real-docker deploy tests")
	}
}

// runDocker runs the docker CLI with args in dir and fails the test on a
// non-zero exit, naming the command but never any output beyond its
// first lines (the output can hold a planted marker by design; a value
// it could hold is a fixture's, never a credential — none is built here).
func runDocker(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("docker", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+os.Getenv("HOME"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s failed: %v\n%.2000s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// composePs is the project container IDs `docker compose ps -q` lists.
func composePs(t *testing.T, tree *deployTree) []string {
	t.Helper()
	out := runDocker(t, tree.pipe, "compose", "-f", "generated/compose.yaml", "-p", tree.project(), "ps", "-q")
	var ids []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line != "" {
			ids = append(ids, line)
		}
	}
	if strings.TrimSpace(out) == "" {
		return nil
	}
	return ids
}

func cleanupProject(t *testing.T, tree *deployTree) {
	t.Helper()
	t.Cleanup(func() {
		cmd := exec.Command("docker", "compose", "-f", "generated/compose.yaml", "-p", tree.project(), "down", "-v", "--remove-orphans")
		cmd.Dir = tree.pipe
		_ = cmd.Run()
		_ = exec.Command("docker", "image", "rm", "-f", tree.project()+":latest").Run()
	})
}

func TestDeployDockerHappyPathAndRedeployIsOneContainer(t *testing.T) {
	requireDocker(t)
	tree := newDeployTree(t, "FROM alpine:3.22\nCMD [\"sleep\", \"3600\"]\n")
	cleanupProject(t, tree)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	for attempt := 1; attempt <= 2; attempt++ {
		report, err := tree.deploy.Deploy(context.Background(), tree.location())
		if err != nil {
			t.Fatal(err)
		}
		if report.Problem != nil {
			t.Fatalf("deploy %d problem is %+v, steps %+v", attempt, report.Problem, report.Steps)
		}
		for _, step := range report.Steps {
			want := StatusOK
			if step.Step == StepCleanup {
				want = StatusSkipped
			}
			if step.Status != want {
				t.Fatalf("deploy %d: %s is %s, want %s", attempt, step.Step, step.Status, want)
			}
		}
		ids := composePs(t, tree)
		if len(ids) != 1 {
			t.Fatalf("after deploy %d the project has %d containers, want exactly 1", attempt, len(ids))
		}
		running := runDocker(t, tree.pipe, "inspect", "--format", "{{.State.Running}}", ids[0])
		if strings.TrimSpace(running) != "true" {
			t.Errorf("after deploy %d the container is not running: %s", attempt, running)
		}
	}
}

func TestDeployDockerBuildFailureLeavesNothingRunning(t *testing.T) {
	requireDocker(t)
	tree := newDeployTree(t, "FROM alpine:3.22\nRUN echo planted-build-boom && exit 1\n")
	cleanupProject(t, tree)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	up := stepOf(t, report, StepUp)
	if up.Status != StatusFailed {
		t.Fatalf("up is %s, want failed (%+v)", up.Status, report.Steps)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemUpFailed {
		t.Fatalf("problem is %+v, want upFailed", report.Problem)
	}
	if got := stepOf(t, report, StepCleanup); got.Status != StatusOK {
		t.Errorf("cleanup is %s, want ok (the down ran)", got.Status)
	}
	if ids := composePs(t, tree); len(ids) != 0 {
		t.Errorf("%d containers remain after the failed build, want none", len(ids))
	}
	networks := runDocker(t, tree.pipe, "network", "ls", "--filter", "name="+tree.project()+"-net", "-q")
	if strings.TrimSpace(networks) != "" {
		t.Errorf("the project network remains after the failed build: %s", networks)
	}
	t.Logf("the failed up's output (first 500 bytes): %.500s", up.Output)
}

func TestDeployDockerCancelMidBuildLeavesNothing(t *testing.T) {
	requireDocker(t)
	tree := newDeployTree(t, "FROM alpine:3.22\nRUN sleep 45\nCMD [\"sleep\", \"3600\"]\n")
	cleanupProject(t, tree)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var report *Report
	var err error
	go func() {
		report, err = tree.deploy.Deploy(ctx, tree.location())
		close(done)
	}()
	// Let the build start, then cancel: the alpine base is cached or
	// pulled first, and the sleep is what is canceled.
	time.Sleep(3 * time.Second)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Minute):
		t.Fatal("Deploy did not return within a minute of the cancel")
	}
	if err != nil {
		t.Fatalf("a canceled deploy answered an error, want its report: %v", err)
	}
	if got := stepOf(t, report, StepUp); got.Status != StatusFailed {
		t.Errorf("up is %s, want failed", got.Status)
	}
	if got := stepOf(t, report, StepCleanup); got.Status != StatusOK {
		t.Errorf("cleanup is %s, want ok: the down ran under a fresh context", got.Status)
	}
	if ids := composePs(t, tree); len(ids) != 0 {
		t.Errorf("%d containers remain after the cancel, want none", len(ids))
	}
	networks := runDocker(t, tree.pipe, "network", "ls", "--filter", "name="+tree.project()+"-net", "-q")
	if strings.TrimSpace(networks) != "" {
		t.Errorf("the project network remains after the cancel: %s", networks)
	}
}

func TestDeployDockerRuntimeStatusRunningDownStopped(t *testing.T) {
	requireDocker(t)
	tree := newDeployTree(t, "FROM alpine:3.22\nCMD [\"sleep\", \"3600\"]\n")
	cleanupProject(t, tree)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	// Never deployed: real compose ps cannot read a generated compose
	// file that does not exist yet, and the derivation still answers
	// neverDeployed rather than unknown or stopped.
	status, err := tree.deploy.Status(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Runtime.State != StateNeverDeployed {
		t.Fatalf("before deploy runtime is %+v, want neverDeployed", status.Runtime)
	}

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("deploy problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	status, err = tree.deploy.Status(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Runtime.State != StateRunning || status.Runtime.Reason != "" || status.Runtime.ExitCode != nil {
		t.Fatalf("after deploy runtime is %+v, want running", status.Runtime)
	}

	// Real compose down (#33's Down operation is not landed yet, so the
	// service records the outcome through the same seam Down calls).
	runDocker(t, tree.pipe, "compose", "-f", "generated/compose.yaml", "-p", tree.project(), "down")
	tree.deploy.RecordOperation(tree.location(), OperationDown, true)
	status, err = tree.deploy.Status(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Runtime.State != StateStopped || status.Runtime.ExitCode != nil {
		t.Fatalf("after down runtime is %+v, want stopped without exitCode", status.Runtime)
	}

	// Post-restart: a fresh service with no operation record still reads
	// stopped from the generated compose file on disk.
	logger := slog.New(slog.NewTextHandler(tree.logs, nil))
	fresh := newStore(t, tree.pipelines, tree.guard, tree.mapping, logger, fixtureRuntime(), fixtureImage("FROM alpine:3.22\nCMD [\"sleep\", \"3600\"]\n"))
	status, err = fresh.Status(tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Runtime.State != StateStopped || status.Runtime.ExitCode != nil {
		t.Fatalf("after restart runtime is %+v, want stopped without exitCode", status.Runtime)
	}
}
