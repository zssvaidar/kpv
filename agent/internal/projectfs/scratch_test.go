// PrivateScratch (#25): the short-lived files the connectivity probe hands
// to docker by path, beside the roots store and so outside every root.

package projectfs

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestAPrivateScratchFileIsBesideTheRootsStoreOwnerOnly(t *testing.T) {
	t.Parallel()
	f := newRootsFixture(t)
	// The store directory already exists with a looser mode, as a umask or
	// an earlier version could leave it.
	mustMkdirAll(t, filepath.Dir(f.store))
	if err := os.Chmod(filepath.Dir(f.store), 0o755); err != nil {
		t.Fatal(err)
	}
	scratch, err := OpenPrivateScratch(f.roots, "probe")
	if err != nil || scratch == nil {
		t.Fatalf("PrivateScratch = %v, %v", scratch, err)
	}
	path, err := scratch.WriteFile("env-abc", []byte("KPV_SOURCE_BOOTSTRAP_SERVERS=localhost:9092\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(filepath.Dir(f.store), "probe", "env-abc")
	if path != want {
		t.Fatalf("the scratch file is at %q, not beside the roots store at %q", path, want)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "KPV_SOURCE_BOOTSTRAP_SERVERS=localhost:9092\n" {
		t.Fatalf("the scratch file holds %q, %v", raw, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v, %v", info.Mode(), err)
	}
	for _, directory := range []string{filepath.Join(filepath.Dir(f.store), "probe"), filepath.Dir(f.store)} {
		info, err := os.Stat(directory)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Fatalf("directory %s mode %v, %v", directory, info.Mode(), err)
		}
	}
	// No root may hold the scratch directory, as none may hold the store.
	for _, holder := range []string{filepath.Join(filepath.Dir(f.store), "probe"), filepath.Dir(f.store)} {
		_, err := f.roots.Authorize(holder)
		_ = refusedAs(t, err, KindForbidden, "a directory holding the probe scratch")
	}
	if err := scratch.Remove("env-abc"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the scratch file is still there: %v", err)
	}
	// Removing what is not there is no error.
	if err := scratch.Remove("env-abc"); err != nil {
		t.Fatal(err)
	}
}

func TestAPrivateScratchDirectoryHoldsExactlyTheFilesGiven(t *testing.T) {
	t.Parallel()
	f := newRootsFixture(t)
	scratch, err := OpenPrivateScratch(f.roots, "probe")
	if err != nil {
		t.Fatal(err)
	}
	// A directory of that name left behind by an earlier run, holding a file
	// the new context must not carry.
	stale, err := scratch.MakeDirectory("build-1", map[string][]byte{"Dockerfile": []byte("old"), "leftover": []byte("x")})
	if err != nil {
		t.Fatal(err)
	}
	directory, err := scratch.MakeDirectory("build-1", map[string][]byte{"Dockerfile": []byte("FROM scratch\n"), "probe.py": []byte("print()\n")})
	if err != nil {
		t.Fatal(err)
	}
	if directory != stale {
		t.Fatalf("the second call made %q, not %q", directory, stale)
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "Dockerfile,probe.py" {
		t.Fatalf("the context holds %v", names)
	}
	if raw, err := os.ReadFile(filepath.Join(directory, "Dockerfile")); err != nil || string(raw) != "FROM scratch\n" {
		t.Fatalf("Dockerfile holds %q, %v", raw, err)
	}
	if info, err := os.Stat(directory); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory mode %v, %v", info.Mode(), err)
	}
	if info, err := os.Stat(filepath.Join(directory, "probe.py")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode %v, %v", info.Mode(), err)
	}
	if err := scratch.Remove("build-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(directory); !os.IsNotExist(err) {
		t.Fatalf("the context directory is still there: %v", err)
	}
}

func TestAPrivateScratchNameIsOnePlainNameAndNotTheRootsStore(t *testing.T) {
	t.Parallel()
	f := newRootsFixture(t)
	for _, name := range []string{"", ".", "..", "a/b", "../x", ".hidden", "a\x00b", "roots.json"} {
		scratch, err := OpenPrivateScratch(f.roots, name)
		if scratch != nil || err == nil {
			t.Fatalf("OpenPrivateScratch(%q) = %v, %v", name, scratch, err)
		}
		_ = refusedAs(t, err, KindInvalid, "a scratch directory called "+name)
	}
	scratch, err := OpenPrivateScratch(f.roots, "probe")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", "..", "a/b", "../../x", ".hidden", "a\x00b", "env.corrupt-20260101T000000Z"} {
		if _, err := scratch.WriteFile(name, []byte("x")); err == nil {
			t.Fatalf("WriteFile(%q) was not refused", name)
		} else {
			_ = refusedAs(t, err, KindInvalid, "a scratch file called "+name)
		}
		if _, err := scratch.MakeDirectory(name, nil); err == nil {
			t.Fatalf("MakeDirectory(%q) was not refused", name)
		}
		if err := scratch.Remove(name); err == nil {
			t.Fatalf("Remove(%q) was not refused", name)
		}
		if _, err := scratch.MakeDirectory("build-1", map[string][]byte{name: []byte("x")}); err == nil {
			t.Fatalf("MakeDirectory with a file called %q was not refused", name)
		}
	}
	// A refused file name left nothing behind.
	if _, err := os.Lstat(filepath.Join(filepath.Dir(f.store), "probe", "build-1")); !os.IsNotExist(err) {
		t.Fatalf("a refused context was made anyway: %v", err)
	}
}

func TestWithoutARootsStoreThereIsNoPrivateScratch(t *testing.T) {
	t.Parallel()
	f := newRootsFixture(t)
	roots, err := OpenRoots(f.browser, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	scratch, err := OpenPrivateScratch(roots, "probe")
	if scratch != nil || err != nil {
		t.Fatalf("PrivateScratch without a store = %v, %v", scratch, err)
	}
}

func TestAPrivateScratchThatIsASymbolicLinkIsNeverGoneThrough(t *testing.T) {
	t.Parallel()
	f := newRootsFixture(t)
	mustMkdirAll(t, filepath.Dir(f.store))
	target := filepath.Join(t.TempDir(), "elsewhere")
	mustMkdirAll(t, target)
	if err := os.Symlink(target, filepath.Join(filepath.Dir(f.store), "probe")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	scratch, err := OpenPrivateScratch(f.roots, "probe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scratch.WriteFile("env-abc", []byte("x")); err == nil {
		t.Fatal("a write went through the link")
	}
	if _, err := scratch.MakeDirectory("build-1", map[string][]byte{"Dockerfile": []byte("x")}); err == nil {
		t.Fatal("a context went through the link")
	}
	if err := scratch.Remove("env-abc"); err == nil {
		t.Fatal("a removal went through the link")
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatalf("the link's target gained %v, %v", entries, err)
	}
}
