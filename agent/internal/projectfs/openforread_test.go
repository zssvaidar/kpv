package projectfs

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// OpenForRead (#80) through a pinned directory, by a single name, as
// internal/catalog opens pipeline.yaml: a regular file comes back with its
// bytes, a symbolic link in the last component is refused wherever it
// leads and is never followed, and a name swapped between the description
// and the open is refused however it was swapped.
func TestOpenForReadReadsARegularFileByItsSingleNameInAPinnedDirectory(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	pinned := pinOf(t, allowed(t, f.guard, f.in("inside"), f.in("inside")))
	file, err := pinned.Path().Join("ok.txt")
	if err != nil {
		t.Fatal(err)
	}
	opened, err := file.OpenForRead()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = opened.Close() }()
	data, err := io.ReadAll(opened)
	if err != nil || string(data) != "ok" {
		t.Errorf("read %q (%v), want the file's bytes", data, err)
	}
}

func TestOpenForReadRefusesASymbolicLinkInTheLastComponent(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.write(filepath.Join("project", "inside", "sibling.txt"), "sibling's")
	f.symlink("sibling.txt", filepath.Join("project", "inside", "link-sibling.txt"))
	f.symlink(filepath.Join(f.outside, "secret.txt"), filepath.Join("project", "inside", "link-outside.txt"))
	pinned := pinOf(t, allowed(t, f.guard, f.in("inside"), f.in("inside")))

	for _, name := range []string{"link-sibling.txt", "link-outside.txt"} {
		file, err := pinned.Path().Join(name)
		if err != nil {
			t.Fatal(err)
		}
		opened, err := file.OpenForRead()
		if opened != nil {
			_ = opened.Close()
			t.Errorf("%s was opened through its link", name)
		}
		if KindOf(err) != KindLink {
			t.Errorf("%s refused as %v (%v), want link", name, KindOf(err), err)
		}
	}
}

// The swap between OpenForRead's own description and its open, reached
// through openForRead's hook as pin_test reaches Pin's: a link to a
// sibling regular file, and another regular file outright. Neither hands
// out the swapped-in file, whatever it now is.
func TestOpenForReadRefusesANameSwappedBetweenTheDescriptionAndTheOpen(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		swap func(t *testing.T, f *fixture)
		want ErrorKind
	}{
		{
			"a link to a sibling file",
			func(t *testing.T, f *fixture) {
				at := f.in("inside", "ok.txt")
				if err := os.Remove(at); err != nil {
					t.Error(err)
				}
				if err := os.Symlink("sibling.txt", at); err != nil {
					t.Error(err)
				}
			},
			KindLink,
		},
		{
			"another regular file",
			func(t *testing.T, f *fixture) {
				at := f.in("inside", "ok.txt")
				if err := os.Rename(at, at+".moved"); err != nil {
					t.Error(err)
				}
				if err := os.WriteFile(at, []byte("swapped in"), 0o644); err != nil {
					t.Error(err)
				}
			},
			KindChanged,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			f.write(filepath.Join("project", "inside", "sibling.txt"), "sibling's")
			pinned := pinOf(t, allowed(t, f.guard, f.in("inside"), f.in("inside")))
			file, err := pinned.Path().Join("ok.txt")
			if err != nil {
				t.Fatal(err)
			}
			opened, err := file.openForRead(func() { tc.swap(t, f) })
			if opened != nil {
				data, _ := io.ReadAll(opened)
				_ = opened.Close()
				t.Fatalf("the swapped-in file was handed out: %q", data)
			}
			if KindOf(err) != tc.want {
				t.Errorf("refused as %v (%v), want %v", KindOf(err), err, tc.want)
			}
		})
	}
}
