// The two-broker deploy end-to-end (#32, #68's headline): a real Python
// pipeline — the real Python runtime generator, the real compose
// generator and #20's real image generator (landed as #156 during this
// build and rechecked at push; wired in cmd/agent's and this test's
// selection alike) — deployed by the real deploy operation, moving one
// keyed, headered message from a
// source connection's broker to a destination connection's, a different
// broker, through a filter, a transform and custom code; then a recreate
// (#33), after which the new container continues in the same consumer
// group, and a stop. Gated on
// KPV_TEST_DOCKER and KPV_TEST_KAFKA, the #89 broker (see
// internal/runtimecontract/CLAUDE.md for starting it); the destination
// broker is a second container this test starts itself. The exact
// commands and versions are in CLAUDE.md.
//
// A value with $, #, =, quotes and spaces rides a hand-set .env line
// into the container and is asserted byte-for-byte from inside it —
// the test compares bytes and reports only lengths on a mismatch,
// never the value.

package deploy

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	imagepkg "github.com/zssvaidar/kpv/agent/internal/codegen/image"
	pythonpkg "github.com/zssvaidar/kpv/agent/internal/codegen/python"
)

const kafkaImage = "apache/kafka:4.4.0@sha256:833b867a9585a141da455dc2b57431c65cbccb27f11c91f694444cca9f777e0f"

const e2ePipelineYAML = `id: orders
language: python
source:
  id: source
  type: kafkaSource
  topic: orders.in
  connection: src-conn
destination:
  id: destination
  type: kafkaDestination
  topic: orders.out
  connection: dst-conn
processingSteps:
  - id: keep
    type: filter
    configuration:
      expression: keep
  - id: total
    type: transform
    configuration:
      mappings:
        - targetField: total
          expression: amount * 2
  - id: enrich
    type: customCode
    configuration:
      entrypoint: Enrich
    customCode:
      path: src/steps.py
runtimeConfiguration:
  networkMode: docker
`

const e2eStepsPY = `def Enrich(message):
    message.value["enriched"] = True
    message.headers.append(("x-enriched", b"1"))
    return message
`

// probeValue is the special-character value asserted inside the
// container; probeLine is the .env user line carrying it, escaped the
// way secrets' writer escapes a value ($, " and \ each escaped).
const (
	probeValue = "probe $val #tag a=b \"quoted\" end"
	probeLine  = "KPV_PROBE=\"probe \\$val #tag a=b \\\"quoted\\\" end\"\n"
)

func requireBrokerE2E(t *testing.T) string {
	t.Helper()
	kafka := os.Getenv("KPV_TEST_KAFKA")
	if os.Getenv("KPV_TEST_DOCKER") == "" || kafka == "" {
		t.Skip("the two-broker deploy e2e needs both KPV_TEST_DOCKER and KPV_TEST_KAFKA set (see CLAUDE.md); skipping")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker on PATH for the two-broker deploy e2e")
	}
	return kafka
}

// runKafkaCLI runs one kafka-* tool one-off on the host network,
// returning its output. The error names only the tool.
func runKafkaCLI(t *testing.T, tool string, args ...string) (string, error) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Minute)
	defer stop()
	full := append([]string{"run", "--rm", "--network", "host", "--entrypoint", tool, kafkaImage}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	return listener.Addr().(*net.TCPAddr).Port
}

// containerBootstrap prepares the address the deployed container will
// dial for a loopback-published broker (the #89 harness publishes
// 127.0.0.1 only, and its image advertises localhost:9092): a forwarder
// on the host network, bound to the docker bridge gateway address,
// into the loopback broker. It answers the container address (the
// original loopback address, which a sidecar in the container's
// network namespace will listen on — see startLoopbackSidecar) and the
// gateway address the sidecar forwards to. A non-loopback address
// needs neither and answers itself with an empty gateway. The
// forwarder, when started, is removed with the test.
func containerBootstrap(t *testing.T, broker string) (forContainer, gatewayTarget string) {
	t.Helper()
	host, port, err := net.SplitHostPort(broker)
	if err != nil {
		t.Fatalf("the broker address %q is not host:port", broker)
	}
	if host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return broker, ""
	}
	gateway := bridgeGateway(t)
	forwardPort := freePort(t)
	name := fmt.Sprintf("kpv32-e2e-fwd-%d", time.Now().UnixNano()%100000000)
	runDocker(t, ".", "run", "-d", "--rm", "--name", name, "--network", "host",
		"--entrypoint", "python3", "python:3.12-slim", "-c", forwarderScript, gateway, strconv.Itoa(forwardPort), "127.0.0.1", port)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	translated := net.JoinHostPort(gateway, strconv.Itoa(forwardPort))
	for deadline := time.Now().Add(time.Minute); ; {
		conn, err := net.DialTimeout("tcp", translated, 2*time.Second)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the bridge forwarder to the loopback broker never answered")
		}
		time.Sleep(time.Second)
	}
	return broker, translated
}

func bridgeGateway(t *testing.T) string {
	t.Helper()
	gateway := strings.TrimSpace(runDocker(t, ".", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}"))
	if gateway == "" {
		t.Fatal("docker's bridge network has no gateway to reach a loopback broker from the container")
	}
	return gateway
}

// startLoopbackSidecar listens in the deployed container's own network
// namespace on the loopback broker's port and on 9092 (the port the
// #89 image advertises whatever it is published on), forwarding both
// to the gateway forwarder. The runtime's metadata answer sends it to
// localhost:9092 — itself — so this is what makes that answer land on
// the broker. Removed with the test.
func startLoopbackSidecar(t *testing.T, container, gatewayTarget, broker string) {
	t.Helper()
	if gatewayTarget == "" {
		return
	}
	_, port, err := net.SplitHostPort(broker)
	if err != nil {
		t.Fatal(err)
	}
	ports := []string{port}
	if port != "9092" {
		ports = append(ports, "9092")
	}
	gatewayHost, gatewayPort, err := net.SplitHostPort(gatewayTarget)
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"run", "-d", "--rm", "--name", fmt.Sprintf("kpv32-e2e-side-%d", time.Now().UnixNano()%100000000),
		"--network", "container:" + container, "--entrypoint", "python3", "python:3.12-slim",
		"-c", multiForwarderScript, gatewayHost, gatewayPort}, ports...)
	name := args[4]
	runDocker(t, ".", args...)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
}

const multiForwarderScript = `import socket, sys, threading
dst_ip, dst_port = sys.argv[1], int(sys.argv[2])
def pipe(a, b):
    try:
        while True:
            data = a.recv(65536)
            if not data:
                break
            b.sendall(data)
    except OSError:
        pass
    finally:
        try:
            b.shutdown(socket.SHUT_WR)
        except OSError:
            pass
def serve(bind_port):
    srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
    srv.bind(("0.0.0.0", bind_port))
    srv.listen(50)
    while True:
        client, _ = srv.accept()
        upstream = socket.create_connection((dst_ip, dst_port))
        threading.Thread(target=pipe, args=(client, upstream), daemon=True).start()
        threading.Thread(target=pipe, args=(upstream, client), daemon=True).start()
for p in sys.argv[3:]:
    threading.Thread(target=serve, args=(int(p),), daemon=True).start()
threading.Event().wait()
`

const forwarderScript = `import socket, sys, threading
bind_ip, bind_port, dst_ip, dst_port = sys.argv[1], int(sys.argv[2]), sys.argv[3], int(sys.argv[4])
srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind((bind_ip, bind_port))
srv.listen(50)
def pipe(a, b):
    try:
        while True:
            data = a.recv(65536)
            if not data:
                break
            b.sendall(data)
    except OSError:
        pass
    finally:
        try:
            b.shutdown(socket.SHUT_WR)
        except OSError:
            pass
while True:
    client, _ = srv.accept()
    upstream = socket.create_connection((dst_ip, dst_port))
    threading.Thread(target=pipe, args=(client, upstream), daemon=True).start()
    threading.Thread(target=pipe, args=(upstream, client), daemon=True).start()
`

func TestDeployTwoBrokerEndToEnd(t *testing.T) {
	sourceBroker := requireBrokerE2E(t)
	// What the deployed container dials for the source broker, and the
	// gateway forwarder a sidecar in its namespace will chain to (see
	// containerBootstrap and startLoopbackSidecar).
	sourceForContainer, sourceGateway := containerBootstrap(t, sourceBroker)

	// The destination broker: a second PLAINTEXT container of our own,
	// removed when the test ends. Published on all interfaces, dialed
	// at the bridge gateway as the container reaches it, and advertised
	// at that same address so the container's metadata answer agrees
	// with its bootstrap address.
	destPort := freePort(t)
	destBroker := "127.0.0.1:" + strconv.Itoa(destPort)
	destForContainer := net.JoinHostPort(bridgeGateway(t), strconv.Itoa(destPort))
	secondName := fmt.Sprintf("kpv32-e2e-kafka-%d", time.Now().UnixNano()%100000000)
	// The full KRaft env set flips the image from its template config
	// (advertised localhost:9092) to this one, advertised at the gateway
	// address the container dials. Without KAFKA_NODE_ID and friends the
	// image refuses to start at all.
	runDocker(t, ".", "run", "-d", "--rm", "--name", secondName,
		"-e", "KAFKA_NODE_ID=1",
		"-e", "KAFKA_PROCESS_ROLES=broker,controller",
		"-e", "KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9093",
		"-e", "KAFKA_LISTENERS=PLAINTEXT://:9092,CONTROLLER://:9093",
		"-e", "KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://"+destForContainer,
		"-e", "KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER",
		"-e", "KAFKA_LISTENER_SECURITY_PROTOCOL_MAP=CONTROLLER:PLAINTEXT,PLAINTEXT:PLAINTEXT",
		"-e", "KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1",
		"-e", "KAFKA_TRANSACTION_STATE_LOG_REPLICATION_FACTOR=1",
		"-e", "KAFKA_TRANSACTION_STATE_LOG_MIN_ISR=1",
		"-e", "CLUSTER_ID=5L6g3nShT-eMCtK--X86sw",
		"-p", strconv.Itoa(destPort)+":9092", kafkaImage)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", secondName).Run() })
	for deadline := time.Now().Add(3 * time.Minute); ; {
		cmd := exec.Command("docker", "exec", secondName, "/opt/kafka/bin/kafka-topics.sh", "--bootstrap-server", "localhost:9092", "--list")
		if out, err := cmd.CombinedOutput(); err == nil {
			_ = out
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the second broker never answered")
		}
		time.Sleep(time.Second)
	}
	if _, err := runKafkaCLI(t, "/opt/kafka/bin/kafka-topics.sh",
		"--bootstrap-server", sourceBroker, "--create", "--if-not-exists", "--topic", "orders.in", "--partitions", "3"); err != nil {
		t.Fatal("creating orders.in on the source broker failed")
	}
	if _, err := runKafkaCLI(t, "/opt/kafka/bin/kafka-topics.sh",
		"--bootstrap-server", destBroker, "--create", "--if-not-exists", "--topic", "orders.out", "--partitions", "3"); err != nil {
		t.Fatal("creating orders.out on the destination broker failed")
	}

	tree := newDeployTreeWith(t, pythonpkg.New(), imagepkg.New())
	cleanupProject(t, tree)
	tree.createConnection(t, map[string]any{"name": "src-conn", "bootstrapServers": []string{sourceForContainer}, "securityProtocol": "PLAINTEXT"})
	tree.createConnection(t, map[string]any{"name": "dst-conn", "bootstrapServers": []string{destForContainer}, "securityProtocol": "PLAINTEXT"})
	if err := os.MkdirAll(tree.pipe+"/src", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tree.pipe+"/src/steps.py", []byte(e2eStepsPY), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tree.pipe+"/pipeline.yaml", []byte(e2ePipelineYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tree.pipe+"/.env", []byte(probeLine), 0o600); err != nil {
		t.Fatal(err)
	}

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("the deploy did not complete cleanly: problem kind %s, steps %+v", report.Problem.Kind, report.Steps)
	}
	ids := composePs(t, tree)
	if len(ids) != 1 {
		t.Fatalf("the project has %d containers, want 1", len(ids))
	}
	container := ids[0]
	if state := strings.TrimSpace(runDocker(t, tree.pipe, "inspect", "--format", "{{.State.Status}}", container)); state != "running" {
		// The runtime's own log lines never carry a value (#89), so the
		// tail is safe to show when diagnosing a container that died.
		t.Fatalf("the deployed container is %s, want running; its last log lines:\n%s",
			state, runDocker(t, tree.pipe, "logs", "--tail", "5", container))
	}

	// The special-character value, byte-for-byte from inside the
	// container. A mismatch reports lengths only.
	execOut, err := exec.Command("docker", "exec", container, "printenv", "KPV_PROBE").Output()
	if err != nil {
		t.Fatalf("printenv in the deployed container failed: %v", err)
	}
	if got := strings.TrimSuffix(string(execOut), "\n"); got != probeValue {
		t.Errorf("the probe value in the container differs in length: got %d bytes, want %d (first difference at byte %d)",
			len(got), len(probeValue), firstDiff(got, probeValue))
	}

	// The loopback sidecar, for the source broker's advertised
	// localhost answer (see startLoopbackSidecar).
	startLoopbackSidecar(t, container, sourceGateway, sourceBroker)

	// Wait until the runtime has joined its default consumer group, so
	// the produced record is not skipped by a latest reset.
	waitGroup(t, sourceBroker, "kpv-orders", "orders.in")

	// Produce through the deployed image (it carries confluent-kafka),
	// keyed, with a header, murmur2 partitioning as the runtime uses.
	image := tree.project() + ":latest"
	// The log-end offset of the produced record's partition, read
	// before producing: the committed-offset expectation below is
	// relative to it (before+1), so this test re-runs against a reused
	// broker — whose orders.in topic (--if-not-exists above) and
	// kpv-orders group already hold an earlier run's record — instead
	// of presuming a fresh broker's offset 1.
	before := logEndOffset(t, image, sourceBroker, "orders.in", "1")
	producer := `import sys
from confluent_kafka import Producer
bootstrap, topic, key = sys.argv[1], sys.argv[2], sys.argv[3]
p = Producer({"bootstrap.servers": bootstrap, "partitioner": "murmur2_random"})
seen = []
def cb(err, msg):
    seen.append((err, msg.partition() if msg else -1))
p.produce(topic, key=key.encode(), value=b'{"keep": true, "amount": 21}', headers=[("h1", b"v1")], callback=cb)
if p.flush(30) or not seen or seen[0][0] is not None:
    sys.exit(3)
print(seen[0][1])
`
	partOut, err := runInImage(t, image, producer, sourceBroker, "orders.in", "order-1")
	if err != nil {
		t.Fatalf("the producer failed")
	}
	// #89's partitioning vectors: key order-1 over 3 partitions is 1.
	if strings.TrimSpace(partOut) != "1" {
		t.Errorf("the producer put order-1 on partition %s, want 1 (#89's vector)", strings.TrimSpace(partOut))
	}

	consumer := `import sys, json, base64, time
from confluent_kafka import Consumer
bootstrap, topic, group = sys.argv[1], sys.argv[2], sys.argv[3]
c = Consumer({"bootstrap.servers": bootstrap, "group.id": group, "auto.offset.reset": "earliest", "enable.auto.commit": False})
c.subscribe([topic])
deadline = time.time() + 120
while time.time() < deadline:
    msg = c.poll(2.0)
    if msg is None or msg.error():
        continue
    rec = {"key": base64.b64encode(msg.key()).decode() if msg.key() is not None else None,
           "value": msg.value().decode(),
           "headers": [[k, base64.b64encode(v).decode() if v is not None else None] for k, v in msg.headers()],
           "partition": msg.partition(), "offset": msg.offset()}
    print(json.dumps(rec))
    c.close()
    sys.exit(0)
sys.exit(4)
`
	group := fmt.Sprintf("kpv32-e2e-check-%d", time.Now().UnixNano()%100000000)
	recordOut, err := runInImage(t, image, consumer, destBroker, "orders.out", group)
	if err != nil {
		t.Fatal("the destination consumer saw no record in 120s")
	}
	assertRecord(t, recordOut)

	// The committed offset under the pipeline's default consumer
	// group: log-end before producing, plus the one produced record.
	waitOffset(t, sourceBroker, "kpv-orders", "orders.in", "1", strconv.FormatInt(before+1, 10))

	// Recreate: a new container, which must read on in the same group.
	report, err = tree.deploy.Recreate(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("the recreate did not complete cleanly: problem kind %s, steps %+v", report.Problem.Kind, report.Steps)
	}
	ids = composePs(t, tree)
	if len(ids) != 1 {
		t.Fatalf("the project has %d containers after the recreate, want 1", len(ids))
	}
	if ids[0] == container {
		t.Fatal("the recreate kept the old container, want a new one")
	}
	// The first sidecar lived in the old container's network namespace.
	startLoopbackSidecar(t, ids[0], sourceGateway, sourceBroker)

	// One more record with the same key, so on the same partition. The
	// group already holds a committed offset there, so there is no reset
	// to wait out. What is asserted is that the group's offset passes the
	// new record, not that nothing was processed twice: a restart may
	// repeat a message.
	partOut, err = runInImage(t, image, producer, sourceBroker, "orders.in", "order-1")
	if err != nil {
		t.Fatal("the producer failed after the recreate")
	}
	if strings.TrimSpace(partOut) != "1" {
		t.Errorf("the producer put order-1 on partition %s after the recreate, want 1", strings.TrimSpace(partOut))
	}
	waitOffset(t, sourceBroker, "kpv-orders", "orders.in", "1", strconv.FormatInt(before+2, 10))

	// The stop: compose's down stops the container (the runtime's 10s
	// SIGTERM rule) and removes it.
	report, err = tree.deploy.Down(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Errorf("the stop did not complete cleanly: problem kind %s, steps %+v", report.Problem.Kind, report.Steps)
	}
	if ids := composePs(t, tree); len(ids) != 0 {
		t.Errorf("%d containers remain after down, want none", len(ids))
	}
}

func firstDiff(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	if len(a) == len(b) {
		return -1
	}
	return min(len(a), len(b))
}

func runInImage(t *testing.T, image, script string, args ...string) (string, error) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Minute)
	defer stop()
	full := append([]string{"run", "--rm", "--network", "host", "--entrypoint", "python3", image, "-c", script}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

type consumedRecord struct {
	Key       string           `json:"key"`
	Value     string           `json:"value"`
	Headers   [][2]interface{} `json:"headers"`
	Partition int              `json:"partition"`
	Offset    int64            `json:"offset"`
}

func assertRecord(t *testing.T, out string) {
	t.Helper()
	line := strings.TrimSpace(out)
	if idx := strings.LastIndex(line, "\n"); idx >= 0 {
		line = line[idx+1:]
	}
	var record consumedRecord
	if err := json.Unmarshal([]byte(line), &record); err != nil {
		t.Fatalf("the consumer's record did not parse")
	}
	key, err := base64.StdEncoding.DecodeString(record.Key)
	if err != nil || string(key) != "order-1" {
		t.Errorf("the record's key is not order-1")
	}
	if record.Partition != 1 {
		t.Errorf("the record is on partition %d, want 1 (murmur2 of order-1 over 3, #89's vector)", record.Partition)
	}
	var value map[string]interface{}
	if err := json.Unmarshal([]byte(record.Value), &value); err != nil {
		t.Fatalf("the record's value is not the transformed JSON")
	}
	if value["total"] != float64(42) {
		t.Errorf("the transform did not run (total is not 42)")
	}
	if value["enriched"] != true {
		t.Errorf("the custom code step did not run")
	}
	if value["keep"] != true || value["amount"] != float64(21) {
		t.Errorf("the original fields did not survive")
	}
	headers := map[string]string{}
	for _, h := range record.Headers {
		name, _ := h[0].(string)
		encoded, _ := h[1].(string)
		decoded, _ := base64.StdEncoding.DecodeString(encoded)
		headers[name] = string(decoded)
	}
	if headers["h1"] != "v1" {
		t.Errorf("the produced header did not survive")
	}
	if headers["x-enriched"] != "1" {
		t.Errorf("the custom code step's header is absent")
	}
}

// logEndOffset reads one partition's log-end offset (the next offset
// to be written) through the deployed image, which carries
// confluent-kafka — the same harness the producer and consumer below
// use — under its own throwaway group so the read touches no group
// the test asserts on.
func logEndOffset(t *testing.T, image, bootstrap, topic, partition string) int64 {
	t.Helper()
	script := `import sys
from confluent_kafka import Consumer, TopicPartition
c = Consumer({"bootstrap.servers": sys.argv[1], "group.id": "kpv32-e2e-offset-read", "enable.auto.commit": False})
low, high = c.get_watermark_offsets(TopicPartition(sys.argv[2], int(sys.argv[3])))
c.close()
print(high)
`
	out, err := runInImage(t, image, script, bootstrap, topic, partition)
	if err != nil {
		t.Fatal("reading the log-end offset before producing failed")
	}
	line := strings.TrimSpace(out)
	if idx := strings.LastIndex(line, "\n"); idx >= 0 {
		line = strings.TrimSpace(line[idx+1:])
	}
	high, err := strconv.ParseInt(line, 10, 64)
	if err != nil {
		t.Fatalf("the log-end offset read answered %q, want a number", line)
	}
	return high
}

// waitGroup polls the consumer-groups describe until the group lists
// the topic (the runtime has subscribed), or the deadline passes.
func waitGroup(t *testing.T, bootstrap, group, topic string) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); {
		out, err := runKafkaCLI(t, "/opt/kafka/bin/kafka-consumer-groups.sh",
			"--bootstrap-server", bootstrap, "--describe", "--group", group)
		if err == nil && strings.Contains(out, topic) {
			return
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("consumer group %s never listed %s", group, topic)
}

// waitOffset polls until the group's current offset for topic/partition
// is want.
func waitOffset(t *testing.T, bootstrap, group, topic, partition, want string) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); {
		out, err := runKafkaCLI(t, "/opt/kafka/bin/kafka-consumer-groups.sh",
			"--bootstrap-server", bootstrap, "--describe", "--group", group)
		if err == nil {
			for _, line := range strings.Split(out, "\n") {
				fields := strings.Fields(line)
				// GROUP TOPIC PARTITION CURRENT-OFFSET LOG-END-OFFSET LAG ...
				if len(fields) >= 4 && fields[1] == topic && fields[2] == partition && fields[3] == want {
					return
				}
			}
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("group %s never committed offset %s on %s partition %s", group, want, topic, partition)
}
