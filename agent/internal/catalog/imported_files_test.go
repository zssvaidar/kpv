// An importable directory as the working copy and the conflict check reach
// it (#97): WithImportedFiles and ReadImportedSource, beside WithFiles and
// ReadSource, which keep refusing it. The two kinds of directory stay
// separate entry points.

package catalog

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// importWorld is a root holding the importable directory app (src/main.py,
// no pipeline.yaml), the pipeline billing, a dot directory, a link to app,
// and a second root that is itself a pipeline with a directory inside it.
func importWorld(t *testing.T) (*world, string, Location) {
	t.Helper()
	w := newWorld(t)
	root := w.root("code")
	write(t, filepath.Join(root, "app", "src", "main.py"), "print('hi')\n")
	write(t, filepath.Join(root, "app", "README"), "an import\n")
	pipelineAt(t, root, "billing", "billing")
	write(t, filepath.Join(root, ".hidden", "main.py"), "hidden\n")
	if err := os.Symlink(filepath.Join(root, "app"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	return w, root, Location{Root: root, Directory: "app"}
}

func TestAnImportIsReadWrittenAndRemovedThroughWithImportedFiles(t *testing.T) {
	t.Parallel()
	w, root, app := importWorld(t)
	before := sourcetest.Snapshot(t, root)
	err := w.catalog.WithImportedFiles(app, func(files *Files) error {
		current, err := files.Read("src/main.py")
		if err != nil || !current.Present || current.Kind != "" || string(current.Data) != "print('hi')\n" {
			t.Errorf("Read = %+v, %v", current, err)
		}
		if current, err := files.Read("src/none.py"); err != nil || current.Present {
			t.Errorf("a missing file reads as %+v, %v", current, err)
		}
		if err := files.Verify(); err != nil {
			t.Errorf("Verify: %v", err)
		}
		if err := files.Write("src/main.py", []byte("print('written')\r\n")); err != nil {
			t.Errorf("Write: %v", err)
		}
		if err := files.Write("lib/new.py", []byte("new\n")); err != nil {
			t.Errorf("Write in a new directory: %v", err)
		}
		// pipeline.yaml deeper than the top is any other file.
		if err := files.Write("src/pipeline.yaml", []byte("x: 1\n")); err != nil {
			t.Errorf("Write src/pipeline.yaml: %v", err)
		}
		if err := files.Remove("README"); err != nil {
			t.Errorf("Remove: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	after := sourcetest.Snapshot(t, root)
	for _, path := range []string{"app/src/main.py", "app/lib/new.py", "app/lib", "app/src/pipeline.yaml", "app/README"} {
		delete(before, path)
		delete(after, path)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("more than the written files changed:\nbefore %v\nafter  %v", before, after)
	}
	dir := filepath.Join(root, "app")
	if got := read(t, filepath.Join(dir, "src", "main.py")); got != "print('written')\r\n" {
		t.Errorf("src/main.py is %q", got)
	}
	if got := read(t, filepath.Join(dir, "lib", "new.py")); got != "new\n" {
		t.Errorf("lib/new.py is %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "README")); !os.IsNotExist(err) {
		t.Errorf("README was not removed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, FileName)); !os.IsNotExist(err) {
		t.Errorf("a pipeline.yaml appeared: %v", err)
	}

	// The root itself, holding no pipeline.yaml, is an import too.
	plain := w.root("plain")
	write(t, filepath.Join(plain, "main.go"), "package main\n")
	if err := w.catalog.WithImportedFiles(Location{Root: plain}, func(files *Files) error {
		current, err := files.Read("main.go")
		if err != nil || string(current.Data) != "package main\n" {
			t.Errorf("the root's main.go reads as %+v, %v", current, err)
		}
		return files.Verify()
	}); err != nil {
		t.Fatal(err)
	}
}

func TestWithImportedFilesRefusesWhatIsNotAnImportAndNeverCallsFn(t *testing.T) {
	t.Parallel()
	w, root, _ := importWorld(t)
	pipelineRoot := w.root("single")
	write(t, filepath.Join(pipelineRoot, FileName), valid("single"))
	write(t, filepath.Join(pipelineRoot, "inside", "main.py"), "inside\n")
	revoked := w.root("revoked")
	write(t, filepath.Join(revoked, "app", "main.py"), "revoked\n")
	if _, err := w.roots.Revoke(revoked); err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		location Location
		want     ErrorKind
	}{
		"no root":                        {Location{}, KindInvalid},
		"a slash in the directory":       {Location{Root: root, Directory: "a/b"}, KindInvalid},
		"a pipeline directory":           {Location{Root: root, Directory: "billing"}, KindRootIsPipeline},
		"a root that is a pipeline":      {Location{Root: pipelineRoot}, KindRootIsPipeline},
		"a missing directory":            {Location{Root: root, Directory: "missing"}, KindNotFound},
		"a dot directory":                {Location{Root: root, Directory: ".hidden"}, KindNotFound},
		"a link":                         {Location{Root: root, Directory: "linked"}, KindLink},
		"a revoked root":                 {Location{Root: revoked, Directory: "app"}, KindNotAuthorized},
		"a directory in a pipeline root": {Location{Root: pipelineRoot, Directory: "inside"}, KindNotFound},
	}
	before := sourcetest.Snapshot(t, w.home)
	for name, test := range cases {
		called := false
		err := w.catalog.WithImportedFiles(test.location, func(*Files) error {
			called = true
			return nil
		})
		if called || err == nil || kindOf(t, err) != test.want {
			t.Errorf("%s: called %v, answered %v, want %s", name, called, err, test.want)
		}
	}
	if after := sourcetest.Snapshot(t, w.home); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused WithImportedFiles changed the disk:\nbefore %v\nafter  %v", before, after)
	}
}

func TestAnImportedFilesRefusesPipelineYAMLAndTheStagingRulesInEveryOperation(t *testing.T) {
	t.Parallel()
	w, root, app := importWorld(t)
	dir := filepath.Join(root, "app")
	if err := os.Symlink(filepath.Join(dir, "src"), filepath.Join(dir, "dir-link")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "generated", "x"), "generated\n")
	write(t, filepath.Join(dir, MessagesFileName), "{}\n")
	cases := map[string]ErrorKind{
		"pipeline.yaml":     KindReserved,
		"PIPELINE.YAML":     KindReserved,
		"Pipeline.Yaml":     KindReserved,
		"generated/x":       KindGenerated,
		MessagesFileName:    KindReserved,
		"../x":              KindInvalid,
		"dir-link/main.py":  KindLink,
		"dir-link/other.py": KindLink,
	}
	before := sourcetest.Snapshot(t, w.home)
	err := w.catalog.WithImportedFiles(app, func(files *Files) error {
		for path, want := range cases {
			if _, err := files.Read(path); err == nil || kindOf(t, err) != want {
				t.Errorf("Read %s: %v, want %s", path, err, want)
			}
			if err := files.Write(path, []byte("written\n")); err == nil || kindOf(t, err) != want {
				t.Errorf("Write %s: %v, want %s", path, err, want)
			}
			if err := files.Remove(path); err == nil || kindOf(t, err) != want {
				t.Errorf("Remove %s: %v, want %s", path, err, want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if after := sourcetest.Snapshot(t, w.home); !reflect.DeepEqual(before, after) {
		t.Fatalf("a refused operation changed the disk:\nbefore %v\nafter  %v", before, after)
	}
	// A pipeline's Files still reads and writes pipeline.yaml (#77).
	if err := w.catalog.WithFiles(Location{Root: root, Directory: "billing"}, func(files *Files) error {
		current, err := files.Read(FileName)
		if err != nil || !current.Present {
			t.Errorf("a pipeline's pipeline.yaml reads as %+v, %v", current, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyRefusesAnImportThatBecameAPipelineOrALink(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		directory string
		change    func(t *testing.T, root string)
		want      ErrorKind
	}{
		"pipeline.yaml in the directory": {"app", func(t *testing.T, root string) {
			write(t, filepath.Join(root, "app", FileName), valid("app"))
		}, KindRootIsPipeline},
		"pipeline.yaml in the directory, as a directory": {"app", func(t *testing.T, root string) {
			mkdir(t, filepath.Join(root, "app", FileName))
		}, KindRootIsPipeline},
		"pipeline.yaml in the root above it": {"app", func(t *testing.T, root string) {
			write(t, filepath.Join(root, FileName), valid("root"))
		}, KindNotFound},
		"pipeline.yaml in the root that is the import": {"", func(t *testing.T, root string) {
			write(t, filepath.Join(root, FileName), valid("root"))
		}, KindRootIsPipeline},
		"the directory swapped for a link": {"app", func(t *testing.T, root string) {
			if err := os.Rename(filepath.Join(root, "app"), filepath.Join(root, "app-old")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(root, "app-old"), filepath.Join(root, "app")); err != nil {
				t.Fatal(err)
			}
		}, KindLink},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w, root, _ := importWorld(t)
			if test.directory == "" {
				// The root itself is an import only while nothing in it is
				// a pipeline.
				if err := os.RemoveAll(filepath.Join(root, "billing")); err != nil {
					t.Fatal(err)
				}
			}
			written := false
			err := w.catalog.WithImportedFiles(Location{Root: root, Directory: test.directory}, func(files *Files) error {
				path := "src/main.py"
				if test.directory == "" {
					path = "app/src/main.py"
				}
				if _, err := files.Read(path); err != nil {
					return err
				}
				test.change(t, root)
				if err := files.Verify(); err != nil {
					return err
				}
				written = true
				return files.Write(path, []byte("written\n"))
			})
			if written || err == nil || kindOf(t, err) != test.want {
				t.Fatalf("written %v, answered %v, want %s", written, err, test.want)
			}
		})
	}
}

func TestReadImportedSourceRefusesWhatReadSourceRefuses(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root := w.root("code")
	pipelineAt(t, root, "orders", "orders")
	mkdir(t, filepath.Join(root, "plain"))
	pipelineCases := plantEveryWayNotAFile(t, filepath.Join(root, "orders"))
	importCases := plantEveryWayNotAFile(t, filepath.Join(root, "plain"))
	orders, plain := Location{Root: root, Directory: "orders"}, Location{Root: root, Directory: "plain"}
	for name, test := range pipelineCases {
		_, pipelineErr := w.catalog.ReadSource(orders, test.path)
		_, importErr := w.catalog.ReadImportedSource(plain, importCases[name].path)
		if sourceKind(t, pipelineErr) != test.want || sourceKind(t, importErr) != test.want {
			t.Errorf("%s: ReadSource %v, ReadImportedSource %v, want %s", name, pipelineErr, importErr, test.want)
		}
	}

	// The path rules and the reserved names, before anything is touched.
	for path, want := range map[string]ErrorKind{
		"../x": KindInvalid, ".env": KindInvalid, "src/": KindInvalid,
		FileName: KindReserved, "PIPELINE.YAML": KindReserved, MessagesFileName: KindReserved,
	} {
		if _, err := w.catalog.ReadImportedSource(plain, path); sourceKind(t, err) != want {
			t.Errorf("ReadImportedSource %s: %v, want %s", path, err, want)
		}
	}

	// Read back exactly, generated/ readable and marked as ReadSource marks it.
	write(t, filepath.Join(root, "plain", "generated", "x.py"), "# generated\n")
	got, err := w.catalog.ReadImportedSource(plain, "src/main.py")
	if err != nil || string(got.Text) != "print('hi')\n" || got.SHA256 != hashOf("print('hi')\n") || got.Location != plain {
		t.Fatalf("ReadImportedSource = %+v, %v", got, err)
	}
	if got, err := w.catalog.ReadImportedSource(plain, "generated/x.py"); err != nil || !got.Generated {
		t.Fatalf("generated/x.py = %+v, %v", got, err)
	}

	// The locations: what PinImportable refuses.
	pipelineAt(t, root, ".hidden", "hidden")
	if err := os.Symlink(filepath.Join(root, "plain"), filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		location Location
		want     ErrorKind
	}{
		"a pipeline directory":         {orders, KindRootIsPipeline},
		"a missing directory":          {Location{Root: root, Directory: "gone"}, KindNotFound},
		"a dot directory":              {Location{Root: root, Directory: ".hidden"}, KindNotFound},
		"a link":                       {Location{Root: root, Directory: "linked"}, KindLink},
		"an unauthorized root":         {Location{Root: filepath.Join(w.home, "elsewhere"), Directory: "plain"}, KindNotAuthorized},
		"a root holding a pipeline in": {Location{Root: root}, ""},
	} {
		_, err := w.catalog.ReadImportedSource(test.location, "src/main.py")
		if test.want == "" {
			// The root holds no pipeline.yaml, so it is an import; the
			// file is simply not at its top.
			if sourceKind(t, err) != KindNotFound {
				t.Errorf("%s: %v, want notFound for the file", name, err)
			}
			continue
		}
		if sourceKind(t, err) != test.want {
			t.Errorf("%s: %v, want %s", name, err, test.want)
		}
	}

	// A root that is renamed away answers for itself.
	if err := os.Rename(root, root+"-moved"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.catalog.ReadImportedSource(plain, "src/main.py"); sourceKind(t, err) != KindRootUnavailable {
		t.Errorf("an unavailable root: %v", err)
	}
}

func TestWithFilesAndReadSourceStillRefuseAnImportableDirectory(t *testing.T) {
	t.Parallel()
	w, root, app := importWorld(t)
	before := sourcetest.Snapshot(t, root)
	called := false
	err := w.catalog.WithFiles(app, func(*Files) error {
		called = true
		return nil
	})
	if called || err == nil || kindOf(t, err) != KindNotFound {
		t.Fatalf("WithFiles on an import: called %v, %v", called, err)
	}
	if _, err := w.catalog.ReadSource(app, "src/main.py"); sourceKind(t, err) != KindNotFound {
		t.Fatalf("ReadSource on an import: %v", err)
	}
	if _, err := w.catalog.WriteSource(SourceWrite{Location: app, Path: "src/main.py", Text: "x", ExpectedSHA256: hashOf("print('hi')\n")}); sourceKind(t, err) != KindNotFound {
		t.Fatalf("WriteSource on an import: %v", err)
	}
	if after := sourcetest.Snapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Fatalf("the disk changed:\nbefore %v\nafter  %v", before, after)
	}
}
