// The network mode (#45) through the fake docker: what each mode writes
// and reports, a switch in either direction, the old bridge network's
// removal after the up, and the refusal of host mode off Linux.

package deploy

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// localConnections stores a source on this computer's loopback and a
// remote destination.
func (tree *deployTree) localConnections(t *testing.T) {
	t.Helper()
	tree.createConnection(t, map[string]any{"name": "local-conn", "bootstrapServers": []string{"localhost:9092"}, "securityProtocol": "PLAINTEXT"})
	tree.createConnection(t, map[string]any{"name": "dst-conn", "bootstrapServers": []string{"dst-broker:9092"}, "securityProtocol": "PLAINTEXT"})
}

func (tree *deployTree) writePipelineIn(t *testing.T, networkMode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(deployPipelineYAMLIn(networkMode, "local-conn", "dst-conn")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// operations is the docker calls that change something, in order, each
// as one word: down, up or network (with the network it names).
func (tree *deployTree) operations(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(tree.dockerCalls(t), "\n") {
		switch {
		case strings.HasPrefix(line, "network rm -f "):
			out = append(out, "network "+strings.TrimPrefix(line, "network rm -f "))
		case strings.HasSuffix(line, " up -d --build"):
			out = append(out, "up")
		case strings.HasSuffix(line, " down"):
			out = append(out, "down")
		}
	}
	return out
}

func wantNetworking(t *testing.T, report *Report, mode connectionenv.NetworkMode, translations []Translation) {
	t.Helper()
	if report.Networking == nil {
		t.Fatalf("the report has no networking: %+v", report)
	}
	if report.Networking.Mode != mode {
		t.Errorf("the report's mode is %q, want %q", report.Networking.Mode, mode)
	}
	if report.Networking.Translations == nil || !reflect.DeepEqual(report.Networking.Translations, translations) {
		t.Errorf("the report's translations are %#v, want %#v", report.Networking.Translations, translations)
	}
}

var localTranslation = []Translation{{BlockID: "source", From: "localhost:9092", To: "host.docker.internal:9092"}}

func TestADockerModeDeployTranslatesALoopbackBrokerAndRemovesNoNetwork(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.localConnections(t)
	tree.writePipelineIn(t, "docker")
	debug := &sourcetest.LockedBuffer{}
	tree.deploy.logger = slog.New(slog.NewTextHandler(debug, &slog.HandlerOptions{Level: slog.LevelDebug}))

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil || report.Problem != nil {
		t.Fatalf("report %+v, error %v", report, err)
	}
	wantNetworking(t, report, connectionenv.NetworkDocker, localTranslation)
	envText := readFile(t, filepath.Join(tree.pipe, ".env"))
	for _, want := range []string{`KPV_SOURCE_BOOTSTRAP_SERVERS="host.docker.internal:9092"`, `KPV_DESTINATION_BOOTSTRAP_SERVERS="dst-broker:9092"`} {
		if !strings.Contains(envText, want) {
			t.Errorf(".env does not hold %s:\n%s", want, envText)
		}
	}
	if strings.Contains(envText, "localhost") {
		t.Errorf(".env still names localhost:\n%s", envText)
	}
	if got := tree.operations(t); !reflect.DeepEqual(got, []string{"up"}) {
		t.Errorf("the docker operations are %v, want only the up", got)
	}
	// The count is logged, never an address.
	logs := debug.String()
	if !strings.Contains(logs, "translations=1") {
		t.Errorf("the log does not count the translation:\n%s", logs)
	}
	for _, address := range []string{"localhost", "host.docker.internal", "dst-broker"} {
		if strings.Contains(logs, address) {
			t.Errorf("the log holds %q:\n%s", address, logs)
		}
	}
}

func TestAHostModeDeployWritesTheAddressAsItIsAndRemovesTheOldNetworkAfterTheUp(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.localConnections(t)
	tree.writePipelineIn(t, "host")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil || report.Problem != nil {
		t.Fatalf("report %+v, error %v", report, err)
	}
	wantNetworking(t, report, connectionenv.NetworkHost, []Translation{})
	envText := readFile(t, filepath.Join(tree.pipe, ".env"))
	if !strings.Contains(envText, `KPV_SOURCE_BOOTSTRAP_SERVERS="localhost:9092"`) || strings.Contains(envText, "host.docker.internal") {
		t.Errorf(".env does not hold the stored address as it is:\n%s", envText)
	}
	if got, want := tree.operations(t), []string{"up", "network " + tree.project() + "-net"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the docker operations are %v, want %v", got, want)
	}
}

// A switch takes effect at the next deploy or recreate, whichever way it
// goes: the report names the new mode, a recreate is down, up and then
// (to host) the network, and docker mode removes nothing.
func TestASwitchTakesEffectAtTheNextDeployOrRecreate(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.localConnections(t)
	network := "network " + tree.project() + "-net"

	tree.writePipelineIn(t, "docker")
	if report, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil || report.Problem != nil {
		t.Fatalf("first deploy: report %+v, error %v", report, err)
	}

	for _, step := range []struct {
		name         string
		mode         string
		want         []string
		translations []Translation
	}{
		{"recreate to host", "host", []string{"down", "up", network}, []Translation{}},
		{"recreate to docker", "docker", []string{"down", "up"}, localTranslation},
		{"deploy to host", "host", []string{"up", network}, []Translation{}},
		{"deploy to docker", "docker", []string{"up"}, localTranslation},
	} {
		tree.writePipelineIn(t, step.mode)
		tree.clearCalls(t)
		var report *Report
		var err error
		if strings.HasPrefix(step.name, "recreate") {
			report, err = tree.deploy.Recreate(context.Background(), tree.location())
		} else {
			report, err = tree.deploy.Deploy(context.Background(), tree.location())
		}
		if err != nil || report.Problem != nil {
			t.Fatalf("%s: report %+v, error %v", step.name, report, err)
		}
		wantNetworking(t, report, connectionenv.NetworkMode(step.mode), step.translations)
		if got := tree.operations(t); !reflect.DeepEqual(got, step.want) {
			t.Errorf("%s: the docker operations are %v, want %v", step.name, got, step.want)
		}
	}
}

// Editing pipeline.yaml changes nothing that runs: no docker call, and the
// last report still names the mode the container was started in.
func TestAnEditedModeChangesNothingUntilTheNextRun(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.localConnections(t)
	tree.writePipelineIn(t, "docker")
	if report, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil || report.Problem != nil {
		t.Fatalf("deploy: report %+v, error %v", report, err)
	}
	tree.clearCalls(t)
	tree.writePipelineIn(t, "host")
	if calls := tree.dockerCalls(t); calls != "" {
		t.Fatalf("editing the mode ran docker:\n%s", calls)
	}
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil || status.Report == nil {
		t.Fatalf("status %+v, error %v", status, err)
	}
	wantNetworking(t, status.Report, connectionenv.NetworkDocker, localTranslation)
	if got := tree.operations(t); len(got) != 0 {
		t.Errorf("the status query changed something: %v", got)
	}
}

func TestAFailedHostModeUpIsCleanedUpAndThenTheNetworkRemoved(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.localConnections(t)
	tree.writePipelineIn(t, "host")
	tree.setMode(t, "fail")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil || report.Problem == nil || report.Problem.Kind != ProblemUpFailed {
		t.Fatalf("report %+v, error %v; want upFailed", report, err)
	}
	if got := stepOf(t, report, StepCleanup); got.Status != StatusOK {
		t.Errorf("cleanup is %s, want ok", got.Status)
	}
	wantNetworking(t, report, connectionenv.NetworkHost, []Translation{})
	if got, want := tree.operations(t), []string{"up", "down", "network " + tree.project() + "-net"}; !reflect.DeepEqual(got, want) {
		t.Errorf("the docker operations are %v, want %v", got, want)
	}
}

// A network that could not be removed is not the operation's failure: the
// pipeline runs, and the log holds the process kind and nothing else.
func TestAFailedNetworkRemovalLeavesTheReportClean(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.localConnections(t)
	tree.writePipelineIn(t, "host")
	tree.setMode(t, "failnetwork")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil || report.Problem != nil {
		t.Fatalf("report %+v, error %v; want a clean report", report, err)
	}
	for _, step := range report.Steps {
		want := StatusOK
		if step.Step == StepCleanup {
			want = StatusSkipped
		}
		if step.Status != want {
			t.Errorf("%s is %s, want %s", step.Step, step.Status, want)
		}
		if strings.Contains(step.Output, "planted-network-boom") {
			t.Errorf("%s's output holds the removal's output: %q", step.Step, step.Output)
		}
	}
	if got := tree.operations(t); len(got) != 2 || got[1] != "network "+tree.project()+"-net" {
		t.Fatalf("the docker operations are %v, want the up and one removal", got)
	}
	logs := tree.logs.String()
	if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "old bridge network was not removed") || !strings.Contains(logs, "kind=exited") {
		t.Errorf("the log does not say the removal failed with its kind:\n%s", logs)
	}
	if strings.Contains(logs, "planted-network-boom") || strings.Contains(logs, tree.project()+"-net") {
		t.Errorf("the log holds the removal's output or the network's name:\n%s", logs)
	}
}

// Host mode is refused off Linux before anything is written, for a deploy
// and a recreate: no file changes, no compose runs, nothing is published,
// and the claim is free again. Docker mode there still deploys, and a stop
// is never refused.
func TestHostModeOffLinuxIsUnsupported(t *testing.T) {
	for _, operation := range []string{"deploy", "recreate"} {
		t.Run(operation, func(t *testing.T) {
			tree := newDeployTree(t, fakeDockerfile)
			tree.fakeDockerOnPath(t)
			tree.localConnections(t)
			tree.deploy.platform = "darwin"
			publisher := &recordingPublisher{}
			tree.deploy.SetPublisher(publisher)
			tree.writePipelineIn(t, "host")
			run := tree.deploy.Deploy
			if operation == "recreate" {
				run = tree.deploy.Recreate
			}
			before := sourcetest.Snapshot(t, tree.pipe)
			for attempt := 1; attempt <= 2; attempt++ {
				report, err := run(context.Background(), tree.location())
				if KindOf(err) != KindUnsupported || report != nil {
					t.Fatalf("attempt %d: report %+v, error %v; want unsupported", attempt, report, err)
				}
			}
			sameSnapshot(t, "an unsupported "+operation, before, sourcetest.Snapshot(t, tree.pipe))
			if calls := tree.dockerCalls(t); strings.Contains(calls, "compose -f") || strings.Contains(calls, "network") {
				t.Errorf("an unsupported %s ran docker beyond the probes:\n%s", operation, calls)
			}
			if events := publisher.snapshot(); len(events) != 0 {
				t.Errorf("an unsupported %s published %d events", operation, len(events))
			}
		})
	}

	t.Run("docker mode still deploys", func(t *testing.T) {
		tree := newDeployTree(t, fakeDockerfile)
		tree.fakeDockerOnPath(t)
		tree.localConnections(t)
		tree.deploy.platform = "darwin"
		tree.writePipelineIn(t, "docker")
		report, err := tree.deploy.Deploy(context.Background(), tree.location())
		if err != nil || report.Problem != nil {
			t.Fatalf("report %+v, error %v", report, err)
		}
		wantNetworking(t, report, connectionenv.NetworkDocker, localTranslation)
	})

	t.Run("a stop still works", func(t *testing.T) {
		tree := newDeployTree(t, fakeDockerfile)
		tree.fakeDockerOnPath(t)
		tree.localConnections(t)
		tree.writePipelineIn(t, "docker")
		if report, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil || report.Problem != nil {
			t.Fatalf("deploy: report %+v, error %v", report, err)
		}
		tree.deploy.platform = "darwin"
		tree.writePipelineIn(t, "host")
		tree.clearCalls(t)
		report, err := tree.deploy.Down(context.Background(), tree.location())
		if err != nil || report.Problem != nil || stepOf(t, report, StepDown).Status != StatusOK {
			t.Fatalf("stop: report %+v, error %v", report, err)
		}
		if got := tree.operations(t); !reflect.DeepEqual(got, []string{"down"}) {
			t.Errorf("the stop's docker operations are %v, want the down", got)
		}
	})
}

// A report that stopped before the environment names the mode and no
// translation; a stop's report has no networking at all.
func TestTheNetworkingIsOnEveryDeployReportAndNoStopReport(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.localConnections(t)
	blocked := deployPipelineYAMLIn("docker", "local-conn", "dst-conn") + `processingSteps:
  - id: enrich
    type: customCode
    configuration:
      entrypoint: enrich
`
	if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(blocked), 0o644); err != nil {
		t.Fatal(err)
	}
	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil || report.Problem == nil || report.Problem.Kind != ProblemValidationFailed {
		t.Fatalf("report %+v, error %v; want validationFailed", report, err)
	}
	wantNetworking(t, report, connectionenv.NetworkDocker, []Translation{})

	// Apply wrote and then refused, on a hand-set line on a name it only
	// removes: what it wrote stands, and so its translations are reported.
	tree.writePipelineIn(t, "docker")
	appendUserLine(t, tree.pipe, "KPV_SOURCE_SASL_USERNAME=mine")
	report, err = tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil || report.Problem == nil || report.Problem.Kind != ProblemEnvironmentRefused {
		t.Fatalf("report %+v, error %v; want environmentRefused", report, err)
	}
	wantNetworking(t, report, connectionenv.NetworkDocker, localTranslation)
	if err := os.Remove(filepath.Join(tree.pipe, ".env")); err != nil {
		t.Fatal(err)
	}

	if report, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil || report.Problem != nil {
		t.Fatalf("deploy: report %+v, error %v", report, err)
	}
	stop, err := tree.deploy.Down(context.Background(), tree.location())
	if err != nil || stop.Problem != nil {
		t.Fatalf("stop: report %+v, error %v", stop, err)
	}
	if stop.Networking != nil {
		t.Errorf("a stop's report carries networking: %+v", stop.Networking)
	}
}
