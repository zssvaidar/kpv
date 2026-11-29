//go:build unix

package prereq_test

// The fake toolchain. A fake is this test binary, hard linked (or copied)
// into a scratch directory under the name of the tool it stands in for, with
// that directory as the whole PATH. process.Run starts it with argv[0] set to
// the bare name, so TestMain hands a run whose argv[0] is docker, python3 or
// node to fakeTool before any test flag is parsed. What it does is read from
// behaviours.json beside it; each run records its argv and environment in
// runs/ beside it. Nothing here needs Docker, python3 or node on the machine.

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "docker", "python3", "node":
		// syscall.Exit rather than os.Exit: under -race, os.Exit waits a
		// second for the race detector's report, which would be a second on
		// every probe.
		syscall.Exit(fakeTool(os.Args))
	}
	os.Exit(m.Run())
}

// behaviour is what one fake run does. The zero behaviour prints a version
// and exits 0.
type behaviour struct {
	Stdout string `json:"stdout,omitempty"`
	Stderr string `json:"stderr,omitempty"`
	Exit   int    `json:"exit,omitempty"`
	Hang   bool   `json:"hang,omitempty"`
	// EchoEnv writes every environment value the run has to stdout and
	// stderr, so a value from the agent's environment is on both.
	EchoEnv bool `json:"echoEnv,omitempty"`
}

// The keys of behaviours.json: which run of which fake.
const (
	dockerInfo    = "docker info"
	dockerCompose = "docker compose"
	python3       = "python3"
	node          = "node"
)

func runKey(args []string) string {
	key := filepath.Base(args[0])
	if key == "docker" && len(args) > 1 {
		key += " " + args[1]
	}
	return key
}

func fakeTool(args []string) int {
	self, err := os.Executable()
	if err != nil {
		return 98
	}
	dir := filepath.Dir(self)
	key := runKey(args)
	record := strings.Join(args, "\n") + "\n--\n" + strings.Join(os.Environ(), "\n") + "\n"
	_ = os.WriteFile(filepath.Join(dir, "runs", strings.ReplaceAll(key, " ", "-")+"."+strconv.Itoa(os.Getpid())), []byte(record), 0o600)

	var all map[string]behaviour
	if data, err := os.ReadFile(filepath.Join(dir, "behaviours.json")); err == nil {
		_ = json.Unmarshal(data, &all)
	}
	b := all[key]
	_, _ = io.Copy(io.Discard, os.Stdin)
	if b.Stdout == "" && b.Stderr == "" && b.Exit == 0 && !b.Hang && !b.EchoEnv {
		_, _ = os.Stdout.WriteString("v1.2.3\n")
		return 0
	}
	if b.EchoEnv {
		values := strings.Join(os.Environ(), "\n") + "\n"
		_, _ = os.Stdout.WriteString(values)
		_, _ = os.Stderr.WriteString(values)
	}
	_, _ = os.Stdout.WriteString(b.Stdout)
	_, _ = os.Stderr.WriteString(b.Stderr)
	if b.Hang {
		time.Sleep(time.Hour)
	}
	return b.Exit
}

// machine is a scratch PATH holding the fakes a test installs.
type machine struct {
	t   *testing.T
	dir string
}

// newMachine makes PATH an empty scratch directory for the rest of t.
func newMachine(t *testing.T) *machine {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "runs"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	return &machine{t: t, dir: dir}
}

// install puts fakes for names on the PATH.
func (m *machine) install(names ...string) *machine {
	m.t.Helper()
	self, err := os.Executable()
	if err != nil {
		m.t.Fatalf("find the test binary: %v", err)
	}
	for _, name := range names {
		target := filepath.Join(m.dir, name)
		if err := os.Link(self, target); err == nil {
			continue
		}
		data, err := os.ReadFile(self)
		if err != nil {
			m.t.Fatalf("read the test binary: %v", err)
		}
		if err := os.WriteFile(target, data, 0o755); err != nil {
			m.t.Fatalf("install %s: %v", name, err)
		}
	}
	return m
}

// behave sets what each run does; a run with no entry succeeds.
func (m *machine) behave(behaviours map[string]behaviour) *machine {
	m.t.Helper()
	data, err := json.Marshal(behaviours)
	if err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.dir, "behaviours.json"), data, 0o600); err != nil {
		m.t.Fatal(err)
	}
	return m
}

// runs answers every recorded run of key, argv then environment.
func (m *machine) runs(key string) []string {
	m.t.Helper()
	entries, err := os.ReadDir(filepath.Join(m.dir, "runs"))
	if err != nil {
		m.t.Fatal(err)
	}
	prefix := strings.ReplaceAll(key, " ", "-") + "."
	var out []string
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prefix) {
			data, err := os.ReadFile(filepath.Join(m.dir, "runs", entry.Name()))
			if err != nil {
				m.t.Fatal(err)
			}
			out = append(out, string(data))
		}
	}
	return out
}
