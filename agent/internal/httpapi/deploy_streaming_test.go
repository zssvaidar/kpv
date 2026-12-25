// The deploy status and cancel routes (#32, slice 2) and the channel
// adapter behind them, through a real server over the deploy
// service's real state (the harness in deploy_test.go: fixture
// generators, fake docker on PATH). The service-level streaming,
// busy/cancel and hub-burst behaviour is held in internal/deploy.

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/channel"
)

func (tree *deployTree) do(t *testing.T, method, path, body string) response {
	t.Helper()
	want := tree.server.allowed(path)
	want.method = method
	if body != "" {
		want.body = body
		want.headers = http.Header{"Content-Type": {"application/json"}}
	}
	return tree.server.do(t, want)
}

func (tree *deployTree) statusPath(directory string) string {
	query := url.Values{"root": {tree.root}}
	if directory != "" {
		query.Set("directory", directory)
	}
	return "/api/pipelines/deploy?" + query.Encode()
}

func deployStatusAnswer(t *testing.T, answer response) DeployStatus {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Fatalf("want a 200 deploy status, got %s", answer)
	}
	if err := deploySchemas(t).status.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the status is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var status DeployStatus
	if err := json.Unmarshal([]byte(answer.Body), &status); err != nil {
		t.Fatal(err)
	}
	if !deployPairingsHold(&status) {
		t.Fatalf("the status breaks a pairing the schema states: %+v", status)
	}
	return status
}

func TestDeployStatusAndCancelRoutes(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)

	// Before any deploy: idle, empty tail, derived neverDeployed with a
	// fresh derivedAt, nothing else.
	status := deployStatusAnswer(t, tree.do(t, http.MethodGet, tree.statusPath("orders"), ""))
	if status.Running || status.Report != nil || status.DeployID != nil || status.Step != nil || len(status.Tail) != 0 {
		t.Fatalf("status before any deploy is %+v, want idle with an empty tail", status)
	}
	if status.State != DeployRuntimeStateNeverDeployed || status.DerivedAt.IsZero() || status.Reason != nil || status.ExitCode != nil {
		t.Fatalf("status before any deploy has derived %+v, want neverDeployed with derivedAt and no reason/exitCode", status)
	}

	// Nothing running: cancel answers notFound and does nothing, and a
	// malformed cancel body is invalid.
	deployFailureOf(t, tree.do(t, http.MethodPost, "/api/pipelines/deploy/cancel", tree.deployBody("orders")), DeployErrorKindNotFound)
	deployFailureOf(t, tree.do(t, http.MethodPost, "/api/pipelines/deploy/cancel", `{"directory":"orders"}`), DeployErrorKindInvalid)

	// The location kinds map as the POST's do.
	deployFailureOf(t, tree.do(t, http.MethodGet, tree.statusPath("nope"), ""), DeployErrorKindNotFound)
	deployFailureOf(t, tree.do(t, http.MethodGet, "/api/pipelines/deploy?root="+url.QueryEscape(tree.root)+"&bogus=1", ""), DeployErrorKindInvalid)

	// A deploy runs; afterwards the status carries its report.
	deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))
	status = deployStatusAnswer(t, tree.do(t, http.MethodGet, tree.statusPath("orders"), ""))
	if status.Running || status.Report == nil || len(status.Report.Steps) != 6 {
		t.Fatalf("status after a deploy is %+v, want the finished six-step report", status)
	}
	if status.DeployID == nil || *status.DeployID == "" {
		t.Errorf("the finished status carries no deployId: %+v", status)
	}
	if status.State != DeployRuntimeStateStopped || status.DerivedAt.IsZero() || status.ExitCode != nil {
		t.Errorf("the finished status carries derived %+v, want stopped from the record/compose witness", status)
	}

	// A nil service is the uniform rejection on both new routes.
	bare := startServer(t, Options{})
	want := bare.allowed(tree.statusPath("orders"))
	want.method = http.MethodGet
	if answer := bare.do(t, want); answer.Status != rejectionStatus || answer.Body != rejectionBody {
		t.Errorf("a server with no deploy service answered the status %s", answer)
	}
	want = bare.allowed("/api/pipelines/deploy/cancel")
	want.method = http.MethodPost
	want.body = tree.deployBody("orders")
	want.headers = http.Header{"Content-Type": {"application/json"}}
	if answer := bare.do(t, want); answer.Status != rejectionStatus || answer.Body != rejectionBody {
		t.Errorf("a server with no deploy service answered the cancel %s", answer)
	}
}

func TestDeployStreamsOverTheRealChannel(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)

	ws := tree.server.connect(t, http.DefaultClient)
	subscribeTo(t, ws, "orders")

	done := make(chan []channel.ChannelMessage, 1)
	go func() {
		var out []channel.ChannelMessage
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, raw, err := ws.Read(ctx)
			cancel()
			if err != nil {
				done <- out
				return
			}
			var message channel.ChannelMessage
			if err := json.Unmarshal(raw, &message); err != nil || message.Kind != channel.ChannelMessageKindDeploy {
				continue
			}
			out = append(out, message)
			if message.Payload["event"] == "finished" {
				done <- out
				return
			}
		}
	}()

	posted := deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))

	messages := <-done
	if len(messages) == 0 || messages[0].Payload["event"] != "started" {
		t.Fatalf("first deploy message is %+v, want started", messages)
	}
	for i, message := range messages {
		seq, _ := message.Payload["seq"].(float64)
		if message.Payload["deployId"] == nil || message.PipelineID != "orders" {
			t.Errorf("message %d is off-contract: %+v", i, message)
		}
		if seq != float64(i+1) {
			t.Fatalf("message %d has seq %v, want %d: events %v", i, seq, i+1, messages)
		}
	}
	finished := messages[len(messages)-1]
	if finished.Payload["event"] != "finished" {
		t.Fatalf("last deploy message is %+v, want finished", finished)
	}
	reportRaw, ok := finished.Payload["report"].(map[string]any)
	if !ok {
		t.Fatalf("the finished payload's report is %T, want the DeployReport object", finished.Payload["report"])
	}
	steps, ok := reportRaw["steps"].([]any)
	if !ok || len(steps) != 6 {
		t.Fatalf("the finished report's steps are %v, want six", reportRaw["steps"])
	}
	var streamed DeployReport
	encoded, err := json.Marshal(reportRaw)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &streamed); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(streamed, posted) {
		t.Errorf("the finished event's report is %+v, want the POST report %+v", streamed, posted)
	}
	if got := deployStepOf(t, streamed, DeployStepNameValidation); got.Status != DeployStepStatusOk {
		t.Errorf("the streamed validation step is %+v, want ok", got)
	}
	if streamed.Findings == nil || len(streamed.Findings) != 0 {
		t.Errorf("a clean deploy's findings are %+v, want an empty list", streamed.Findings)
	}
}

func TestRuntimeStatusPublishesOverTheRealChannel(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)

	ws := tree.server.connect(t, http.DefaultClient)
	subscribeTo(t, ws, "orders")

	checkPayload := func(message channel.ChannelMessage, state string) map[string]any {
		t.Helper()
		if message.Kind != channel.ChannelMessageKindStatus || message.PipelineID != "orders" {
			t.Fatalf("status push is %+v, want a status message for orders", message)
		}
		if message.Payload["state"] != state {
			t.Fatalf("status payload is %v, want state %s", message.Payload, state)
		}
		derivedAt, ok := message.Payload["derivedAt"].(string)
		if !ok || derivedAt == "" {
			t.Fatalf("status payload has no derivedAt: %v", message.Payload)
		}
		if _, err := time.Parse(time.RFC3339, derivedAt); err != nil {
			t.Errorf("derivedAt %q is not RFC3339: %v", derivedAt, err)
		}
		return message.Payload
	}

	tree.setMode(t, "running")
	status := deployStatusAnswer(t, tree.do(t, http.MethodGet, tree.statusPath("orders"), ""))
	if status.State != DeployRuntimeStateRunning || status.DerivedAt.IsZero() || status.Reason != nil || status.ExitCode != nil {
		t.Fatalf("running status is %+v", status)
	}
	message, _ := receiveFrom(t, ws)
	payload := checkPayload(message, "running")
	if _, ok := payload["reason"]; ok {
		t.Errorf("running payload carries a reason: %v", payload)
	}
	if _, ok := payload["exitCode"]; ok {
		t.Errorf("running payload carries an exitCode: %v", payload)
	}

	tree.setMode(t, "exit7")
	status = deployStatusAnswer(t, tree.do(t, http.MethodGet, tree.statusPath("orders"), ""))
	if status.State != DeployRuntimeStateFailed || status.ExitCode == nil || *status.ExitCode != 7 || status.Reason != nil {
		t.Fatalf("failed status is %+v", status)
	}
	message, _ = receiveFrom(t, ws)
	payload = checkPayload(message, "failed")
	if payload["exitCode"] != float64(7) {
		t.Errorf("failed payload exitCode is %v, want 7", payload["exitCode"])
	}
	if _, ok := payload["reason"]; ok {
		t.Errorf("failed payload carries a reason: %v", payload)
	}

	tree.setMode(t, "daemon")
	status = deployStatusAnswer(t, tree.do(t, http.MethodGet, tree.statusPath("orders"), ""))
	if status.State != DeployRuntimeStateUnknown || status.Reason == nil || *status.Reason != DeployStatusReasonDaemonUnreachable || status.ExitCode != nil {
		t.Fatalf("unknown status is %+v, want unknown + daemonUnreachable", status)
	}
	message, _ = receiveFrom(t, ws)
	payload = checkPayload(message, "unknown")
	if payload["reason"] != "daemonUnreachable" {
		t.Errorf("unknown payload reason is %v, want daemonUnreachable", payload["reason"])
	}
	if _, ok := payload["exitCode"]; ok {
		t.Errorf("unknown payload carries an exitCode: %v", payload)
	}
}

// The deploy service's status tick asks deployPublisher.Subscribed before
// each derivation. The tick's 2 s interval cannot be shortened from this
// package, so this holds the adapter against the real server's hub and a
// real channel client instead: true while the client is subscribed to the
// pipeline, false for another pipeline and after the client goes away.
func TestDeployPublisherSubscribedAnswersFromTheServersHub(t *testing.T) {
	tree := newDeployTree(t)
	publisher := deployPublisher{hub: tree.server.channel}
	if publisher.Subscribed("orders") {
		t.Fatal("orders is subscribed before any client subscribed")
	}

	ws := tree.server.connect(t, channelClient())
	subscribeTo(t, ws, "orders")
	if !publisher.Subscribed("orders") {
		t.Fatal("orders is not subscribed while a client holds it")
	}
	if publisher.Subscribed("billing") {
		t.Fatal("billing is subscribed though only orders was")
	}

	_ = ws.CloseNow()
	waitUntil(t, "the closed client to leave the subscription", func() bool {
		return !publisher.Subscribed("orders")
	})
}
