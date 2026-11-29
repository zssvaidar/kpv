// The end-to-end test against #89's broker (KPV_TEST_KAFKA, PLAINTEXT): a
// generated project, its requirements installed into a virtual environment
// in the scratch directory, started with #89's start command from the
// pipeline directory. CLAUDE.md records how it was run.

package python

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
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	rc "github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

func TestEndToEndThroughARealBroker(t *testing.T) {
	broker := os.Getenv("KPV_TEST_KAFKA")
	if broker == "" {
		t.Skip("KPV_TEST_KAFKA is not set; the end-to-end test needs #89's broker (internal/runtimecontract/CLAUDE.md)")
	}
	interpreter := python3(t)
	suffix := fmt.Sprint(time.Now().UnixNano())
	source, destination := "e2e-in-"+suffix, "e2e-out-"+suffix
	const partitions = 3
	document := fmt.Sprintf(`{
	  "id": "e2e", "language": "python",
	  "source": {"id": "in", "type": "kafkaSource", "topic": %q, "autoOffsetReset": "earliest"},
	  "destination": {"id": "out", "type": "kafkaDestination", "topic": %q},
	  "runtimeConfiguration": {"networkMode": "host"},
	  "processingSteps": [
	    {"id": "orders", "type": "filter", "configuration": {"expression": "kind == 'order'"}},
	    {"id": "total", "type": "transform", "configuration": {"mappings": [{"targetField": "total", "expression": "price * quantity"}]}},
	    {"id": "mark", "type": "customCode", "configuration": {"entrypoint": "mark"}, "customCode": {"path": "src/steps.py"}}
	  ]}`, source, destination)
	p := newProject(t, []byte(document), map[string]string{
		"src/steps.py": "def mark(message):\n    message.value[\"by\"] = \"custom\"\n    return message\n",
	})
	model := parse(t, []byte(document))
	p.generateOK(t, model)

	// The test installs the dependencies, never the tool.
	scratch := t.TempDir()
	venv := filepath.Join(scratch, "venv")
	if out, err := exec.Command(interpreter, "-m", "venv", venv).CombinedOutput(); err != nil {
		// No ensurepip (Debian without python3-venv): the system pip
		// installs into the environment instead.
		t.Logf("venv with pip failed (%v: %s); using --without-pip --system-site-packages", err, out)
		if out, err := exec.Command(interpreter, "-m", "venv", "--without-pip", "--system-site-packages", venv).CombinedOutput(); err != nil {
			t.Fatalf("venv: %v\n%s", err, out)
		}
	}
	python := filepath.Join(venv, "bin", "python")
	install := exec.Command(python, "-m", "pip", "install", "-q", "-r", filepath.Join(p.pipe, "generated", "requirements.txt"))
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("pip install: %v\n%s", err, out)
	}
	helper := testdataPath(t, "e2e.py")
	var runtimeStderr bytes.Buffer
	kafka := func(args ...string) []byte {
		t.Helper()
		command := exec.Command(python, append([]string{helper}, args...)...)
		var stderr bytes.Buffer
		command.Stderr = &stderr
		out, err := command.Output()
		if err != nil {
			t.Fatalf("e2e.py %s: %v\n%s\nthe runtime's stderr:\n%s", args[0], err, stderr.Bytes(), runtimeStderr.String())
		}
		return out
	}
	kafka("setup", broker, source, destination, fmt.Sprint(partitions))

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	runtime := exec.CommandContext(ctx, python, "-m", "generated")
	runtime.Dir = p.pipe
	runtime.Env = []string{
		rc.SourceBootstrapServers + "=" + broker,
		rc.DestinationBootstrapServers + "=" + broker,
	}
	stdout, err := runtime.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	runtime.Stderr = &runtimeStderr
	if err := runtime.Start(); err != nil {
		t.Fatal(err)
	}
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

	if err := runtime.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	<-done
	err = runtime.Wait()
	if code := runtime.ProcessState.ExitCode(); code != rc.ExitStopped {
		t.Fatalf("exit code %d (%v)\nstderr:\n%s", code, err, runtimeStderr.String())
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
