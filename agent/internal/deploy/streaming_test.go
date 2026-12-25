// Streaming (#32, slice 2) at its real surfaces: the fake docker on PATH
// (deploy_test.go's harness), a recording Publisher, and — for the burst
// and isolation tests — a real channel hub with real socket clients
// subscribing the way the page does. None of these is parallel: the
// harness sets HOME and PATH for the whole process.

package deploy

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/zssvaidar/kpv/agent/internal/channel"
)

type recordingPublisher struct {
	mu       sync.Mutex
	events   []Event
	byPipe   []string
	statuses []publishedStatus
	// unwatched names the pipelines Subscribed answers false for; every
	// other pipeline has a subscriber. A test sets it with setSubscribed.
	unwatched map[string]bool
}

func (p *recordingPublisher) Subscribed(pipelineID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.unwatched[pipelineID]
}

// setSubscribed says whether pipelineID has a subscriber from now on.
func (p *recordingPublisher) setSubscribed(pipelineID string, subscribed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unwatched == nil {
		p.unwatched = map[string]bool{}
	}
	p.unwatched[pipelineID] = !subscribed
}

type publishedStatus struct {
	pipelineID string
	status     RuntimeStatus
}

func (p *recordingPublisher) PublishDeploy(pipelineID string, event Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, event)
	p.byPipe = append(p.byPipe, pipelineID)
}

func (p *recordingPublisher) PublishStatus(pipelineID string, status RuntimeStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.statuses = append(p.statuses, publishedStatus{pipelineID: pipelineID, status: cloneRuntime(status)})
}

func (p *recordingPublisher) statusSnapshot() []publishedStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]publishedStatus, len(p.statuses))
	copy(out, p.statuses)
	return out
}

func (p *recordingPublisher) snapshot() []Event {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Event(nil), p.events...)
}

func newStreamingTree(t *testing.T) (*deployTree, *recordingPublisher) {
	t.Helper()
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)
	return tree, publisher
}

func outputLines(events []Event) []string {
	var lines []string
	for _, event := range events {
		if event.Event == eventOutput {
			lines = append(lines, event.Lines...)
		}
	}
	return lines
}

func TestDeployStreamsStartedStepOutputFinishedInSeqOrder(t *testing.T) {
	tree, publisher := newStreamingTree(t)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	events := publisher.snapshot()
	if len(events) == 0 {
		t.Fatal("no deploy events were published")
	}
	if events[0].Event != eventStarted || events[0].Seq != 1 {
		t.Errorf("first event is %+v, want started at seq 1", events[0])
	}
	if last := events[len(events)-1]; last.Event != eventFinished {
		t.Errorf("last event is %+v, want finished", last)
	}
	for i, event := range events {
		if event.Seq != int64(i+1) {
			t.Fatalf("event %d has seq %d, want %d (monotonic from 1, no gaps): %+v", i, event.Seq, i+1, events)
		}
		if event.DeployID == "" || event.DeployID != events[0].DeployID {
			t.Errorf("event %d names deploy %q, want the run's %q", i, event.DeployID, events[0].DeployID)
		}
	}
	var steps []string
	sawUpOutput := false
	for _, event := range events {
		if event.Event == eventStep {
			steps = append(steps, fmt.Sprintf("%s:%s", event.Step, event.Status))
		}
		if event.Event == eventOutput && event.Step == StepUp {
			for _, line := range event.Lines {
				if line == "fake-up-ok" {
					sawUpOutput = true
				}
			}
		}
	}
	for _, want := range []string{
		"prerequisites:running", "prerequisites:ok",
		"environment:running", "environment:ok",
		"generate:running", "generate:ok",
		"up:running", "up:ok", "cleanup:skipped",
	} {
		found := false
		for _, got := range steps {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Errorf("step events %v do not hold %s", steps, want)
		}
	}
	if !sawUpOutput {
		t.Errorf("no up output event carried fake-up-ok: %v", outputLines(events))
	}
	finished := events[len(events)-1]
	if finished.Report == nil {
		t.Fatalf("the finished event carries no report: %+v", finished)
	}
	if got := stepOf(t, finished.Report, StepUp); got.Status != StatusOK || !strings.Contains(got.Output, "fake-up-ok") {
		t.Errorf("finished report's up step is %+v, want ok with the run's tail", got)
	}
	if got := stepOf(t, report, StepUp); got.Output != stepOf(t, finished.Report, StepUp).Output {
		t.Errorf("POST report and finished report differ on the up output:\n%q\n%q", got.Output, stepOf(t, finished.Report, StepUp).Output)
	}
	publisher.mu.Lock()
	for _, id := range publisher.byPipe {
		if id != "orders" {
			t.Errorf("an event was published for pipeline %q, want orders", id)
		}
	}
	publisher.mu.Unlock()
}

func TestDeployStreamingRedactsEverySurface(t *testing.T) {
	const canary = "canary-password-9f27d1"
	tree := saslTree(t, canary)
	tree.setMode(t, "echoenv")
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(publisher.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), canary) {
		t.Errorf("the streamed events carry the password:\n%s", encoded[:min(len(encoded), 400)])
	}
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Running || status.Report == nil {
		t.Fatalf("status after the deploy is %+v, want the finished report", status)
	}
	statusEncoded, _ := json.Marshal(status)
	if strings.Contains(string(statusEncoded), canary) {
		t.Errorf("the status answer carries the password:\n%s", statusEncoded)
	}
	if strings.Contains(tree.logs.String(), canary) {
		t.Errorf("a log line carries the password:\n%s", tree.logs.String())
	}
	if up := stepOf(t, report, StepUp); !strings.Contains(up.Output, "[redacted]") {
		t.Errorf("the up tail was not redacted: %q", up.Output)
	}
}

// streamingTestPEMs makes one CA certificate and one client
// certificate+key pair (each parseable, as the connection store
// requires), retrying until every PEM line is at least 8 bytes so a
// substring assertion on a surface cannot trip on a coincidental
// short fragment of unrelated text.
func streamingTestPEMs(t *testing.T) (caCert, clientCert, clientKey string) {
	t.Helper()
	for attempt := 0; attempt < 100; attempt++ {
		makeCert := func(serial int64) (*ecdsa.PrivateKey, string) {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			template := &x509.Certificate{
				SerialNumber: big.NewInt(serial),
				Subject:      pkix.Name{CommonName: "kpv streaming test"},
				NotBefore:    time.Now().Add(-time.Hour),
				NotAfter:     time.Now().Add(time.Hour),
			}
			der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
			if err != nil {
				t.Fatal(err)
			}
			return key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
		}
		_, caCert = makeCert(1)
		clientKeyEC, clientCert := makeCert(2)
		pkcs8, err := x509.MarshalPKCS8PrivateKey(clientKeyEC)
		if err != nil {
			t.Fatal(err)
		}
		clientKey = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
		longEnough := true
		for _, text := range []string{caCert, clientCert, clientKey} {
			for _, line := range strings.Split(text, "\n") {
				if line != "" && len(line) < 8 {
					longEnough = false
				}
			}
		}
		if longEnough {
			return caCert, clientCert, clientKey
		}
	}
	t.Fatal("no generated PEM had every line at least 8 bytes")
	return "", "", ""
}

// B1 regression: a TLS connection's PEM texts echoed line by line in
// build output (the echoenv class, decoded) must not reach any
// surface — published output events, the status tail, the final
// report's step output, or the logs — in any of their lines: header,
// body or footer. Before the fix the sink's whole-value redaction
// matched only the BEGIN line (a trailing prefix of the whole text)
// and passed every body and END line through reconstructibly.
func TestDeployStreamingRedactsMultiLinePEMLines(t *testing.T) {
	caCert, clientCert, clientKey := streamingTestPEMs(t)
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.createConnection(t, map[string]any{
		"name": "src-conn", "bootstrapServers": []string{"src-broker:9093"},
		"securityProtocol": "SASL_SSL", "saslMechanism": "SCRAM-SHA-512",
		"saslUsername": "orders-writer", "saslPassword": "canary-password-9f27d1",
		"tlsCaCertificate": caCert, "tlsClientCertificate": clientCert, "tlsClientKey": clientKey,
	})
	tree.createConnection(t, map[string]any{"name": "dst-conn", "bootstrapServers": []string{"dst-broker:9092"}, "securityProtocol": "PLAINTEXT"})
	tree.writePipeline(t, "src-conn", "dst-conn")
	tree.setMode(t, "echopem")
	planted := caCert + clientCert + clientKey
	if err := os.WriteFile(filepath.Join(tree.home, "pem-canary"), []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	events := publisher.snapshot()
	published := outputLines(events)
	sawOK := false
	for _, line := range published {
		if line == "fake-up-ok" {
			sawOK = true
		}
	}
	if !sawOK {
		t.Fatalf("the fake up never ran its course: %v", published)
	}
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	eventsEncoded, _ := json.Marshal(events)
	statusEncoded, _ := json.Marshal(status)
	reportEncoded, _ := json.Marshal(report)
	surfaces := map[string]string{
		"output events": string(eventsEncoded),
		"status":        string(statusEncoded),
		"report":        string(reportEncoded),
		"up output":     stepOf(t, report, StepUp).Output,
		"logs":          tree.logs.String(),
	}
	leaked := 0
	for _, pemText := range []string{caCert, clientCert, clientKey} {
		for _, line := range strings.Split(pemText, "\n") {
			if line == "" {
				continue
			}
			for _, got := range published {
				if got == line {
					leaked++
					break
				}
			}
			for name, surface := range surfaces {
				if strings.Contains(surface, line) {
					leaked++
					if leaked <= 3 {
						t.Errorf("the %s surface carries a PEM line (%d bytes)", name, len(line))
					}
				}
			}
		}
	}
	if leaked > 0 {
		t.Errorf("%d PEM line/surface leaks in all (see the first above)", leaked)
	}
	if up := stepOf(t, report, StepUp); !strings.Contains(up.Output, "[redacted]") {
		t.Errorf("the up tail was not redacted: %q", up.Output[:min(len(up.Output), 200)])
	}
	for _, tailLine := range status.Tail {
		for _, pemText := range []string{caCert, clientCert, clientKey} {
			for _, pemLine := range strings.Split(pemText, "\n") {
				if pemLine != "" && tailLine == pemLine {
					t.Errorf("a status tail line is a PEM line (%d bytes)", len(pemLine))
				}
			}
		}
	}
}

// The status pairing holds from the moment the flight is claimed:
// during the brief pre-report window (after acquire, before the
// first step event) the status already answers running with the
// prerequisites step, so a step is present exactly while running.
func TestDeployStatusNamesPrerequisitesInThePreReportWindow(t *testing.T) {
	tree, _ := newStreamingTree(t)
	_, state, err := tree.deploy.acquire(context.Background(), tree.location(), StepPrerequisites)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.deploy.release(tree.location(), state)
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || status.Step != StepPrerequisites {
		t.Errorf("status in the pre-report window is %+v, want running at prerequisites", status)
	}
}

func TestDeployBurstIsCoalescedAndBounded(t *testing.T) {
	tree, publisher := newStreamingTree(t)
	tree.setMode(t, "burst")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	events := publisher.snapshot()
	outputEvents := 0
	for _, event := range events {
		if event.Event == eventOutput {
			outputEvents++
		}
	}
	lines := outputLines(events)
	if len(lines) < 500 {
		t.Fatalf("only %d of the burst's 500 lines were published", len(lines))
	}
	if outputEvents > 100 {
		t.Errorf("%d lines became %d output events, want coalescing near one per %d lines", len(lines), outputEvents, coalesceLineCap)
	}
	up := stepOf(t, report, StepUp)
	// The tail's 200 lines are its last 200 written: 199 burst lines and
	// the run's final fake-up-ok.
	if lines := strings.Count(strings.TrimSuffix(up.Output, "\n"), "\n") + 1; lines != tailBound {
		t.Errorf("the report tail holds %d lines, want the bound %d", lines, tailBound)
	}
	if count := strings.Count(up.Output, "burst-"); count != tailBound-1 {
		t.Errorf("the report tail holds %d burst lines, want %d (plus fake-up-ok)", count, tailBound-1)
	}
	if !strings.Contains(up.Output, "burst-499") || !strings.Contains(up.Output, "fake-up-ok") {
		t.Errorf("the tail does not end at the run's end: tail end %q", up.Output[max(0, len(up.Output)-60):])
	}
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Tail) != tailBound {
		t.Errorf("the status tail holds %d lines, want the same bound %d", len(status.Tail), tailBound)
	}
}

func TestDeployLongLineTruncatedAfterRedaction(t *testing.T) {
	const canary = "s3cr3t-canary-longline1"
	tree := saslTree(t, canary)
	tree.setMode(t, "longline")
	tree.writeStraddleCanary(t, canary)
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range outputLines(publisher.snapshot()) {
		if strings.Contains(line, canary) {
			t.Errorf("a published line carries the credential: %q…", line[:min(len(line), 40)])
		}
		if len(line) > maxLineBytes+len(truncationMarker) {
			t.Errorf("a published line is %d bytes, want at most %d", len(line), maxLineBytes+len(truncationMarker))
		}
	}
	sawTruncated := false
	for _, line := range outputLines(publisher.snapshot()) {
		if strings.HasSuffix(line, truncationMarker) {
			sawTruncated = true
			if strings.Contains(line, canary) {
				t.Errorf("the truncated line still carries the credential")
			}
		}
	}
	if !sawTruncated {
		t.Errorf("no line was marked truncated: %v", outputLines(publisher.snapshot()))
	}
	encoded, _ := json.Marshal(report)
	if strings.Contains(string(encoded), canary) {
		t.Errorf("the report carries the credential")
	}
}

// hubPublisher adapts a real hub to deploy's Publisher seam the way
// httpapi does (its own adapter is exercised by httpapi's route tests):
// the envelope's payload is the event as JSON.
func hubPublisher(hub *channel.Hub) Publisher {
	return hubAdapter{hub: hub}
}

type hubAdapter struct{ hub *channel.Hub }

func (a hubAdapter) Subscribed(pipelineID string) bool {
	return a.hub.Subscribed(channel.PipelineID(pipelineID))
}

func (a hubAdapter) PublishStatus(pipelineID string, status RuntimeStatus) {
	payload := channel.ChannelPayload{
		"state":     string(status.State),
		"derivedAt": status.DerivedAt.UTC().Format(time.RFC3339),
	}
	if status.Reason != "" {
		payload["reason"] = string(status.Reason)
	}
	if status.ExitCode != nil {
		payload["exitCode"] = *status.ExitCode
	}
	a.hub.Publish(channel.ChannelMessage{
		Kind:       channel.ChannelMessageKindStatus,
		PipelineID: channel.PipelineID(pipelineID), Payload: payload,
	})
}

func (a hubAdapter) PublishDeploy(pipelineID string, event Event) {
	payload := channel.ChannelPayload{
		"event": event.Event, "deployId": event.DeployID, "seq": event.Seq,
	}
	if event.Step != "" {
		payload["step"] = string(event.Step)
	}
	if event.Status != "" {
		payload["status"] = event.Status
	}
	if event.Stream != "" {
		payload["stream"] = event.Stream
	}
	if len(event.Lines) > 0 {
		payload["lines"] = event.Lines
	}
	if event.Report != nil {
		steps := make([]map[string]any, 0, len(event.Report.Steps))
		for _, step := range event.Report.Steps {
			row := map[string]any{"step": string(step.Step), "status": string(step.Status)}
			if step.Output != "" {
				row["output"] = step.Output
			}
			steps = append(steps, row)
		}
		payload["report"] = map[string]any{"steps": steps}
	}
	a.hub.Publish(channel.ChannelMessage{
		Kind:       channel.ChannelMessageKindDeploy,
		PipelineID: channel.PipelineID(pipelineID), Payload: payload,
	})
}

func TestDeployBurstOverRealHubDoesNotDisconnectReadingClient(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.setMode(t, "burst")
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")

	hub := channel.New(channel.Options{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = hub.Serve(w, r)
	}))
	t.Cleanup(func() { hub.Close(); server.Close() })
	tree.deploy.SetPublisher(hubPublisher(hub))
	url := "ws" + strings.TrimPrefix(server.URL, "http")

	dial := func(pipeline string) *websocket.Conn {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		ws, _, err := websocket.Dial(ctx, url, nil)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() })
		cmd, _ := json.Marshal(map[string]any{"command": "subscribe", "pipelineId": pipeline})
		wctx, wcancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer wcancel()
		if err := ws.Write(wctx, websocket.MessageText, cmd); err != nil {
			t.Fatalf("subscribe: %v", err)
		}
		// Drain the acknowledgement.
		rctx, rcancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer rcancel()
		if _, _, err := ws.Read(rctx); err != nil {
			t.Fatalf("read ack: %v", err)
		}
		return ws
	}
	subscribed := dial("orders")
	other := dial("billingx")

	done := make(chan struct{})
	go func() {
		defer close(done)
		var lastSeq int64
		sawFinished := false
		outputLinesSeen := 0
		for !sawFinished {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			_, raw, err := subscribed.Read(ctx)
			cancel()
			if err != nil {
				t.Errorf("the subscribed client lost its connection mid-burst: %v", err)
				return
			}
			var message channel.ChannelMessage
			if err := json.Unmarshal(raw, &message); err != nil {
				t.Errorf("frame is not an envelope: %v", err)
				return
			}
			if message.Kind != channel.ChannelMessageKindDeploy {
				continue
			}
			seq64, _ := message.Payload["seq"].(float64)
			if int64(seq64) <= lastSeq {
				t.Errorf("seq went %d -> %d, want strictly increasing", lastSeq, int64(seq64))
			}
			lastSeq = int64(seq64)
			if lines, ok := message.Payload["lines"].([]any); ok {
				outputLinesSeen += len(lines)
			}
			if message.Payload["event"] == "finished" {
				sawFinished = true
			}
		}
		if outputLinesSeen < 500 {
			t.Errorf("the socket client saw %d burst lines, want all 500 coalesced", outputLinesSeen)
		}
	}()

	if _, err := tree.deploy.Deploy(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(40 * time.Second):
		t.Fatal("the socket client never saw the finished event")
	}
	// The client subscribed to another pipeline receives none of it.
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, raw, err := other.Read(ctx); err == nil {
		t.Errorf("a client subscribed elsewhere received %q", raw)
	}
}

func TestDeployBusyAndCancelWithStatusReconcile(t *testing.T) {
	tree := newDeployTree(t, fakeDockerfile)
	tree.fakeDockerOnPath(t)
	tree.setMode(t, "sleep")
	tree.plaintextConnections(t)
	tree.writePipeline(t, "src-conn", "dst-conn")
	publisher := &recordingPublisher{}
	tree.deploy.SetPublisher(publisher)

	done := make(chan error, 1)
	go func() {
		_, err := tree.deploy.Deploy(context.Background(), tree.location())
		done <- err
	}()
	deadline := time.Now().Add(15 * time.Second)
	for !strings.Contains(tree.dockerCalls(t), " up -d --build") {
		if time.Now().After(deadline) {
			t.Fatalf("the up never started; calls:\n%s", tree.dockerCalls(t))
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Single flight: a second deploy answers busy and touches nothing.
	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if report != nil || KindOf(err) != KindBusy {
		t.Fatalf("second deploy answered (%v, %v), want (nil, busy)", report, err)
	}

	// A late subscriber reconciles from the status query.
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if !status.Running || status.DeployID == "" || status.Step != StepUp {
		t.Fatalf("status during the run is %+v, want running at up with its id", status)
	}

	// Cancel: the route's own effect is the finished event that
	// follows, with cleanup down run fresh.
	if _, err := tree.deploy.Cancel(context.Background(), tree.location()); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the cancelled deploy answered an error, want its report: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the cancelled deploy never finished")
	}
	events := publisher.snapshot()
	last := events[len(events)-1]
	if last.Event != eventFinished || last.Report == nil {
		t.Fatalf("last event is %+v, want finished with the cancelled report", last)
	}
	if up := stepOf(t, last.Report, StepUp); up.Status != StatusFailed {
		t.Errorf("cancelled up is %s, want failed", up.Status)
	}
	if last.Report.Problem == nil || last.Report.Problem.ProcessKind != "canceled" {
		t.Errorf("problem is %+v, want upFailed/canceled", last.Report.Problem)
	}
	if got := stepOf(t, last.Report, StepCleanup); got.Status != StatusOK {
		t.Errorf("cleanup is %s, want ok (the down ran after the cancel)", got.Status)
	}
	if !strings.Contains(tree.dockerCalls(t), " down") {
		t.Errorf("no cleanup down recorded:\n%s", tree.dockerCalls(t))
	}

	// After: status carries the finished report; a cancel with nothing
	// running is notFound and does nothing.
	status, err = tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Running || status.Report == nil {
		t.Fatalf("status after cancel is %+v, want the finished report", status)
	}
	if _, err := tree.deploy.Cancel(context.Background(), tree.location()); KindOf(err) != KindNotFound {
		t.Errorf("cancel with nothing running is %v, want notFound", err)
	}
}

func TestDeployStatusBeforeAnyDeploy(t *testing.T) {
	tree, _ := newStreamingTree(t)
	status, err := tree.deploy.Status(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if status.Running || status.Report != nil || status.DeployID != "" || len(status.Tail) != 0 {
		t.Errorf("status before any deploy is %+v, want idle with an empty tail", status)
	}
	if status.Tail == nil {
		t.Error("the tail is nil, want an empty (non-null) tail for the wire")
	}
	if _, err := tree.deploy.Status(context.Background(), tree.location()); err != nil {
		t.Fatal(err)
	}
	// A cancel with nothing running, before any deploy either.
	if _, err := tree.deploy.Cancel(context.Background(), tree.location()); KindOf(err) != KindNotFound {
		t.Errorf("cancel before any deploy is %v, want notFound", err)
	}
}
