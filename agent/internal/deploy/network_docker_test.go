// The network modes (#45) against a real Docker daemon, gated on
// KPV_TEST_DOCKER: both modes reaching a broker on this computer through a
// generated Python runtime, and a switch between the modes leaving no
// bridge network behind. The broker cases need the pinned Kafka image and
// skip when it is not on this machine; the switch case needs no Kafka.

package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	imagepkg "github.com/zssvaidar/kpv/agent/internal/codegen/image"
	pythonpkg "github.com/zssvaidar/kpv/agent/internal/codegen/python"
	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/process"
)

// networkKafkaImage is the broker the #45 deploy tests start, the same
// pinned image probe/live_test.go uses. The tests never pull it: without
// it they skip.
const networkKafkaImage = "apache/kafka:4.0.0@sha256:3f7b939115cd4872e9cee9369d80bd69712fde55f9902f46d793f64848dedc75"

const networkPipelineYAML = `id: orders
language: python
source:
  id: source
  type: kafkaSource
  topic: orders.in
  connection: src-conn
  autoOffsetReset: earliest
destination:
  id: destination
  type: kafkaDestination
  topic: orders.out
  connection: dst-conn
runtimeConfiguration:
  networkMode: %s
`

// networkMessageValue is one JSON object: the generated runtime parses the
// source topic's JSON payload and refuses anything else before a step or the
// destination runs.
const networkMessageValue = `{"message":"hello network"}`

const networkProducerScript = `import sys
from confluent_kafka import Producer
bootstrap, topic, key, value = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
p = Producer({"bootstrap.servers": bootstrap})
seen = []
def cb(err, msg):
    seen.append(err)
p.produce(topic, key=key.encode(), value=value.encode(), callback=cb)
if p.flush(30) or not seen or seen[0] is not None:
    sys.exit(3)
`

const networkConsumerScript = `import sys, json, time
from confluent_kafka import Consumer
bootstrap, topic, group = sys.argv[1], sys.argv[2], sys.argv[3]
c = Consumer({"bootstrap.servers": bootstrap, "group.id": group, "auto.offset.reset": "earliest", "enable.auto.commit": False})
c.subscribe([topic])
deadline = time.time() + 120
while time.time() < deadline:
    msg = c.poll(2.0)
    if msg is None or msg.error():
        continue
    key = msg.key().decode() if msg.key() is not None else None
    value = msg.value().decode()
    print(json.dumps({"key": key, "value": value}))
    c.close()
    sys.exit(0)
c.close()
sys.exit(4)
`

type networkBroker struct {
	name    string
	port    int
	address string
}

func requireNetworkKafkaImage(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "image", "inspect", networkKafkaImage).Run(); err != nil {
		t.Skipf("the Kafka image %s is not on this machine, and these tests never pull it", networkKafkaImage)
	}
}

// startNetworkBroker starts one single-node KRaft broker whose PLAINTEXT
// listener is published on port and advertises advertisedHost:<port>.
// publishHost is "" for all interfaces or 127.0.0.1. A second INT listener
// on the container's own loopback serves the test's docker exec tools, so
// they never depend on the advertised name. The container is removed in
// t.Cleanup.
func startNetworkBroker(t *testing.T, advertisedHost, publishHost string) networkBroker {
	t.Helper()
	port := freePort(t)
	name := fmt.Sprintf("kpv45-test-kafka-%d", time.Now().UnixNano()%100000000)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	publish := fmt.Sprintf("%d:9092", port)
	if publishHost != "" {
		publish = fmt.Sprintf("%s:%d:9092", publishHost, port)
	}
	advertised := net.JoinHostPort(advertisedHost, strconv.Itoa(port))
	runDocker(t, ".", "run", "-d", "--rm", "--pull", "never", "--name", name,
		"-p", publish,
		"-e", "KAFKA_NODE_ID=1",
		"-e", "KAFKA_PROCESS_ROLES=broker,controller",
		"-e", "KAFKA_LISTENERS=PLAINTEXT://:9092,CONTROLLER://:9093,INT://127.0.0.1:9094",
		"-e", "KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://"+advertised+",INT://127.0.0.1:9094",
		"-e", "KAFKA_INTER_BROKER_LISTENER_NAME=INT",
		"-e", "KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER",
		"-e", "KAFKA_LISTENER_SECURITY_PROTOCOL_MAP=CONTROLLER:PLAINTEXT,INT:PLAINTEXT,PLAINTEXT:PLAINTEXT",
		"-e", "KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9093",
		"-e", "KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1",
		networkKafkaImage)
	waitForNetworkBroker(t, name)
	return networkBroker{name: name, port: port, address: "localhost:" + strconv.Itoa(port)}
}

func networkKafkaTool(timeout time.Duration, broker, tool string, args ...string) (string, error) {
	ctx, stop := context.WithTimeout(context.Background(), timeout)
	defer stop()
	full := append([]string{"exec", broker, tool}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// waitForNetworkBroker polls the broker's own tools through the internal
// listener until the broker answers.
func waitForNetworkBroker(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for {
		out, err := networkKafkaTool(10*time.Second, name, "/opt/kafka/bin/kafka-topics.sh",
			"--bootstrap-server", "127.0.0.1:9094", "--list")
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the Kafka broker %s never answered: %v\n%.2000s", name, err, out)
		}
		time.Sleep(time.Second)
	}
}

func createNetworkTopic(t *testing.T, broker networkBroker, topic string) {
	t.Helper()
	out, err := networkKafkaTool(2*time.Minute, broker.name, "/opt/kafka/bin/kafka-topics.sh",
		"--bootstrap-server", "127.0.0.1:9094", "--create", "--if-not-exists",
		"--topic", topic, "--partitions", "1")
	if err != nil {
		t.Fatalf("creating topic %s failed: %v\n%.2000s", topic, err, out)
	}
}

func writeNetworkPipeline(t *testing.T, tree *deployTree, mode string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(tree.pipe, "pipeline.yaml"), []byte(fmt.Sprintf(networkPipelineYAML, mode)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// newNetworkDeployTree is a real Python pipeline tree whose source and
// destination both connect to address, and whose image is #20's real
// generator, so the deployed image carries confluent-kafka for producing
// and consuming.
func newNetworkDeployTree(t *testing.T, address, mode string) *deployTree {
	t.Helper()
	tree := newDeployTreeWith(t, pythonpkg.New(), imagepkg.New())
	t.Cleanup(func() {
		_ = exec.Command("docker", "network", "rm", "-f", tree.project()+process.ProjectNetworkSuffix).Run()
	})
	cleanupProject(t, tree)
	tree.createConnection(t, map[string]any{"name": "src-conn", "bootstrapServers": []string{address}, "securityProtocol": "PLAINTEXT"})
	tree.createConnection(t, map[string]any{"name": "dst-conn", "bootstrapServers": []string{address}, "securityProtocol": "PLAINTEXT"})
	writeNetworkPipeline(t, tree, mode)
	return tree
}

func runningContainer(t *testing.T, tree *deployTree) string {
	t.Helper()
	ids := composePs(t, tree)
	if len(ids) != 1 {
		t.Fatalf("the project has %d containers, want 1", len(ids))
	}
	if state := strings.TrimSpace(runDocker(t, tree.pipe, "inspect", "--format", "{{.State.Running}}", ids[0])); state != "true" {
		t.Fatalf("the deployed container is not running: %s\n%s", state, runDocker(t, tree.pipe, "logs", "--tail", "10", ids[0]))
	}
	return ids[0]
}

func containerPrintenv(t *testing.T, container, name string) string {
	t.Helper()
	out, err := exec.Command("docker", "exec", container, "printenv", name).Output()
	if err != nil {
		t.Fatalf("printenv %s in %s failed: %v", name, container, err)
	}
	return strings.TrimSuffix(string(out), "\n")
}

// runInDeployedImage produces or consumes through the deployed image on the
// host network, as e2e_test.go's runInImage does. hostAlias adds
// host.docker.internal:127.0.0.1 for a broker that advertises it.
func runInDeployedImage(t *testing.T, image, script string, hostAlias bool, args ...string) (string, error) {
	t.Helper()
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Minute)
	defer stop()
	full := []string{"run", "--rm", "--network", "host"}
	if hostAlias {
		full = append(full, "--add-host", "host.docker.internal:127.0.0.1")
	}
	full = append(full, "--entrypoint", "python3", image, "-c", script)
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), err
	}
	return string(out), nil
}

func assertMessageGoesThrough(t *testing.T, tree *deployTree, bootstrap string, hostAlias bool) {
	t.Helper()
	image := tree.project() + ":latest"
	if out, err := runInDeployedImage(t, image, networkProducerScript, hostAlias, bootstrap, "orders.in", "key-1", networkMessageValue); err != nil {
		t.Fatalf("the producer failed: %v\n%.2000s", err, out)
	}
	group := fmt.Sprintf("kpv45-test-check-%d", time.Now().UnixNano()%100000000)
	out, err := runInDeployedImage(t, image, networkConsumerScript, hostAlias, bootstrap, "orders.out", group)
	if err != nil {
		t.Fatalf("the destination consumer saw no record in 120s: %v\n%.2000s", err, out)
	}
	line := strings.TrimSpace(out)
	if idx := strings.LastIndex(line, "\n"); idx >= 0 {
		line = line[idx+1:]
	}
	var got struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatalf("the consumer's record did not parse: %v\n%.2000s", err, out)
	}
	if got.Key != "key-1" || got.Value != networkMessageValue {
		t.Errorf("the record is %+v, want key-1 and %s", got, networkMessageValue)
	}
}

func TestDeployDockerBridgeModeReachesAHostBroker(t *testing.T) {
	requireDocker(t)
	requireNetworkKafkaImage(t)
	broker := startNetworkBroker(t, "host.docker.internal", "")
	createNetworkTopic(t, broker, "orders.in")
	createNetworkTopic(t, broker, "orders.out")
	tree := newNetworkDeployTree(t, broker.address, "docker")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("deploy problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	translated := "host.docker.internal:" + strconv.Itoa(broker.port)
	wantNetworking(t, report, connectionenv.NetworkDocker, []Translation{
		{BlockID: "source", From: broker.address, To: translated},
		{BlockID: "destination", From: broker.address, To: translated},
	})
	container := runningContainer(t, tree)
	for _, name := range []string{"KPV_SOURCE_BOOTSTRAP_SERVERS", "KPV_DESTINATION_BOOTSTRAP_SERVERS"} {
		if got := containerPrintenv(t, container, name); got != translated {
			t.Errorf("%s in the container is %q, want %q", name, got, translated)
		}
	}
	assertMessageGoesThrough(t, tree, broker.address, true)
}

func TestDeployDockerHostModeReachesALocalhostBroker(t *testing.T) {
	requireDocker(t)
	if runtime.GOOS != "linux" {
		t.Skip("host networking works only on Linux")
	}
	requireNetworkKafkaImage(t)
	broker := startNetworkBroker(t, "localhost", "127.0.0.1")
	createNetworkTopic(t, broker, "orders.in")
	createNetworkTopic(t, broker, "orders.out")
	tree := newNetworkDeployTree(t, broker.address, "host")

	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("deploy problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	wantNetworking(t, report, connectionenv.NetworkHost, []Translation{})
	container := runningContainer(t, tree)
	if mode := strings.TrimSpace(runDocker(t, tree.pipe, "inspect", "--format", "{{.HostConfig.NetworkMode}}", container)); mode != "host" {
		t.Errorf("the container's NetworkMode is %q, want host", mode)
	}
	for _, name := range []string{"KPV_SOURCE_BOOTSTRAP_SERVERS", "KPV_DESTINATION_BOOTSTRAP_SERVERS"} {
		if got := containerPrintenv(t, container, name); got != broker.address {
			t.Errorf("%s in the container is %q, want %q", name, got, broker.address)
		}
	}
	assertMessageGoesThrough(t, tree, broker.address, false)
}

func networkExists(t *testing.T, name string) bool {
	t.Helper()
	out := runDocker(t, ".", "network", "ls", "--format", "{{.Name}}")
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == name {
			return true
		}
	}
	return false
}

func TestDeployDockerASwitchLeavesNoNetwork(t *testing.T) {
	requireDocker(t)
	tree := newDeployTree(t, "FROM alpine:3.22\nCMD [\"sleep\", \"3600\"]\n")
	network := tree.project() + process.ProjectNetworkSuffix
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", "-f", network).Run() })
	cleanupProject(t, tree)
	tree.localConnections(t)

	tree.writePipelineIn(t, "docker")
	report, err := tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("docker deploy problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	wantNetworking(t, report, connectionenv.NetworkDocker, localTranslation)
	if !networkExists(t, network) {
		t.Fatalf("the docker-mode deploy left no network %s", network)
	}
	_ = runningContainer(t, tree)

	tree.writePipelineIn(t, "host")
	report, err = tree.deploy.Recreate(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("recreate to host problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	wantNetworking(t, report, connectionenv.NetworkHost, []Translation{})
	container := runningContainer(t, tree)
	if mode := strings.TrimSpace(runDocker(t, tree.pipe, "inspect", "--format", "{{.HostConfig.NetworkMode}}", container)); mode != "host" {
		t.Errorf("after the recreate to host the container's NetworkMode is %q, want host", mode)
	}
	if networkExists(t, network) {
		t.Errorf("the project network %s remains after the recreate to host", network)
	}

	tree.writePipelineIn(t, "docker")
	report, err = tree.deploy.Recreate(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("recreate back to docker problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	wantNetworking(t, report, connectionenv.NetworkDocker, localTranslation)
	_ = runningContainer(t, tree)
	if !networkExists(t, network) {
		t.Fatalf("the recreate back to docker left no network %s", network)
	}

	tree.writePipelineIn(t, "host")
	report, err = tree.deploy.Deploy(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil {
		t.Fatalf("deploy to host problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	wantNetworking(t, report, connectionenv.NetworkHost, []Translation{})
	container = runningContainer(t, tree)
	if mode := strings.TrimSpace(runDocker(t, tree.pipe, "inspect", "--format", "{{.HostConfig.NetworkMode}}", container)); mode != "host" {
		t.Errorf("after the deploy to host the container's NetworkMode is %q, want host", mode)
	}
	if networkExists(t, network) {
		t.Errorf("the project network %s remains after the deploy to host", network)
	}

	report, err = tree.deploy.Down(context.Background(), tree.location())
	if err != nil {
		t.Fatal(err)
	}
	if report.Problem != nil || stepOf(t, report, StepDown).Status != StatusOK {
		t.Fatalf("stop problem is %+v, steps %+v", report.Problem, report.Steps)
	}
	if ids := composePs(t, tree); len(ids) != 0 {
		t.Errorf("after the stop the project has %d containers, want none", len(ids))
	}
	if networkExists(t, network) {
		t.Errorf("the project network %s remains after the stop", network)
	}
}
