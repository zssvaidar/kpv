// The network mode (#45) through the routes: the report's networking in
// the POST answer, in the finished channel event and in the status query,
// none on a stop's, and the unsupported refusal's answer.

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/channel"
	"github.com/zssvaidar/kpv/agent/internal/deploy"
)

func localPipelineYAML(mode string) string {
	return strings.Replace(strings.Replace(deployPipelineYAML, "connection: src-conn", "connection: local-conn", 1),
		"networkMode: docker", "networkMode: "+mode, 1)
}

func TestDeployNetworkingThroughTheRoutes(t *testing.T) {
	tree := newDeployTree(t)
	tree.createConnection(t, "local-conn", "localhost:9092")
	tree.createConnection(t, "dst-conn", "dst-broker:9092")
	tree.writePipeline(t, "orders", localPipelineYAML("docker"))

	ws := tree.server.connect(t, http.DefaultClient)
	subscribeTo(t, ws, "orders")
	finished := make(chan map[string]any, 1)
	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_, raw, err := ws.Read(ctx)
			cancel()
			if err != nil {
				finished <- nil
				return
			}
			var message channel.ChannelMessage
			if json.Unmarshal(raw, &message) == nil && message.Kind == channel.ChannelMessageKindDeploy && message.Payload["event"] == "finished" {
				report, _ := message.Payload["report"].(map[string]any)
				finished <- report
				return
			}
		}
	}()

	answer := tree.post(t, tree.deployBody("orders"), "application/json")
	posted := deployReportAnswer(t, answer)
	want := &DeployNetworking{
		Mode:         DeployNetworkingModeDocker,
		Translations: []DeployTranslation{{BlockID: "source", From: "localhost:9092", To: "host.docker.internal:9092"}},
	}
	if !reflect.DeepEqual(posted.Networking, want) {
		t.Fatalf("the POST answer's networking is %+v, want %+v", posted.Networking, want)
	}

	raw := <-finished
	if raw == nil {
		t.Fatal("no finished event arrived")
	}
	encoded, _ := json.Marshal(raw)
	var streamed DeployReport
	if err := json.Unmarshal(encoded, &streamed); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(streamed.Networking, want) {
		t.Errorf("the finished event's networking is %+v, want %+v", streamed.Networking, want)
	}

	status := deployStatusAnswer(t, tree.do(t, http.MethodGet, tree.statusPath("orders"), ""))
	if status.Report == nil || !reflect.DeepEqual(status.Report.Networking, want) {
		t.Errorf("the status report's networking is %+v, want %+v", status.Report, want)
	}

	// Host mode: no translation, written as an empty list and never null.
	tree.writePipeline(t, "orders", localPipelineYAML("host"))
	answer = tree.post(t, tree.deployBody("orders"), "application/json")
	host := deployReportAnswer(t, answer)
	if host.Networking == nil || host.Networking.Mode != DeployNetworkingModeHost || len(host.Networking.Translations) != 0 {
		t.Errorf("the host-mode answer's networking is %+v", host.Networking)
	}
	if !strings.Contains(answer.Body, `"networking":{"mode":"host","translations":[]}`) {
		t.Errorf("the host-mode answer does not carry an empty translations list: %s", answer.Body)
	}

	// A stop's report carries no networking at all.
	stop := tree.postTo(t, "/api/pipelines/down", tree.deployBody("orders"), "application/json")
	if report := deployReportAnswer(t, stop); report.Networking != nil || strings.Contains(stop.Body, "networking") {
		t.Errorf("a stop's answer carries networking: %s", stop.Body)
	}
}

// The agent under test runs on Linux, so the route cannot be made to refuse
// host mode; the deploy package holds the refusal itself, and this the
// answer the route gives it.
func TestTheUnsupportedRefusalIs422WithItsSentence(t *testing.T) {
	t.Parallel()
	recorded := httptest.NewRecorder()
	writeDeployError(recorded, &deploy.Error{Kind: deploy.KindUnsupported})
	if recorded.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unsupported answered %d, want 422", recorded.Code)
	}
	var answer DeployError
	if err := json.Unmarshal(recorded.Body.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	if answer.Error != DeployErrorKindUnsupported || answer.Message != "host networking works only on Linux: choose Docker (bridge) networking for this pipeline" || answer.Reason != nil || answer.Sentences != nil {
		t.Errorf("unsupported answered %+v", answer)
	}
	if err := deploySchemas(t).failure.Validate(decodeDocument(t, recorded.Body.Bytes())); err != nil {
		t.Errorf("the unsupported answer is not valid against the schema: %v", err)
	}
}
