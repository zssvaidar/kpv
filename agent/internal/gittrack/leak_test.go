package gittrack

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// No answer or log line holds a path, a file's content or a byte of the
// index: a known value is written into .env, into a tracked file and into
// the pipeline directory's name, and every answer and log line of a tracked,
// a not tracked and each cannot-tell repository is searched for it, for the
// scratch path and for the index's own checksum.
func TestNoAnswerOrLogLineHoldsAPathContentOrIndexBytes(t *testing.T) {
	t.Parallel()
	const canary = "kpv-canary-7f3a91c2"
	directory := "pipe-" + canary
	builds := map[string]func(t *testing.T, s *scratch, dir string){
		"tracked": func(t *testing.T, s *scratch, dir string) {
			gitInit(t, s.root)
			write(t, filepath.Join(dir, ".env"), "PASSWORD="+canary+"\n")
			write(t, filepath.Join(dir, "secret.txt"), canary+"\n")
			git(t, s.root, "add", ".")
		},
		"not tracked": func(t *testing.T, s *scratch, dir string) {
			gitInit(t, s.root)
			write(t, filepath.Join(dir, ".env"), "PASSWORD="+canary+"\n")
			write(t, filepath.Join(dir, "secret.txt"), canary+"\n")
			git(t, s.root, "add", "--", filepath.Join(directory, "secret.txt"))
		},
		"corrupt": func(t *testing.T, s *scratch, dir string) {
			gitInit(t, s.root)
			write(t, filepath.Join(dir, ".env"), "PASSWORD="+canary+"\n")
			git(t, s.root, "add", ".")
			data := readIndexFile(t, s.root)
			writeIndexFile(t, s.root, data[:len(data)-3])
		},
		"git file": func(t *testing.T, _ *scratch, dir string) {
			write(t, filepath.Join(dir, ".git"), "gitdir: "+canary+"\n")
		},
		"split index": func(t *testing.T, s *scratch, dir string) {
			gitInit(t, s.root)
			write(t, filepath.Join(dir, ".env"), "PASSWORD="+canary+"\n")
			git(t, s.root, "add", ".")
			git(t, s.root, "update-index", "--split-index")
		},
	}
	for name, build := range builds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newScratch(t)
			dir := s.in(directory)
			build(t, s, dir)
			searched := []string{canary, s.base}
			if data, err := os.ReadFile(indexPath(s.root)); err == nil && len(data) > 20 {
				searched = append(searched, hex.EncodeToString(data[len(data)-20:]), string(data[len(data)-20:]))
			}
			answer := s.check(directory)
			text := fmt.Sprintf("%v %+v %#v", answer, answer, answer) + s.logs.String()
			for _, value := range searched {
				if strings.Contains(text, value) {
					t.Fatalf("the answer or a log line holds %q:\n%s", value, text)
				}
			}
		})
	}
}
