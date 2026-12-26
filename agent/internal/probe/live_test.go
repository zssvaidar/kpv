// The live half of #25's credential and cleanup proofs, gated on
// KPV_TEST_DOCKER like internal/deploy's docker tests: a real daemon, the
// real probe image and a real container. The unit tests in probe_test.go
// always run; these are what a builder runs when a daemon is available. If
// the probe image is not built yet, set KPV_TEST_PROBE_BUILD=1 to let the
// first check build it (the same cached image a real agent builds).

package probe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/process"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

func requireProbeDocker(t *testing.T) {
	t.Helper()
	if os.Getenv("KPV_TEST_DOCKER") == "" {
		t.Skip("KPV_TEST_DOCKER is not set, so the live probe tests skip (see probe/CLAUDE.md)")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker on PATH for the live probe tests")
	}
	if err := exec.Command("docker", "info", "--format", "{{.ServerVersion}}").Run(); err != nil {
		t.Skip("no Docker daemon is answering for the live probe tests")
	}
}

func probeImageReady(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "image", "inspect", ImageTag()).Run(); err == nil {
		return
	}
	if os.Getenv("KPV_TEST_PROBE_BUILD") == "" {
		t.Skipf("the probe image %s is not built and KPV_TEST_PROBE_BUILD is not set; set it to let the check build the image", ImageTag())
	}
}

func dockerOutput(t *testing.T, args ...string) ([]byte, error) {
	t.Helper()
	return exec.Command("docker", args...).CombinedOutput()
}

func containerNames(t *testing.T) map[string]bool {
	t.Helper()
	out, err := dockerOutput(t, "ps", "-a", "--format", "{{.Names}}")
	if err != nil {
		t.Fatalf("docker ps: %v\n%s", err, out)
	}
	names := map[string]bool{}
	for _, name := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if name != "" {
			names[name] = true
		}
	}
	return names
}

// TestLiveProbeLeavesNoContainerNoEnvFileAndNoCredentialInItsImage runs the
// real engine against an address that cannot answer. The check reaches the
// timeout path, so the container must be removed there too — not only on
// success — and the image's own layer bytes must not carry the password.
func TestLiveProbeLeavesNoContainerNoEnvFileAndNoCredentialInItsImage(t *testing.T) {
	requireProbeDocker(t)
	probeImageReady(t)
	scratch, directory := testScratchTree(t)
	var logs bytes.Buffer
	runner := New(nil, scratch, Options{Logger: slog.New(slog.NewTextHandler(&logs, nil)), Check: availableCheck})
	runner.store = fakeStore{"orders-kafka": storedConnectionWithBootstrap("127.0.0.1:1")}

	before := containerNames(t)
	result, err := runner.Probe(context.Background(), "orders-kafka", "")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if result.Failure == nil || result.Failure.Kind != FailureTimeout || result.Reachable {
		t.Fatalf("result = %+v, want a timeout that reached nothing", result)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(encoded, []byte(marker)) || bytes.Contains(logs.Bytes(), []byte(marker)) {
		t.Fatalf("the result or the agent log carries the credential: result %s, log %s", encoded, logs.Bytes())
	}

	after := containerNames(t)
	for name := range after {
		if !before[name] && strings.HasPrefix(name, "kpv-probe-") {
			t.Errorf("a probe container survived: %s", name)
		}
	}
	if entries, err := os.ReadDir(directory); err == nil && len(entries) != 0 {
		t.Errorf("the private scratch directory still holds %v", entries)
	}

	command := exec.Command("docker", "save", ImageTag())
	command.Stderr = io.Discard
	stream, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	contains, err := streamContains(stream, []byte(marker))
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Wait(); err != nil {
		t.Fatalf("docker save: %v", err)
	}
	if contains {
		t.Fatal("the probe image's layers carry the credential")
	}
}

// storedConnectionWithBootstrap is storedConnection at an address a test
// chooses; the credential is the same planted marker.
func storedConnectionWithBootstrap(server string) connections.Connection {
	connection := storedConnection()
	connection.BootstrapServers = []string{server}
	return connection
}

// TestLiveRunningProbeInspectionKeepsTheCredentialOnlyInItsEnv reads the
// container while it is still running. Docker's own env-file mechanism makes
// the value part of Config.Env — that is how the process receives it — so
// the assertion is exact: the marker appears there once, and nowhere else in
// docker inspect: not in the name, argv, image or labels.
func TestLiveRunningProbeInspectionKeepsTheCredentialOnlyInItsEnv(t *testing.T) {
	requireProbeDocker(t)
	probeImageReady(t)
	scratch, _ := testScratchTree(t)
	container := "kpv-probe-1a2b3c4d5e6f"
	_ = exec.Command("docker", "rm", "-f", container).Run()
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", container).Run() })

	envFile, err := scratch.WriteFile("probe-live.env", []byte(
		"KPV_SOURCE_BOOTSTRAP_SERVERS=127.0.0.1:1\nKPV_SOURCE_SASL_PASSWORD="+marker+"\n",
	))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = scratch.Remove("probe-live.env") })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := process.RunProbe(ctx, process.DockerRunProbe, process.ProbeSlots{
			Tag: ImageTag(), Container: container, EnvFile: envFile,
		}, []byte("import time\ntime.sleep(60)\n"))
		done <- err
	}()

	inspect := waitForContainer(t, container)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the probe run reported success after its context was canceled")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the probe run did not stop when its context was canceled")
	}

	if count := bytes.Count(inspect, []byte(marker)); count != 1 {
		t.Fatalf("docker inspect holds the credential %d times, want once in Config.Env: %s", count, inspect)
	}
	// docker inspect answers an array, one entry per name it was given.
	var answered []struct {
		Name   string
		Path   string
		Args   []string
		Config struct {
			Image string
			Cmd   []string
			Env   []string
		}
	}
	if err := json.Unmarshal(inspect, &answered); err != nil {
		t.Fatal(err)
	}
	if len(answered) != 1 {
		t.Fatalf("docker inspect answered %d entries, want the one container", len(answered))
	}
	parsed := answered[0]
	allowed := false
	for _, value := range parsed.Config.Env {
		if value == "KPV_SOURCE_SASL_PASSWORD="+marker {
			allowed = true
		}
	}
	if !allowed {
		t.Fatalf("Config.Env does not carry the planted value once: %v", parsed.Config.Env)
	}
	rest, err := json.Marshal(struct {
		Name, Path string
		Args       []string
		Image      string
		Cmd        []string
	}{parsed.Name, parsed.Path, parsed.Args, parsed.Config.Image, parsed.Config.Cmd})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rest, []byte(marker)) {
		t.Fatalf("the container's name, argv, image or command carries the credential: %s", rest)
	}
}

// waitForContainer polls docker inspect until the run has made the container,
// which is the first moment there is anything to inspect. The bound is a
// bound on a wait, not a claim about startup time.
func waitForContainer(t *testing.T, name string) []byte {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		out, err := dockerOutput(t, "inspect", name)
		if err == nil {
			return out
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the probe container %s never appeared", name)
	return nil
}

// streamContains reads r until needle is found or the stream ends, keeping a
// window one byte shorter than needle so a match across reads is still seen.
func streamContains(r io.Reader, needle []byte) (bool, error) {
	if len(needle) == 0 {
		return true, nil
	}
	reader := bufio.NewReaderSize(r, 64<<10)
	window := make([]byte, 0, len(needle)*2)
	buffer := make([]byte, 64<<10)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			window = append(window, buffer[:n]...)
			if bytes.Contains(window, needle) {
				return true, nil
			}
			if len(window) > len(needle)-1 {
				window = append(window[:0], window[len(window)-(len(needle)-1):]...)
			}
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
}

// kafkaImage is the broker the advertised-address cases start. A test never
// pulls it: with the image missing they skip.
const kafkaImage = "apache/kafka:4.0.0@sha256:3f7b939115cd4872e9cee9369d80bd69712fde55f9902f46d793f64848dedc75"

func requireKafkaImage(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "image", "inspect", kafkaImage).Run(); err != nil {
		t.Skipf("the Kafka image %s is not on this machine, and these tests never pull it", kafkaImage)
	}
}

// startKafka starts one single-node KRaft broker on Docker's default bridge
// that advertises advertised:9092, or its own bridge IP when advertised is
// "". It answers the broker's bridge IP; the container is removed in
// t.Cleanup.
func startKafka(advertised string) (name, ip string, err error) {
	name, err = kafkaContainerName()
	if err != nil {
		return "", "", err
	}
	host := advertised
	if host == "" {
		host = "$(hostname -i)"
	}
	out, err := exec.Command("docker", "run", "-d", "--rm", "--pull", "never", "--name", name, "--entrypoint", "sh",
		"-e", "KAFKA_NODE_ID=1",
		"-e", "KAFKA_PROCESS_ROLES=broker,controller",
		"-e", "KAFKA_LISTENERS=PLAINTEXT://:9092,CONTROLLER://:9093",
		"-e", "KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER",
		"-e", "KAFKA_LISTENER_SECURITY_PROTOCOL_MAP=CONTROLLER:PLAINTEXT,PLAINTEXT:PLAINTEXT",
		"-e", "KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9093",
		"-e", "KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1",
		kafkaImage,
		"-c", "export KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://"+host+":9092; exec /__cacert_entrypoint.sh /etc/kafka/docker/run",
	).CombinedOutput()
	if err != nil {
		return name, "", fmt.Errorf("docker run: %v: %s", err, out)
	}
	ip, err = bridgeIP(name)
	return name, ip, err
}

// kafkaContainerName is a fresh name for a broker a test starts.
func kafkaContainerName() (string, error) {
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return "kpv-probe-test-" + hex.EncodeToString(raw), nil
}

// bridgeIP answers a running container's IP on Docker's default bridge.
func bridgeIP(name string) (string, error) {
	out, err := exec.Command("docker", "inspect", "--format", "{{.NetworkSettings.Networks.bridge.IPAddress}}", name).CombinedOutput()
	ip := strings.TrimSpace(string(out))
	if err != nil || net.ParseIP(ip) == nil {
		return "", fmt.Errorf("docker inspect: %v: %s", err, out)
	}
	return ip, nil
}

// waitForPort dials address until it connects or the deadline passes.
func waitForPort(address string, deadline time.Duration) error {
	until := time.Now().Add(deadline)
	for {
		connection, err := net.DialTimeout("tcp", address, time.Second)
		if err == nil {
			return connection.Close()
		}
		if time.Now().After(until) {
			return fmt.Errorf("%s did not open within %v: %v", address, deadline, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func plaintextConnection(server string) connections.Connection {
	return connections.Connection{Name: "orders-kafka", BootstrapServers: []string{server}, SecurityProtocol: "PLAINTEXT"}
}

// liveScratch is a private scratch directory with the probe image built, so
// parallel checks never build it twice.
func liveScratch(t *testing.T) *projectfs.PrivateScratch {
	t.Helper()
	scratch, _ := testScratchTree(t)
	if _, err := New(nil, scratch, Options{Check: availableCheck}).ensureImage(context.Background()); err != nil {
		t.Fatalf("the probe image could not be built: %v", err)
	}
	return scratch
}

// liveCheck runs one real check and logs its result and how long it took.
func liveCheck(t *testing.T, scratch *projectfs.PrivateScratch, connection connections.Connection, topic string) Result {
	t.Helper()
	runner := New(nil, scratch, Options{Check: availableCheck})
	runner.store = fakeStore{"orders-kafka": connection}
	started := time.Now()
	result, err := runner.Probe(context.Background(), "orders-kafka", topic)
	took := time.Since(started)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	document, _ := json.Marshal(result)
	t.Logf("result %s in %v", document, took.Round(10*time.Millisecond))
	return result
}

func wantFailure(t *testing.T, result Result, kind FailureKind) {
	t.Helper()
	if result.Failure == nil || result.Failure.Kind != kind {
		t.Fatalf("result = %+v, want %s", result, kind)
	}
}

// TestLiveTheCheckNamesTheAdvertisedAddress starts three brokers at once:
// one that advertises localhost, which the probe container reaches as
// itself; one that advertises an address that drops packets, so the
// metadata request itself fails; and one that advertises its own bridge IP.
func TestLiveTheCheckNamesTheAdvertisedAddress(t *testing.T) {
	requireProbeDocker(t)
	probeImageReady(t)
	requireKafkaImage(t)

	advertised := map[string]string{"localhost": "localhost", "dropped": "10.255.255.1", "own": ""}
	ips := map[string]string{}
	var mutex sync.Mutex
	var started sync.WaitGroup
	var failures []error
	for role, host := range advertised {
		started.Add(1)
		go func() {
			defer started.Done()
			name, ip, err := startKafka(host)
			if err == nil {
				err = waitForPort(ip+":9092", 90*time.Second)
			}
			mutex.Lock()
			defer mutex.Unlock()
			if name != "" {
				t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
			}
			if err != nil {
				failures = append(failures, err)
			}
			ips[role] = ip
		}()
	}
	started.Wait()
	if len(failures) != 0 {
		t.Fatalf("the brokers did not start: %v", failures)
	}

	scratch := liveScratch(t)
	t.Run("metadata answered", func(t *testing.T) {
		t.Parallel()
		result := liveCheck(t, scratch, plaintextConnection(ips["localhost"]+":9092"), "")
		wantFailure(t, result, FailureAdvertisedListener)
		if !reflect.DeepEqual(result.Advertised, []string{"localhost:9092"}) || result.ReachableFromHost != nil {
			t.Fatalf("result = %+v, want advertised [localhost:9092]", result)
		}
	})
	t.Run("metadata failed", func(t *testing.T) {
		t.Parallel()
		result := liveCheck(t, scratch, plaintextConnection(ips["dropped"]+":9092"), "")
		wantFailure(t, result, FailureAdvertisedListener)
		if !reflect.DeepEqual(result.Advertised, []string{"10.255.255.1:9092"}) || result.ReachableFromHost != nil {
			t.Fatalf("result = %+v, want advertised [10.255.255.1:9092]", result)
		}
	})
	t.Run("healthy", func(t *testing.T) {
		t.Parallel()
		result := liveCheck(t, scratch, plaintextConnection(ips["own"]+":9092"), "")
		if result.Failure != nil || !result.Reachable || !result.Authenticated || result.Advertised != nil {
			t.Fatalf("result = %+v, want ok", result)
		}
		result = liveCheck(t, scratch, plaintextConnection(ips["own"]+":9092"), "kpv-probe-test-missing")
		wantFailure(t, result, FailureTopicMissing)
		if result.Topic != TopicMissing || result.Advertised != nil {
			t.Fatalf("result = %+v, want topicMissing", result)
		}
	})
}

// startPublishedKafka starts one single-node KRaft broker whose PLAINTEXT
// listener is published on all interfaces at a free port and advertises
// advertisedHost at that port. Its INT listener stays on the container's own
// loopback for tools run through docker exec. It answers the broker's name
// and published port; the container is removed in t.Cleanup.
func startPublishedKafka(t *testing.T, advertisedHost string) (name string, port int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port = listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	name = "kpv45-test-probe-kafka-" + hex.EncodeToString(raw)
	advertised := net.JoinHostPort(advertisedHost, fmt.Sprintf("%d", port))
	out, err := exec.Command("docker", "run", "-d", "--rm", "--pull", "never", "--name", name,
		"-p", fmt.Sprintf("%d:9092", port),
		"-e", "KAFKA_NODE_ID=1",
		"-e", "KAFKA_PROCESS_ROLES=broker,controller",
		"-e", "KAFKA_LISTENERS=PLAINTEXT://:9092,CONTROLLER://:9093,INT://127.0.0.1:9094",
		"-e", "KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://"+advertised+",INT://127.0.0.1:9094",
		"-e", "KAFKA_INTER_BROKER_LISTENER_NAME=INT",
		"-e", "KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER",
		"-e", "KAFKA_LISTENER_SECURITY_PROTOCOL_MAP=CONTROLLER:PLAINTEXT,INT:PLAINTEXT,PLAINTEXT:PLAINTEXT",
		"-e", "KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9093",
		"-e", "KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1",
		kafkaImage,
	).CombinedOutput()
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	if err != nil {
		t.Fatalf("docker run: %v: %s", err, out)
	}
	if err := waitForPort(fmt.Sprintf("127.0.0.1:%d", port), 90*time.Second); err != nil {
		t.Fatal(err)
	}
	return name, port
}

// TestLiveTheCheckReachesAHostBrokerAsDockerModeDoes: a stored localhost
// bootstrap is translated to host.docker.internal inside the probe container,
// as a docker-mode deploy writes it. A broker that advertises that name is
// reachable; one that advertises localhost sends the client to the container
// itself, which the check names as the advertised address.
func TestLiveTheCheckReachesAHostBrokerAsDockerModeDoes(t *testing.T) {
	requireProbeDocker(t)
	probeImageReady(t)
	requireKafkaImage(t)

	_, deliveredPort := startPublishedKafka(t, "host.docker.internal")
	_, localPort := startPublishedKafka(t, "localhost")
	scratch := liveScratch(t)

	t.Run("advertised host.docker.internal", func(t *testing.T) {
		t.Parallel()
		result := liveCheck(t, scratch, plaintextConnection(fmt.Sprintf("localhost:%d", deliveredPort)), "")
		if result.Failure != nil || !result.Reachable || !result.Authenticated || result.Advertised != nil {
			t.Fatalf("result = %+v, want ok", result)
		}
	})
	t.Run("advertised localhost", func(t *testing.T) {
		t.Parallel()
		result := liveCheck(t, scratch, plaintextConnection(fmt.Sprintf("localhost:%d", localPort)), "")
		wantFailure(t, result, FailureAdvertisedListener)
		want := fmt.Sprintf("localhost:%d", localPort)
		if !reflect.DeepEqual(result.Advertised, []string{want}) || result.ReachableFromHost != nil {
			t.Fatalf("result = %+v, want advertised [%s]", result, want)
		}
	})
}

// TestLiveTheCheckSaysWhenOnlyTheHostReachesTheBootstrap: a listener on the
// host's 127.0.0.1 is the container's own loopback inside it, so the check
// times out there and the host reaches it; an address neither reaches says
// false.
func TestLiveTheCheckSaysWhenOnlyTheHostReachesTheBootstrap(t *testing.T) {
	requireProbeDocker(t)
	probeImageReady(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			_ = connection.Close()
		}
	}()

	scratch := liveScratch(t)
	for _, test := range []struct {
		name   string
		server string
		kind   FailureKind
		host   bool
	}{
		{"host only", listener.Addr().String(), FailureTimeout, true},
		{"neither, a closed port", "127.0.0.1:1", FailureTimeout, false},
		{"neither, a name that does not resolve", "unresolvable.invalid:9092", FailureDNS, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			result := liveCheck(t, scratch, plaintextConnection(test.server), "")
			wantFailure(t, result, test.kind)
			if result.ReachableFromHost == nil || *result.ReachableFromHost != test.host || result.Reachable {
				t.Fatalf("result = %+v, want reachableFromHost %v", result, test.host)
			}
		})
	}
}

// saslSSLServerConfig is a single-node KRaft broker whose only client
// listener is SASL_SSL with PLAIN, one user u, and its key and certificate
// in /k/ks.pem. The brokers talk to each other on a loopback listener.
const saslSSLServerConfig = `node.id=1
process.roles=broker,controller
listeners=SASL_SSL://:9092,CONTROLLER://:9093,INT://127.0.0.1:9094
advertised.listeners=SASL_SSL://%[1]s:9092,INT://127.0.0.1:9094
inter.broker.listener.name=INT
controller.listener.names=CONTROLLER
listener.security.protocol.map=CONTROLLER:PLAINTEXT,INT:PLAINTEXT,SASL_SSL:SASL_SSL
controller.quorum.voters=1@localhost:9093
offsets.topic.replication.factor=1
log.dirs=/tmp/kd
ssl.keystore.type=PEM
ssl.keystore.location=/k/ks.pem
sasl.enabled.mechanisms=PLAIN
listener.name.sasl_ssl.plain.sasl.jaas.config=org.apache.kafka.common.security.plain.PlainLoginModule required user_u="%[2]s";
`

// saslSSLStart waits for the test to write /k/ready, formats the storage and
// starts the broker. The test writes the files only once it knows the
// container's bridge IP, which the broker's certificate has to name.
const saslSSLStart = `while [ ! -f /k/ready ]; do sleep 0.1; done
sed "s/@IP@/$(hostname -i)/" /k/server.properties > /tmp/server.properties
/opt/kafka/bin/kafka-storage.sh format -t MkU3OEVBNTcwNTJENDM2Qg -c /tmp/server.properties
exec /opt/kafka/bin/kafka-server-start.sh /tmp/server.properties
`

// testCertificates makes a CA valid for one hour and a broker certificate it
// signed for ip. It answers the CA as PEM and the broker's PKCS#8 key
// followed by its certificate, which is what a PEM keystore holds.
func testCertificates(ip net.IP) (caPEM, keystore []byte, err error) {
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "kpv-probe-test-ca"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	brokerKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	brokerTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: ip.String()},
		NotBefore:    now.Add(-time.Minute),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{ip},
	}
	brokerDER, err := x509.CreateCertificate(rand.Reader, brokerTemplate, caTemplate, &brokerKey.PublicKey, caKey)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(brokerKey)
	if err != nil {
		return nil, nil, err
	}
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	keystore = append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: brokerDER})...)
	return caPEM, keystore, nil
}

// startSASLSSLKafka starts a SASL_SSL broker that accepts user u with
// password and answers its bridge IP and the CA that signed its certificate.
// The container is removed in t.Cleanup.
func startSASLSSLKafka(t *testing.T, password string) (ip string, caPEM []byte) {
	t.Helper()
	directory := t.TempDir()
	// The broker's user is not this one, so it reads through "other".
	if err := os.Chmod(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	name, err := kafkaContainerName()
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("docker", "run", "-d", "--rm", "--pull", "never", "--name", name,
		"-v", directory+":/k:ro", "--entrypoint", "sh", kafkaImage, "-c", saslSSLStart).CombinedOutput()
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", name).Run() })
	if err != nil {
		t.Fatalf("docker run: %v: %s", err, out)
	}
	ip, err = bridgeIP(name)
	if err != nil {
		t.Fatal(err)
	}
	caPEM, keystore, err := testCertificates(net.ParseIP(ip))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []struct {
		name    string
		content []byte
	}{
		{"ks.pem", keystore},
		{"server.properties", []byte(fmt.Sprintf(saslSSLServerConfig, "@IP@", password))},
		{"ready", nil},
	} {
		path := filepath.Join(directory, file.name)
		if err := os.WriteFile(path, file.content, 0o644); err != nil {
			t.Fatal(err)
		}
		// WriteFile's mode passes through the umask.
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := waitForPort(ip+":9092", 90*time.Second); err != nil {
		t.Fatal(err)
	}
	return ip, caPEM
}

// TestLiveTheCheckTellsAWrongPasswordFromATLSFailure: on SASL_SSL every log
// line's thread and broker names say "ssl", so only what librdkafka says
// happened may decide between auth and tls.
func TestLiveTheCheckTellsAWrongPasswordFromATLSFailure(t *testing.T) {
	requireProbeDocker(t)
	probeImageReady(t)
	requireKafkaImage(t)

	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	password := hex.EncodeToString(raw)
	ip, caPEM := startSASLSSLKafka(t, password)
	scratch := liveScratch(t)

	connection := func(password string, ca []byte) connections.Connection {
		secret := secrets.NewSecret(password)
		return connections.Connection{
			Name:             "orders-kafka",
			BootstrapServers: []string{ip + ":9092"},
			SecurityProtocol: "SASL_SSL",
			SASLMechanism:    "PLAIN",
			SASLUsername:     "u",
			SASLPassword:     &secret,
			TLSCACertificate: string(ca),
		}
	}
	t.Run("the right password and the CA", func(t *testing.T) {
		t.Parallel()
		result := liveCheck(t, scratch, connection(password, caPEM), "")
		if result.Failure != nil || !result.Reachable || !result.Authenticated {
			t.Fatalf("result = %+v, want ok", result)
		}
	})
	t.Run("a wrong password and the CA", func(t *testing.T) {
		t.Parallel()
		result := liveCheck(t, scratch, connection(marker, caPEM), "")
		wantFailure(t, result, FailureAuth)
		encoded, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(encoded, []byte(marker)) {
			t.Fatalf("the result carries the password: %s", encoded)
		}
	})
	t.Run("the right password and no CA", func(t *testing.T) {
		t.Parallel()
		result := liveCheck(t, scratch, connection(password, nil), "")
		wantFailure(t, result, FailureTLS)
	})
}
