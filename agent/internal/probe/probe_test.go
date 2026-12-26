// The probe engine at its seams: a fake Docker, a real private scratch
// directory, and a connection store in memory. The live tests in
// live_test.go are the gated ones that need a daemon; these always run.

package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/prereq"
	"github.com/zssvaidar/kpv/agent/internal/process"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

const marker = "planted-hunter2-password"

type fakeStore map[string]connections.Connection

func (s fakeStore) Get(name string) (connections.Connection, bool) {
	connection, found := s[name]
	return connection, found
}

func storedConnection() connections.Connection {
	password := secrets.NewSecret(marker)
	return connections.Connection{
		Name:             "orders-kafka",
		BootstrapServers: []string{"127.0.0.1:9092"},
		SecurityProtocol: "SASL_PLAINTEXT",
		SASLMechanism:    "PLAIN",
		SASLUsername:     "svc",
		SASLPassword:     &password,
	}
}

func testScratch(t *testing.T) *projectfs.PrivateScratch {
	t.Helper()
	scratch, _ := testScratchTree(t)
	return scratch
}

// testScratchTree also answers the scratch directory's path, for a test that
// has to look at the whole directory rather than one file it wrote.
func testScratchTree(t *testing.T) (*projectfs.PrivateScratch, string) {
	t.Helper()
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	roots, err := projectfs.OpenRoots(browser, filepath.Join(home, "roots.json"), nil)
	if err != nil {
		t.Fatal(err)
	}
	scratch, err := projectfs.OpenPrivateScratch(roots, ScratchDirectoryName)
	if err != nil || scratch == nil {
		t.Fatalf("PrivateScratch = %v, %v", scratch, err)
	}
	return scratch, filepath.Join(home, ScratchDirectoryName)
}

func availableCheck(context.Context) prereq.Report {
	return prereq.Report{Entries: []prereq.Entry{{
		Tool: prereq.Docker, Kind: prereq.KindAvailable, Sentence: "Docker is installed and its daemon is answering.",
	}}}
}

// fakeDocker records every call and answers what a test sets.
type fakeDocker struct {
	mutex sync.Mutex

	present          bool
	builds           int
	buildSetsPresent bool
	inspect          int
	runs             int
	removes          int

	contextDirectory string
	slots            []process.ProbeSlots
	stderr           []byte
	inspectErr       error
	buildErr         error
	removeErr        error
	runResult        func(context.Context, process.ProbeSlots) (process.Output, error)
}

func (f *fakeDocker) ImagePresent(context.Context, string) (bool, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.inspect++
	return f.present, f.inspectErr
}

func (f *fakeDocker) BuildImage(_ context.Context, _ string, directory string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.builds++
	f.contextDirectory = directory
	if f.buildSetsPresent && f.buildErr == nil {
		f.present = true
	}
	return f.buildErr
}

func (f *fakeDocker) Run(ctx context.Context, slots process.ProbeSlots, _ []byte) (process.Output, error) {
	f.mutex.Lock()
	f.runs++
	f.slots = append(f.slots, slots)
	result := f.runResult
	stderr := f.stderr
	f.mutex.Unlock()
	if result != nil {
		return result(ctx, slots)
	}
	return process.Output{Stdout: []byte(`{"outcome":"ok"}`), Stderr: stderr}, nil
}

func (f *fakeDocker) Remove(_ context.Context, slots process.ProbeSlots) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	f.removes++
	f.slots = append(f.slots, slots)
	return f.removeErr
}

func (f *fakeDocker) snapshot() (int, int, int, int, []process.ProbeSlots, string, []byte) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	out := append([]process.ProbeSlots(nil), f.slots...)
	return f.inspect, f.builds, f.runs, f.removes, out, f.contextDirectory, append([]byte(nil), f.stderr...)
}

func okOutput(string) (process.Output, error) {
	return process.Output{Stdout: []byte(`{"outcome":"ok"}`)}, nil
}

func newRunner(t *testing.T, docker *fakeDocker, store connectionStore, random io.Reader, logger *slog.Logger) *Runner {
	t.Helper()
	if store == nil {
		store = fakeStore{"orders-kafka": storedConnection()}
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	runner := New(nil, testScratch(t), Options{
		Logger: logger, Docker: docker, Check: availableCheck, Random: random,
		// No unit test dials from the host unless it says so.
		HostReach: func(context.Context, []string) bool { return false },
	})
	runner.store = store
	return runner
}

func TestProbeReportsReachableAndAuthenticatedAndRemovesTheContainer(t *testing.T) {
	docker := &fakeDocker{present: true}
	runner := newRunner(t, docker, nil, nil, nil)
	result, err := runner.Probe(context.Background(), "orders-kafka", "")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if !result.Reachable || !result.Authenticated || result.Failure != nil || result.Topic != "" {
		t.Fatalf("result = %+v", result)
	}
	if result.CheckedWith != CheckedWith || !strings.Contains(result.CheckedWith, "franz-go") {
		t.Fatalf("checkedWith = %q", result.CheckedWith)
	}
	_, builds, runs, removes, slots, _, _ := docker.snapshot()
	if builds != 0 || runs != 1 || removes != 1 {
		t.Fatalf("builds=%d runs=%d removes=%d", builds, runs, removes)
	}
	run := slots[0]
	if run.Tag != ImageTag() || !strings.HasPrefix(run.Container, "kpv-probe-") || len(run.Container) != len("kpv-probe-")+12 {
		t.Fatalf("run slots = %+v", run)
	}
	if _, err := os.Lstat(run.EnvFile); !os.IsNotExist(err) {
		t.Fatalf("the env file is still there: %v", err)
	}
}

func TestProbeBuildsOnlyWhenTheImageIsMissing(t *testing.T) {
	docker := &fakeDocker{present: false}
	runner := newRunner(t, docker, nil, nil, nil)
	if _, err := runner.Probe(context.Background(), "orders-kafka", ""); err != nil {
		t.Fatal(err)
	}
	inspect, builds, _, _, _, contextDirectory, _ := docker.snapshot()
	if inspect != 1 || builds != 1 {
		t.Fatalf("inspect=%d builds=%d", inspect, builds)
	}
	if _, err := os.Lstat(contextDirectory); !os.IsNotExist(err) {
		t.Fatalf("the build context is still there: %v", err)
	}

	docker.present = true
	if _, err := runner.Probe(context.Background(), "orders-kafka", ""); err != nil {
		t.Fatal(err)
	}
	_, builds, _, _, _, _, _ = docker.snapshot()
	if builds != 1 {
		t.Fatalf("a cached image was rebuilt: builds=%d", builds)
	}
}

func TestProbeRemovesTheContainerOnFailureTimeoutAndInterruption(t *testing.T) {
	for _, test := range []struct {
		name    string
		result  func(context.Context, process.ProbeSlots) (process.Output, error)
		failure FailureKind
		route   bool
	}{
		{
			name: "failure",
			result: func(context.Context, process.ProbeSlots) (process.Output, error) {
				return process.Output{}, &process.Error{Kind: process.KindExited, ExitCode: 1}
			},
			route: true,
		},
		{
			name: "timeout",
			result: func(context.Context, process.ProbeSlots) (process.Output, error) {
				return process.Output{}, &process.Error{Kind: process.KindTimedOut}
			},
			failure: FailureTimeout,
		},
		{
			name: "interruption",
			result: func(context.Context, process.ProbeSlots) (process.Output, error) {
				return process.Output{}, &process.Error{Kind: process.KindCanceled}
			},
			failure: FailureTimeout,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			docker := &fakeDocker{present: true, runResult: test.result}
			runner := newRunner(t, docker, nil, nil, nil)
			result, err := runner.Probe(context.Background(), "orders-kafka", "")
			if test.route {
				if KindOf(err) != KindIO {
					t.Fatalf("error = %v", err)
				}
			} else {
				if err != nil || result.Failure == nil || result.Failure.Kind != test.failure {
					t.Fatalf("result = %+v, error = %v", result, err)
				}
			}
			_, _, _, removes, slots, _, _ := docker.snapshot()
			if removes != 1 {
				t.Fatalf("the container was not removed: removes=%d", removes)
			}
			if _, err := os.Lstat(slots[0].EnvFile); !os.IsNotExist(err) {
				t.Fatalf("the env file is still there: %v", err)
			}
		})
	}
}

func TestTwoConcurrentProbesUseDistinctContainers(t *testing.T) {
	started := make(chan string, 2)
	release := make(chan struct{})
	docker := &fakeDocker{present: true, runResult: func(_ context.Context, slots process.ProbeSlots) (process.Output, error) {
		started <- slots.Container
		<-release
		return okOutput("")
	}}
	// The first draw is repeated, so the second check has to draw again.
	runner := newRunner(t, docker, nil, &sequenceReader{chunks: [][]byte{
		bytes.Repeat([]byte{0xaa}, 6),
		bytes.Repeat([]byte{0xaa}, 6),
		bytes.Repeat([]byte{0xbb}, 6),
	}}, nil)
	var wait sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := runner.Probe(context.Background(), "orders-kafka", "")
			errs <- err
		}()
	}
	first, second := <-started, <-started
	close(release)
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if first == second {
		t.Fatalf("both checks used %s", first)
	}
}

type sequenceReader struct {
	mutex  sync.Mutex
	chunks [][]byte
}

func (r *sequenceReader) Read(target []byte) (int, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	if len(r.chunks) == 0 {
		return 0, errors.New("the sequence is exhausted")
	}
	chunk := r.chunks[0]
	r.chunks = r.chunks[1:]
	return copy(target, chunk), nil
}

func TestConnectionValuesNeverStartAContainer(t *testing.T) {
	broken := connections.Connection{
		Name: "orders-kafka", BootstrapServers: []string{"not a server"},
		SecurityProtocol: "PLAINTEXT",
	}
	docker := &fakeDocker{present: true}
	runner := newRunner(t, docker, fakeStore{"orders-kafka": broken}, nil, nil)
	result, err := runner.Probe(context.Background(), "orders-kafka", "")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if result.Failure == nil || result.Failure.Kind != FailureConnectionValues {
		t.Fatalf("result = %+v", result)
	}
	if inspect, builds, runs, removes, _, _, _ := docker.snapshot(); inspect+builds+runs+removes != 0 {
		t.Fatalf("a container path ran: inspect=%d builds=%d runs=%d removes=%d", inspect, builds, runs, removes)
	}
}

func TestAnUnknownConnectionNeverStartsAContainer(t *testing.T) {
	docker := &fakeDocker{present: true}
	runner := newRunner(t, docker, fakeStore{}, nil, nil)
	if _, err := runner.Probe(context.Background(), "orders-kafka", ""); KindOf(err) != KindNotFound {
		t.Fatalf("error = %v", err)
	}
	if _, builds, runs, removes, _, _, _ := docker.snapshot(); builds+runs+removes != 0 {
		t.Fatalf("a container path ran: builds=%d runs=%d removes=%d", builds, runs, removes)
	}
}

func TestUnavailableDockerNeverStartsAContainer(t *testing.T) {
	docker := &fakeDocker{present: true}
	runner := New(nil, testScratch(t), Options{
		Docker: docker,
		Check: func(context.Context) prereq.Report {
			return prereq.Report{Entries: []prereq.Entry{{
				Tool: prereq.Docker, Kind: prereq.KindNotInstalled, Sentence: "Docker is not installed.",
			}}}
		},
	})
	runner.store = fakeStore{"orders-kafka": storedConnection()}
	_, err := runner.Probe(context.Background(), "orders-kafka", "")
	if KindOf(err) != KindPrerequisites {
		t.Fatalf("error = %v", err)
	}
	var refused *Error
	if !errors.As(err, &refused) || len(refused.Sentences) != 1 || refused.Sentences[0] != "Docker is not installed." {
		t.Fatalf("sentences = %+v", refused)
	}
	if _, builds, runs, removes, _, _, _ := docker.snapshot(); builds+runs+removes != 0 {
		t.Fatalf("a container path ran: builds=%d runs=%d removes=%d", builds, runs, removes)
	}
}

func TestNoCredentialReachesTheResultTheLogsOrTheBuildContext(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	docker := &fakeDocker{present: false, stderr: []byte("a broker said " + marker)}
	docker.runResult = func(_ context.Context, slots process.ProbeSlots) (process.Output, error) {
		// The env file carries the credential when the container starts.
		body, err := os.ReadFile(slots.EnvFile)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(body, []byte(marker)) {
			t.Fatalf("the env file does not carry the credential: %q", body)
		}
		return process.Output{Stdout: []byte(`{"outcome":"ok"}`), Stderr: []byte(marker)}, nil
	}
	runner := newRunner(t, docker, nil, nil, logger)
	result, err := runner.Probe(context.Background(), "orders-kafka", "")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _, slots, contextDirectory, _ := docker.snapshot()
	for name, content := range map[string][]byte{
		"result JSON": encoded,
		"agent logs":  logs.Bytes(),
	} {
		if bytes.Contains(content, []byte(marker)) {
			t.Errorf("%s carries the credential: %s", name, content)
		}
	}
	_ = filepath.Walk(contextDirectory, func(file string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		body, readErr := os.ReadFile(file)
		if readErr == nil && bytes.Contains(body, []byte(marker)) {
			t.Errorf("the build context file %s carries the credential", file)
		}
		return nil
	})
	if _, err := os.Lstat(slots[0].EnvFile); !os.IsNotExist(err) {
		t.Fatalf("the env file is still there: %v", err)
	}

	t.Run("a failed run's retained stderr is not relayed", func(t *testing.T) {
		var failedLogs bytes.Buffer
		failedDocker := &fakeDocker{present: true, runResult: func(context.Context, process.ProbeSlots) (process.Output, error) {
			return process.Output{Stderr: []byte("the broker said " + marker)}, &process.Error{Kind: process.KindExited}
		}}
		failedRunner := newRunner(t, failedDocker, nil, nil, slog.New(slog.NewTextHandler(&failedLogs, nil)))
		if _, err := failedRunner.Probe(context.Background(), "orders-kafka", ""); KindOf(err) != KindIO {
			t.Fatalf("error = %v, want io", err)
		}
		if bytes.Contains(failedLogs.Bytes(), []byte(marker)) {
			t.Fatalf("the agent log relays the container's stderr: %s", failedLogs.Bytes())
		}
		_, _, _, _, failedSlots, _, _ := failedDocker.snapshot()
		if _, err := os.Lstat(failedSlots[0].EnvFile); !os.IsNotExist(err) {
			t.Fatalf("the env file is still there after a failed run: %v", err)
		}
	})
}

func TestTheOutcomeTableIsTheSchemasFailureKinds(t *testing.T) {
	raw, err := os.ReadFile("../../../schema/connection.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Defs struct {
			FailureKind struct {
				Enum []string `json:"enum"`
			} `json:"probeFailureKind"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	known := map[FailureKind]bool{}
	for kind := range sentences {
		known[kind] = true
	}
	if len(known) != len(schema.Defs.FailureKind.Enum) {
		t.Fatalf("the engine knows %d kinds, the schema %d", len(known), len(schema.Defs.FailureKind.Enum))
	}
	for _, name := range schema.Defs.FailureKind.Enum {
		if !known[FailureKind(name)] {
			t.Errorf("the schema's kind %q has no sentence", name)
		}
	}
	if !known[FailureTopicMissing] || !known[FailureAuth] {
		t.Fatal("auth and topicMissing are not distinct kinds")
	}
}

func TestTheTimeoutIsBounded(t *testing.T) {
	if RunTimeout <= 0 || RunTimeout > 30*time.Second {
		t.Fatalf("RunTimeout = %v", RunTimeout)
	}
}

// TestRecordedLibrdkafkaOutcomesBecomeTheFixedKinds holds the agent's half of
// the failure table to the outcomes recorded from real librdkafka runs. The
// script's classification is in probe.py; the evidence it saw is kept beside
// the outcome so a change to either side can be reviewed against it.
func TestRecordedLibrdkafkaOutcomesBecomeTheFixedKinds(t *testing.T) {
	raw, err := os.ReadFile("testdata/recorded-outcomes.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Outcomes []struct {
			Name       string `json:"name"`
			Captured   string `json:"captured"`
			Outcome    string `json:"outcome"`
			Kind       string `json:"kind"`
			Reachable  bool   `json:"reachable"`
			Rdkafka    string `json:"librdkafkaName"`
			RdkafkaNum *int   `json:"librdkafkaCode"`
		} `json:"outcomes"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	evidence := map[FailureKind]string{
		FailureDNS:                "failed to resolve",
		FailureTimeout:            "timed out",
		FailureTLS:                "ssl handshake",
		FailureAuth:               "authentication",
		FailureAdvertisedListener: "broker transport failure",
	}
	for _, recorded := range fixture.Outcomes {
		t.Run(recorded.Name, func(t *testing.T) {
			topicRequested := recorded.Outcome == "topicMissing" || recorded.Outcome == "ok"
			document := []byte(`{"outcome":"` + recorded.Outcome + `"`)
			if recorded.Outcome == "topicMissing" {
				document = append(document, []byte(`,"topic":"missing"`)...)
			}
			if recorded.Outcome == "ok" && topicRequested {
				document = append(document, []byte(`,"topic":"present"`)...)
			}
			document = append(document, '}')
			result, err := resultFromScript(document, topicRequested)
			if err != nil {
				t.Fatalf("resultFromScript: %v", err)
			}
			if result.Reachable != recorded.Reachable {
				t.Errorf("reachable = %v, recorded %v", result.Reachable, recorded.Reachable)
			}
			if recorded.Kind == "" {
				if result.Failure != nil {
					t.Fatalf("a successful check has %+v", result.Failure)
				}
				return
			}
			if result.Failure == nil || string(result.Failure.Kind) != recorded.Kind {
				t.Fatalf("failure = %+v, recorded kind %q", result.Failure, recorded.Kind)
			}
			if token := evidence[result.Failure.Kind]; token != "" && !strings.Contains(strings.ToLower(recorded.Captured), token) {
				t.Errorf("the recorded evidence %q does not carry the script's %q token", recorded.Captured, token)
			}
		})
	}
}

// TestConcurrentFirstProbesBuildTheImageOnce holds the cache rule: the
// inspect is the check, the build mutex serializes the miss, and the second
// check finds the tag the first made.
func TestConcurrentFirstProbesBuildTheImageOnce(t *testing.T) {
	docker := &fakeDocker{present: false, buildSetsPresent: true}
	runner := newRunner(t, docker, nil, nil, nil)
	var wait sync.WaitGroup
	errs := make(chan error, 2)
	for range 2 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := runner.Probe(context.Background(), "orders-kafka", "")
			errs <- err
		}()
	}
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	inspect, builds, _, _, _, _, _ := docker.snapshot()
	if builds != 1 {
		t.Fatalf("two first checks built %d images; the cache rule says one", builds)
	}
	if inspect != 2 {
		t.Fatalf("two checks inspected %d times, want one each", inspect)
	}
}

// TestTheEnvFileIsSortedValuesAndTheTopic is the file docker reads: one
// KEY=value line per variable in name order, then the topic, and nothing
// that could become a second line because connectionenv and plainTopic
// refuse one.
func TestTheEnvFileIsSortedValuesAndTheTopic(t *testing.T) {
	body := envBytes(map[string]secrets.Secret{
		"KPV_SOURCE_SASL_PASSWORD":     secrets.NewSecret("p"),
		"KPV_SOURCE_BOOTSTRAP_SERVERS": secrets.NewSecret("b:1"),
	}, "orders.created")
	want := "KPV_SOURCE_BOOTSTRAP_SERVERS=b:1\nKPV_SOURCE_SASL_PASSWORD=p\nKPV_PROBE_TOPIC=orders.created\n"
	if string(body) != want {
		t.Fatalf("env file = %q, want %q", body, want)
	}
	if strings.Contains(string(envBytes(map[string]secrets.Secret{"A": secrets.NewSecret("1")}, "")), "KPV_PROBE_TOPIC") {
		t.Fatal("a check with no topic wrote a topic line")
	}
}

// TestTheScriptOutcomesThatTheSchemaCannotAcceptAreIO keeps the boundary
// between a connection's failure and the script's own bug: an outcome the
// request did not allow, an unknown outcome and a document that does not
// parse are never reported as a broker failure.
func TestTheScriptOutcomesThatTheSchemaCannotAcceptAreIO(t *testing.T) {
	for _, test := range []struct {
		name           string
		document       string
		topicRequested bool
	}{
		{"unknown outcome", `{"outcome":"brokerDown"}`, false},
		{"no outcome", `{}`, false},
		{"not JSON", `not json`, false},
		{"empty", ``, false},
		{"topicMissing without a requested topic", `{"outcome":"topicMissing","topic":"missing"}`, false},
		{"topicMissing with a present topic", `{"outcome":"topicMissing","topic":"present"}`, true},
		{"topicMissing with no topic", `{"outcome":"topicMissing"}`, true},
		{"ok for a requested topic with no topic", `{"outcome":"ok"}`, true},
		{"ok with a missing topic", `{"outcome":"ok","topic":"missing"}`, true},
		{"an extra field", `{"outcome":"ok","host":"broker"}`, false},
		{"trailing data", `{"outcome":"ok"} {"outcome":"ok"}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := resultFromScript([]byte(test.document), test.topicRequested); KindOf(err) != KindIO {
				t.Fatalf("error = %v, want io", err)
			}
		})
	}
}

func TestTheImageTagIsAContentHash(t *testing.T) {
	tag := ImageTag()
	if !strings.HasPrefix(tag, "kpv-probe:") || len(tag) != len("kpv-probe:")+12 {
		t.Fatalf("tag = %q", tag)
	}
	for _, c := range tag[len("kpv-probe:"):] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			t.Fatalf("tag = %q is not lowercase hex", tag)
		}
	}
}

func TestATopicIsTheSchemaRuleAndNothingElse(t *testing.T) {
	for _, topic := range []string{"a", "orders.created", "a_b-c", strings.Repeat("x", 249)} {
		if !plainTopic(topic) {
			t.Errorf("%q was refused", topic)
		}
	}
	for _, topic := range []string{"", "a/b", "a b", "a\nb", strings.Repeat("x", 250)} {
		if plainTopic(topic) {
			t.Errorf("%q was accepted", topic)
		}
	}
}

// TestTheScriptClassifierMatchesRecordedLibrdkafkaFailures runs probe.py's
// metadata-phase classifier against the captured librdkafka code and stderr
// text recorded in testdata/recorded-outcomes.json. It substitutes a tiny
// confluent_kafka module holding the recorded error codes so the real Python
// classifier executes without installing a client on the host. The recorded
// dns and timeout outcomes are decided by the TCP precheck before this
// classifier, so they are held by the Go mapping test; a resolve failure in
// the metadata phase is an advertised listener, never the seed's dns, because
// every seed already answered TCP.
func TestTheScriptClassifierMatchesRecordedLibrdkafkaFailures(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH, so probe.py's classifier cannot be run")
	}
	raw, err := os.ReadFile("testdata/recorded-outcomes.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Outcomes []struct {
			Name           string `json:"name"`
			Captured       string `json:"captured"`
			Outcome        string `json:"outcome"`
			LibrdkafkaName string `json:"librdkafkaName"`
			LibrdkafkaCode *int   `json:"librdkafkaCode"`
		} `json:"outcomes"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}

	codes := standInCodes()
	for _, recorded := range fixture.Outcomes {
		if recorded.LibrdkafkaName != "" && recorded.LibrdkafkaCode != nil {
			codes[recorded.LibrdkafkaName] = *recorded.LibrdkafkaCode
		}
	}
	fakeRoot := standInKafka(t, codes)

	type classified struct {
		Name     string `json:"name"`
		Captured string `json:"captured"`
		Outcome  string `json:"outcome"`
		Code     int    `json:"code"`
	}
	var cases []classified
	for _, recorded := range fixture.Outcomes {
		if recorded.LibrdkafkaCode == nil {
			continue
		}
		if recorded.Outcome != "tls" && recorded.Outcome != "auth" && recorded.Outcome != "advertisedListener" {
			continue
		}
		cases = append(cases, classified{
			Name: recorded.Name, Captured: recorded.Captured,
			Outcome: recorded.Outcome, Code: *recorded.LibrdkafkaCode,
		})
	}
	cases = append(cases, classified{
		Name:     "metadata-resolve-is-advertised-listener",
		Captured: "Failed to resolve 'broker.internal:9092'",
		Outcome:  "advertisedListener",
		Code:     codes["_RESOLVE"],
	})
	if len(cases) < 4 {
		t.Fatalf("only %d recorded classifier cases were found, so this test is looking at the wrong fixture", len(cases))
	}
	input, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	harness := `import json, sys
import probe

class Error:
    def __init__(self, code):
        self._code = code
    def code(self):
        return self._code

cases = json.load(sys.stdin)
print(json.dumps({c["name"]: probe.classify(Error(c["code"]), c["captured"].lower()) for c in cases}))
`
	command := exec.Command("python3", "-c", harness)
	command.Env = append(os.Environ(), "PYTHONPATH="+fakeRoot, "PYTHONDONTWRITEBYTECODE=1")
	command.Stdin = bytes.NewReader(input)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("running probe.py's classifier: %v\n%s", err, output)
	}
	var got map[string]string
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatalf("classifier output %q: %v", output, err)
	}
	for _, c := range cases {
		if got[c.Name] != c.Outcome {
			t.Errorf("%s classified as %q, recorded %q (captured %q)", c.Name, got[c.Name], c.Outcome, c.Captured)
		}
	}
}

// TestTheRecordedLogsGiveTheRecordedAnswer runs probe.py's own log readers
// and classifier, through the stand-in confluent_kafka module, against each
// recorded entry that keeps the client's deciding log line: the advertised
// addresses read from that line, and the outcome classify() gives once the
// debug lines, thread names and broker names are removed. The error is the
// generic _TRANSPORT failure every such entry recorded. It makes no
// connection: neither main() nor unreachable() is called.
func TestTheRecordedLogsGiveTheRecordedAnswer(t *testing.T) {
	requirePython(t)
	raw, err := os.ReadFile("testdata/recorded-outcomes.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Outcomes []struct {
			Name       string   `json:"name"`
			Log        string   `json:"log"`
			Outcome    string   `json:"outcome"`
			Advertised []string `json:"advertised"`
		} `json:"outcomes"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	type logged struct {
		Name string `json:"name"`
		Log  string `json:"log"`
	}
	var cases []logged
	for _, recorded := range fixture.Outcomes {
		if recorded.Log != "" {
			cases = append(cases, logged{Name: recorded.Name, Log: recorded.Log})
		}
	}
	if len(cases) < 4 {
		t.Fatalf("only %d recorded entries keep a log, so this test is looking at the wrong fixture", len(cases))
	}
	input, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	harness := `import json, sys
import probe

class Error:
    def code(self):
        return -195
    def __str__(self):
        return "Failed to get metadata: Local: Broker transport failure"

answers = {}
for c in json.load(sys.stdin):
    answers[c["name"]] = {
        "advertised": probe.advertised_list(probe.endpoints_from_log(c["log"])),
        "outcome": probe.classify(Error(), probe.for_classify(c["log"]).lower()),
    }
print(json.dumps(answers))
`
	command := exec.Command("python3", "-c", harness)
	command.Env = append(os.Environ(), "PYTHONPATH="+standInKafka(t, standInCodes()), "PYTHONDONTWRITEBYTECODE=1")
	command.Stdin = bytes.NewReader(input)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("running probe.py's log readers: %v\n%s", err, output)
	}
	var got map[string]struct {
		Advertised []string `json:"advertised"`
		Outcome    string   `json:"outcome"`
	}
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatalf("output %q: %v", output, err)
	}
	for _, recorded := range fixture.Outcomes {
		if recorded.Log == "" {
			continue
		}
		answer, found := got[recorded.Name]
		if !found {
			t.Errorf("%s: no answer", recorded.Name)
			continue
		}
		if !slices.Equal(answer.Advertised, recorded.Advertised) {
			t.Errorf("%s: advertised %q, recorded %q", recorded.Name, answer.Advertised, recorded.Advertised)
		}
		if answer.Outcome != recorded.Outcome {
			t.Errorf("%s: classified as %q, recorded %q", recorded.Name, answer.Outcome, recorded.Outcome)
		}
	}
}
