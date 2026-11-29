package gittrack

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each case builds a repository with real git in a scratch root and asks the
// agent's check about one pipeline in it. version, when set, is the index
// version git must have written, so the case reads the format it names.
type trackCase struct {
	name      string
	directory string // the pipeline, "" for the root itself
	build     func(t *testing.T, s *scratch) string
	version   uint32
	want      Answer
}

var (
	tracked      = Answer{State: Tracked}
	notTracked   = Answer{State: NotTracked}
	noRepository = Answer{State: NoRepository}
)

func TestTheIndexSaysWhetherThePipelineEnvIsTracked(t *testing.T) {
	t.Parallel()
	cases := []trackCase{
		{name: "version 2, committed", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env", "pipeline.yaml")
			git(t, s.root, "commit", "-qm", "first")
			return s.root
		}, version: 2, want: tracked},
		{name: "version 2, not added", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, "pipeline.yaml")
			write(t, filepath.Join(s.root, ".env"), "A=1\n")
			git(t, s.root, "commit", "-qm", "first")
			return s.root
		}, version: 2, want: notTracked},
		{name: "version 3, intent to add", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, "pipeline.yaml")
			write(t, filepath.Join(s.root, ".env"), "A=1\n")
			git(t, s.root, "add", "-N", ".env")
			return s.root
		}, version: 3, want: tracked},
		{name: "version 3, another file intent to add", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			write(t, filepath.Join(s.root, ".env"), "A=1\n")
			write(t, filepath.Join(s.root, "a.env"), "A=1\n")
			git(t, s.root, "add", "-N", "a.env")
			return s.root
		}, version: 3, want: notTracked},
		{name: "version 4, pipeline in a directory", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, "billing/.env", "billing/.envrc", "billing/pipeline.yaml", "billing/src/a.go", "billing/src/b.go", "orders/.env")
			git(t, s.root, "update-index", "--index-version", "4")
			return s.root
		}, version: 4, want: tracked},
		{name: "version 4, only names ending in .env", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env", "billing.env", "billing/a.env", "billing/.env.example", "billing/sub/.env", "billing/pipeline.yaml", "orders/.env")
			git(t, s.root, "update-index", "--index-version", "4")
			return s.root
		}, version: 4, want: notTracked},
		{name: "only staged, never committed", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env")
			return s.root
		}, version: 2, want: tracked},
		{name: "committed then deleted from the disk", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env", "pipeline.yaml")
			git(t, s.root, "commit", "-qm", "first")
			if err := os.Remove(filepath.Join(s.root, ".env")); err != nil {
				t.Fatal(err)
			}
			return s.root
		}, version: 2, want: tracked},
		{name: "in a merge conflict", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env", "pipeline.yaml")
			git(t, s.root, "commit", "-qm", "base")
			git(t, s.root, "checkout", "-qb", "other")
			write(t, filepath.Join(s.root, ".env"), "A=other\n")
			git(t, s.root, "commit", "-qam", "other")
			git(t, s.root, "checkout", "-q", "-")
			write(t, filepath.Join(s.root, ".env"), "A=mine\n")
			git(t, s.root, "commit", "-qam", "mine")
			if _, ok := gitResult(t, s.root, "merge", "-q", "other"); ok {
				t.Fatal("the merge did not conflict")
			}
			if got := stages(t, s.root, ".env"); got != "1,2,3" {
				t.Fatalf(".env is at stages %q, want 1,2,3", got)
			}
			return s.root
		}, want: tracked},
		{name: "pipeline at the root, other names only", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, "a.env", "x/.env", ".env.example", "pipeline.yaml")
			return s.root
		}, version: 2, want: notTracked},
		{name: "pipeline in a directory, repository at the root", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, "billing/.env", "billing/pipeline.yaml")
			return s.root
		}, version: 2, want: tracked},
		{name: "pipeline in a directory, .env only outside it", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env", "x/.env", "billing/a.env", "billing/.env.example", "billing/pipeline.yaml")
			return s.root
		}, version: 2, want: notTracked},
		{name: "repository inside the pipeline directory", directory: "billing", build: func(t *testing.T, s *scratch) string {
			dir := s.in("billing")
			gitInit(t, dir)
			add(t, dir, ".env", "pipeline.yaml")
			return dir
		}, version: 2, want: tracked},
		{name: "the root tracks it, the pipeline's own repository does not", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, "billing/.env")
			dir := s.in("billing")
			gitInit(t, dir)
			add(t, dir, "pipeline.yaml")
			return dir
		}, version: 2, want: tracked},
		{name: "the pipeline's own repository tracks it, the root's does not", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, "pipeline.yaml")
			dir := s.in("billing")
			gitInit(t, dir)
			add(t, dir, ".env")
			return dir
		}, version: 2, want: tracked},
		{name: "neither repository tracks it", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env", "billing/a.env")
			dir := s.in("billing")
			gitInit(t, dir)
			add(t, dir, "pipeline.yaml")
			return dir
		}, version: 2, want: notTracked},
		{name: "the pipeline's own repository has no index, the root's has none either", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			gitInit(t, s.in("billing"))
			return ""
		}, want: notTracked},
		{name: "only the root's repository, not tracked", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, "billing/pipeline.yaml")
			return s.root
		}, version: 2, want: notTracked},
		{name: "upper case .ENV", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".ENV")
			return s.root
		}, version: 2, want: tracked},
		{name: "upper case directory", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			s.in("billing")
			add(t, s.root, "Billing/.Env")
			return s.root
		}, version: 2, want: tracked},
		{name: "no index yet", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			write(t, filepath.Join(s.root, ".env"), "A=1\n")
			return ""
		}, want: notTracked},
		{name: "no repository", directory: "billing", build: func(t *testing.T, s *scratch) string {
			write(t, filepath.Join(s.in("billing"), ".env"), "A=1\n")
			return ""
		}, want: noRepository},
		{name: "a repository above the root is not looked for", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.base)
			add(t, s.base, "project/.env")
			return ""
		}, want: noRepository},
		{name: "SHA-256 repository", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root, "--object-format=sha256")
			add(t, s.root, "billing/.env", "billing/pipeline.yaml")
			return s.root
		}, version: 2, want: tracked},
		{name: "SHA-256 repository, not tracked", directory: "billing", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root, "--object-format=sha256")
			add(t, s.root, "billing/a.env", "billing/pipeline.yaml")
			return s.root
		}, version: 2, want: notTracked},
		{name: "index.skipHash", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			git(t, s.root, "config", "index.skipHash", "true")
			add(t, s.root, ".env")
			return s.root
		}, want: tracked},
		{name: "a zero trailer, as index.skipHash writes", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env", "pipeline.yaml")
			zeroTheTrailer(t, s.root, sha1Size)
			return s.root
		}, want: tracked},
		{name: "a zero trailer in a SHA-256 repository", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root, "--object-format=sha256")
			add(t, s.root, ".env", "pipeline.yaml")
			zeroTheTrailer(t, s.root, sha256Size)
			return s.root
		}, want: tracked},
		{name: "a zero trailer, version 4, not tracked", build: func(t *testing.T, s *scratch) string {
			gitInit(t, s.root)
			add(t, s.root, ".env.example", "pipeline.yaml", "src/a.go")
			git(t, s.root, "update-index", "--index-version", "4")
			zeroTheTrailer(t, s.root, sha1Size)
			return s.root
		}, want: notTracked},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			if c.directory != "" {
				s.in(c.directory)
			}
			repository := c.build(t, s)
			if c.version != 0 {
				if got := indexVersion(t, repository); got != c.version {
					t.Fatalf("git wrote index version %d, want %d", got, c.version)
				}
			}
			if got := s.check(c.directory); got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func zeroTheTrailer(t *testing.T, directory string, size int) {
	t.Helper()
	data := readIndexFile(t, directory)
	for i := len(data) - size; i < len(data); i++ {
		data[i] = 0
	}
	writeIndexFile(t, directory, data)
}

// Each of these answers cannotTell with its own reason.
func TestWhatCannotBeReadAnswersCannotTellWithItsReason(t *testing.T) {
	t.Parallel()
	committed := func(t *testing.T, s *scratch) {
		gitInit(t, s.root)
		add(t, s.root, ".env", "pipeline.yaml")
	}
	cases := []struct {
		name      string
		directory string
		build     func(t *testing.T, s *scratch)
		want      Reason
	}{
		{"a .git file", "billing", func(t *testing.T, s *scratch) {
			committed(t, s)
			write(t, filepath.Join(s.in("billing"), ".git"), "gitdir: ../.git\n")
		}, ReasonGitFile},
		{"a .git link", "", func(t *testing.T, s *scratch) {
			dir := s.in("elsewhere")
			gitInit(t, dir)
			add(t, dir, ".env")
			if err := os.Symlink(filepath.Join(dir, ".git"), filepath.Join(s.root, ".git")); err != nil {
				t.Fatal(err)
			}
		}, ReasonGitLink},
		{"a split index", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			git(t, s.root, "update-index", "--split-index")
		}, ReasonSplitIndex},
		{"a sparse index", "", func(t *testing.T, s *scratch) {
			gitInit(t, s.root)
			add(t, s.root, ".env", "a/f", "b/f")
			git(t, s.root, "commit", "-qm", "first")
			git(t, s.root, "sparse-checkout", "init", "--cone", "--sparse-index")
			git(t, s.root, "sparse-checkout", "set", "a")
		}, ReasonSparseIndex},
		{"version 5", "", func(t *testing.T, s *scratch) { setVersion(t, s.root, 5) }, ReasonUnsupportedVersion},
		{"version 1", "", func(t *testing.T, s *scratch) { setVersion(t, s.root, 1) }, ReasonUnsupportedVersion},
		{"truncated", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			data := readIndexFile(t, s.root)
			writeIndexFile(t, s.root, data[:len(data)-7])
		}, ReasonChecksumMismatch},
		{"one byte changed", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			data := readIndexFile(t, s.root)
			data[20] ^= 0xff
			writeIndexFile(t, s.root, data)
		}, ReasonChecksumMismatch},
		{"shorter than a header", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			writeIndexFile(t, s.root, []byte("DIRC"))
		}, ReasonCorrupt},
		{"not an index", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			writeIndexFile(t, s.root, []byte("this is not an index file at all, not at all\n"))
		}, ReasonCorrupt},
		{"an entry count the file cannot hold, checksum right", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			data := readIndexFile(t, s.root)
			data[11] = 0xff
			writeIndexFile(t, s.root, rechecksum(data, sha1Size))
		}, ReasonCorrupt},
		{"a name length that disagrees, checksum right", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			data := readIndexFile(t, s.root)
			data[12+entryStatSize+sha1Size+1]++ // the first entry's flags
			writeIndexFile(t, s.root, rechecksum(data, sha1Size))
		}, ReasonCorrupt},
		{"an unknown required extension", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			data := readIndexFile(t, s.root)
			body := append(append([]byte(nil), data[:len(data)-sha1Size]...), 'z', 'z', 'z', 'z', 0, 0, 0, 0)
			writeIndexFile(t, s.root, rechecksum(append(body, make([]byte, sha1Size)...), sha1Size))
		}, ReasonUnknownExtension},
		{"over the size cap", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			file, err := os.OpenFile(indexPath(s.root), os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := file.Truncate(MaxIndexSize + 1); err != nil {
				t.Fatal(err)
			}
			_ = file.Close()
		}, ReasonTooLarge},
		{"an index that is a link", "", func(t *testing.T, s *scratch) {
			committed(t, s)
			moved := filepath.Join(s.root, ".git", "index.real")
			if err := os.Rename(indexPath(s.root), moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(moved, indexPath(s.root)); err != nil {
				t.Fatal(err)
			}
		}, ReasonIndexLink},
		{"an index that is a directory", "", func(t *testing.T, s *scratch) {
			gitInit(t, s.root)
			if err := os.Mkdir(indexPath(s.root), 0o755); err != nil {
				t.Fatal(err)
			}
		}, ReasonIndexNotRegular},
		{"an unreadable index", "", func(t *testing.T, s *scratch) {
			if os.Geteuid() == 0 {
				t.Skip("root reads a file whatever its mode")
			}
			committed(t, s)
			if err := os.Chmod(indexPath(s.root), 0); err != nil {
				t.Fatal(err)
			}
		}, ReasonIndexUnreadable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			c.build(t, s)
			want := Answer{State: CannotTell, Reason: c.want}
			if got := s.check(c.directory); got != want {
				t.Fatalf("got %+v, want %+v", got, want)
			}
			if logs := s.logs.String(); !strings.Contains(logs, "reason="+string(c.want)) {
				t.Fatalf("no log line names the reason:\n%s", logs)
			}
		})
	}
}

func setVersion(t *testing.T, directory string, version byte) {
	t.Helper()
	gitInit(t, directory)
	add(t, directory, ".env")
	data := readIndexFile(t, directory)
	data[7] = version
	writeIndexFile(t, directory, rechecksum(data, sha1Size))
}
