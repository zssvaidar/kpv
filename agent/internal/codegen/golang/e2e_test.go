// The end-to-end test against #89's broker (KPV_TEST_KAFKA, PLAINTEXT): a
// generated project, its modules downloaded by the test in generated/,
// started with #89's start command from the pipeline directory.
// CLAUDE.md records how it was run.

package golang

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	rc "github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

// toolEnv is what the go tool needs beyond the given variables, with the
// parent's own GOPROXY kept (downloading is the test's doing, and needs
// the network the parent configured).
func toolEnv(environment map[string]string) []string {
	base := map[string]string{}
	for _, name := range []string{"PATH", "HOME", "GOPATH", "GOMODCACHE", "GOCACHE", "GOTOOLCHAIN", "GOENV", "GOPROXY", "TMPDIR", "XDG_CACHE_HOME"} {
		if value, ok := os.LookupEnv(name); ok {
			base[name] = value
		}
	}
	for name, value := range environment {
		base[name] = value
	}
	names := make([]string, 0, len(base))
	for name := range base {
		names = append(names, name)
	}
	env := make([]string, 0, len(names))
	for _, name := range names {
		env = append(env, name+"="+base[name])
	}
	return env
}

// runtimeChildPid is the runtime process `go run` started: go run is a
// launcher and does not forward SIGTERM to it, so the test signals the
// child directly — the process a built image would run itself.
func runtimeChildPid(t *testing.T, parent int) int {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		entries, err := os.ReadDir("/proc")
		if err == nil {
			for _, entry := range entries {
				pid, err := strconv.Atoi(entry.Name())
				if err != nil {
					continue
				}
				stat, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
				if err != nil {
					continue
				}
				fields := strings.Fields(string(stat))
				if len(fields) > 3 {
					if ppid, err := strconv.Atoi(fields[3]); err == nil && ppid == parent {
						return pid
					}
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("go run (%d) started no child process", parent)
	return 0
}

func TestEndToEndThroughARealBroker(t *testing.T) {
	broker := os.Getenv("KPV_TEST_KAFKA")
	if broker == "" {
		t.Skip("KPV_TEST_KAFKA is not set; the end-to-end test needs #89's broker (internal/runtimecontract/CLAUDE.md)")
	}
	goBin := goToolchain(t)
	suffix := fmt.Sprint(time.Now().UnixNano())
	source, destination := "e2e-in-"+suffix, "e2e-out-"+suffix
	const partitions = 3
	document := fmt.Sprintf(`{
	  "id": "e2e", "language": "go",
	  "source": {"id": "in", "type": "kafkaSource", "topic": %q, "autoOffsetReset": "earliest"},
	  "destination": {"id": "out", "type": "kafkaDestination", "topic": %q},
	  "runtimeConfiguration": {"networkMode": "host"},
	  "processingSteps": [
	    {"id": "orders", "type": "filter", "configuration": {"expression": "kind == 'order'"}},
	    {"id": "total", "type": "transform", "configuration": {"mappings": [{"targetField": "total", "expression": "price * quantity"}]}},
	    {"id": "mark", "type": "customCode", "configuration": {"entrypoint": "Mark"}, "customCode": {"path": "src/steps.go"}}
	  ]}`, source, destination)
	p := newProject(t, []byte(document), map[string]string{
		"src/steps.go": "package src\n\nimport (\n\t\"context\"\n\n\t\"kpv.local/runtime/kpv\"\n)\n\nfunc Mark(ctx context.Context, m *kpv.Message) (*kpv.Message, error) {\n\tm.Value.(map[string]any)[\"by\"] = \"custom\"\n\treturn m, nil\n}\n",
		"go.mod":       "module kpv.local/user\n\ngo 1.27.3\n",
	})
	p.generateOK(t, parse(t, []byte(document)))

	// The test installs the dependencies, never the tool.
	generatedDir := filepath.Join(p.pipe, "generated")
	download := exec.Command(goBin, "mod", "download")
	download.Dir = generatedDir
	download.Env = toolEnv(nil)
	if out, err := download.CombinedOutput(); err != nil {
		t.Fatalf("go mod download: %v\n%s", err, out)
	}
	// The emitted module compiles read-only once downloaded: go.sum is
	// complete as generated.
	build := exec.Command(goBin, "build", "-C", generatedDir, "-mod=readonly", "-o", filepath.Join(t.TempDir(), "runtimebin"), ".")
	build.Env = toolEnv(nil)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build -mod=readonly: %v\n%s", err, out)
	}

	// The Kafka side helper: its own module, reusing the generated
	// go.mod/go.sum under another module name.
	helperDir := filepath.Join(t.TempDir(), "e2ehelper")
	helperSource, err := os.ReadFile(testdataPath(t, "e2e/main.go.txt"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(helperDir, "main.go"), string(helperSource))
	generatedMod, err := os.ReadFile(filepath.Join(generatedDir, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	helperMod := strings.Replace(string(generatedMod), "module kpv.local/runtime", "module kpv.local/e2ehelper", 1)
	writeFile(t, filepath.Join(helperDir, "go.mod"), helperMod)
	generatedSum, err := os.ReadFile(filepath.Join(generatedDir, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(helperDir, "go.sum"), string(generatedSum))
	helperBuild := exec.Command(goBin, "build", "-o", filepath.Join(helperDir, "e2ehelper"), ".")
	helperBuild.Dir = helperDir
	helperBuild.Env = append(toolEnv(nil), "GOFLAGS=-mod=mod")
	if out, err := helperBuild.CombinedOutput(); err != nil {
		t.Fatalf("building the e2e helper: %v\n%s", err, out)
	}
	helper := filepath.Join(helperDir, "e2ehelper")

	var runtimeStderr bytes.Buffer
	var runtimeStderrMu sync.Mutex
	kafka := func(args ...string) []byte {
		t.Helper()
		command := exec.Command(helper, args...)
		var stderr bytes.Buffer
		command.Stderr = &stderr
		out, err := command.Output()
		if err != nil {
			runtimeStderrMu.Lock()
			stderrText := runtimeStderr.String()
			runtimeStderrMu.Unlock()
			t.Fatalf("e2ehelper %s: %v\n%s\nthe runtime's stderr:\n%s", args[0], err, stderr.Bytes(), stderrText)
		}
		return out
	}
	kafka("setup", broker, source, destination, fmt.Sprint(partitions))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	runtime := exec.CommandContext(ctx, goBin, "run", "-C", generatedDir, ".")
	runtime.Dir = p.pipe
	runtime.Env = toolEnv(map[string]string{
		rc.SourceBootstrapServers:      broker,
		rc.DestinationBootstrapServers: broker,
		"GOWORK":                       filepath.Join(generatedDir, "go.work"),
	})
	runtime.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := runtime.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	runtime.Stderr = &lockedBuffer{buf: &runtimeStderr, mu: &runtimeStderrMu}
	if err := runtime.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-runtime.Process.Pid, syscall.SIGKILL)
	})
	var lines []map[string]any
	var mu sync.Mutex
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			var line map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &line); err != nil {
				line = map[string]any{"notJSON": scanner.Text()}
			}
			mu.Lock()
			lines = append(lines, line)
			mu.Unlock()
		}
	}()

	var got struct {
		Key       string     `json:"key"`
		Value     any        `json:"value"`
		Headers   [][]string `json:"headers"`
		Partition int32      `json:"partition"`
		Timestamp int64      `json:"timestamp"`
	}
	consumed := kafka("consume", broker, destination)
	if err := json.Unmarshal(consumed, &got); err != nil {
		t.Fatalf("consume: %v: %s", err, consumed)
	}
	key := []byte("customer-42")
	if decodedKey, _ := base64.StdEncoding.DecodeString(got.Key); !bytes.Equal(decodedKey, key) {
		t.Errorf("key %q", decodedKey)
	}
	wantValue := map[string]any{"kind": "order", "price": 2.5, "quantity": float64(4), "total": float64(10), "by": "custom"}
	if !reflect.DeepEqual(got.Value, wantValue) {
		t.Errorf("value %v, want %v", got.Value, wantValue)
	}
	wantHeaders := [][]string{{"trace", base64.StdEncoding.EncodeToString([]byte("t-1"))}, {"bin", "AP8="}}
	if !reflect.DeepEqual(got.Headers, wantHeaders) {
		t.Errorf("headers %v, want %v", got.Headers, wantHeaders)
	}
	if want := (murmur2(key) & 0x7fffffff) % partitions; got.Partition != want {
		t.Errorf("partition %d, want murmur2's %d", got.Partition, want)
	}
	if got.Timestamp != 1767225600000 {
		t.Errorf("timestamp %d", got.Timestamp)
	}

	child := runtimeChildPid(t, runtime.Process.Pid)
	if err := syscall.Kill(child, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-done
	err = runtime.Wait()
	runtimeStderrMu.Lock()
	stderrText := runtimeStderr.String()
	runtimeStderrMu.Unlock()
	if code := runtime.ProcessState.ExitCode(); code != rc.ExitStopped {
		t.Fatalf("exit code %d (%v)\nstderr:\n%s", code, err, stderrText)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(lines) < 3 || lines[0]["event"] != "startup" || lines[len(lines)-2]["event"] != "stopping" ||
		lines[len(lines)-1]["event"] != "stopped" || lines[len(lines)-1]["exitCode"] != float64(0) {
		t.Errorf("the log lines are %v", lines)
	}
	committed := strings.TrimSpace(string(kafka("committed", broker, rc.DefaultConsumerGroup("e2e"), source)))
	if committed != "2" {
		t.Errorf("the committed source offset is %s, want 2 (both messages final)", committed)
	}
}

type lockedBuffer struct {
	buf *bytes.Buffer
	mu  *sync.Mutex
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// murmur2 is Kafka's Java client hash, the reference runtimecontract's
// cases_test.go holds the partitioning vectors against.
func murmur2(data []byte) int32 {
	const seed uint32 = 0x9747b28c
	const m uint32 = 0x5bd1e995
	n := len(data)
	h := seed ^ uint32(n)
	for i := 0; i+4 <= n; i += 4 {
		k := uint32(data[i]) | uint32(data[i+1])<<8 | uint32(data[i+2])<<16 | uint32(data[i+3])<<24
		k *= m
		k ^= k >> 24
		k *= m
		h *= m
		h ^= k
	}
	tail := n &^ 3
	switch n % 4 {
	case 3:
		h ^= uint32(data[tail+2]) << 16
		fallthrough
	case 2:
		h ^= uint32(data[tail+1]) << 8
		fallthrough
	case 1:
		h ^= uint32(data[tail])
		h *= m
	}
	h ^= h >> 13
	h *= m
	h ^= h >> 15
	return int32(h)
}
