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
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/process"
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
