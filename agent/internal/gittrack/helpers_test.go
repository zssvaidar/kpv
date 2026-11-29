package gittrack

import (
	"bytes"
	"crypto/sha1" //nolint:gosec // git's index checksum
	"crypto/sha256"
	"encoding/binary"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// scratch is one authorized root in a scratch directory. Nothing here is the
// real home or a real repository.
type scratch struct {
	t    *testing.T
	base string // above the root, outside every root
	root string
	logs *logBuffer
}

type logBuffer struct {
	mutex sync.Mutex
	text  bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.text.Write(p)
}

func (b *logBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()
	return b.text.String()
}

func newScratch(t *testing.T) *scratch {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return &scratch{t: t, base: base, root: root, logs: &logBuffer{}}
}

// check runs the agent's check for the pipeline at directory in the root
// ("" for the root itself), through a guard over the root, as
// internal/catalog does: the root pinned, the pipeline directory pinned in
// it.
func (s *scratch) check(directory string) Answer {
	s.t.Helper()
	guard, err := projectfs.New(s.root)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	resolved, err := guard.Resolve(s.root)
	if err != nil {
		s.t.Fatal(err)
	}
	rootPin, err := resolved.Pin()
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = rootPin.Close() }()
	pipeline := rootPin.Path()
	if directory != "" {
		joined, err := pipeline.Join(directory)
		if err != nil {
			s.t.Fatal(err)
		}
		pin, err := joined.Pin()
		if err != nil {
			s.t.Fatal(err)
		}
		defer func() { _ = pin.Close() }()
		pipeline = pin.Path()
	}
	logger := slog.New(slog.NewTextHandler(s.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return New(logger).Check(pipeline, rootPin.Path(), directory)
}

// in is a directory inside the root, made when missing.
func (s *scratch) in(relative string) string {
	s.t.Helper()
	dir := filepath.Join(s.root, relative)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		s.t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// git runs git in directory with no user or system configuration, and
// fails the test when it fails. GIT_CEILING_DIRECTORIES keeps it from finding
// a repository above the scratch directory.
func git(t *testing.T, directory string, args ...string) string {
	t.Helper()
	out, ok := gitResult(t, directory, args...)
	if !ok {
		t.Fatalf("git %v: %s", args, out)
	}
	return out
}

func gitResult(t *testing.T, directory string, args ...string) (string, bool) {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed, and these tests build every index with it")
	}
	home := t.TempDir()
	command := exec.Command(path, args...)
	command.Dir = directory
	command.Env = append(os.Environ(),
		"HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CEILING_DIRECTORIES="+filepath.Dir(directory),
		"LC_ALL=C", "GIT_AUTHOR_NAME=kpv", "GIT_AUTHOR_EMAIL=kpv@example.invalid",
		"GIT_COMMITTER_NAME=kpv", "GIT_COMMITTER_EMAIL=kpv@example.invalid",
	)
	out, err := command.CombinedOutput()
	if err != nil {
		if _, exited := err.(*exec.ExitError); !exited {
			t.Fatalf("git %v: %v", args, err)
		}
		return string(out), false
	}
	return string(out), true
}

// gitInit makes a repository in directory, with extra arguments to git init.
func gitInit(t *testing.T, directory string, extra ...string) {
	t.Helper()
	git(t, directory, append([]string{"init", "-q"}, extra...)...)
}

// add writes each file (relative to directory) and adds it.
func add(t *testing.T, directory string, files ...string) {
	t.Helper()
	for _, name := range files {
		write(t, filepath.Join(directory, name), "content of "+name+"\n")
	}
	git(t, directory, append([]string{"add", "--"}, files...)...)
}

func indexPath(directory string) string { return filepath.Join(directory, ".git", "index") }

func readIndexFile(t *testing.T, directory string) []byte {
	t.Helper()
	data, err := os.ReadFile(indexPath(directory))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeIndexFile(t *testing.T, directory string, data []byte) {
	t.Helper()
	if err := os.WriteFile(indexPath(directory), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// indexVersion is the version in the index header.
func indexVersion(t *testing.T, directory string) uint32 {
	t.Helper()
	return binary.BigEndian.Uint32(readIndexFile(t, directory)[4:8])
}

// rechecksum replaces the trailing checksum of an index whose hash is size
// bytes with the right one for its body.
func rechecksum(data []byte, size int) []byte {
	body := append([]byte(nil), data[:len(data)-size]...)
	if size == sha1Size {
		sum := sha1.Sum(body) //nolint:gosec // git's index checksum
		return append(body, sum[:]...)
	}
	sum := sha256.Sum256(body)
	return append(body, sum[:]...)
}

// stages is git's list of the stages an index holds for name.
func stages(t *testing.T, directory, name string) string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(git(t, directory, "ls-files", "-s", "--", name)), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			out = append(out, fields[2])
		}
	}
	return strings.Join(out, ",")
}
