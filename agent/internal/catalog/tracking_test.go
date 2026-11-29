// Open and create carry whether git tracks the pipeline's .env (#73). The
// index reading itself is internal/gittrack's, tested there; this holds the
// wiring: which directories the check is handed.

package catalog

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/gittrack"
)

// git runs git in directory with no user or system configuration.
func git(t *testing.T, directory string, args ...string) {
	t.Helper()
	path, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed, and this test builds an index with it")
	}
	home := t.TempDir()
	command := exec.Command(path, args...)
	command.Dir = directory
	command.Env = append(os.Environ(),
		"HOME="+home, "XDG_CONFIG_HOME="+home, "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CEILING_DIRECTORIES="+filepath.Dir(directory),
	)
	if out, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

func TestOpenSaysWhetherGitTracksThePipelineEnv(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	pipelineAt(t, root, "orders", "orders")
	pipelineAt(t, root, "billing", "billing")
	write(t, filepath.Join(root, "orders", ".env"), "A=1\n")
	write(t, filepath.Join(root, "billing", ".env"), "A=1\n")
	git(t, root, "init", "-q")
	git(t, root, "add", "orders/.env")

	for directory, want := range map[string]gittrack.State{"orders": gittrack.Tracked, "billing": gittrack.NotTracked} {
		document, err := w.catalog.Open(Location{Root: root, Directory: directory})
		if err != nil {
			t.Fatal(err)
		}
		if document.EnvTracking != (gittrack.Answer{State: want}) {
			t.Errorf("%s: %+v, want %s", directory, document.EnvTracking, want)
		}
	}

	single := w.root("single")
	write(t, filepath.Join(single, FileName), valid("single"))
	if document, err := w.catalog.Open(Location{Root: single}); err != nil || document.EnvTracking.State != gittrack.NoRepository {
		t.Errorf("a root pipeline with no repository: %v %+v", err, document)
	}
	write(t, filepath.Join(single, ".env"), "A=1\n")
	git(t, single, "init", "-q")
	git(t, single, "add", ".env")
	if document, err := w.catalog.Open(Location{Root: single}); err != nil || document.EnvTracking.State != gittrack.Tracked {
		t.Errorf("a root pipeline whose repository tracks .env: %v %+v", err, document)
	}
}

func TestCreateSaysWhetherGitTracksTheNewPipelineEnv(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	created, err := w.catalog.Create(request(root, "Orders"))
	if err != nil {
		t.Fatal(err)
	}
	if created.EnvTracking.State != gittrack.NoRepository {
		t.Errorf("no repository: %+v", created.EnvTracking)
	}
	// The root's index still holds billing/.env after the directory went.
	write(t, filepath.Join(root, "billing", ".env"), "A=1\n")
	git(t, root, "init", "-q")
	git(t, root, "add", "billing/.env")
	if err := os.RemoveAll(filepath.Join(root, "billing")); err != nil {
		t.Fatal(err)
	}
	created, err = w.catalog.Create(request(root, "Billing"))
	if err != nil || created.Directory != "billing" {
		t.Fatalf("%v %+v", err, created)
	}
	if created.EnvTracking.State != gittrack.Tracked {
		t.Errorf("an index tracking the new directory's .env: %+v", created.EnvTracking)
	}
}
