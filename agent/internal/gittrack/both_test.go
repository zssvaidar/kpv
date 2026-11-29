package gittrack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #115: when the pipeline directory holds its own .git, the root's
// repository can still commit <directory>/.env, so both are read.
func TestTheRootRepositoryIsReadWhenThePipelineHasItsOwn(t *testing.T) {
	t.Parallel()
	for _, own := range []struct {
		name  string
		build func(t *testing.T, dir string)
	}{
		{"git init", func(t *testing.T, dir string) { gitInit(t, dir) }},
		{"an empty .git directory", func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(own.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			gitInit(t, s.root)
			add(t, s.root, "p/.env", "p/pipeline.yaml")
			git(t, s.root, "commit", "-qm", "first")
			dir := s.in("p")
			own.build(t, dir)
			// As QA found: the root's repository still commits p/.env.
			write(t, filepath.Join(dir, ".env"), "SECRET=changed\n")
			git(t, s.root, "commit", "-qam", "second")
			if out := git(t, s.root, "show", "--name-only", "--format=", "HEAD"); strings.TrimSpace(out) != "p/.env" {
				t.Fatalf("the root's commit holds %q, want p/.env", out)
			}
			if got := s.check("p"); got != tracked {
				t.Fatalf("got %+v, want %+v", got, tracked)
			}
		})
	}
}

// Either repository's cannotTell, with the other not tracked, is cannotTell
// and never notTracked; either's tracked is tracked.
func TestCannotTellFromEitherRepositoryIsNeverNotTracked(t *testing.T) {
	t.Parallel()
	// The builders make the root's and the pipeline's repository; each
	// returns nothing and leaves its repository in the named state.
	rootTracks := func(t *testing.T, s *scratch) {
		gitInit(t, s.root)
		add(t, s.root, "p/.env")
	}
	rootDoesNot := func(t *testing.T, s *scratch) {
		gitInit(t, s.root)
		add(t, s.root, ".env", "p/pipeline.yaml")
	}
	rootCorrupt := func(t *testing.T, s *scratch) {
		rootDoesNot(t, s)
		writeIndexFile(t, s.root, []byte("DIRC"))
	}
	ownTracks := func(t *testing.T, dir string) {
		gitInit(t, dir)
		add(t, dir, ".env")
	}
	ownDoesNot := func(t *testing.T, dir string) {
		gitInit(t, dir)
		add(t, dir, "pipeline.yaml")
	}
	ownGitFile := func(t *testing.T, dir string) {
		write(t, filepath.Join(dir, ".git"), "gitdir: ../.git/modules/p\n")
	}
	ownCorrupt := func(t *testing.T, dir string) {
		ownDoesNot(t, dir)
		data := readIndexFile(t, dir)
		writeIndexFile(t, dir, data[:len(data)-7])
	}
	cases := []struct {
		name string
		root func(t *testing.T, s *scratch)
		own  func(t *testing.T, dir string)
		want Answer
	}{
		{"own .git file, root not tracking", rootDoesNot, ownGitFile, Answer{State: CannotTell, Reason: ReasonGitFile}},
		{"own .git file, root tracking", rootTracks, ownGitFile, tracked},
		{"own index truncated, root not tracking", rootDoesNot, ownCorrupt, Answer{State: CannotTell, Reason: ReasonChecksumMismatch}},
		{"own index truncated, root tracking", rootTracks, ownCorrupt, tracked},
		{"root index corrupt, own not tracking", rootCorrupt, ownDoesNot, Answer{State: CannotTell, Reason: ReasonCorrupt}},
		{"root index corrupt, own tracking", rootCorrupt, ownTracks, tracked},
		{"both unreadable, the nearest's reason", rootCorrupt, ownGitFile, Answer{State: CannotTell, Reason: ReasonGitFile}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			c.root(t, s)
			c.own(t, s.in("p"))
			if got := s.check("p"); got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
			logs := s.logs.String()
			if c.want.State == CannotTell && !strings.Contains(logs, "reason="+string(c.want.Reason)) {
				t.Fatalf("no log line names the reason:\n%s", logs)
			}
			if c.want.State != CannotTell && logs != "" {
				t.Fatalf("logged for %+v:\n%s", c.want, logs)
			}
		})
	}
}
