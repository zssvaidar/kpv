package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/sample"
)

// The sample endpoint (#26), against a real server, a real store beside a
// scratch roots store, and a sampler over that store with short injected
// bounds. The broker-facing outcomes are the sampler's live tests
// (internal/sample); here the route's own contract is held: the checks, the
// strict body, the rejection matrix and the conversion.

type sampleTree struct {
	server *testServer
	base   string
}

func newSampleTree(t *testing.T, options sample.Options) *sampleTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	root := filepath.Join(home, "code")
	mustMkdir(t, root)
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(home, ".config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	private, err := projectfs.OpenPrivateFile(roots, "connections.json")
	if err != nil {
		t.Fatal(err)
	}
	store := connections.Open(private, pipelines, discardLogger())
	sampler := sample.New(store, nil, options)
	return &sampleTree{base: base, server: startServer(t, Options{Browser: browser, Roots: roots, Pipelines: pipelines, Connections: store, Sampler: sampler})}
}

func (tree *sampleTree) sample(t *testing.T, body string) response {
	t.Helper()
	want := tree.server.allowed("/api/connections/sample")
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {jsonType}}
	return tree.server.do(t, want)
}

func (tree *sampleTree) createConnection(t *testing.T, body string) response {
	t.Helper()
	want := tree.server.allowed("/api/connections")
	want.method = http.MethodPost
	want.body = body
	want.headers = http.Header{"Content-Type": {jsonType}}
	return tree.server.do(t, want)
}

func sampleFailureOf(t *testing.T, answer response, kind SampleErrorKind) SampleError {
	t.Helper()
	want := sampleFailures[kind]
	if answer.Status != want.status {
		t.Fatalf("want %d %s, got %s", want.status, kind, answer)
	}
	if err := connectionsSchemas(t).sampleFailure.Validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the error is not valid against the schema: %v\n%s", err, answer.Body)
	}
	var failure SampleError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != kind || failure.Message != want.message {
		t.Fatalf("want a %s error with its fixed message, got %+v", kind, failure)
	}
	if kind != SampleErrorKindInvalid && failure.Problems != nil {
		t.Fatalf("a %s error has problems", kind)
	}
	return failure
}

func TestTheSampleEndpointIsBehindTheChecks(t *testing.T) {
	t.Parallel()
	tree := newSampleTree(t, sample.Options{Deadline: 100 * time.Millisecond})
	server := tree.server
	body := `{"name":"a","topic":"events"}`
	for name, want := range map[string]request{
		"no token":       {method: http.MethodPost, path: "/api/connections/sample", origins: []string{server.URL()}, body: body, headers: http.Header{"Content-Type": {jsonType}}},
		"a wrong token":  {method: http.MethodPost, path: "/api/connections/sample", token: "wrong", origins: []string{server.URL()}, body: body, headers: http.Header{"Content-Type": {jsonType}}},
		"a bad origin":   {method: http.MethodPost, path: "/api/connections/sample", token: server.Token().Secret(), origins: []string{"https://evil.example"}, body: body, headers: http.Header{"Content-Type": {jsonType}}},
		"no origin":      {method: http.MethodPost, path: "/api/connections/sample", token: server.Token().Secret(), body: body, headers: http.Header{"Content-Type": {jsonType}}},
		"nothing at all": {method: http.MethodPost, path: "/api/connections/sample", body: body},
	} {
		if answer := server.do(t, want); answer.Status != rejectionStatus || answer.Body != rejectionBody {
			t.Errorf("%s was not rejected: %s", name, answer)
		}
	}
	// A POST with no Origin is refused even when fetch metadata vouches.
	want := server.pageFetch("/api/connections/sample")
	want.method = http.MethodPost
	want.body = body
	want.headers.Set("Content-Type", jsonType)
	if answer := server.do(t, want); answer.Status != rejectionStatus {
		t.Errorf("an origin-less POST was answered %s", answer)
	}
	recorded := httptest.NewRecorder()
	server.http.Handler.ServeHTTP(recorded, httptest.NewRequest(http.MethodPost, "http://"+server.Addr()+"/api/connections/sample", strings.NewReader(body)))
	if recorded.Code != rejectionStatus || recorded.Body.String() != rejectionBody {
		t.Errorf("the served handler answered an unauthorized POST with %d %q", recorded.Code, recorded.Body.String())
	}
}

func TestAServerWithNoSamplerRejectsTheSampleEndpointUniformly(t *testing.T) {
	t.Parallel()
	server := startServer(t, Options{})
	want := server.allowed("/api/connections/sample")
	want.method = http.MethodPost
	want.body = `{"name":"a","topic":"events"}`
	want.headers = http.Header{"Content-Type": {jsonType}}
	if answer := server.do(t, want); answer.Status != rejectionStatus || answer.Body != rejectionBody {
		t.Errorf("a server with no sampler answered %s", answer)
	}
}

// The rejection matrix: every body the strict reader or the sampler refuses,
// each with its kind's status and sentence, and the problems the sampler
// validation carries.
func TestTheSampleRejectionMatrix(t *testing.T) {
	t.Parallel()
	tree := newSampleTree(t, sample.Options{Deadline: 100 * time.Millisecond, IdleWindow: 20 * time.Millisecond})
	for name, tc := range map[string]struct {
		body    string
		kind    SampleErrorKind
		pointer string
	}{
		"not json":           {"{", SampleErrorKindInvalid, ""},
		"trailing data":      {`{"name":"a","topic":"events"} {}`, SampleErrorKindInvalid, ""},
		"array body":         {`[]`, SampleErrorKindInvalid, ""},
		"unknown field":      {`{"name":"a","topic":"events","extra":1}`, SampleErrorKindInvalid, ""},
		"wrong case field":   {`{"Name":"a","topic":"events"}`, SampleErrorKindInvalid, ""},
		"duplicate field":    {`{"name":"a","name":"b","topic":"events"}`, SampleErrorKindInvalid, ""},
		"missing topic":      {`{"name":"a"}`, SampleErrorKindInvalid, ""},
		"missing name":       {`{"topic":"events"}`, SampleErrorKindInvalid, ""},
		"name not string":    {`{"name":1,"topic":"events"}`, SampleErrorKindInvalid, ""},
		"count not number":   {`{"name":"a","topic":"events","count":"3"}`, SampleErrorKindInvalid, ""},
		"fractional count":   {`{"name":"a","topic":"events","count":1.5}`, SampleErrorKindInvalid, ""},
		"unknown connection": {`{"name":"absent","topic":"events"}`, SampleErrorKindNotFound, ""},
		"dot topic":          {`{"name":"absent","topic":"."}`, SampleErrorKindInvalid, "/topic"},
		"count over cap":     {`{"name":"absent","topic":"events","count":101}`, SampleErrorKindInvalid, "/count"},
		"zero count":         {`{"name":"absent","topic":"events","count":0}`, SampleErrorKindInvalid, "/count"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answer := tree.sample(t, tc.body)
			failure := sampleFailureOf(t, answer, tc.kind)
			if tc.pointer != "" {
				found := false
				for _, problem := range failure.Problems {
					if problem.Pointer == tc.pointer {
						found = true
					}
					if tc.pointer == "/count" && !strings.Contains(problem.Message, "100") {
						t.Errorf("the count problem %q does not name the cap 100", problem.Message)
					}
				}
				if !found {
					t.Errorf("problems = %+v, want one at %s", failure.Problems, tc.pointer)
				}
			}
		})
	}
	// A body over the cap, and one with the wrong Content-Type.
	big := `{"name":"` + strings.Repeat("a", maxSampleRequestBytes) + `","topic":"events"}`
	sampleFailureOf(t, tree.sample(t, big), SampleErrorKindInvalid)
	want := tree.server.allowed("/api/connections/sample")
	want.method = http.MethodPost
	want.body = `{"name":"a","topic":"events"}`
	want.headers = http.Header{"Content-Type": {"text/plain"}}
	sampleFailureOf(t, tree.server.do(t, want), SampleErrorKindInvalid)
}

// A credential created through the connections endpoint never reaches a
// sample answer or the log: the sampler reads the store itself, and every
// failure it returns is a kind and a fixed sentence.
func TestTheSampleEndpointLeaksNoCredential(t *testing.T) {
	t.Parallel()
	tree := newSampleTree(t, sample.Options{Deadline: 300 * time.Millisecond, IdleWindow: 20 * time.Millisecond})
	created := tree.createConnection(t, connectionBody(t, map[string]any{
		"name": "closed", "bootstrapServers": []string{"127.0.0.1:1"}, "securityProtocol": "SASL_PLAINTEXT",
		"saslMechanism": "PLAIN", "saslUsername": "svc", "saslPassword": leakPassword,
	}))
	if created.Status != http.StatusOK {
		t.Fatalf("create the connection: %s", created)
	}
	answer := tree.sample(t, `{"name":"closed","topic":"events","count":1}`)
	if answer.Status == http.StatusOK {
		t.Fatalf("sampling a closed port answered 200: %s", answer)
	}
	var failure SampleError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatalf("the answer is not a sample error: %v\n%s", err, answer)
	}
	// A refused loopback port is the connect phase's timeout kind (the
	// sampler's documented mapping); the point here is that it is a kind
	// with a fixed sentence, carrying nothing.
	sampleFailureOf(t, answer, failure.Error)
	for _, text := range []string{answer.Body, tree.server.logs.String()} {
		if strings.Contains(text, leakPassword) {
			t.Errorf("the password reached an answer or the log:\n%s", text)
		}
	}
}

// The conversion spells the sampler's messages through the generated types:
// encodings, nulls, truncation and the timestamp survive a marshal, and the
// answer validates against the sample result schema.
func TestSampleResultConversionRoundTrips(t *testing.T) {
	t.Parallel()
	key := base64.StdEncoding.EncodeToString([]byte{0xff})
	headerValue := "v"
	result := sample.Result{
		Outcome: sample.OutcomeCount,
		Messages: []sample.Message{
			{
				Key: &key, KeyEncoding: "base64",
				Value: "aGVsbG8=", ValueEncoding: "base64",
				Headers: []sample.MessageHeader{
					{Name: "h", Value: &headerValue},
					{Name: "noval"},
				},
				Timestamp: "2026-12-13T01:02:03.004Z", Partition: 2, Offset: 41,
				Truncated: true, ValueBytes: 70000,
			},
			{Value: "", Timestamp: "2026-12-13T01:02:03.004Z"},
		},
	}
	converted := sampleResultOf(result)
	body, err := json.Marshal(converted)
	if err != nil {
		t.Fatal(err)
	}
	if err := connectionsSchemas(t).sample.Validate(decodeDocument(t, body)); err != nil {
		t.Fatalf("the converted result is not valid against the schema: %v\n%s", err, body)
	}
	var decoded SampleResult
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Messages) != 2 || decoded.Messages[0].Key == nil || *decoded.Messages[0].Key != key {
		t.Fatalf("converted = %+v", decoded)
	}
	if decoded.Messages[0].Headers[1].Value != nil {
		t.Errorf("a null header value became %v", decoded.Messages[0].Headers[1].Value)
	}
	if decoded.Messages[1].Key != nil || decoded.Messages[1].Value != "" {
		t.Errorf("the second message = %+v, want a null key and an empty value", decoded.Messages[1])
	}
	if decoded.Messages[0].Timestamp.Format("2006-01-02T15:04:05.000Z") != "2026-12-13T01:02:03.004Z" {
		t.Errorf("timestamp = %v", decoded.Messages[0].Timestamp)
	}
}

func TestTheSampleEndpointWritesNoFile(t *testing.T) {
	t.Parallel()
	tree := newSampleTree(t, sample.Options{Deadline: 100 * time.Millisecond})
	before := tree.snapshot(t)
	// Both answers the route gives without a broker: notFound for an
	// unknown connection, invalid for a count over the cap.
	tree.sample(t, `{"name":"absent","topic":"events"}`)
	tree.sample(t, `{"name":"absent","topic":"events","count":101}`)
	after := tree.snapshot(t)
	// The store file the tree was built over may be created by Open; what a
	// sample must never do is add a file of its own anywhere under the
	// scratch tree, so compare the sets of paths.
	for path := range after {
		if _, existed := before[path]; !existed {
			t.Errorf("sampling wrote %s", path)
		}
	}
}

// The route end to end against the docker broker (internal/sample,
// live_test.go): a message produced after the request starts is the one
// the sample answers, at 200 with the count outcome.
func TestLiveSampleEndpointOverHTTP(t *testing.T) {
	t.Parallel()
	if os.Getenv("KPV_TEST_DOCKER") == "" || os.Getenv("KPV_TEST_KAFKA") == "" {
		t.Skip("live sample tests need KPV_TEST_DOCKER=1 and KPV_TEST_KAFKA=<host:port> set (the docker broker in internal/sample/CLAUDE.md)")
	}
	broker := os.Getenv("KPV_TEST_KAFKA")
	tree := newSampleTree(t, sample.Options{Deadline: 15 * time.Second, IdleWindow: 8 * time.Second})
	created := tree.createConnection(t, connectionBody(t, map[string]any{
		"name": "live", "bootstrapServers": []string{broker}, "securityProtocol": "PLAINTEXT",
	}))
	if created.Status != http.StatusOK {
		t.Fatalf("create the live connection: %s", created)
	}
	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatal(err)
	}
	topic := "kpv-sample-http-" + hex.EncodeToString(suffix[:])
	kafka, err := kgo.NewClient(kgo.SeedBrokers(broker))
	if err != nil {
		t.Fatal(err)
	}
	defer kafka.Close()
	createReq := kmsg.NewPtrCreateTopicsRequest()
	createReq.Topics = []kmsg.CreateTopicsRequestTopic{{Topic: topic, NumPartitions: 1, ReplicationFactor: 1}}
	createReq.TimeoutMillis = 10000
	createCtx, cancelCreate := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelCreate()
	if _, err := kafka.Request(createCtx, createReq); err != nil {
		t.Fatalf("create the topic: %v", err)
	}

	type answered struct {
		status int
		body   string
		err    error
	}
	done := make(chan answered, 1)
	go func() {
		body := strings.NewReader(`{"name":"live","topic":"` + topic + `","count":1}`)
		request, reqErr := http.NewRequestWithContext(context.Background(), http.MethodPost, tree.server.URL()+"/api/connections/sample", body)
		if reqErr != nil {
			done <- answered{err: reqErr}
			return
		}
		request.Header.Set("Authorization", "Bearer "+tree.server.Token().Secret())
		request.Header.Set("Origin", tree.server.URL())
		request.Header.Set("Content-Type", jsonType)
		response, doErr := tree.server.client.Do(request)
		if doErr != nil {
			done <- answered{err: doErr}
			return
		}
		defer func() { _ = response.Body.Close() }()
		data, readErr := io.ReadAll(response.Body)
		done <- answered{status: response.StatusCode, body: string(data), err: readErr}
	}()
	time.Sleep(time.Second)
	produceCtx, cancelProduce := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancelProduce()
	if err := kafka.ProduceSync(produceCtx, &kgo.Record{Topic: topic, Key: []byte("k"), Value: []byte("live-value")}).FirstErr(); err != nil {
		t.Fatalf("produce: %v", err)
	}
	select {
	case answer := <-done:
		if answer.err != nil {
			t.Fatal(answer.err)
		}
		if answer.status != http.StatusOK {
			t.Fatalf("the sample answered %d: %s", answer.status, answer.body)
		}
		if err := connectionsSchemas(t).sample.Validate(decodeDocument(t, []byte(answer.body))); err != nil {
			t.Fatalf("the answer is not valid against the schema: %v\n%s", err, answer.body)
		}
		var result SampleResult
		if err := json.Unmarshal([]byte(answer.body), &result); err != nil {
			t.Fatal(err)
		}
		if result.Outcome != SampleOutcomeCount || len(result.Messages) != 1 || result.Messages[0].Value != "live-value" {
			t.Errorf("result = %+v, want the one live message at the count outcome", result)
		}
	case <-time.After(25 * time.Second):
		t.Fatal("the HTTP sample did not finish")
	}
}

func (tree *sampleTree) snapshot(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	_ = filepath.WalkDir(tree.base, func(path string, _ os.DirEntry, err error) error {
		if err == nil {
			out[path] = true
		}
		return nil
	})
	return out
}
