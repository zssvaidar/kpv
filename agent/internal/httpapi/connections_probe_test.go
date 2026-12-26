// POST /api/connections/probe (#25): the strict body, the route-level error
// vocabulary, and the generated result shape. The engine itself is
// internal/probe's tests; this file answers with a fake Prober so no Docker
// daemon or connection store is involved.

package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/probe"
)

type fakeProber struct {
	result probe.Result
	err    error
	calls  []struct{ name, topic string }
	// onProbe, when set, runs as the engine is called.
	onProbe func()
}

func (f *fakeProber) Probe(_ context.Context, name, topic string) (probe.Result, error) {
	f.calls = append(f.calls, struct{ name, topic string }{name, topic})
	if f.onProbe != nil {
		f.onProbe()
	}
	return f.result, f.err
}

func probeServer(t *testing.T, prober Prober) *testServer {
	t.Helper()
	return startServer(t, Options{Probe: prober})
}

func postProbe(t *testing.T, server *testServer, body string) response {
	t.Helper()
	want := server.allowed(connectionsProbePattern[strings.IndexByte(connectionsProbePattern, ' ')+1:])
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {jsonType}}
	return server.do(t, want)
}

func TestAProbeAnswersTheGeneratedResult(t *testing.T) {
	prober := &fakeProber{result: probe.Result{
		Reachable: true, Authenticated: true, Topic: probe.TopicPresent,
		CheckedWith: probe.CheckedWith,
	}}
	server := probeServer(t, prober)
	answer := postProbe(t, server, `{"name":"orders-kafka","topic":"orders.created"}`)
	if answer.Status != http.StatusOK {
		t.Fatalf("want 200, got %s", answer)
	}
	if err := connectionsSchemas(t).probeResult.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("not a probe result: %v\n%s", err, answer.Body)
	}
	var result ProbeResult
	if err := json.Unmarshal([]byte(answer.Body), &result); err != nil {
		t.Fatal(err)
	}
	if !result.Reachable || !result.Authenticated || result.Topic == nil || *result.Topic != ProbeTopicStatePresent {
		t.Fatalf("result = %+v", result)
	}
	if len(prober.calls) != 1 || prober.calls[0].name != "orders-kafka" || prober.calls[0].topic != "orders.created" {
		t.Fatalf("calls = %+v", prober.calls)
	}
}

func TestAProbeResultCanCarryEveryFailureKind(t *testing.T) {
	for _, kind := range []probe.FailureKind{
		probe.FailureDNS, probe.FailureTimeout, probe.FailureTLS, probe.FailureAuth,
		probe.FailureAdvertisedListener, probe.FailureTopicMissing, probe.FailureConnectionValues,
	} {
		t.Run(string(kind), func(t *testing.T) {
			prober := &fakeProber{result: probe.Result{
				Reachable:   kind == probe.FailureAuth || kind == probe.FailureAdvertisedListener || kind == probe.FailureTLS || kind == probe.FailureTopicMissing,
				Failure:     &probe.Failure{Kind: kind, Message: "a fixed sentence"},
				CheckedWith: probe.CheckedWith,
			}}
			answer := postProbe(t, probeServer(t, prober), `{"name":"orders-kafka"}`)
			if answer.Status != http.StatusOK {
				t.Fatalf("want 200, got %s", answer)
			}
			var result ProbeResult
			if err := json.Unmarshal([]byte(answer.Body), &result); err != nil {
				t.Fatal(err)
			}
			if result.Failure == nil || string(result.Failure.Kind) != string(kind) {
				t.Fatalf("failure = %+v", result.Failure)
			}
		})
	}
}

func TestAProbeResultCarriesTheAdvertisedAddressesAndTheHostReach(t *testing.T) {
	reached := false
	for _, test := range []struct {
		name   string
		result probe.Result
		want   string
	}{
		{"advertised", probe.Result{
			Reachable:   true,
			Failure:     &probe.Failure{Kind: probe.FailureAdvertisedListener, Message: "a fixed sentence"},
			CheckedWith: probe.CheckedWith,
			Advertised:  []string{"localhost:9092", "[fd00::5]:9093"},
		}, `"advertised":["localhost:9092","[fd00::5]:9093"]`},
		{"reachableFromHost", probe.Result{
			Failure:           &probe.Failure{Kind: probe.FailureTimeout, Message: "a fixed sentence"},
			CheckedWith:       probe.CheckedWith,
			ReachableFromHost: &reached,
		}, `"reachableFromHost":false`},
	} {
		t.Run(test.name, func(t *testing.T) {
			answer := postProbe(t, probeServer(t, &fakeProber{result: test.result}), `{"name":"orders-kafka"}`)
			if answer.Status != http.StatusOK {
				t.Fatalf("want 200, got %s", answer)
			}
			if err := connectionsSchemas(t).probeResult.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
				t.Fatalf("not a probe result: %v\n%s", err, answer.Body)
			}
			if !strings.Contains(answer.Body, test.want) {
				t.Fatalf("the answer %s does not hold %s", answer.Body, test.want)
			}
		})
	}
	t.Run("absent when nil", func(t *testing.T) {
		answer := postProbe(t, probeServer(t, &fakeProber{result: probe.Result{
			Failure:     &probe.Failure{Kind: probe.FailureAdvertisedListener, Message: "a fixed sentence"},
			CheckedWith: probe.CheckedWith,
		}}), `{"name":"orders-kafka"}`)
		if answer.Status != http.StatusOK || strings.Contains(answer.Body, `"advertised"`) || strings.Contains(answer.Body, `"reachableFromHost"`) {
			t.Fatalf("got %s", answer)
		}
	})
}

func TestAProbeOfAnUnknownConnectionIsNotFound(t *testing.T) {
	prober := &fakeProber{err: &probe.Error{Kind: probe.KindNotFound}}
	answer := postProbe(t, probeServer(t, prober), `{"name":"orders-kafka"}`)
	if answer.Status != http.StatusNotFound {
		t.Fatalf("want 404, got %s", answer)
	}
	var failure ConnectionsError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != ConnectionsErrorKindNotFound || failure.Message != probeFailures[ConnectionsErrorKindNotFound].message {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestAProbeWithoutPrerequisitesSaysWhich(t *testing.T) {
	prober := &fakeProber{err: &probe.Error{
		Kind: probe.KindPrerequisites, Sentences: []string{"Docker is not installed."},
	}}
	answer := postProbe(t, probeServer(t, prober), `{"name":"orders-kafka"}`)
	if answer.Status != http.StatusServiceUnavailable {
		t.Fatalf("want 503, got %s", answer)
	}
	if err := connectionsSchemas(t).failure.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("not a connections error: %v\n%s", err, answer.Body)
	}
	var failure ConnectionsError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != ConnectionsErrorKindPrerequisites || len(failure.Sentences) != 1 ||
		failure.Sentences[0] != "Docker is not installed." {
		t.Fatalf("failure = %+v", failure)
	}
}

func TestAProbeBodyIsStrict(t *testing.T) {
	for _, test := range []struct{ name, body string }{
		{"no name", `{}`},
		{"no body", ``},
		{"name is not a string", `{"name":3}`},
		{"topic is not a string", `{"name":"a","topic":3}`},
		{"unknown field", `{"name":"a","topic":"t","confirm":true}`},
		{"duplicate field", `{"name":"a","name":"b"}`},
		{"bad name", `{"name":"-a"}`},
		{"bad topic", `{"name":"a","topic":"a/b"}`},
		{"trailing value", `{"name":"a"} {}`},
		{"not an object", `[]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			prober := &fakeProber{result: probe.Result{CheckedWith: probe.CheckedWith}}
			answer := postProbe(t, probeServer(t, prober), test.body)
			if answer.Status != http.StatusBadRequest {
				t.Fatalf("want 400, got %s", answer)
			}
			var failure ConnectionsError
			if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
				t.Fatal(err)
			}
			if failure.Error != ConnectionsErrorKindInvalid {
				t.Fatalf("failure = %+v", failure)
			}
			if len(prober.calls) != 0 {
				t.Fatalf("a refused body reached the engine: %+v", prober.calls)
			}
		})
	}
}

func TestAProbeBodyHasAContentTypeAndASizeCap(t *testing.T) {
	prober := &fakeProber{result: probe.Result{CheckedWith: probe.CheckedWith}}
	server := probeServer(t, prober)
	want := server.allowed(connectionsProbePattern[strings.IndexByte(connectionsProbePattern, ' ')+1:])
	want.method = http.MethodPost
	want.body = `{"name":"a"}`
	if answer := server.do(t, want); answer.Status != http.StatusBadRequest {
		t.Fatalf("a body with no content type got %s", answer)
	}
	huge := `{"name":"a","topic":"` + strings.Repeat("x", maxProbeRequestBytes) + `"}`
	if answer := postProbe(t, server, huge); answer.Status != http.StatusBadRequest {
		t.Fatalf("a huge body got %s", answer)
	}
	if len(prober.calls) != 0 {
		t.Fatalf("a refused body reached the engine: %+v", prober.calls)
	}
}

// deadlineRecorder is the writer the probe route's write deadline is set
// on: a recorder cannot take one, so this wrapper records the deadline the
// route asks http.ResponseController for.
type deadlineRecorder struct {
	http.ResponseWriter
	deadline time.Time
	set      bool
}

func (w *deadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadline, w.set = deadline, true
	return nil
}

func (w *deadlineRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// A first check may wait for another check's image build and then build
// itself, 5 minutes each, so the route extends the write deadline past both
// before the engine runs; an invalid body is refused first and sets none.
func TestTheProbeRouteExtendsTheWriteDeadlinePastTheServers(t *testing.T) {
	prober := &fakeProber{result: probe.Result{Reachable: true, Authenticated: true, CheckedWith: probe.CheckedWith}}
	handler := (&guard{prober: prober}).connectionsProbeRoute()

	before := time.Now()
	recorder := httptest.NewRecorder()
	writer := &deadlineRecorder{ResponseWriter: recorder}
	setWhenCalled := false
	prober.onProbe = func() { setWhenCalled = writer.set }
	request := httptest.NewRequest(http.MethodPost, "/api/connections/probe", strings.NewReader(`{"name":"orders-kafka"}`))
	request.Header.Set("Content-Type", jsonType)
	handler(writer, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", recorder.Code, recorder.Body)
	}
	if !setWhenCalled {
		t.Fatal("the write deadline was not set when the engine was called")
	}
	if until := writer.deadline.Sub(before); until <= 12*time.Minute {
		t.Fatalf("write deadline is %s away, want more than the 12 minutes a check may take", until)
	}

	recorder = httptest.NewRecorder()
	writer = &deadlineRecorder{ResponseWriter: recorder}
	request = httptest.NewRequest(http.MethodPost, "/api/connections/probe", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", jsonType)
	handler(writer, request)
	if recorder.Code != http.StatusBadRequest || writer.set || len(prober.calls) != 1 {
		t.Fatalf("an invalid body got %d with a deadline set %v", recorder.Code, writer.set)
	}
}

func TestTheProbeRouteRejectsUniformlyWithoutAnEngine(t *testing.T) {
	server := startServer(t, Options{})
	answer := postProbe(t, server, `{"name":"orders-kafka"}`)
	if answer.Status != http.StatusNotFound {
		t.Fatalf("a server with no probe engine answered %s", answer)
	}
}
