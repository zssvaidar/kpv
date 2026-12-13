// Create writes internal/secrets' .gitignore block into the new pipeline
// directory (#74), so a .env written there by hand is ignored by git from the
// start. The block itself and its matching are internal/secrets' (#23),
// tested there; this holds the wiring, checked against real git in a scratch
// repository with no user or system configuration.

package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/secrets"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// gitIn runs git in directory with no user or system configuration and
// answers its standard output and exit code.
func gitIn(t *testing.T, directory string, args ...string) (string, int) {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed, and this test checks what git ignores")
	}
	home := t.TempDir()
	command := exec.Command(path, args...)
	command.Dir = directory
	command.Env = append(os.Environ(),
		"HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CEILING_DIRECTORIES="+filepath.Dir(directory),
	)
	var stderr strings.Builder
	command.Stderr = &stderr
	out, err := command.Output()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	}
	t.Fatalf("git %v: %v %s", args, err, stderr.String())
	return "", -1
}

// ignored reports whether git, at root, ignores the path relative to it.
func ignored(t *testing.T, root, path string) bool {
	t.Helper()
	_, code := gitIn(t, root, "check-ignore", "-q", path)
	if code != 0 && code != 1 {
		t.Fatalf("git check-ignore %s exited %d", path, code)
	}
	return code == 0
}

// checkBlock fails unless text is exactly one marker block holding .env and
// ..env.tmp-*, whose end marker holds the SHA-256 of the lines between.
func checkBlock(t *testing.T, text string) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 4 || lines[0] != secrets.StartMarker || lines[1] != ".env" || lines[2] != "..env.tmp-*" {
		t.Fatalf("the .gitignore is not the block of .env and ..env.tmp-*: %q", text)
	}
	sum := sha256.Sum256([]byte(lines[1] + "\n" + lines[2] + "\n"))
	if want := "# <<< kpv managed block sha256=" + hex.EncodeToString(sum[:]) + " <<<"; lines[3] != want {
		t.Errorf("the end marker is %q, want %q", lines[3], want)
	}
}

func TestCreateWritesTheGitignoreBlockSoAHandWrittenEnvIsIgnored(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	gitIn(t, root, "init", "-q")
	created, err := w.catalog.Create(request(root, "Orders"))
	if err != nil || created.Directory != "orders" {
		t.Fatalf("%v %+v", err, created)
	}
	path := filepath.Join(root, "orders", ".gitignore")
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 {
		t.Errorf("the .gitignore's mode is %v, want a regular file 0644", info.Mode())
	}
	checkBlock(t, read(t, path))
	// internal/secrets accepts it as its own block, so the hash is valid.
	report, err := secrets.New(w.guard, nil).WriteGitignore(t.Context(), created.Dir)
	if err != nil || report.Gitignore != secrets.Unchanged || !report.EnvIgnored {
		t.Errorf("writing the block again: %v %+v", err, report)
	}
	if !ignored(t, root, "orders/.env") {
		t.Error("git does not ignore orders/.env")
	}

	write(t, filepath.Join(root, "orders", ".env"), "TOKEN=canary\n")
	status, code := gitIn(t, root, "status", "--porcelain", "--untracked-files=all")
	if code != 0 {
		t.Fatalf("git status exited %d", code)
	}
	listed := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(status), "\n") {
		listed[line] = true
	}
	for _, want := range []string{"?? orders/pipeline.yaml", "?? orders/.gitignore"} {
		if !listed[want] {
			t.Errorf("git status does not list %q: %q", want, status)
		}
	}
	if strings.Contains(status, ".env") {
		t.Errorf("git status lists the .env: %q", status)
	}
	if strings.Contains(w.logs.String(), "was not written") {
		t.Errorf("a written .gitignore was logged as not written: %s", w.logs.String())
	}
}

func TestCreateLeavesTheRootGitignoreAndEverythingOutsideTheDirectoryAlone(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	gitIn(t, root, "init", "-q")
	own := "# mine\r\nbuild/\r\n*.log"
	write(t, filepath.Join(root, ".gitignore"), own)
	pipelineAt(t, root, "billing", "billing")
	before := sourcetest.Snapshot(t, w.home)
	created, err := w.catalog.Create(request(root, "Orders"))
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(root, ".gitignore")); got != own {
		t.Errorf("the root .gitignore is %q, want %q unchanged", got, own)
	}
	after := sourcetest.Snapshot(t, w.home)
	inside := filepath.Join("code", created.Directory)
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s changed: %q, was %q", path, after[path], was)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok && path != inside && !strings.HasPrefix(path, inside+string(filepath.Separator)) {
			t.Errorf("%s was created outside the pipeline directory", path)
		}
	}
	for _, want := range []string{FileName, ".gitignore"} {
		if _, ok := after[filepath.Join(inside, want)]; !ok {
			t.Errorf("%s was not created", want)
		}
	}
}

func TestARootGitignoreThatUnignoresEnvDoesNotUnignoreTheNewPipelines(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	gitIn(t, root, "init", "-q")
	write(t, filepath.Join(root, ".gitignore"), "!.env\n!**/.env\n")
	if ignored(t, root, "orders/.env") {
		t.Fatal("the root .gitignore was meant to un-ignore .env")
	}
	if _, err := w.catalog.Create(request(root, "Orders")); err != nil {
		t.Fatal(err)
	}
	if !ignored(t, root, "orders/.env") {
		t.Error("git does not ignore orders/.env, though the pipeline's own .gitignore is the deeper one")
	}
}

func TestAGitignoreWriteThatFailsDoesNotFailTheCreate(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		force func(t *testing.T, dir string)
		kind  string
	}{
		"a directory at .gitignore": {
			force: func(t *testing.T, dir string) { mkdir(t, filepath.Join(dir, ".gitignore")) },
			kind:  "notRegularFile",
		},
		"a read-only directory": {
			force: func(t *testing.T, dir string) {
				if os.Geteuid() == 0 {
					t.Skip("root writes into a read-only directory")
				}
				if err := os.Chmod(dir, 0o555); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			},
			kind: "refused",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			root := w.root("secret-code")
			w.catalog.hook.beforeGitignore = func(id string) {
				if _, err := os.Lstat(filepath.Join(root, id, FileName)); err != nil {
					t.Errorf("the hook ran before pipeline.yaml was written: %v", err)
				}
				testCase.force(t, filepath.Join(root, id))
			}
			created, err := w.catalog.Create(request(root, "Orders"))
			if err != nil || created == nil || created.Directory != "orders" || created.Pipeline == nil {
				t.Fatalf("the create failed: %v %+v", err, created)
			}
			if got := read(t, filepath.Join(root, "orders", FileName)); got == "" {
				t.Error("pipeline.yaml is empty")
			}
			if info, err := os.Stat(filepath.Join(root, "orders", ".gitignore")); err == nil && info.Mode().IsRegular() {
				t.Error("a .gitignore was written")
			}
			logs := w.logs.String()
			var lines []string
			for _, line := range strings.Split(logs, "\n") {
				if strings.Contains(line, "a pipeline's .gitignore was not written") {
					lines = append(lines, line)
				}
			}
			if len(lines) != 1 || !strings.Contains(lines[0], "kind="+testCase.kind) {
				t.Errorf("want one line with kind=%s, logged %q", testCase.kind, lines)
			}
			if !strings.Contains(logs, "a pipeline was created") {
				t.Errorf("the create was not logged as made: %s", logs)
			}
			if strings.Contains(logs, w.home) || strings.Contains(logs, "secret-code") || strings.Contains(logs, "orders") {
				t.Errorf("a log line carries a path: %s", logs)
			}
		})
	}
}
