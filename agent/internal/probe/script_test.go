// probe.py itself, run by the host's python3 against a stand-in
// confluent_kafka module: the advertised addresses it reports, how it tells
// them from auth and tls when the METADATA debug lines are in the log, its
// bounds, and that nothing but its fixed answer leaves it.

package probe

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// standInCodes are librdkafka's codes for the names probe.py reads.
func standInCodes() map[string]int {
	return map[string]int{
		"SASL_AUTHENTICATION_FAILED":   -150,
		"CLUSTER_AUTHORIZATION_FAILED": -152,
		"TOPIC_AUTHORIZATION_FAILED":   -153,
		"GROUP_AUTHORIZATION_FAILED":   -154,
		"_AUTHENTICATION":              -169,
		"_SSL":                         -181,
		"_RESOLVE":                     -193,
		"_TRANSPORT":                   -195,
		"_ALL_BROKERS_DOWN":            -187,
		"_TIMED_OUT":                   -185,
		"_TIMED_OUT_QUEUE":             -184,
		"_INVALID_ARG":                 -186,
		"INVALID_CONFIG":               -198,
	}
}

// standInAdmin is the stand-in AdminClient. list_topics plays the scenario
// in KPV_FAKE_SCENARIO: it writes log to fd 2, starts a thread that writes
// late_log to fd 2 after it has returned, and then raises the scenario's
// unexpected exception or KafkaException, or answers its brokers and topics.
const standInAdmin = `import json, os, threading, time
from confluent_kafka import KafkaException


class _Error:
    def __init__(self, code, text):
        self._code = code
        self._text = text

    def code(self):
        return self._code

    def __str__(self):
        return self._text


class _Broker:
    def __init__(self, id, host, port):
        self.id = id
        self.host = host
        self.port = port


class _Metadata:
    def __init__(self, brokers, topics):
        self.brokers = {b[0]: _Broker(*b) for b in brokers}
        self.topics = {t: object() for t in topics}


def _late(text):
    time.sleep(0.2)
    os.write(2, text.encode())


class AdminClient:
    def __init__(self, config):
        self.config = config

    def list_topics(self, timeout=None):
        scenario = json.loads(os.environ.get("KPV_FAKE_SCENARIO", "{}"))
        if scenario.get("log"):
            os.write(2, scenario["log"].encode())
        if scenario.get("late_log"):
            threading.Thread(target=_late, args=(scenario["late_log"],)).start()
        if scenario.get("unexpected"):
            raise RuntimeError(scenario["unexpected"])
        if scenario.get("error_code") is not None:
            raise KafkaException(_Error(scenario["error_code"], scenario.get("error_text", "")))
        return _Metadata(scenario.get("brokers", []), scenario.get("topics", []))
`

// standInKafka writes the stand-in confluent_kafka package with codes and
// answers the directory to put on PYTHONPATH.
func standInKafka(t *testing.T, codes map[string]int) string {
	t.Helper()
	root := t.TempDir()
	packageDirectory := filepath.Join(root, "confluent_kafka")
	if err := os.MkdirAll(packageDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	var module strings.Builder
	module.WriteString("class KafkaError:\n")
	for name, code := range codes {
		module.WriteString("    " + name + " = " + strconv.Itoa(code) + "\n")
	}
	module.WriteString("class KafkaException(Exception):\n    pass\n")
	if err := os.WriteFile(filepath.Join(packageDirectory, "__init__.py"), []byte(module.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(packageDirectory, "admin.py"), []byte(standInAdmin), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

// scriptHarness runs probe.py as the container does, except that a host
// ending in .hang never answers TCP, so a test can see the bounds without a
// network that drops packets.
const scriptHarness = `import socket, time
_connect = socket.create_connection
def _create(address, *args, **kwargs):
    if address[0].endswith(".hang"):
        time.sleep(60)
    return _connect(address, *args, **kwargs)
socket.create_connection = _create
import probe
probe.run()
`

type scriptRun struct {
	stdout, stderr string
	exit           int
	took           time.Duration
}

// scenario is what the stand-in list_topics does.
type scenario struct {
	Log        string   `json:"log,omitempty"`
	LateLog    string   `json:"late_log,omitempty"`
	Unexpected string   `json:"unexpected,omitempty"`
	ErrorCode  *int     `json:"error_code,omitempty"`
	ErrorText  string   `json:"error_text,omitempty"`
	Brokers    [][]any  `json:"brokers,omitempty"`
	Topics     []string `json:"topics,omitempty"`
}

func requirePython(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH, so probe.py cannot be run")
	}
}

// seedListener is a TCP listener on 127.0.0.1 the script's seed check
// reaches; its address is the bootstrap server.
func seedListener(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener.Addr().String()
}

func runScript(t *testing.T, seed string, play scenario, extra ...string) scriptRun {
	t.Helper()
	requirePython(t)
	encoded, err := json.Marshal(play)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("python3", "-c", scriptHarness)
	command.Env = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"PYTHONPATH=" + standInKafka(t, standInCodes()),
		"PYTHONDONTWRITEBYTECODE=1",
		"KPV_SOURCE_BOOTSTRAP_SERVERS=" + seed,
		"KPV_SOURCE_SECURITY_PROTOCOL=PLAINTEXT",
		"KPV_FAKE_SCENARIO=" + string(encoded),
	}, extra...)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	started := time.Now()
	err = command.Run()
	run := scriptRun{stdout: stdout.String(), stderr: stderr.String(), took: time.Since(started)}
	var exited *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exited):
		run.exit = exited.ExitCode()
	default:
		t.Fatalf("running probe.py: %v", err)
	}
	return run
}

func code(name string) *int {
	value := standInCodes()[name]
	return &value
}

// debugBroker is one METADATA debug line naming an advertised broker, as
// librdkafka 2.16 writes it with "debug": "metadata".
func debugBroker(seed string, index, count int, address string, id int) string {
	return fmt.Sprintf("%%7|1798205096.613|METADATA|rdkafka#producer-1| [thrd:main]: %s/bootstrap:   Broker #%d/%d: %s NodeId %d\n", seed, index, count, address, id)
}

// debugNoise is a debug line that holds every word classify() looks for.
func debugNoise(seed string) string {
	return "%7|1798205096.610|METADATA|rdkafka#producer-1| [thrd:sasl_ssl://" + seed + "/bootstrap]: sasl ssl tls certificate authentication: Requesting metadata for all topics\n"
}

// disconnected is the log of a client whose seed closes every connection,
// as a SASL_PLAINTEXT client sees a TLS listener: no "Broker #" line, and
// only the broker names say "ssl".
func disconnected(protocol, seed string) string {
	line := "%3|1798206345.232|FAIL|rdkafka#producer-1| [thrd:" + protocol + "://" + seed + "/bootstrap]: " + protocol + "://" + seed + "/bootstrap: Disconnected: connection closed by peer: receive 0 after 0 bytes (after 2ms in state APIVERSION_QUERY)\n"
	return line + line
}

func TestTheScriptNamesTheAdvertisedAddressItCouldNotReach(t *testing.T) {
	t.Parallel()
	brokers := func(entries ...[]any) [][]any { return entries }
	for _, test := range []struct {
		name    string
		play    func(seed string) scenario
		want    string
		between [2]time.Duration
	}{
		{
			name: "metadata failed and the log names an unreachable endpoint",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: debugNoise(seed) + debugBroker(seed, 0, 1, "127.0.0.1:1", 1),
				}
			},
			want: `{"outcome":"advertisedListener","advertised":["127.0.0.1:1"]}`,
		},
		{
			name: "sasl_plaintext in the thread name is still advertisedListener",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: debugBroker(seed, 0, 1, "127.0.0.1:1", 1) +
						"%3|1798205096.700|FAIL|rdkafka#producer-1| [thrd:sasl_plaintext://127.0.0.1:1/1]: sasl_plaintext://127.0.0.1:1/1: Connect to ipv4#127.0.0.1:1 failed: Connection refused (after 0ms in state CONNECT)\n",
				}
			},
			want: `{"outcome":"advertisedListener","advertised":["127.0.0.1:1"]}`,
		},
		{
			name: "ssl in the thread name is still advertisedListener",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: debugBroker(seed, 0, 1, "127.0.0.1:1", 1) +
						"%3|1798205096.700|FAIL|rdkafka#producer-1| [thrd:ssl://127.0.0.1:1/1]: ssl://127.0.0.1:1/1: Connect to ipv4#127.0.0.1:1 failed: Connection refused (after 0ms in state CONNECT)\n",
				}
			},
			want: `{"outcome":"advertisedListener","advertised":["127.0.0.1:1"]}`,
		},
		{
			name: "a wrong password with debug lines is auth",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: debugNoise(seed) +
						"%3|1798205096.700|FAIL|rdkafka#producer-1| [thrd:sasl_plaintext://" + seed + "/bootstrap]: sasl_plaintext://" + seed + "/bootstrap: SASL authentication error: Authentication failed: Invalid username or password (after 3ms in state AUTH_REQ)\n",
				}
			},
			want: `{"outcome":"auth"}`,
		},
		{
			name: "a TLS failure with debug lines is tls",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: debugNoise(seed) +
						"%3|1798205096.700|FAIL|rdkafka#producer-1| [thrd:ssl://" + seed + "/bootstrap]: ssl://" + seed + "/bootstrap: SSL handshake failed: error:0A000086:SSL routines::certificate verify failed (after 4ms in state SSL_HANDSHAKE)\n",
				}
			},
			want: `{"outcome":"tls"}`,
		},
		{
			name: "a wrong password on SASL_SSL is auth",
			play: func(string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: "%3|1798206345.232|FAIL|rdkafka#producer-1| [thrd:sasl_ssl://172.17.0.2:9092/bootstrap]: sasl_ssl://172.17.0.2:9092/bootstrap: SASL authentication error: Authentication failed: Invalid username or password (after 185ms in state AUTH_REQ)\n",
				}
			},
			want: `{"outcome":"auth"}`,
		},
		{
			name: "a failed certificate check on SASL_SSL is tls",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: "%3|1798206345.232|FAIL|rdkafka#producer-1| [thrd:sasl_ssl://" + seed + "/bootstrap]: sasl_ssl://" + seed + "/bootstrap: SSL handshake failed: error:0A000086:SSL routines::certificate verify failed (after 4ms in state SSL_HANDSHAKE)\n",
				}
			},
			want: `{"outcome":"tls"}`,
		},
		{
			name: "only Disconnected lines under sasl_ssl names are advertisedListener",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: disconnected("sasl_ssl", seed),
				}
			},
			want: `{"outcome":"advertisedListener"}`,
		},
		{
			name: "only Disconnected lines under ssl names are advertisedListener",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: Broker transport failure",
					Log: disconnected("ssl", seed),
				}
			},
			want: `{"outcome":"advertisedListener"}`,
		},
		{
			name: "a broker name in the error text is not a TLS failure",
			play: func(string) scenario {
				return scenario{ErrorCode: code("_TRANSPORT"), ErrorText: "sasl_ssl://b:9092/bootstrap: Disconnected"}
			},
			want: `{"outcome":"advertisedListener"}`,
		},
		{
			name: "an error text that says SSL handshake failed is still tls",
			play: func(string) scenario {
				return scenario{ErrorCode: code("_TRANSPORT"), ErrorText: "ssl://b:9092/bootstrap: SSL handshake failed"}
			},
			want: `{"outcome":"tls"}`,
		},
		{
			name: "an error text with a SASL authentication error after a sasl_ssl name is auth",
			play: func(string) scenario {
				return scenario{ErrorCode: code("_TRANSPORT"), ErrorText: "sasl_ssl://b:9092/bootstrap: SASL authentication error: Authentication failed"}
			},
			want: `{"outcome":"auth"}`,
		},
		{
			name: "three unreachable brokers come in id order within one advertised bound",
			play: func(string) scenario {
				return scenario{Brokers: brokers(
					[]any{3, "a.hang", 9092}, []any{1, "b.hang", 9092}, []any{2, "c.hang", 9092},
				)}
			},
			want:    `{"outcome":"advertisedListener","advertised":["b.hang:9092","c.hang:9092","a.hang:9092"]}`,
			between: [2]time.Duration{2500 * time.Millisecond, 5500 * time.Millisecond},
		},
		{
			name: "an address outside the pattern is left out and an IPv6 host is bracketed",
			play: func(string) scenario {
				return scenario{Brokers: brokers(
					[]any{1, "bad/host", 9092}, []any{2, "::1", 1}, []any{3, "127.0.0.1", 1},
				)}
			},
			want: `{"outcome":"advertisedListener","advertised":["[::1]:1","127.0.0.1:1"]}`,
		},
		{
			name: "more than eight unreachable addresses are cut to eight",
			play: func(string) scenario {
				var list [][]any
				for id := 10; id >= 1; id-- {
					list = append(list, []any{id, "127.0.1." + strconv.Itoa(id), 1})
				}
				return scenario{Brokers: list}
			},
			want: `{"outcome":"advertisedListener","advertised":["127.0.1.1:1","127.0.1.2:1","127.0.1.3:1","127.0.1.4:1","127.0.1.5:1","127.0.1.6:1","127.0.1.7:1","127.0.1.8:1"]}`,
		},
		{
			name: "a seed among the brokers is not reported",
			play: func(seed string) scenario {
				host, port, _ := net.SplitHostPort(seed)
				number, _ := strconv.Atoi(port)
				return scenario{Brokers: brokers([]any{1, host, number})}
			},
			want: `{"outcome":"ok"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			seed := seedListener(t)
			run := runScript(t, seed, test.play(seed))
			if run.exit != 0 || strings.TrimSpace(run.stdout) != test.want {
				t.Fatalf("exit %d, stdout %q, want %s (stderr %q)", run.exit, run.stdout, test.want, run.stderr)
			}
			var answer struct{ Outcome string }
			_ = json.Unmarshal([]byte(run.stdout), &answer)
			wantStderr := "probe: " + answer.Outcome + "\n"
			if answer.Outcome == "ok" {
				wantStderr = ""
			}
			if run.stderr != wantStderr {
				t.Fatalf("stderr = %q, want %q", run.stderr, wantStderr)
			}
			if test.between[1] != 0 && (run.took < test.between[0] || run.took > test.between[1]) {
				t.Fatalf("the run took %v, want between %v and %v", run.took, test.between[0], test.between[1])
			}
		})
	}
}

func TestAnUnexpectedExceptionExitsOneWithNoItsText(t *testing.T) {
	t.Parallel()
	run := runScript(t, seedListener(t), scenario{Unexpected: "boom " + marker})
	if run.exit != 1 || run.stdout != "" || run.stderr != "probe: unexpected\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q; want 1, nothing and the fixed line", run.exit, run.stdout, run.stderr)
	}
}

// TestNoBrokerTextLeavesTheScript plants a marker in every place broker text
// can appear: the log, a line written to fd 2 after list_topics returned,
// the exception text and a topic name. Only the fixed answer may leave.
func TestNoBrokerTextLeavesTheScript(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		play  func(seed string) scenario
		extra []string
		want  string
	}{
		{
			name: "a failed request",
			play: func(seed string) scenario {
				return scenario{
					ErrorCode: code("_TRANSPORT"), ErrorText: "Local: " + marker,
					Log: debugBroker(seed, 0, 1, "127.0.0.1:1", 1) +
						"%7|1798205096.613|METADATA|rdkafka#producer-1| [thrd:main]: " + marker + "\n" +
						"%3|1798205096.700|FAIL|rdkafka#producer-1| [thrd:main]: " + marker + "\n",
					LateLog: "%3|1798205097.000|FAIL|rdkafka#producer-1| [thrd:main]: late " + marker + "\n",
				}
			},
			want: `{"outcome":"advertisedListener","advertised":["127.0.0.1:1"]}`,
		},
		{
			name: "an answered request for a topic",
			play: func(string) scenario {
				return scenario{
					Topics:  []string{marker},
					Log:     "%7|1798205096.613|METADATA|rdkafka#producer-1| [thrd:main]: Topic " + marker + " with 1 partitions\n",
					LateLog: "%3|1798205097.000|FAIL|rdkafka#producer-1| [thrd:main]: late " + marker + "\n",
				}
			},
			extra: []string{"KPV_PROBE_TOPIC=" + marker},
			want:  `{"outcome":"ok","topic":"present"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			seed := seedListener(t)
			run := runScript(t, seed, test.play(seed), test.extra...)
			if strings.Contains(run.stdout, marker) || strings.Contains(run.stderr, marker) {
				t.Fatalf("broker text left the script: stdout %q, stderr %q", run.stdout, run.stderr)
			}
			if run.exit != 0 || strings.TrimSpace(run.stdout) != test.want {
				t.Fatalf("exit %d, stdout %q, want %s", run.exit, run.stdout, test.want)
			}
			if strings.Contains(run.stderr, "late") || strings.Count(run.stderr, "\n") > 1 {
				t.Fatalf("stderr holds more than the fixed line: %q", run.stderr)
			}
		})
	}
}

// TestTheScriptAsksForMetadataDebugOnly: "all", "conf" or "security" would
// log the configuration, credentials included, into the captured file.
func TestTheScriptAsksForMetadataDebugOnly(t *testing.T) {
	t.Parallel()
	requirePython(t)
	command := exec.Command("python3", "-c", "import json, probe\nprint(json.dumps(probe.client_config()[1]['debug']))\n")
	command.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"PYTHONPATH=" + standInKafka(t, standInCodes()),
		"PYTHONDONTWRITEBYTECODE=1",
		"KPV_SOURCE_BOOTSTRAP_SERVERS=127.0.0.1:9092",
	}
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if strings.TrimSpace(string(output)) != `"metadata"` {
		t.Fatalf("debug = %s, want exactly \"metadata\"", output)
	}
}

// TestTheScriptPassesPEMValuesAsText: confluent-kafka reads bytes in
// ssl.ca.pem as no certificate ("not in PEM format?"), so each PEM value
// must reach the client as the text it was.
func TestTheScriptPassesPEMValuesAsText(t *testing.T) {
	t.Parallel()
	requirePython(t)
	pem := map[string]string{
		"ssl.ca.pem":          "-----BEGIN CERTIFICATE-----\nY2E=\n-----END CERTIFICATE-----\n",
		"ssl.certificate.pem": "-----BEGIN CERTIFICATE-----\nY2VydA==\n-----END CERTIFICATE-----\n",
		"ssl.key.pem":         "-----BEGIN PRIVATE KEY-----\na2V5\n-----END PRIVATE KEY-----\n",
	}
	command := exec.Command("python3", "-c", "import json, probe\n"+
		"config = probe.client_config()[1]\n"+
		"keys = ('ssl.ca.pem', 'ssl.certificate.pem', 'ssl.key.pem')\n"+
		"print(json.dumps({k: [type(config.get(k)).__name__, config.get(k)] for k in keys}))\n")
	command.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"PYTHONPATH=" + standInKafka(t, standInCodes()),
		"PYTHONDONTWRITEBYTECODE=1",
		"KPV_SOURCE_BOOTSTRAP_SERVERS=127.0.0.1:9092",
		"KPV_SOURCE_SECURITY_PROTOCOL=SSL",
		"KPV_SOURCE_TLS_CA_CERTIFICATE=" + base64.StdEncoding.EncodeToString([]byte(pem["ssl.ca.pem"])),
		"KPV_SOURCE_TLS_CLIENT_CERTIFICATE=" + base64.StdEncoding.EncodeToString([]byte(pem["ssl.certificate.pem"])),
		"KPV_SOURCE_TLS_CLIENT_KEY=" + base64.StdEncoding.EncodeToString([]byte(pem["ssl.key.pem"])),
	}
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	var got map[string][2]any
	if err := json.Unmarshal(output, &got); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	for key, text := range pem {
		if got[key][0] != "str" || got[key][1] != text {
			t.Errorf("%s = %v, want the str %q", key, got[key], text)
		}
	}
}

func TestACertificateThatIsNotUTF8IsAConnectionValue(t *testing.T) {
	t.Parallel()
	notText := base64.StdEncoding.EncodeToString([]byte("\xff\xfe-----BEGIN CERTIFICATE-----\n"))
	run := runScript(t, seedListener(t), scenario{}, "KPV_SOURCE_SECURITY_PROTOCOL=SSL", "KPV_SOURCE_TLS_CA_CERTIFICATE="+notText)
	if run.exit != 0 || strings.TrimSpace(run.stdout) != `{"outcome":"connectionValues"}` || run.stderr != "probe: connectionValues\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q; want 0 and connectionValues", run.exit, run.stdout, run.stderr)
	}
}

// countingHarness is scriptHarness that also appends every address the
// script tries over TCP to the file in KPV_TRIED_FILE, one per line.
const countingHarness = `import os, socket
_connect = socket.create_connection
def _create(address, *args, **kwargs):
    with open(os.environ["KPV_TRIED_FILE"], "a") as tried:
        tried.write("%s:%d\n" % address)
    return _connect(address, *args, **kwargs)
socket.create_connection = _create
import probe
probe.run()
`

// runCounting runs probe.py under countingHarness and answers its stdout
// and the addresses it tried, in no particular order.
func runCounting(t *testing.T, seed string, play scenario) (string, []string) {
	t.Helper()
	requirePython(t)
	encoded, err := json.Marshal(play)
	if err != nil {
		t.Fatal(err)
	}
	triedFile := filepath.Join(t.TempDir(), "tried")
	command := exec.Command("python3", "-c", countingHarness)
	command.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"PYTHONPATH=" + standInKafka(t, standInCodes()),
		"PYTHONDONTWRITEBYTECODE=1",
		"KPV_SOURCE_BOOTSTRAP_SERVERS=" + seed,
		"KPV_SOURCE_SECURITY_PROTOCOL=PLAINTEXT",
		"KPV_FAKE_SCENARIO=" + string(encoded),
		"KPV_TRIED_FILE=" + triedFile,
	}
	output, err := command.Output()
	if err != nil {
		t.Fatalf("running probe.py: %v (stdout %q)", err, output)
	}
	tried, err := os.ReadFile(triedFile)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(output)), strings.Fields(string(tried))
}

// unreachableBroker is broker id's address on a loopback host where nothing
// listens on port 1, so the attempt is refused at once.
func unreachableBroker(id int) []any {
	return []any{id, fmt.Sprintf("127.%d.%d.%d", 1+id/65536, (id/256)%256, id%256), 1}
}

func TestTheScriptTriesAtMost64AdvertisedAddresses(t *testing.T) {
	t.Parallel()
	seed := seedListener(t)
	var brokers [][]any
	for id := 200; id >= 1; id-- {
		brokers = append(brokers, unreachableBroker(id))
	}
	answer, tried := runCounting(t, seed, scenario{Brokers: brokers})
	advertised := 0
	for _, address := range tried {
		if address != seed {
			advertised++
		}
	}
	if advertised > 64 {
		t.Fatalf("the script tried %d advertised addresses, want at most 64", advertised)
	}
	var got struct {
		Outcome    string
		Advertised []string
	}
	if err := json.Unmarshal([]byte(answer), &got); err != nil {
		t.Fatalf("%v: %s", err, answer)
	}
	if got.Outcome != "advertisedListener" || len(got.Advertised) != 8 {
		t.Fatalf("answer %s, want advertisedListener with eight addresses", answer)
	}
	for index, address := range got.Advertised {
		want := unreachableBroker(index + 1)
		if address != fmt.Sprintf("%s:%d", want[1], want[2]) {
			t.Fatalf("advertised[%d] = %s, want broker %d's address first in id order", index, address, index+1)
		}
	}
}

func TestASeedAmongTheAdvertisedDoesNotUseUpAnAttempt(t *testing.T) {
	t.Parallel()
	seed := seedListener(t)
	host, port, _ := net.SplitHostPort(seed)
	number, _ := strconv.Atoi(port)
	brokers := [][]any{{1, host, number}}
	for id := 2; id <= 66; id++ {
		brokers = append(brokers, unreachableBroker(id))
	}
	_, tried := runCounting(t, seed, scenario{Brokers: brokers})
	seen := map[string]int{}
	for _, address := range tried {
		seen[address]++
	}
	last := unreachableBroker(65)
	beyond := unreachableBroker(66)
	switch {
	case seen[seed] != 1:
		t.Fatalf("the seed was tried %d times, want once, before the client", seen[seed])
	case seen[fmt.Sprintf("%s:%d", last[1], last[2])] != 1:
		t.Fatalf("broker 65, the 64th address after the seed, was not tried: %v", tried)
	case seen[fmt.Sprintf("%s:%d", beyond[1], beyond[2])] != 0:
		t.Fatalf("broker 66, the 65th address after the seed, was tried: %v", tried)
	case len(tried) != 65:
		t.Fatalf("%d attempts, want the seed and 64 advertised addresses", len(tried))
	}
}
