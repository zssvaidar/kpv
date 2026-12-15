package sample

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

type stubGetter map[string]connections.Connection

func (g stubGetter) Get(name string) (connections.Connection, bool) {
	connection, ok := g[name]
	return connection, ok
}

// fakeClient delivers its batches in order and then blocks, as a broker
// with nothing new does, until the poll's context ends it.
type fakeClient struct {
	partitionsResult []int32
	partitionsErr    error
	batches          [][]Record
	pollErr          error

	mu      sync.Mutex
	next    int
	started []int32
	entered chan struct{}
	once    sync.Once
}

func (f *fakeClient) partitions(context.Context, string) ([]int32, error) {
	return f.partitionsResult, f.partitionsErr
}

func (f *fakeClient) start(_ string, partitions []int32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append([]int32{}, partitions...)
}

func (f *fakeClient) poll(ctx context.Context) ([]Record, error) {
	if f.entered != nil {
		f.once.Do(func() { close(f.entered) })
	}
	f.mu.Lock()
	if f.pollErr != nil {
		f.mu.Unlock()
		return nil, f.pollErr
	}
	if f.next < len(f.batches) {
		batch := f.batches[f.next]
		f.next++
		f.mu.Unlock()
		return batch, nil
	}
	f.mu.Unlock()
	<-ctx.Done()
	return nil, ctx.Err()
}

func (f *fakeClient) close() {}

func intPointer(n int) *int { return &n }

func plaintextConnection(name string) connections.Connection {
	return connections.Connection{
		Name: name, BootstrapServers: []string{"127.0.0.1:9092"}, SecurityProtocol: "PLAINTEXT",
	}
}

func newTestSampler(t *testing.T, fake *fakeClient, options Options) *Sampler {
	t.Helper()
	sampler := New(stubGetter{"c": plaintextConnection("c")}, nil, options)
	sampler.factory = func(connections.Connection) (client, error) { return fake, nil }
	return sampler
}

func refuseKind(t *testing.T, err error, want ErrorKind) {
	t.Helper()
	if err == nil {
		t.Fatalf("want a %s refusal, got no error", want)
	}
	var refused *Error
	if !errors.As(err, &refused) {
		t.Fatalf("want a *sample.Error, got %T %v", err, err)
	}
	if refused.Kind != want {
		t.Fatalf("want %s, got %s (%v)", want, refused.Kind, refused)
	}
}

// recordedFailure is a verbatim text a Kafka client reported, held as data
// for the classification tests; it is not an error this package makes.
func recordedFailure(text string) error { return errors.New(text) }

func TestSampleValidatesBeforeAnyClientRuns(t *testing.T) {
	t.Parallel()
	fake := &fakeClient{partitionsResult: []int32{0}}
	sampler := newTestSampler(t, fake, Options{MaxCount: 7})
	cases := map[string]struct {
		request Request
		pointer string
	}{
		"empty name":     {Request{Name: "", Topic: "events"}, "/name"},
		"nul in name":    {Request{Name: "a\x00b", Topic: "events"}, "/name"},
		"slashed name":   {Request{Name: "a/b", Topic: "events"}, "/name"},
		"dot topic":      {Request{Name: "c", Topic: "."}, "/topic"},
		"dotdot topic":   {Request{Name: "c", Topic: ".."}, "/topic"},
		"slashed topic":  {Request{Name: "c", Topic: "a/b"}, "/topic"},
		"long topic":     {Request{Name: "c", Topic: strings.Repeat("a", 250)}, "/topic"},
		"zero count":     {Request{Name: "c", Topic: "events", Count: intPointer(0)}, "/count"},
		"count over cap": {Request{Name: "c", Topic: "events", Count: intPointer(8)}, "/count"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := sampler.Sample(context.Background(), tc.request)
			refuseKind(t, err, KindInvalid)
			var refused *Error
			if !errors.As(err, &refused) {
				t.Fatalf("want a *sample.Error, got %T", err)
			}
			found := false
			for _, problem := range refused.Problems {
				if problem.Pointer == tc.pointer {
					found = true
				}
			}
			if !found {
				t.Errorf("problems = %+v, want one at %s", refused.Problems, tc.pointer)
			}
			if tc.pointer == "/count" && !strings.Contains(refused.Problems[0].Message, "7") {
				t.Errorf("the count problem %q does not name the cap", refused.Problems[0].Message)
			}
		})
	}
	if fake.started != nil {
		t.Errorf("a refused sample started consuming on %v", fake.started)
	}
}

func TestSampleUnknownConnectionIsNotFound(t *testing.T) {
	t.Parallel()
	sampler := newTestSampler(t, &fakeClient{partitionsResult: []int32{0}}, Options{})
	_, err := sampler.Sample(context.Background(), Request{Name: "absent", Topic: "events"})
	refuseKind(t, err, KindNotFound)
}

func TestSampleMissingTopicIsDistinctFromAuth(t *testing.T) {
	t.Parallel()
	for name, fake := range map[string]*fakeClient{
		"error":     {partitionsErr: errTopicMissing},
		"empty":     {partitionsResult: nil},
		"kerr text": {partitionsErr: recordedFailure("UNKNOWN_TOPIC_OR_PARTITION: This server does not host this topic-partition.")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sampler := newTestSampler(t, fake, Options{})
			_, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "gone"})
			refuseKind(t, err, KindTopicMissing)
		})
	}
}

func recordBatch(values ...string) []Record {
	records := make([]Record, 0, len(values))
	for i, value := range values {
		records = append(records, Record{Value: []byte(value), Partition: 0, Offset: int64(i)})
	}
	return records
}

func TestSampleCountOutcome(t *testing.T) {
	t.Parallel()
	fake := &fakeClient{partitionsResult: []int32{0}, batches: [][]Record{recordBatch("a", "b"), recordBatch("c", "d")}}
	sampler := newTestSampler(t, fake, Options{Deadline: time.Second, IdleWindow: time.Second})
	got, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "events", Count: intPointer(3)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != OutcomeCount || len(got.Messages) != 3 {
		t.Fatalf("got %+v, want the count outcome with 3 messages", got)
	}
	if got.Messages[2].Value != "c" {
		t.Errorf("third message = %q, want c", got.Messages[2].Value)
	}
}

func TestSampleDefaultCountAppliesWhenAbsent(t *testing.T) {
	t.Parallel()
	fake := &fakeClient{partitionsResult: []int32{0}, batches: [][]Record{recordBatch("a", "b")}}
	sampler := newTestSampler(t, fake, Options{DefaultCount: 2, Deadline: time.Second, IdleWindow: time.Second})
	got, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "events"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != OutcomeCount || len(got.Messages) != 2 {
		t.Fatalf("got %+v, want the default count outcome with 2 messages", got)
	}
}

func TestSampleIdleOutcomeEmptyAndPartial(t *testing.T) {
	t.Parallel()
	empty := newTestSampler(t, &fakeClient{partitionsResult: []int32{0}}, Options{Deadline: time.Second, IdleWindow: 40 * time.Millisecond})
	got, err := empty.Sample(context.Background(), Request{Name: "c", Topic: "events", Count: intPointer(5)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != OutcomeIdle || len(got.Messages) != 0 {
		t.Errorf("empty topic got %+v, want idle with no messages", got)
	}

	partial := newTestSampler(t, &fakeClient{partitionsResult: []int32{0}, batches: [][]Record{recordBatch("a")}}, Options{Deadline: time.Second, IdleWindow: 40 * time.Millisecond})
	got, err = partial.Sample(context.Background(), Request{Name: "c", Topic: "events", Count: intPointer(5)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != OutcomeIdle || len(got.Messages) != 1 {
		t.Errorf("partial got %+v, want idle with the one message", got)
	}
}

func TestSampleTimeoutOutcomeReturnsCollectedSoFar(t *testing.T) {
	t.Parallel()
	fake := &fakeClient{partitionsResult: []int32{0}, batches: [][]Record{recordBatch("a", "b")}}
	sampler := newTestSampler(t, fake, Options{Deadline: 60 * time.Millisecond, IdleWindow: time.Second})
	got, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "events", Count: intPointer(9)})
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != OutcomeTimeout || len(got.Messages) != 2 {
		t.Errorf("got %+v, want timeout with the 2 collected messages", got)
	}
}

func TestSampleStreamFailureIsClassifiedNotPartial(t *testing.T) {
	t.Parallel()
	fake := &fakeClient{partitionsResult: []int32{0}, pollErr: recordedFailure("SASL Authentication failed.")}
	sampler := newTestSampler(t, fake, Options{Deadline: time.Second, IdleWindow: time.Second})
	_, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "events"})
	refuseKind(t, err, KindAuth)
}

func TestSampleTruncatesWithInjectedCap(t *testing.T) {
	t.Parallel()
	fake := &fakeClient{partitionsResult: []int32{0}, batches: [][]Record{recordBatch("12345678")}}
	sampler := newTestSampler(t, fake, Options{MaxPayloadBytes: 4, Deadline: time.Second, IdleWindow: time.Second})
	got, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "events", Count: intPointer(1)})
	if err != nil {
		t.Fatal(err)
	}
	message := got.Messages[0]
	if message.Value != "1234" || !message.Truncated || message.ValueBytes != 8 {
		t.Errorf("message = %+v, want the truncated spelling", message)
	}
}

func TestSampleExcessIsBusy(t *testing.T) {
	t.Parallel()
	fake := &fakeClient{partitionsResult: []int32{0}, entered: make(chan struct{})}
	sampler := newTestSampler(t, fake, Options{MaxConcurrent: 1, Deadline: 500 * time.Millisecond, IdleWindow: 500 * time.Millisecond})
	done := make(chan error, 1)
	go func() {
		_, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "events", Count: intPointer(1)})
		done <- err
	}()
	<-fake.entered
	_, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "events", Count: intPointer(1)})
	refuseKind(t, err, KindBusy)
	if first := <-done; first != nil {
		t.Errorf("the running sample ended with %v, want its ordinary outcome", first)
	}
}

func TestSampleNeverLeaksACredentialToErrorsOrLogs(t *testing.T) {
	t.Parallel()
	const canary = "sample-canary-password-42"
	logs := &bytes.Buffer{}
	connection := connections.Connection{
		Name: "c", BootstrapServers: []string{"127.0.0.1:9092"}, SecurityProtocol: "SASL_PLAINTEXT",
		SASLMechanism: "PLAIN", SASLUsername: "svc",
		SASLPassword: passwordSecret(canary),
	}
	sampler := New(stubGetter{"c": connection}, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})), Options{})
	sampler.factory = func(connections.Connection) (client, error) {
		return &fakeClient{partitionsErr: errTopicMissing}, nil
	}
	_, err := sampler.Sample(context.Background(), Request{Name: "c", Topic: "gone"})
	refuseKind(t, err, KindTopicMissing)
	if err != nil && strings.Contains(err.Error(), canary) {
		t.Errorf("the error carries the password: %v", err)
	}
	if strings.Contains(logs.String(), canary) {
		t.Errorf("the log carries the password: %s", logs.String())
	}
}

func passwordSecret(value string) *secrets.Secret {
	secret := secrets.NewSecret(value)
	return &secret
}
