// The host-side reach (#45) and when the engine asks it: only after the
// script itself reached no seed, only about the stored bootstrap addresses,
// and never while or after the request was canceled.

package probe

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/process"
)

// liveListener accepts on 127.0.0.1 and reports what each connection sent.
func liveListener(t *testing.T) (string, <-chan []byte) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	received := make(chan []byte, 4)
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = connection.Close() }()
				_ = connection.SetReadDeadline(time.Now().Add(5 * time.Second))
				body, _ := io.ReadAll(connection)
				received <- body
			}()
		}
	}()
	return listener.Addr().String(), received
}

// closedAddress is a 127.0.0.1 port nothing listens on any more.
func closedAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	return address
}

func TestHostReachConnectsFromTheHost(t *testing.T) {
	t.Parallel()
	t.Run("a listener on 127.0.0.1", func(t *testing.T) {
		t.Parallel()
		address, received := liveListener(t)
		if !reachableFromHost(context.Background(), []string{address}) {
			t.Fatal("a live listener was not reached")
		}
		select {
		case body := <-received:
			if len(body) != 0 {
				t.Fatalf("the reach sent %q; it sends no byte", body)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the reach did not close its connection")
		}
	})
	t.Run("a closed port", func(t *testing.T) {
		t.Parallel()
		if reachableFromHost(context.Background(), []string{closedAddress(t)}) {
			t.Fatal("a closed port was reached")
		}
	})
	t.Run("one dead and one live", func(t *testing.T) {
		t.Parallel()
		address, _ := liveListener(t)
		if !reachableFromHost(context.Background(), []string{closedAddress(t), address}) {
			t.Fatal("the live one of two was not reached")
		}
	})
	t.Run("a canceled request returns at once", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		started := time.Now()
		// 10.255.255.1 drops packets on most networks, so only the canceled
		// context can end this attempt quickly.
		if reachableFromHost(ctx, []string{"10.255.255.1:9092"}) {
			t.Fatal("a canceled reach answered true")
		}
		if took := time.Since(started); took > 500*time.Millisecond {
			t.Fatalf("a canceled reach took %v", took)
		}
	})
}

// recordedReach is a HostReach that records each call.
type recordedReach struct {
	mutex  sync.Mutex
	calls  [][]string
	answer bool
	during func()
}

func (r *recordedReach) reach(_ context.Context, addresses []string) bool {
	r.mutex.Lock()
	r.calls = append(r.calls, append([]string(nil), addresses...))
	during := r.during
	r.mutex.Unlock()
	if during != nil {
		during()
	}
	return r.answer
}

var twoBootstraps = []string{"127.0.0.1:9092", "broker.example:9093"}

func twoBootstrapConnection() connections.Connection {
	connection := storedConnection()
	connection.BootstrapServers = slices.Clone(twoBootstraps)
	return connection
}

func scriptAnswer(document string) func(context.Context, process.ProbeSlots) (process.Output, error) {
	return func(context.Context, process.ProbeSlots) (process.Output, error) {
		return process.Output{Stdout: []byte(document)}, nil
	}
}

func TestTheHostIsAskedOnlyWhenTheScriptReachedNoSeed(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		answer bool
		kind   FailureKind
		run    func(context.Context, process.ProbeSlots) (process.Output, error)
	}{
		{"dns", true, FailureDNS, scriptAnswer(`{"outcome":"dns"}`)},
		{"timeout", false, FailureTimeout, scriptAnswer(`{"outcome":"timeout"}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			reach := &recordedReach{answer: test.answer}
			runner := newRunner(t, &fakeDocker{present: true, runResult: test.run}, fakeStore{"orders-kafka": twoBootstrapConnection()}, nil, nil)
			runner.reach = reach.reach
			result, err := runner.Probe(context.Background(), "orders-kafka", "")
			if err != nil || result.Failure == nil || result.Failure.Kind != test.kind {
				t.Fatalf("result = %+v, error = %v", result, err)
			}
			if len(reach.calls) != 1 || !reflect.DeepEqual(reach.calls[0], twoBootstraps) {
				t.Fatalf("the host was asked %v, want once with exactly %v", reach.calls, twoBootstraps)
			}
			if result.ReachableFromHost == nil || *result.ReachableFromHost != test.answer {
				t.Fatalf("reachableFromHost = %v, want %v", result.ReachableFromHost, test.answer)
			}
		})
	}

	for _, test := range []struct {
		name  string
		topic string
		store connections.Connection
		run   func(context.Context, process.ProbeSlots) (process.Output, error)
	}{
		{"ok", "", twoBootstrapConnection(), scriptAnswer(`{"outcome":"ok"}`)},
		{"tls", "", twoBootstrapConnection(), scriptAnswer(`{"outcome":"tls"}`)},
		{"auth", "", twoBootstrapConnection(), scriptAnswer(`{"outcome":"auth"}`)},
		{"advertisedListener", "", twoBootstrapConnection(), scriptAnswer(`{"outcome":"advertisedListener","advertised":["kafka:9092"]}`)},
		{"topicMissing", "orders", twoBootstrapConnection(), scriptAnswer(`{"outcome":"topicMissing","topic":"missing"}`)},
		{"connectionValues from the script", "", twoBootstrapConnection(), scriptAnswer(`{"outcome":"connectionValues"}`)},
		{"connectionValues before a container", "", connections.Connection{
			Name: "orders-kafka", BootstrapServers: []string{"not a server"}, SecurityProtocol: "PLAINTEXT",
		}, nil},
		{"a timed-out run", "", twoBootstrapConnection(), func(context.Context, process.ProbeSlots) (process.Output, error) {
			return process.Output{}, &process.Error{Kind: process.KindTimedOut}
		}},
		{"a canceled run", "", twoBootstrapConnection(), func(context.Context, process.ProbeSlots) (process.Output, error) {
			return process.Output{}, &process.Error{Kind: process.KindCanceled}
		}},
	} {
		t.Run("not for "+test.name, func(t *testing.T) {
			t.Parallel()
			reach := &recordedReach{answer: true}
			runner := newRunner(t, &fakeDocker{present: true, runResult: test.run}, fakeStore{"orders-kafka": test.store}, nil, nil)
			runner.reach = reach.reach
			result, err := runner.Probe(context.Background(), "orders-kafka", test.topic)
			if err != nil {
				t.Fatalf("Probe: %v", err)
			}
			if len(reach.calls) != 0 || result.ReachableFromHost != nil {
				t.Fatalf("the host was asked %v and the result says %v", reach.calls, result.ReachableFromHost)
			}
		})
	}

	t.Run("not once the request has ended", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		reach := &recordedReach{answer: true}
		runner := newRunner(t, &fakeDocker{present: true, runResult: func(context.Context, process.ProbeSlots) (process.Output, error) {
			cancel()
			return process.Output{Stdout: []byte(`{"outcome":"timeout"}`)}, nil
		}}, fakeStore{"orders-kafka": twoBootstrapConnection()}, nil, nil)
		runner.reach = reach.reach
		result, err := runner.Probe(ctx, "orders-kafka", "")
		if err != nil || len(reach.calls) != 0 || result.ReachableFromHost != nil {
			t.Fatalf("result = %+v, error = %v, calls %v", result, err, reach.calls)
		}
	})
	t.Run("no answer when the request ends during the reach", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		reach := &recordedReach{answer: true, during: cancel}
		runner := newRunner(t, &fakeDocker{present: true, runResult: scriptAnswer(`{"outcome":"dns"}`)}, fakeStore{"orders-kafka": twoBootstrapConnection()}, nil, nil)
		runner.reach = reach.reach
		result, err := runner.Probe(ctx, "orders-kafka", "")
		if err != nil || len(reach.calls) != 1 || result.ReachableFromHost != nil {
			t.Fatalf("result = %+v, error = %v, calls %v", result, err, reach.calls)
		}
	})
}

// TestTheAgentLogHoldsNoAddress runs every path that carries an address,
// and one that logs, and searches the agent's log for each address.
func TestTheAgentLogHoldsNoAddress(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	for _, run := range []func(context.Context, process.ProbeSlots) (process.Output, error){
		scriptAnswer(`{"outcome":"advertisedListener","advertised":["kafka-internal:29092","[fd00::7]:9092"]}`),
		scriptAnswer(`{"outcome":"timeout"}`),
		scriptAnswer(`{"outcome":"dns"}`),
		func(context.Context, process.ProbeSlots) (process.Output, error) {
			return process.Output{Stderr: []byte("kafka-internal:29092")}, &process.Error{Kind: process.KindExited}
		},
	} {
		for _, connection := range []connections.Connection{twoBootstrapConnection(), loopbackConnection()} {
			docker := &fakeDocker{present: true, runResult: run, removeErr: &process.Error{Kind: process.KindExited}}
			runner := newRunner(t, docker, fakeStore{"orders-kafka": connection}, nil, logger)
			runner.reach = func(context.Context, []string) bool { return true }
			_, _ = runner.Probe(context.Background(), "orders-kafka", "")
		}
	}
	if logs.Len() == 0 {
		t.Fatal("nothing was logged, so this test searches nothing")
	}
	searched := append([]string{"kafka-internal", "fd00::7", "29092", "localhost", "host.docker.internal"}, twoBootstraps...)
	for _, address := range searched {
		if strings.Contains(logs.String(), address) {
			t.Errorf("the agent log holds %q: %s", address, logs.String())
		}
	}
	for _, server := range twoBootstraps {
		host, _, _ := net.SplitHostPort(server)
		if strings.Contains(logs.String(), host) {
			t.Errorf("the agent log holds the bootstrap host %q", host)
		}
	}
}

func TestTheScriptsAdvertisedListIsCheckedByTheAgent(t *testing.T) {
	t.Parallel()
	result, err := resultFromScript([]byte(`{"outcome":"advertisedListener","advertised":["localhost:9092","[fd00::5]:9093","kafka_1:29092"]}`), false)
	if err != nil || !reflect.DeepEqual(result.Advertised, []string{"localhost:9092", "[fd00::5]:9093", "kafka_1:29092"}) {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
	if result.Failure == nil || result.Failure.Kind != FailureAdvertisedListener || !result.Reachable {
		t.Fatalf("result = %+v", result)
	}
	result, err = resultFromScript([]byte(`{"outcome":"advertisedListener"}`), false)
	if err != nil || result.Advertised != nil || result.Failure == nil || result.Failure.Kind != FailureAdvertisedListener {
		t.Fatalf("advertisedListener without a list: result = %+v, error = %v", result, err)
	}

	nine := `["b1:9092","b2:9092","b3:9092","b4:9092","b5:9092","b6:9092","b7:9092","b8:9092","b9:9092"]`
	for _, test := range []struct{ name, document string }{
		{"with ok", `{"outcome":"ok","advertised":["kafka:9092"]}`},
		{"with timeout", `{"outcome":"timeout","advertised":["kafka:9092"]}`},
		{"with dns", `{"outcome":"dns","advertised":["kafka:9092"]}`},
		{"with auth", `{"outcome":"auth","advertised":["kafka:9092"]}`},
		{"empty", `{"outcome":"advertisedListener","advertised":[]}`},
		{"null", `{"outcome":"advertisedListener","advertised":null}`},
		{"not a list", `{"outcome":"advertisedListener","advertised":"kafka:9092"}`},
		{"not strings", `{"outcome":"advertisedListener","advertised":[9092]}`},
		{"nine entries", `{"outcome":"advertisedListener","advertised":` + nine + `}`},
		{"no port", `{"outcome":"advertisedListener","advertised":["kafka"]}`},
		{"port zero", `{"outcome":"advertisedListener","advertised":["kafka:0"]}`},
		{"a space", `{"outcome":"advertisedListener","advertised":["kaf ka:9092"]}`},
		{"a slash", `{"outcome":"advertisedListener","advertised":["kafka/x:9092"]}`},
		{"a line feed", `{"outcome":"advertisedListener","advertised":["kafka:9092\n"]}`},
		{"a scheme", `{"outcome":"advertisedListener","advertised":["PLAINTEXT://kafka:9092"]}`},
		{"an IPv6 host without brackets", `{"outcome":"advertisedListener","advertised":["fd00::5:9093"]}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := resultFromScript([]byte(test.document), false); KindOf(err) != KindIO {
				t.Fatalf("error = %v, want io", err)
			}
		})
	}
}

// loopbackConnection holds a loopback broker and a remote one, the case the
// check translates as docker mode does.
func loopbackConnection() connections.Connection {
	connection := storedConnection()
	connection.BootstrapServers = []string{"localhost:9092", "broker.example:9093"}
	return connection
}

// TestTheCheckWritesALoopbackBrokerAsDockerModeDoes: the env file the
// container reads names host.docker.internal for a stored localhost and the
// remote broker unchanged, and the host attempt still gets the stored
// addresses, where localhost means this computer.
func TestTheCheckWritesALoopbackBrokerAsDockerModeDoes(t *testing.T) {
	t.Parallel()
	var envFile string
	reach := &recordedReach{answer: true}
	runner := newRunner(t, &fakeDocker{present: true, runResult: func(_ context.Context, slots process.ProbeSlots) (process.Output, error) {
		body, err := os.ReadFile(slots.EnvFile)
		if err != nil {
			return process.Output{}, err
		}
		envFile = string(body)
		return process.Output{Stdout: []byte(`{"outcome":"timeout"}`)}, nil
	}}, fakeStore{"orders-kafka": loopbackConnection()}, nil, nil)
	runner.reach = reach.reach
	result, err := runner.Probe(context.Background(), "orders-kafka", "")
	if err != nil || result.Failure == nil || result.Failure.Kind != FailureTimeout {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
	if !strings.Contains(envFile, "KPV_SOURCE_BOOTSTRAP_SERVERS=host.docker.internal:9092,broker.example:9093\n") {
		t.Fatalf("the env file is %q, want the loopback broker as host.docker.internal and the remote one unchanged", envFile)
	}
	if strings.Contains(envFile, "localhost") {
		t.Fatalf("the env file still names localhost: %q", envFile)
	}
	want := []string{"localhost:9092", "broker.example:9093"}
	if len(reach.calls) != 1 || !reflect.DeepEqual(reach.calls[0], want) {
		t.Fatalf("the host was asked %v, want once with the stored %v", reach.calls, want)
	}
}
