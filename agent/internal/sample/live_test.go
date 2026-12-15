// Live broker tests (#26): produce-then-sample against the docker broker
// harness in sample/CLAUDE.md, gated on both KPV_TEST_DOCKER and
// KPV_TEST_KAFKA so a skip names what to set. The broker-free tests
// (message_test.go, sample_test.go, classify_test.go) hold the mapping,
// bounds and failure classification without one; these hold what only a
// broker can: latest-end delivery, the pipeline-group offsets staying put,
// and the connect-phase kinds a real dial produces.

package sample

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"github.com/twmb/franz-go/pkg/kmsg"

	"github.com/zssvaidar/kpv/agent/internal/connections"
)

func liveBroker(t *testing.T) string {
	t.Helper()
	if os.Getenv("KPV_TEST_DOCKER") == "" || os.Getenv("KPV_TEST_KAFKA") == "" {
		t.Skip("live sample tests need KPV_TEST_DOCKER=1 and KPV_TEST_KAFKA=<host:port> set (the docker broker in sample/CLAUDE.md)")
	}
	return os.Getenv("KPV_TEST_KAFKA")
}

func uniqueTopic(t *testing.T) string {
	t.Helper()
	var bytes [6]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		t.Fatal(err)
	}
	return "kpv-sample-test-" + hex.EncodeToString(bytes[:])
}

func liveSampler(broker string, options Options) *Sampler {
	connection := connections.Connection{
		Name: "live", BootstrapServers: []string{broker}, SecurityProtocol: "PLAINTEXT",
	}
	return New(stubGetter{"live": connection}, nil, options)
}

func producerClient(t *testing.T, broker string) *kgo.Client {
	t.Helper()
	kafka, err := kgo.NewClient(kgo.SeedBrokers(broker))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { kafka.Close() })
	return kafka
}

func createTopic(t *testing.T, kafka *kgo.Client, topic string) {
	t.Helper()
	request := kmsg.NewPtrCreateTopicsRequest()
	request.Topics = []kmsg.CreateTopicsRequestTopic{{Topic: topic, NumPartitions: 1, ReplicationFactor: 1}}
	request.TimeoutMillis = 10000
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	response, err := kafka.Request(ctx, request)
	if err != nil {
		t.Fatalf("create %s: %v", topic, err)
	}
	created := response.(*kmsg.CreateTopicsResponse)
	for _, topicResult := range created.Topics {
		if topicResult.ErrorCode != 0 {
			t.Fatalf("create %s answered error code %d", topic, topicResult.ErrorCode)
		}
	}
	// A created topic is not always visible to the next metadata request
	// at once; wait until it answers with its partition before sampling.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		metaReq := kmsg.NewPtrMetadataRequest()
		metaReq.Topics = []kmsg.MetadataRequestTopic{{Topic: &topic}}
		metaReq.AllowAutoTopicCreation = false
		metaCtx, metaCancel := context.WithTimeout(context.Background(), 3*time.Second)
		metaResp, metaErr := kafka.Request(metaCtx, metaReq)
		metaCancel()
		if metaErr == nil {
			metadata := metaResp.(*kmsg.MetadataResponse)
			for _, found := range metadata.Topics {
				if found.Topic != nil && *found.Topic == topic && found.ErrorCode == 0 && len(found.Partitions) == 1 {
					return
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("topic %s never became visible in metadata", topic)
}

func produce(t *testing.T, kafka *kgo.Client, records ...*kgo.Record) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := kafka.ProduceSync(ctx, records...).FirstErr(); err != nil {
		t.Fatalf("produce: %v", err)
	}
}

func awaitSample(t *testing.T, done chan sampleOutcome) (Result, error) {
	t.Helper()
	select {
	case got := <-done:
		return got.result, got.err
	case <-time.After(25 * time.Second):
		t.Fatal("the sample did not finish")
		return Result{}, nil
	}
}

type sampleOutcome struct {
	result Result
	err    error
}

func goSample(sampler *Sampler, request Request) chan sampleOutcome {
	done := make(chan sampleOutcome, 1)
	go func() {
		result, err := sampler.Sample(context.Background(), request)
		done <- sampleOutcome{result, err}
	}()
	return done
}

// The latest-end proof: a message produced before the sample starts is
// behind the end it starts at, so only the message produced after it starts
// comes back, with its key, headers and binary payload intact.
func TestLiveSampleLatestEndAndFidelity(t *testing.T) {
	t.Parallel()
	broker := liveBroker(t)
	kafka := producerClient(t, broker)
	topic := uniqueTopic(t)
	createTopic(t, kafka, topic)

	produce(t, kafka, &kgo.Record{Topic: topic, Key: []byte("before"), Value: []byte("old")})

	sampler := liveSampler(broker, Options{Deadline: 15 * time.Second, IdleWindow: 8 * time.Second})
	done := goSample(sampler, Request{Name: "live", Topic: topic, Count: intPointer(1)})
	time.Sleep(time.Second)

	binaryKey := []byte{0xff, 0x00}
	binaryValue := []byte{'a', 0x00, 0xff, 'b'}
	produce(t, kafka, &kgo.Record{
		Topic: topic, Key: binaryKey, Value: binaryValue,
		Headers: []kgo.RecordHeader{
			{Key: "bin", Value: []byte{0x01, 0x02}},
			{Key: "noval", Value: nil},
			{Key: "empty", Value: []byte{}},
		},
	})
	result, err := awaitSample(t, done)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeCount || len(result.Messages) != 1 {
		t.Fatalf("got %+v, want the count outcome with the one live message", result)
	}
	message := result.Messages[0]
	if message.ValueEncoding != "base64" {
		t.Fatalf("value encoding = %q, want base64 for a NUL-bearing payload", message.ValueEncoding)
	}
	decoded, decErr := base64.StdEncoding.DecodeString(message.Value)
	if decErr != nil || string(decoded) != string(binaryValue) {
		t.Errorf("value round trip = %v, %v; want %v", decoded, decErr, binaryValue)
	}
	if message.Key == nil {
		t.Fatal("key is nil, want the binary key on its marker")
	}
	keyDecoded, decErr := base64.StdEncoding.DecodeString(*message.Key)
	if decErr != nil || string(keyDecoded) != string(binaryKey) || message.KeyEncoding != "base64" {
		t.Errorf("key round trip = %v/%q, %v; want %v/base64", keyDecoded, message.KeyEncoding, decErr, binaryKey)
	}
	if len(message.Headers) != 3 {
		t.Fatalf("headers = %+v, want bin, noval and empty in order", message.Headers)
	}
	if message.Headers[0].Name != "bin" || message.Headers[0].Value == nil {
		t.Errorf("bin header = %+v", message.Headers[0])
	} else if decoded, _ := base64.StdEncoding.DecodeString(*message.Headers[0].Value); string(decoded) != string([]byte{1, 2}) && *message.Headers[0].Value != string([]byte{1, 2}) {
		t.Errorf("bin header value = %q, want its two bytes spelled", *message.Headers[0].Value)
	}
	if message.Headers[1].Value != nil {
		t.Errorf("noval header = %q, want null", *message.Headers[1].Value)
	}
	if message.Headers[2].Value == nil || *message.Headers[2].Value != "" {
		t.Errorf("empty header = %v, want a pointer to the empty string", message.Headers[2].Value)
	}
	if message.Offset != 1 || message.Partition != 0 {
		t.Errorf("partition/offset = %d/%d, want 0/1 (the pre-sample message is 0)", message.Partition, message.Offset)
	}
	if _, err := time.Parse(time.RFC3339Nano, message.Timestamp); err != nil {
		t.Errorf("timestamp %q does not parse: %v", message.Timestamp, err)
	}
}

func TestLiveSampleEmptyTopicIsIdle(t *testing.T) {
	t.Parallel()
	broker := liveBroker(t)
	kafka := producerClient(t, broker)
	topic := uniqueTopic(t)
	createTopic(t, kafka, topic)

	sampler := liveSampler(broker, Options{Deadline: 5 * time.Second, IdleWindow: 300 * time.Millisecond})
	result, err := sampler.Sample(context.Background(), Request{Name: "live", Topic: topic, Count: intPointer(3)})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeIdle || len(result.Messages) != 0 {
		t.Errorf("got %+v, want idle with no messages inside the idle window", result)
	}
}

func TestLiveSampleMissingTopicIsTopicMissingNotAuth(t *testing.T) {
	t.Parallel()
	broker := liveBroker(t)
	sampler := liveSampler(broker, Options{Deadline: 5 * time.Second, IdleWindow: 300 * time.Millisecond})
	_, err := sampler.Sample(context.Background(), Request{Name: "live", Topic: uniqueTopic(t)})
	var refused *Error
	if !errors.As(err, &refused) || refused.Kind != KindTopicMissing {
		t.Fatalf("got %v, want topicMissing, told apart from auth and connect failures", err)
	}
}

func TestLiveSampleTimeoutReturnsPartialMarked(t *testing.T) {
	t.Parallel()
	broker := liveBroker(t)
	kafka := producerClient(t, broker)
	topic := uniqueTopic(t)
	createTopic(t, kafka, topic)

	sampler := liveSampler(broker, Options{Deadline: 1600 * time.Millisecond, IdleWindow: 10 * time.Second})
	done := goSample(sampler, Request{Name: "live", Topic: topic, Count: intPointer(10)})
	time.Sleep(500 * time.Millisecond)
	produce(t, kafka, &kgo.Record{Topic: topic, Value: []byte("first")})
	time.Sleep(500 * time.Millisecond)
	produce(t, kafka, &kgo.Record{Topic: topic, Value: []byte("second")})
	result, err := awaitSample(t, done)
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeTimeout {
		t.Fatalf("outcome = %s, want timeout with the collected messages marked partial", result.Outcome)
	}
	if len(result.Messages) == 0 {
		t.Error("timeout returned no messages, want what the trickle produced")
	}
	for _, message := range result.Messages {
		if message.Value != "first" && message.Value != "second" {
			t.Errorf("message %q is neither trickled value", message.Value)
		}
	}
}

func TestLiveSampleTruncatesAnOversizePayload(t *testing.T) {
	t.Parallel()
	broker := liveBroker(t)
	kafka := producerClient(t, broker)
	topic := uniqueTopic(t)
	createTopic(t, kafka, topic)

	sampler := liveSampler(broker, Options{Deadline: 15 * time.Second, IdleWindow: 8 * time.Second})
	done := goSample(sampler, Request{Name: "live", Topic: topic, Count: intPointer(1)})
	time.Sleep(time.Second)
	produce(t, kafka, &kgo.Record{Topic: topic, Value: []byte(strings.Repeat("a", 70000))})
	result, err := awaitSample(t, done)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Messages) != 1 {
		t.Fatalf("got %+v, want the one oversize message", result)
	}
	message := result.Messages[0]
	if !message.Truncated || message.ValueBytes != 70000 || len(message.Value) != DefaultMaxPayloadBytes {
		t.Errorf("truncated=%v valueBytes=%d len=%d, want true/70000/%d", message.Truncated, message.ValueBytes, len(message.Value), DefaultMaxPayloadBytes)
	}
}

// The pipeline group's committed offsets are byte-identical before and
// after a sample (read back semantically through an AtCommitted probe
// client, which itself commits nothing), and the sampler issued no commit
// of its own: it consumes with no group at all.
func TestLiveSampleLeavesControlGroupOffsetsUnchanged(t *testing.T) {
	t.Parallel()
	broker := liveBroker(t)
	kafka := producerClient(t, broker)
	topic := uniqueTopic(t)
	createTopic(t, kafka, topic)
	produce(t, kafka,
		&kgo.Record{Topic: topic, Value: []byte("one")},
		&kgo.Record{Topic: topic, Value: []byte("two")},
		&kgo.Record{Topic: topic, Value: []byte("three")},
	)

	group := "kpv-sample-control-" + uniqueTopic(t)[len("kpv-sample-test-"):]
	control, err := kgo.NewClient(
		kgo.SeedBrokers(broker),
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topic),
		kgo.DisableAutoCommit(),
	)
	if err != nil {
		t.Fatal(err)
	}
	pollCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	fetches := control.PollFetches(pollCtx)
	cancel()
	if err := fetches.Err(); err != nil {
		t.Fatalf("control poll: %v", err)
	}
	records := fetches.Records()
	if len(records) == 0 {
		t.Fatal("the control group got no record to commit")
	}
	commitCtx, cancelCommit := context.WithTimeout(context.Background(), 10*time.Second)
	if err := control.CommitRecords(commitCtx, records[0]); err != nil {
		t.Fatalf("control commit: %v", err)
	}
	cancelCommit()
	// The control member must leave before a probe can be assigned the
	// partition and resume at the committed offset.
	control.Close()
	committedBefore := committedOffset(t, broker, group, topic)
	if committedBefore != records[0].Offset+1 {
		t.Fatalf("the control group committed %d, want the offset after its first record (%d)", committedBefore, records[0].Offset+1)
	}

	sampler := liveSampler(broker, Options{Deadline: 5 * time.Second, IdleWindow: 400 * time.Millisecond})
	result, err := sampler.Sample(context.Background(), Request{Name: "live", Topic: topic, Count: intPointer(1)})
	if err != nil {
		t.Fatal(err)
	}
	if result.Outcome != OutcomeIdle {
		t.Errorf("the sample outcome = %s with %d messages, want idle (nothing produced live)", result.Outcome, len(result.Messages))
	}

	committedAfter := committedOffset(t, broker, group, topic)
	if committedAfter != committedBefore {
		t.Errorf("the pipeline group's committed offset moved %d -> %d across a sample", committedBefore, committedAfter)
	}
}

// committedOffset reads a group's committed offset for the topic's single
// partition by resuming at it: the next record's offset is the committed
// one. The probe disables auto-commit and commits nothing itself.
func committedOffset(t *testing.T, broker, group, topic string) int64 {
	t.Helper()
	probe, err := kgo.NewClient(
		kgo.SeedBrokers(broker),
		kgo.ConsumerGroup(group),
		kgo.ConsumeTopics(topic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtCommitted()),
		kgo.DisableAutoCommit(),
	)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fetches := probe.PollFetches(ctx)
	if err := fetches.Err(); err != nil {
		t.Fatalf("committed probe poll: %v", err)
	}
	records := fetches.Records()
	if len(records) == 0 {
		t.Fatal("the committed probe got no record")
	}
	return records[0].Offset
}

// A TLS connection to the harness's PLAINTEXT listener fails its handshake;
// the sampler reports tls, and the raw client text is logged as the
// recorded provenance classify_test.go pins.
func TestLiveSampleTLSFailureKind(t *testing.T) {
	t.Parallel()
	broker := liveBroker(t)
	logRawFailure(t, broker, true)
	connection := connections.Connection{Name: "tls", BootstrapServers: []string{broker}, SecurityProtocol: "SSL"}
	sampler := New(stubGetter{"tls": connection}, nil, Options{Deadline: 10 * time.Second, IdleWindow: time.Second})
	_, err := sampler.Sample(context.Background(), Request{Name: "tls", Topic: "events"})
	var refused *Error
	if !errors.As(err, &refused) || refused.Kind != KindTLS {
		t.Fatalf("got %v, want tls", err)
	}
}

func TestLiveSampleDNSFailureKind(t *testing.T) {
	t.Parallel()
	liveBroker(t)
	logRawFailure(t, "kpv-nonexistent.invalid:9092", false)
	connection := connections.Connection{Name: "dns", BootstrapServers: []string{"kpv-nonexistent.invalid:9092"}, SecurityProtocol: "PLAINTEXT"}
	sampler := New(stubGetter{"dns": connection}, nil, Options{Deadline: 8 * time.Second, IdleWindow: time.Second})
	_, err := sampler.Sample(context.Background(), Request{Name: "dns", Topic: "events"})
	var refused *Error
	if !errors.As(err, &refused) || refused.Kind != KindDNS {
		t.Fatalf("got %v, want dns", err)
	}
}

// Wrong-password SASL needs a SASL listener the default harness does not
// run (#107's), so it is gated on the recorded run's own broker
// (sample/CLAUDE.md) and skips naming that variable when unset.
func TestLiveSampleWrongPasswordIsAuth(t *testing.T) {
	t.Parallel()
	liveBroker(t)
	saslBroker := os.Getenv("KPV_TEST_KAFKA_SASL")
	if saslBroker == "" {
		t.Skip("set KPV_TEST_KAFKA_SASL=<host:port> to a SASL_PLAINTEXT broker (see sample/CLAUDE.md) to run the wrong-password check")
	}
	connection := connections.Connection{
		Name: "sasl", BootstrapServers: []string{saslBroker}, SecurityProtocol: "SASL_PLAINTEXT",
		SASLMechanism: "PLAIN", SASLUsername: "svc",
		SASLPassword: secretPointer("wrong-password"),
	}
	sampler := New(stubGetter{"sasl": connection}, nil, Options{Deadline: 10 * time.Second, IdleWindow: time.Second})
	_, err := sampler.Sample(context.Background(), Request{Name: "sasl", Topic: "events"})
	var refused *Error
	if !errors.As(err, &refused) || refused.Kind != KindAuth {
		t.Fatalf("got %v, want auth", err)
	}
}

// logRawFailure records, in the test log, the raw franz-go failure text for
// a metadata request, which is the provenance for classify's tls and dns
// rows. It is a log line only; the assertions are on the kinds above.
func logRawFailure(t *testing.T, broker string, useTLS bool) {
	t.Helper()
	options := []kgo.Opt{kgo.SeedBrokers(broker)}
	if useTLS {
		config, err := tlsConfigFor(connections.Connection{SecurityProtocol: "SSL"})
		if err != nil {
			t.Fatal(err)
		}
		options = append(options, kgo.DialTLSConfig(config))
	}
	kafka, err := kgo.NewClient(options...)
	if err != nil {
		t.Fatal(err)
	}
	defer kafka.Close()
	request := kmsg.NewPtrMetadataRequest()
	topic := "events"
	request.Topics = []kmsg.MetadataRequestTopic{{Topic: &topic}}
	request.AllowAutoTopicCreation = false
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, err := kafka.Request(ctx, request); err != nil {
		t.Logf("raw metadata failure against %s: %q (classified as %s)", broker, err.Error(), classify(err))
	} else {
		t.Logf("raw metadata against %s unexpectedly succeeded", broker)
	}
}
