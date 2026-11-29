package manifests

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// tree is one scratch directory, the authorized root, that a test fills and
// detects in. Nothing here is the real home or a real project.
type tree struct {
	t    *testing.T
	root string
}

func newTree(t *testing.T) *tree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "project")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return &tree{t: t, root: root}
}

// write writes a file relative to the root, making its directories.
func (tr *tree) write(name, text string) {
	tr.t.Helper()
	path := filepath.Join(tr.root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		tr.t.Fatal(err)
	}
}

// detect runs Detect on the directory relative to the root ("" the root
// itself), pinned through a guard over the root as a caller holds one. It
// snapshots the whole root before and after and fails on any difference, so
// every test here is also the read-only test.
func (tr *tree) detect(directory string) (Report, error) {
	tr.t.Helper()
	before := snapshot(tr.t, tr.root)
	guard, err := projectfs.New(tr.root)
	if err != nil {
		tr.t.Fatal(err)
	}
	defer func() { _ = guard.Close() }()
	resolved, err := guard.Resolve(filepath.Join(tr.root, directory))
	if err != nil {
		tr.t.Fatal(err)
	}
	pin, err := resolved.Pin()
	if err != nil {
		tr.t.Fatal(err)
	}
	report, detectErr := Detect(pin.Path())
	_ = pin.Close()
	after := snapshot(tr.t, tr.root)
	if !reflect.DeepEqual(before, after) {
		tr.t.Errorf("detection changed the directory:\nbefore %v\nafter  %v", before, after)
	}
	return report, detectErr
}

// mustDetect is detect with no error expected.
func (tr *tree) mustDetect(directory string) Report {
	tr.t.Helper()
	report, err := tr.detect(directory)
	if err != nil {
		tr.t.Fatalf("Detect: %v", err)
	}
	return report
}

// snapshot is every entry under root: name, mode, size, modification time
// and, for a readable regular file, the SHA-256 of its content; a link's
// target.
func snapshot(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			out = append(out, path+" walk error")
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %v %d %d", path, info.Mode(), info.Size(), info.ModTime().UnixNano())
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			line += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				line += " unreadable"
			} else {
				sum := sha256.Sum256(data)
				line += " " + hex.EncodeToString(sum[:])
			}
		}
		out = append(out, line)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(out)
	return out
}

// entry is a Manifest written short for comparison.
func entry(file string, kind Kind, outcome Outcome, dependencies []Dependency, clients ...string) Manifest {
	return Manifest{File: file, Kind: kind, Outcome: outcome, Dependencies: dependencies, Clients: clients}
}

func names(list ...string) []Dependency {
	out := []Dependency{}
	for _, name := range list {
		out = append(out, Dependency{Name: name})
	}
	return out
}

// same fails unless got equals want as printed, which treats a nil and an
// empty slice alike.
func same(t *testing.T, got, want any) {
	t.Helper()
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// The snapshot sees each change it is there to catch, so the read-only check
// in detect is not vacuous.
func TestTheSnapshotSeesAChangedFile(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	tr.write("requirements.txt", "a\n")
	before := snapshot(t, tr.root)
	path := filepath.Join(tr.root, "requirements.txt")
	for _, change := range []func(){
		func() { tr.write("requirements.txt", "b\n") },
		func() {
			if err := os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
				t.Fatal(err)
			}
		},
		func() {
			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		func() { tr.write("new.txt", "") },
	} {
		change()
		after := snapshot(t, tr.root)
		if reflect.DeepEqual(before, after) {
			t.Errorf("the snapshot did not see a change: %v", after)
		}
		before = after
	}
}
