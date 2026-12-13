package sourcetest

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// Snapshot is everything under dir, byte for byte, keyed by the path
// relative to dir ("." for dir itself): each entry's mode, and for a
// regular file its content, for a link its target. Entries at a path
// named in skip (relative to dir) are left out, with their subtree when
// the named entry is a directory.
//
// A regular file that cannot be read for permission reasons is recorded
// as its mode plus "(unreadable)" rather than failing the snapshot: the
// trees this snapshots hold chmod-0 files as fixtures (a manifest a run
// must refuse, a file a listing must still name), and a snapshot that
// failed on them could not show that nothing changed around them. Any
// other read failure fails the test. Only regular files are read, so a
// FIFO in the tree cannot block the walk. Comparing two snapshots is
// each caller's own; the comparators differ (a whole-tree equality, a
// diff that ignores named changed paths, a report of every difference)
// and stay with their packages.
func Snapshot(t testing.TB, dir string, skip ...string) map[string]string {
	t.Helper()
	skipped := map[string]bool{}
	for _, name := range skip {
		skipped[name] = true
	}
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if skipped[relative] {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		description := info.Mode().String()
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			description += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			switch {
			case errors.Is(err, fs.ErrPermission):
				description += " (unreadable)"
			case err != nil:
				return err
			default:
				description += " " + string(data)
			}
		}
		out[relative] = description
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
