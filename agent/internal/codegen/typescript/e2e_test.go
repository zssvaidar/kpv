// The end-to-end test against #89's broker (KPV_TEST_KAFKA, PLAINTEXT): a
// generated project, its dependencies installed with npm ci into generated/
// (the test's doing, never the tool's), started with #89's start command
// from the pipeline directory. CLAUDE.md records how it was run.

package typescript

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

// e2eHelper is the test's Kafka side, written into generated/ so its import
// of the client resolves from generated/node_modules. It is test scaffolding
// in a scratch directory, never emitted by the generator.
const e2eHelper = `
import kafka from "@confluentinc/kafka-javascript";

const lib = kafka;
const mode = process.argv[2];

function call(client, method, ...args) {
  return new Promise((resolve, reject) => {
    client[method](...args, (error, result) => {
      if (error) {
        reject(error);
      } else {
        resolve(result);
      }
    });
  });
}

function ready(client) {
  return new Promise((resolve) => {
    client.on("ready", () => resolve());
  });
}

async function consumeOne(client, timeoutMs) {
  client.setDefaultConsumeTimeout(timeoutMs);
  return new Promise((resolve, reject) => {
    client.consume(1, (error, messages) => {
      if (error) {
        reject(error);
        return;
      }
      const found = (messages ?? []).filter((message) => !(message instanceof Error));
      resolve(found.length === 0 ? null : found[0]);
    });
  });
}

async function setup(bootstrap, source, destination, partitions) {
  const admin = lib.AdminClient.create({ "bootstrap.servers": bootstrap });
  await call(admin, "createTopic", { topic: source, num_partitions: 1, replication_factor: 1 }, 30000);
  await call(admin, "createTopic", { topic: destination, num_partitions: Number(partitions), replication_factor: 1 }, 30000);
  admin.disconnect();

  const producer = new lib.HighLevelProducer({ "bootstrap.servers": bootstrap });
  await new Promise((resolve) => {
    producer.on("ready", () => resolve());
    producer.connect({});
  });
  const headers = [{ trace: Buffer.from("t-1") }, { bin: Buffer.from([0, 255]) }];
  for (const value of [
    { kind: "refund", price: 1, quantity: 1 },
    { kind: "order", price: 2.5, quantity: 4 },
  ]) {
    await new Promise((resolve, reject) => {
      producer.produce(
        source,
        -1,
        Buffer.from(JSON.stringify(value)),
        Buffer.from("customer-42"),
        1767225600000,
        headers,
        (error) => (error ? reject(error) : resolve()),
      );
    });
  }
  await call(producer, "flush", 30000);
  await call(producer, "disconnect");
}

async function consume(bootstrap, destination) {
  const consumer = new lib.KafkaConsumer({
    "bootstrap.servers": bootstrap,
    "group.id": "e2e-" + process.pid + "-" + Date.now(),
    "auto.offset.reset": "earliest",
    "enable.auto.commit": false,
  });
  await new Promise((resolve) => {
    consumer.on("ready", () => resolve());
    consumer.connect({});
  });
  consumer.subscribe([destination]);
  const deadline = Date.now() + 90000;
  try {
    for (;;) {
      if (Date.now() > deadline) {
        throw new Error("nothing reached the destination");
      }
      const message = await consumeOne(consumer, 1000);
      if (message === null) {
        continue;
      }
      process.stdout.write(
        JSON.stringify({
          key: message.key.toString("base64"),
          value: JSON.parse(message.value.toString()),
          headers: (message.headers ?? []).map((header) => {
            const name = Object.keys(header)[0];
            return [name, header[name].toString("base64")];
          }),
          partition: message.partition,
          timestamp: message.timestamp,
        }) + "\n",
      );
      const extra = await consumeOne(consumer, 3000);
      if (extra !== null) {
        throw new Error("a second record reached the destination");
      }
      return;
    }
  } finally {
    await call(consumer, "disconnect").catch(() => undefined);
  }
}

async function committed(bootstrap, group, source) {
  const consumer = new lib.KafkaConsumer({
    "bootstrap.servers": bootstrap,
    "group.id": group,
  });
  await new Promise((resolve) => {
    consumer.on("ready", () => resolve());
    consumer.connect({});
  });
  try {
    const topicPartitions = await call(
      consumer,
      "committed",
      [{ topic: source, partition: 0, offset: 0 }],
      30000,
    );
    process.stdout.write(String(topicPartitions[0].offset) + "\n");
  } finally {
    await call(consumer, "disconnect").catch(() => undefined);
  }
}

const runs = { setup, consume, committed };
await runs[mode](...process.argv.slice(3));
`

func TestEndToEndThroughARealBroker(t *testing.T) {
	broker := os.Getenv("KPV_TEST_KAFKA")
	if broker == "" {
		t.Skip("KPV_TEST_KAFKA is not set; the end-to-end test needs #89's broker (internal/runtimecontract/CLAUDE.md)")
	}
	node := nodeBinary(t)
	npm, err := exec.LookPath("npm")
	if err != nil {
		t.Skip("npm is not on PATH; the end-to-end test installs the generated dependencies with it")
	}
	suffix := fmt.Sprint(time.Now().UnixNano())
	source, destination := "e2e-in-"+suffix, "e2e-out-"+suffix
	const partitions = 3
	document := fmt.Sprintf(`{
	  "id": "e2e", "language": "typescript",
	  "source": {"id": "in", "type": "kafkaSource", "topic": %q, "autoOffsetReset": "earliest"},
	  "destination": {"id": "out", "type": "kafkaDestination", "topic": %q},
	  "runtimeConfiguration": {"networkMode": "host"},
	  "processingSteps": [
	    {"id": "orders", "type": "filter", "configuration": {"expression": "kind == 'order'"}},
	    {"id": "total", "type": "transform", "configuration": {"mappings": [{"targetField": "total", "expression": "price * quantity"}]}},
	    {"id": "mark", "type": "customCode", "configuration": {"entrypoint": "mark"}, "customCode": {"path": "src/steps.ts"}}
	  ]}`, source, destination)
	p := newProject(t, []byte(document), map[string]string{
		"src/steps.ts": "import type { Message } from \"../generated/kpv.ts\";\n\nexport function mark(message: Message): Message {\n  (message.value as Record<string, unknown>).by = \"custom\";\n  return message;\n}\n",
		"package.json": "{ \"type\": \"module\", \"private\": true }\n",
	})
	model := parse(t, []byte(document))
	p.generateOK(t, model)

	// The test installs the dependencies, never the tool.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	install := exec.CommandContext(ctx, npm, "ci", "--prefix", "generated")
	install.Dir = p.pipe
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("npm ci: %v\n%s", err, out)
	}
	helper := filepath.Join(p.pipe, "generated", "e2e-helper.mjs")
	writeFile(t, helper, e2eHelper)
	var runtimeStderr bytes.Buffer
	kafka := func(args ...string) []byte {
		t.Helper()
		command := exec.Command(node, append([]string{helper}, args...)...)
		command.Dir = t.TempDir()
		var stderr bytes.Buffer
		command.Stderr = &stderr
		out, err := command.Output()
		if err != nil {
			t.Fatalf("e2e-helper.mjs %s: %v\n%s\nthe runtime's stderr:\n%s", args[0], err, stderr.Bytes(), runtimeStderr.String())
		}
		return out
	}
	kafka("setup", broker, source, destination, fmt.Sprint(partitions))

	runtime := exec.CommandContext(ctx, node, "generated/main.ts")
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
