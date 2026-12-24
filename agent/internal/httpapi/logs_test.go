// The container log snapshot route and channel payloads (#34, slice 1):
// through a real server, the real deploy service and its follower over
// the fake docker on PATH (deploy_test.go), and a real channel client.

package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
)

func (tree *deployTree) writeLogsLines(t *testing.T, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.base, "logs-lines"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (tree *deployTree) setLogsMode(t *testing.T, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.base, "logs-mode"), []byte(mode), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (tree *deployTree) logsPath(directory string) string {
	query := url.Values{"root": {tree.root}}
	if directory != "" {
		query.Set("directory", directory)
	}
	return "/api/pipelines/logs?" + query.Encode()
}

func logsSnapshotAnswer(t *testing.T, answer response) DeployLogs {
	t.Helper()
	if answer.Status != http.StatusOK {
		t.Fatalf("want a 200 logs snapshot, got %s", answer)
	}
	if err := deploySchemas(t).logs.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the logs snapshot is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var snapshot DeployLogs
	if err := json.Unmarshal([]byte(answer.Body), &snapshot); err != nil {
		t.Fatal(err)
	}
	if !deployPairingsHold(&snapshot) {
		t.Fatalf("the logs snapshot breaks a pairing the schema states: %+v", snapshot)
	}
	return snapshot
}

func TestLogsRouteAnswersFollowingSnapshotAndShutdownStopsIt(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	tree.writeLogsLines(t, "first line\nsecond line\n")
	tree.setLogsMode(t, "hold")

	deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))

	var snapshot DeployLogs
	deadline := time.Now().Add(15 * time.Second)
	for {
		snapshot = logsSnapshotAnswer(t, tree.server.do(t, tree.server.allowed(tree.logsPath("orders"))))
		if snapshot.Following && len(snapshot.Lines) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the logs snapshot never followed two lines: %+v", snapshot)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if snapshot.Generation == nil || !regexp.MustCompile(`^log-[0-9a-f]{16}$`).MatchString(*snapshot.Generation) {
		t.Errorf("generation is %v, want log- plus 16 hex", snapshot.Generation)
	}
	if snapshot.Ended != nil {
		t.Errorf("a following snapshot carries ended %v, want absent", *snapshot.Ended)
	}
	if snapshot.FirstSeq == nil || *snapshot.FirstSeq != 1 || snapshot.LastSeq != 2 || snapshot.DroppedBefore != 0 {
		t.Errorf("a fresh following snapshot is first=%v last=%d dropped=%d, want 1/2/0",
			snapshot.FirstSeq, snapshot.LastSeq, snapshot.DroppedBefore)
	}
	for i, want := range []string{"first line", "second line"} {
		line := snapshot.Lines[i]
		if line.Seq != i+1 || line.Stream != LogStreamOut || line.Text != want {
			t.Errorf("line %d is %+v, want seq %d out %q", i, line, i+1, want)
		}
	}
	if strings.Contains(snapshotString(t, snapshot), tree.server.Token().Secret()) {
		t.Error("the snapshot carries the session token")
	}

	// Closing the server closes the deploy service's followers (#34):
	// the follower stops, its ring is retained, and the ended reason is
	// stopped.
	if err := tree.server.Close(); err != nil {
		t.Fatalf("close the server: %v", err)
	}
	deadline = time.Now().Add(15 * time.Second)
	for {
		stopped, err := tree.deploy.Logs(catalog.Location{Root: tree.root, Directory: "orders"})
		if err != nil {
			t.Fatal(err)
		}
		if !stopped.Following && stopped.Ended == "stopped" {
			if stopped.Generation != *snapshot.Generation || len(stopped.Lines) != 2 || stopped.LastSeq != 2 {
				t.Errorf("after shutdown the snapshot is %+v, want the same generation and ring", stopped)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the follower did not stop with reason stopped after server.Close: %+v", stopped)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func snapshotString(t *testing.T, snapshot DeployLogs) string {
	t.Helper()
	raw, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestLogsRouteBeforeAnyFollowerAndItsFailures(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)

	empty := logsSnapshotAnswer(t, tree.server.do(t, tree.server.allowed(tree.logsPath("orders"))))
	if empty.Generation != nil || empty.Following || empty.Ended != nil || empty.FirstSeq != nil ||
		empty.LastSeq != 0 || empty.DroppedBefore != 0 || len(empty.Lines) != 0 {
		t.Errorf("before any follower the snapshot is %+v, want an empty one with no generation", empty)
	}

	outside := filepath.Join(tree.home, "outside")
	answer := tree.server.do(t, tree.server.allowed("/api/pipelines/logs?"+url.Values{"root": {outside}, "directory": {"orders"}}.Encode()))
	deployFailureOf(t, answer, DeployErrorKindNotAuthorized)
	deployFailureOf(t, tree.server.do(t, tree.server.allowed(tree.logsPath("gone"))), DeployErrorKindNotFound)
	deployFailureOf(t, tree.server.do(t, tree.server.allowed("/api/pipelines/logs")), DeployErrorKindInvalid)
	deployFailureOf(t, tree.server.do(t, tree.server.allowed("/api/pipelines/logs?root="+url.QueryEscape(tree.root)+"&directory=orders&extra=1")), DeployErrorKindInvalid)

	tree.writePipeline(t, "broken", "id: [}\n")
	deployFailureOf(t, tree.server.do(t, tree.server.allowed(tree.logsPath("broken"))), DeployErrorKindUnreadable)

	bare := startServer(t, Options{})
	if got := bare.do(t, bare.allowed(tree.logsPath("orders"))); got.Status != rejectionStatus || got.Body != rejectionBody {
		t.Errorf("a server with no deploy service answered %s, want the uniform rejection", got)
	}
}

func TestLogsChannelLinesAndEndedThroughTheServer(t *testing.T) {
	tree := newDeployTree(t)
	tree.plantOrders(t)
	tree.writeLogsLines(t, "hello from the container\n")
	tree.setLogsMode(t, "exit")

	ws := tree.server.connect(t, channelClient())
	subscribeTo(t, ws, "orders")
	deployReportAnswer(t, tree.post(t, tree.deployBody("orders"), "application/json"))

	var linesEvent, endedEvent map[string]any
	deadline := time.Now().Add(15 * time.Second)
	for linesEvent == nil || endedEvent == nil {
		if time.Now().After(deadline) {
			t.Fatalf("did not receive both log events: lines=%v ended=%v", linesEvent, endedEvent)
		}
		message, raw := receiveFrom(t, ws)
		if strings.Contains(string(raw), tree.server.Token().Secret()) {
			t.Errorf("a channel message carries the session token: %s", raw)
		}
		if message.PipelineID != "orders" {
			t.Fatalf("a channel message is for pipeline %q, want orders", message.PipelineID)
		}
		if message.Kind == "deploy" {
			continue
		}
		if message.Kind != "log" {
			t.Fatalf("a non-deploy message is kind %v", message.Kind)
		}
		switch message.Payload["event"] {
		case "lines":
			linesEvent = message.Payload
			if _, hasSeq := message.Payload["seq"]; hasSeq {
				t.Error("a lines payload carries a top-level seq")
			}
			if _, hasReason := message.Payload["reason"]; hasReason {
				t.Error("a lines payload carries a reason")
			}
		case "ended":
			endedEvent = message.Payload
			if _, hasLines := message.Payload["lines"]; hasLines {
				t.Error("an ended payload carries lines")
			}
		default:
			t.Fatalf("unexpected log payload event: %v", message.Payload)
		}
	}

	generation, _ := linesEvent["generation"].(string)
	if !regexp.MustCompile(`^log-[0-9a-f]{16}$`).MatchString(generation) {
		t.Errorf("lines generation is %v, want log- plus 16 hex", linesEvent["generation"])
	}
	if endedEvent["generation"] != generation {
		t.Errorf("ended generation is %v, want %s", endedEvent["generation"], generation)
	}
	if endedEvent["reason"] != "stopped" || endedEvent["seq"] != float64(1) {
		t.Errorf("ended payload is %v, want stopped at seq 1", endedEvent)
	}
	lines, ok := linesEvent["lines"].([]any)
	if !ok || len(lines) != 1 {
		t.Fatalf("lines payload is %v, want one line", linesEvent["lines"])
	}
	line, _ := lines[0].(map[string]any)
	if line["seq"] != float64(1) || line["stream"] != "out" || line["text"] != "hello from the container" {
		t.Errorf("lines payload line is %v, want seq 1 out with the followed text", line)
	}

	// The snapshot and the lines event are the same generation and lines.
	raw, err := tree.deploy.Logs(catalog.Location{Root: tree.root, Directory: "orders"})
	if err != nil {
		t.Fatal(err)
	}
	if raw.Generation != generation || raw.Ended != "stopped" || raw.LastSeq != 1 {
		t.Errorf("snapshot after the ended event is %+v, want generation %s stopped at 1", raw, generation)
	}
}
