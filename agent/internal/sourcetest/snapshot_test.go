package sourcetest

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeTree(t *testing.T, root string) {
	t.Helper()
	write := func(name, content string) {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("file.txt", "content\n")
	write("empty.txt", "")
	write("sub/nested.txt", "nested\n")
	write("skipped/inner.txt", "inner\n")
	if err := os.Symlink("file.txt", filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotDescribesEveryEntryRelativeToTheDirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTree(t, root)
	got := Snapshot(t, root, "skipped")
	want := map[string]string{
		".":                                "drwxr-xr-x",
		"empty.txt":                        "-rw-r--r-- ",
		"file.txt":                         "-rw-r--r-- content\n",
		"link.txt":                         "Lrwxrwxrwx -> file.txt",
		"sub":                              "drwxr-xr-x",
		filepath.Join("sub", "nested.txt"): "-rw-r--r-- nested\n",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("snapshot is %q, want %q", got, want)
	}
	// A skipped file is left out by its own name, not only a subtree.
	if got := Snapshot(t, root, "file.txt"); got["file.txt"] != "" {
		if _, present := got["file.txt"]; present {
			t.Fatalf("the skipped file is in %q", got)
		}
	}
}

func TestSnapshotMarksAnUnreadableRegularFileInsteadOfFailing(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("permission bits do not stop root")
	}
	root := t.TempDir()
	writeTree(t, root)
	path := filepath.Join(root, "file.txt")
	if err := os.Chmod(path, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	got := Snapshot(t, root)
	if want := "---------- (unreadable)"; got["file.txt"] != want {
		t.Fatalf("the unreadable file is %q, want %q", got["file.txt"], want)
	}
	// The marking is not the readable-empty description: the two must
	// stay told apart, or a file that becomes unreadable reads as a
	// file that became empty.
	if got["empty.txt"] != "-rw-r--r-- " {
		t.Fatalf("the empty file is %q", got["empty.txt"])
	}
}
