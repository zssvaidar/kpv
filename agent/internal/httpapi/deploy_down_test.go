// The stop and recreate endpoints (#33): POST /api/pipelines/down and
// POST /api/pipelines/recreate through the same real server, catalog,
// deploy service and fake docker as deploy_test.go. What the two
// operations do is held in internal/deploy; this holds the routes.

package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/channel"
)

const (
	downPath     = "/api/pipelines/down"
	recreatePath = "/api/pipelines/recreate"
	cancelPath   = "/api/pipelines/deploy/cancel"
)

func (tree *deployTree) dockerCalls(t *testing.T) string {
	t.Helper()
	calls, err := os.ReadFile(tree.callsFile)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(calls)
}

func reportSteps(report DeployReport) string {
	words := make([]string, 0, len(report.Steps))
	for _, step := range report.Steps {
		words = append(words, string(step.Step)+":"+string(step.Status))
	}
	return strings.Join(words, " ")
}

func TestTheDownAndRecreateRoutesAreBehindTheChecks(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	server := tree.server
	body := tree.deployBody("orders")
	bare := startServer(t, Options{})

	for _, path := range []string{downPath, recreatePath} {
		for name, want := range map[string]request{
			"no token":     {method: http.MethodPost, path: path, origins: []string{server.URL()}, body: body},
			"a bad token":  {method: http.MethodPost, path: path, token: "wrong", origins: []string{server.URL()}, body: body},
			"no origin":    {method: http.MethodPost, path: path, token: server.Token().Secret(), body: body},
			"a bad origin": {method: http.MethodPost, path: path, token: server.Token().Secret(), origins: []string{"https://evil.example"}, body: body},
		} {
			want.headers = http.Header{"Content-Type": {"application/json"}}
			if answer := server.do(t, want); answer.Status != rejectionStatus || answer.Body != rejectionBody {
				t.Errorf("%s with %s was not rejected: %s", path, name, answer)
			}
		}
		// A GET changes nothing and no route serves it.
		if answer := server.do(t, server.allowed(path)); answer.Status != http.StatusMethodNotAllowed {
			t.Errorf("GET %s answered %d, want 405: %s", path, answer.Status, answer)
		}
		// A nil service is the uniform rejection.
		want := bare.allowed(path)
		want.method = http.MethodPost
		want.body = body
		want.headers = http.Header{"Content-Type": {"application/json"}}
		if answer := bare.do(t, want); answer.Status != rejectionStatus || answer.Body != rejectionBody {
			t.Errorf("%s on a server with no deploy service answered %s", path, answer)
		}
	}
	if calls := tree.dockerCalls(t); calls != "" {
		t.Errorf("a refused request started docker:\n%s", calls)
	}
}

func TestDownAndRecreateBodiesAreReadStrictly(t *testing.T) {
	for name, path := range map[string]string{"down": downPath, "recreate": recreatePath} {
		t.Run(name, func(t *testing.T) {
			tree := newDeployTree(t)
			tree.plantOrders(t)
			bodiesAreReadStrictly(t, tree, path)
		})
	}
}

func TestDownAndRecreateLocationFailuresAreTheirKinds(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	tree.writePipeline(t, "broken", "id: [}\n")
	// No TypeScript pair is wired in this tree.
	tree.writePipeline(t, "typed", strings.Replace(deployPipelineYAML, "language: python", "language: typescript", 1))
	outside, err := json.Marshal(map[string]any{"root": filepath.Join(tree.home, "outside"), "directory": "orders"})
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{downPath, recreatePath} {
		for kind, body := range map[DeployErrorKind]string{
			DeployErrorKindNotAuthorized: string(outside),
			DeployErrorKindNotFound:      tree.deployBody("gone"),
			DeployErrorKindUnreadable:    tree.deployBody("broken"),
		} {
			deployFailureOf(t, tree.postTo(t, path, body, "application/json"), kind)
		}
	}
	// A recreate needs a generator, and a stop does not.
	deployFailureOf(t, tree.postTo(t, recreatePath, tree.deployBody("typed"), "application/json"), DeployErrorKindUnavailable)
	if got := reportSteps(deployReportAnswer(t, tree.postTo(t, downPath, tree.deployBody("typed"), "application/json"))); got != "down:ok" {
		t.Errorf("stopping a pipeline no generator is wired for answered %s, want down:ok", got)
	}
}

func TestDownAndRecreateRoutesEndToEnd(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	ws := tree.server.connect(t, channelClient())
	subscribeTo(t, ws, "orders")
	// finishedReport reads the channel up to the next finished event.
	finishedReport := func() DeployReport {
		t.Helper()
		for {
			message, _ := receiveFrom(t, ws)
			if message.Kind != channel.ChannelMessageKindDeploy || message.Payload["event"] != "finished" {
				continue
			}
			encoded, err := json.Marshal(message.Payload["report"])
			if err != nil {
				t.Fatal(err)
			}
			var report DeployReport
			if err := json.Unmarshal(encoded, &report); err != nil {
				t.Fatal(err)
			}
			return report
		}
	}

	const (
		deployed  = "prerequisites:ok validation:ok environment:ok generate:ok up:ok cleanup:skipped"
		recreated = "prerequisites:ok validation:ok environment:ok generate:ok down:ok up:ok cleanup:skipped"
	)
	for _, call := range []struct{ name, path, mode, steps string }{
		{"the deploy", "/api/pipelines/deploy", "ok", deployed},
		{"the recreate", recreatePath, "ok", recreated},
		{"a stop that fails", downPath, "faildown", "down:failed"},
		{"the stop", downPath, "ok", "down:ok"},
		{"the second stop", downPath, "ok", "down:ok"},
	} {
		tree.setMode(t, call.mode)
		posted := deployReportAnswer(t, tree.postTo(t, call.path, tree.deployBody("orders"), "application/json"))
		if got := reportSteps(posted); got != call.steps {
			t.Errorf("%s answered %s, want %s", call.name, got, call.steps)
		}
		if posted.Findings == nil || len(posted.Findings) != 0 {
			t.Errorf("%s answered findings %+v, want an empty list", call.name, posted.Findings)
		}
		if call.mode == "faildown" {
			if posted.Problem == nil || posted.Problem.Kind != DeployProblemKindDownFailed ||
				posted.Problem.ProcessKind == nil || *posted.Problem.ProcessKind != "exited" {
				t.Errorf("%s answered problem %+v, want downFailed/exited", call.name, posted.Problem)
			}
		} else if posted.Problem != nil {
			t.Errorf("%s answered problem %+v", call.name, posted.Problem)
		}
		if streamed := finishedReport(); !reflect.DeepEqual(streamed, posted) {
			t.Errorf("%s streamed the report %+v, want the POST's %+v", call.name, streamed, posted)
		}
	}
	status := deployStatusAnswer(t, tree.do(t, http.MethodGet, tree.statusPath("orders"), ""))
	if status.Running || status.Report == nil || reportSteps(*status.Report) != "down:ok" || status.State != DeployRuntimeStateStopped {
		t.Errorf("status after the stop is %+v, want the stop's report and stopped", status)
	}
}

func TestABusyPipelineIsAnsweredAndTheCancelRouteStopsAStop(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	body := tree.deployBody("orders")
	deployReportAnswer(t, tree.post(t, body, "application/json"))

	tree.setMode(t, "sleepdown")
	stopped := make(chan response, 1)
	go func() { stopped <- tree.postTo(t, downPath, body, "application/json") }()
	waitUntil(t, "the stop's compose down", func() bool {
		return strings.Contains(tree.dockerCalls(t), " down\n")
	})

	for _, path := range []string{"/api/pipelines/deploy", downPath, recreatePath} {
		deployFailureOf(t, tree.postTo(t, path, body, "application/json"), DeployErrorKindBusy)
	}
	status := deployStatusAnswer(t, tree.do(t, http.MethodGet, tree.statusPath("orders"), ""))
	if !status.Running || status.Step == nil || *status.Step != DeployStepNameDown {
		t.Errorf("status during the stop is %+v, want running at down", status)
	}
	cancelled := deployStatusAnswer(t, tree.do(t, http.MethodPost, cancelPath, body))
	if !cancelled.Running || cancelled.Step == nil || *cancelled.Step != DeployStepNameDown {
		t.Errorf("the cancel answered %+v, want the stop as it stood", cancelled)
	}
	select {
	case answer := <-stopped:
		report := deployReportAnswer(t, answer)
		if reportSteps(report) != "down:failed" || report.Problem == nil || report.Problem.Kind != DeployProblemKindDownFailed ||
			report.Problem.ProcessKind == nil || *report.Problem.ProcessKind != "canceled" {
			t.Errorf("the cancelled stop answered %+v, want downFailed/canceled", report)
		}
	case <-time.After(patience):
		t.Fatal("the cancelled stop never answered")
	}

	// The claim is free again.
	tree.setMode(t, "ok")
	if got := reportSteps(deployReportAnswer(t, tree.postTo(t, downPath, body, "application/json"))); got != "down:ok" {
		t.Errorf("a stop after the cancelled one answered %s, want down:ok", got)
	}
}
