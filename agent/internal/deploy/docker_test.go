// Deploy against a real Docker daemon (#32, gated KPV_TEST_DOCKER):
// the happy build+up of a fixture service, a deliberate build failure
// leaving nothing running, a second deploy staying one container, a
// cancel mid-build cleaning up, and the stop and recreate (#33). Each test's project name is unique to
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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	composepkg "github.com/zssvaidar/kpv/agent/internal/codegen/compose"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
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
	return composePsOf(t, tree.pipe, tree.project())
}

// composePsOf is composePs for any pipeline directory and its project.
func composePsOf(t *testing.T, dir, project string) []string {
	t.Helper()
	out := runDocker(t, dir, "compose", "-f", "generated/compose.yaml", "-p", project, "ps", "-q")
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
	cleanupProjectOf(t, tree.pipe, tree.project())
}

// cleanupProjectOf is cleanupProject for any pipeline directory and its
// project.
func cleanupProjectOf(t *testing.T, dir, project string) {
	t.Helper()
	t.Cleanup(func() {
		cmd := exec.Command("docker", "compose", "-f", "generated/compose.yaml", "-p", project, "down", "-v", "--remove-orphans")
		cmd.Dir = dir
		_ = cmd.Run()
		_ = exec.Command("docker", "image", "rm", "-f", project+":latest").Run()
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
	status, err := tree.deploy.Status(context.Background(), tree.location())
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
	status, err = tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Runtime.State != StateRunning || status.Runtime.Reason != "" || status.Runtime.ExitCode != nil {
		t.Fatalf("after deploy runtime is %+v, want running", status.Runtime)
	}

	// The real stop, which records its own outcome.
	report, err = tree.deploy.Down(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("stop problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	status, err = tree.deploy.Status(context.Background(), tree.location())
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
	status, err = fresh.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Runtime.State != StateStopped || status.Runtime.ExitCode != nil {
		t.Fatalf("after restart runtime is %+v, want stopped without exitCode", status.Runtime)
	}
}

// The #34 log follower against real Compose: --tail=0 starts empty,
// lines the container writes after the follower attaches arrive redacted
// and labelled out (compose merges stdout and stderr onto its own
// stdout), the follower survives docker restart and captures the new
// container's lines, and compose down ends it cleanly as stopped while
// the ring stays queryable.
func TestDeployDockerLogFollowerCapturesRestartsAndEndsOnDown(t *testing.T) {
	requireDocker(t)
	tree := newDeployTree(t, "FROM alpine:3.22\nCMD [\"sh\",\"-c\",\"sleep 2; echo planted-real-log-out; echo planted-real-log-err >&2; sleep 3600\"]\n")
	cleanupProject(t, tree)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("deploy problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	countText := func(lines []LogLine, text string) int {
		n := 0
		for _, line := range lines {
			if line.Text == text {
				n++
			}
		}
		return n
	}
	snap := waitLogs(t, tree, tree.location(), "the real container's two lines", func(s *LogsSnapshot) bool {
		return s.Following && countText(s.Lines, "planted-real-log-out") == 1 && countText(s.Lines, "planted-real-log-err") == 1
	})
	// Compose merges the container's stdout and stderr onto its own
	// stdout, so every delivered line is out, even the stderr echo.
	for _, line := range snap.Lines {
		if line.Stream != logStreamOut {
			t.Errorf("real compose log line %+v has stream %q, want out", line, line.Stream)
		}
	}
	generation := snap.Generation
	if generation == "" {
		t.Fatal("the real follower has no generation")
	}

	// A docker restart keeps the logs follower alive; the restarted
	// container prints its lines again after its 2 s lead-in.
	ids := composePs(t, tree)
	if len(ids) != 1 {
		t.Fatalf("the project has %d containers, want 1", len(ids))
	}
	runDocker(t, tree.pipe, "restart", ids[0])
	restarted := waitLogs(t, tree, tree.location(), "the restarted container's lines", func(s *LogsSnapshot) bool {
		return s.Following && countText(s.Lines, "planted-real-log-out") >= 2 && countText(s.Lines, "planted-real-log-err") >= 2
	})
	if restarted.Generation != generation {
		t.Errorf("generation changed across docker restart: %s -> %s", generation, restarted.Generation)
	}

	// Compose down stops the containers; the follower process exits cleanly
	// and the service retains the generation and ring with ended stopped.
	runDocker(t, tree.pipe, "compose", "-f", "generated/compose.yaml", "-p", tree.project(), "down")
	ended := waitLogs(t, tree, tree.location(), "the follower to end stopped on down", func(s *LogsSnapshot) bool {
		return !s.Following && s.Ended == logReasonStopped
	})
	if ended.Generation != generation || countText(ended.Lines, "planted-real-log-out") < 2 {
		t.Errorf("after down the snapshot is %+v, want generation %s and its retained ring", ended, generation)
	}
}

func isRunning(t *testing.T, dir, container string) bool {
	t.Helper()
	return strings.TrimSpace(runDocker(t, dir, "inspect", "--format", "{{.State.Running}}", container)) == "true"
}

// Three pipelines in one root: stopping one takes down its container and
// its network and nothing of its sibling's, stopping it again is ok, and
// so is stopping the one that was never deployed.
func TestDeployDockerStopLeavesASiblingPipelineRunning(t *testing.T) {
	requireDocker(t)
	tree := newDeployTree(t, "FROM alpine:3.22\nCMD [\"sleep\", \"3600\"]\n")
	tree.plaintextConnections(t)
	type one struct {
		location     catalog.Location
		dir, project string
	}
	plant := func(name string) one {
		p := one{
			location: catalog.Location{Root: tree.root, Directory: name},
			dir:      filepath.Join(tree.root, name),
			project:  composepkg.ProjectName(tree.root, name, name),
		}
		if err := os.MkdirAll(p.dir, 0o755); err != nil {
			t.Fatal(err)
		}
		yaml := strings.Replace(deployPipelineYAML("src-conn", "dst-conn"), "id: orders\n", "id: "+name+"\n", 1)
		if err := os.WriteFile(filepath.Join(p.dir, "pipeline.yaml"), []byte(yaml), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stopped, sibling, never := plant("orders"), plant("billing"), plant("ledger")
	for _, p := range []one{stopped, sibling} {
		cleanupProjectOf(t, p.dir, p.project)
		report, err := tree.deploy.Deploy(context.Background(), p.location)
		if err != nil {
			t.Fatal(err)
		}
		if report.Problem != nil {
			t.Fatalf("deploying %s: problem %+v, steps %+v", p.location.Directory, report.Problem, report.Steps)
		}
	}
	siblings := composePsOf(t, sibling.dir, sibling.project)
	if len(siblings) != 1 {
		t.Fatalf("the sibling has %d containers, want 1", len(siblings))
	}

	for _, attempt := range []string{"the stop", "the second stop"} {
		report, err := tree.deploy.Down(context.Background(), stopped.location)
		if err != nil {
			t.Fatal(err)
		}
		if report.Problem != nil || stepOf(t, report, StepDown).Status != StatusOK {
			t.Fatalf("%s: problem %+v, steps %+v", attempt, report.Problem, report.Steps)
		}
		if ids := composePsOf(t, stopped.dir, stopped.project); len(ids) != 0 {
			t.Errorf("after %s %d containers remain, want none", attempt, len(ids))
		}
		networks := runDocker(t, stopped.dir, "network", "ls", "--filter", "name="+stopped.project+"-net", "-q")
		if strings.TrimSpace(networks) != "" {
			t.Errorf("after %s the project network remains: %s", attempt, networks)
		}
	}
	if ids := composePsOf(t, sibling.dir, sibling.project); len(ids) != 1 || ids[0] != siblings[0] || !isRunning(t, sibling.dir, ids[0]) {
		t.Errorf("the sibling's containers are %v, want %v still running", ids, siblings)
	}

	report, err := tree.deploy.Down(context.Background(), never.location)
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil || stepOf(t, report, StepDown).Status != StatusOK {
		t.Errorf("stopping a never-deployed pipeline: problem %+v, steps %+v", report.Problem, report.Steps)
	}
}

func TestDeployDockerRecreateGivesANewContainer(t *testing.T) {
	requireDocker(t)
	tree := newDeployTree(t, "FROM alpine:3.22\nCMD [\"sleep\", \"3600\"]\n")
	cleanupProject(t, tree)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("deploy problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	before := composePs(t, tree)
	if len(before) != 1 {
		t.Fatalf("the deploy left %d containers, want 1", len(before))
	}

	report, err = tree.deploy.Recreate(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("recreate problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	after := composePs(t, tree)
	if len(after) != 1 || !isRunning(t, tree.pipe, after[0]) {
		t.Fatalf("after the recreate the containers are %v, want exactly one, running", after)
	}
	if after[0] == before[0] {
		t.Errorf("the recreate kept container %s, want a new one", before[0])
	}
}

func TestDeployDockerRecreateWithAFailingBuildEndsStopped(t *testing.T) {
	requireDocker(t)
	// The Dockerfile changes between the deploy and the recreate, as a
	// pipeline edit that breaks the build would change it.
	dockerfile := "FROM alpine:3.22\nCMD [\"sleep\", \"3600\"]\n"
	image := codegen.GeneratorFunc("fixture-image", func(_ *pipeline.Pipeline) ([]codegen.File, error) {
		return []codegen.File{
			{Path: "Dockerfile", Content: []byte(dockerfile)},
			{Path: "Dockerfile.dockerignore", Content: []byte(".env\n")},
		}, nil
	})
	tree := newDeployTreeWith(t, fixtureRuntime(), image)
	cleanupProject(t, tree)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("deploy problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	dockerfile = "FROM alpine:3.22\nRUN echo planted-build-boom && exit 1\n"

	report, err = tree.deploy.Recreate(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if got := stepOf(t, report, StepDown); got.Status != StatusOK {
		t.Fatalf("down is %s, want ok (%+v)", got.Status, report.Steps)
	}
	up := stepOf(t, report, StepUp)
	if up.Status != StatusFailed || !strings.Contains(up.Output, "planted-build-boom") {
		t.Errorf("up is %s with output %.500q, want failed with the build output", up.Status, up.Output)
	}
	if report.Problem == nil || report.Problem.Kind != ProblemUpFailed {
		t.Errorf("problem is %+v, want upFailed", report.Problem)
	}
	if ids := composePs(t, tree); len(ids) != 0 {
		t.Errorf("%d containers remain after the failed recreate, want none", len(ids))
	}
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Runtime.State != StateStopped {
		t.Errorf("after the failed recreate runtime is %+v, want stopped", status.Runtime)
	}
}
