// A working copy of an importable directory (#97): StageImported, and the
// review, apply, restore and list of what it staged, through
// catalog.WithImportedFiles. A working copy holds one kind of directory, and
// a directory that changes kind under it is refused, never written.

package workcopy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// imported makes an authorized root holding the importable directory "app"
// (src/main.py, src/old.py and .env, no pipeline.yaml) and answers the root
// and location.
func (w *world) imported() (string, catalog.Location) {
	w.t.Helper()
	root := filepath.Join(w.home, "project")
	mkdir(w.t, root)
	if _, err := w.roots.Authorize(root); err != nil {
		w.t.Fatal(err)
	}
	write(w.t, filepath.Join(root, "app", "src", "main.py"), "print('hi')\n")
	write(w.t, filepath.Join(root, "app", "src", "old.py"), "old\n")
	write(w.t, filepath.Join(root, "app", ".env"), "SECRET=do-not-copy\n")
	write(w.t, filepath.Join(root, "other.txt"), "beside\n")
	return root, catalog.Location{Root: root, Directory: "app"}
}

func (w *world) stageImported(location catalog.Location, changes ...Change) string {
	w.t.Helper()
	revision, err := w.store.StageImported(location, changes...)
	if err != nil {
		w.t.Fatalf("StageImported: %v", err)
	}
	return revision
}

// storedJSON reads the one stored file whose name starts with prefix as a
// generic object.
func (w *world) storedJSON(prefix string) (string, map[string]any) {
	w.t.Helper()
	for _, name := range w.treeFiles() {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		path := filepath.Join(w.config, TreeName, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			w.t.Fatal(err)
		}
		var object map[string]any
		if err := json.Unmarshal(raw, &object); err != nil {
			w.t.Fatal(err)
		}
		return path, object
	}
	w.t.Fatalf("no stored file %s* in %v", prefix, w.treeFiles())
	return "", nil
}

// rewrite writes object back to path, as a hand edit of the store would.
func rewrite(t *testing.T, path string, object map[string]any) {
	t.Helper()
	raw, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

const pipelineYAML = "id: app\n"

func TestAnImportIsStagedReviewedAppliedAndRestoredByteForByte(t *testing.T) {
	t.Parallel()
	for _, restart := range []bool{false, true} {
		name := "one session"
		if restart {
			name = "across a store restart"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			root, location := w.imported()
			before := sourcetest.Snapshot(t, root)
			revision := w.stageImported(location,
				Change{Path: "src/main.py", Text: []byte("print('café')\r\n")},
				Change{Path: "src/new.py", Text: []byte("new")},
				Change{Path: "src/old.py", Delete: true},
			)
			sameTree(t, before, sourcetest.Snapshot(t, root))
			if _, object := w.storedJSON(copyPrefix); object["imported"] != true {
				t.Fatalf("the stored working copy is %v, want imported", object)
			}
			if restart {
				w.open(true)
			}
			review := w.review(location)
			if review.Revision != revision || len(review.Files) != 3 {
				t.Fatalf("review %+v", review)
			}
			for index, want := range []FileReview{
				{Path: "src/main.py", Change: Modified, State: Ready, Base: []byte("print('hi')\n"), Staged: []byte("print('café')\r\n")},
				{Path: "src/new.py", Change: Added, State: Ready, Staged: []byte("new")},
				{Path: "src/old.py", Change: Deleted, State: Ready, Base: []byte("old\n")},
			} {
				got := review.Files[index]
				if got.Path != want.Path || got.Change != want.Change || got.State != want.State || string(got.Base) != string(want.Base) || string(got.Staged) != string(want.Staged) {
					t.Fatalf("file %d is %+v, want %+v", index, got, want)
				}
			}
			list, err := w.store.List()
			if err != nil || len(list.Copies) != 1 || !list.Copies[0].Available {
				t.Fatalf("List = %+v, %v", list, err)
			}

			report, err := w.store.Apply(location, revision)
			if err != nil {
				t.Fatal(err)
			}
			if !report.Complete || results(report) != "src/main.py:written,src/new.py:written,src/old.py:written" {
				t.Fatalf("report %s", results(report))
			}
			after := sourcetest.Snapshot(t, root)
			sameTree(t, before, after, "app/src/main.py", "app/src/new.py", "app/src/old.py")
			app := filepath.Join(root, "app")
			if got := readFile(t, filepath.Join(app, "src", "main.py")); got != "print('café')\r\n" {
				t.Fatalf("src/main.py is %q", got)
			}
			if got := readFile(t, filepath.Join(app, "src", "new.py")); got != "new" {
				t.Fatalf("src/new.py is %q", got)
			}
			if _, err := os.Lstat(filepath.Join(app, "src", "old.py")); !os.IsNotExist(err) {
				t.Fatalf("src/old.py is still there: %v", err)
			}
			if _, err := os.Lstat(filepath.Join(app, "pipeline.yaml")); !os.IsNotExist(err) {
				t.Fatalf("an apply made the import a pipeline: %v", err)
			}
			if _, object := w.storedJSON(snapshotPrefix); object["imported"] != true {
				t.Fatalf("the snapshot is %v, want imported", object)
			}
			if restart {
				w.open(true)
			}

			// After the apply nothing is staged, and the review still shows
			// the import's snapshot.
			review = w.review(location)
			if review.Revision != "" || len(review.Files) != 0 || len(review.Snapshots) != 1 || review.Snapshots[0].ID != report.Snapshot {
				t.Fatalf("the review after the apply: %+v", review)
			}

			restored, err := w.store.Restore(location, report.Snapshot)
			if err != nil {
				t.Fatal(err)
			}
			if !restored.Complete || results(restored) != "src/main.py:written,src/new.py:written,src/old.py:written" {
				t.Fatalf("restore %s", results(restored))
			}
			sameTree(t, before, sourcetest.Snapshot(t, root))
		})
	}
}

func TestStageImportedRefusesPipelineYAMLAndAPipelineDirectory(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root, location := w.imported()
	before := sourcetest.Snapshot(t, root)
	for _, change := range []Change{
		{Path: "pipeline.yaml", Text: []byte(pipelineYAML)},
		{Path: "PIPELINE.YAML", Text: []byte(pipelineYAML)},
		{Path: "Pipeline.yaml", Delete: true},
	} {
		_, err := w.store.StageImported(location, change)
		_ = kindIs(t, err, KindReserved)
	}
	_, err := w.store.StageImported(location, Change{Path: "kpv-messages.json", Text: []byte("{}")})
	_ = kindIs(t, err, KindReserved)
	_, err = w.store.StageImported(location, Change{Path: "generated/x.py", Text: []byte("x")})
	_ = kindIs(t, err, KindGenerated)
	_, err = w.store.StageImported(location, Change{Path: "../x", Text: []byte("x")})
	_ = kindIs(t, err, KindInvalid)
	sameTree(t, before, sourcetest.Snapshot(t, root))

	// A pipeline directory is not an import: its directory is refused as a
	// pipeline, and Stage refuses the import as no pipeline.
	write(t, filepath.Join(root, "billing", "pipeline.yaml"), pipelineYAML)
	write(t, filepath.Join(root, "billing", "main.py"), "billing\n")
	before = sourcetest.Snapshot(t, root)
	_, err = w.store.StageImported(catalog.Location{Root: root, Directory: "billing"}, Change{Path: "main.py", Text: []byte("x")})
	_ = kindIs(t, err, KindChanged)
	_, err = w.store.Stage(location, Change{Path: "src/main.py", Text: []byte("x")})
	_ = kindIs(t, err, KindNotFound)
	if files := w.treeFiles(); len(files) != 0 {
		t.Fatalf("a refused stage wrote %v", files)
	}
	sameTree(t, before, sourcetest.Snapshot(t, root))
}

func TestACopyAndASnapshotWithoutTheFlagReadAsAPipelines(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root, location := w.pipeline()
	revision := w.stage(location, Change{Path: "src/main.py", Text: []byte("x\n")})
	path, object := w.storedJSON(copyPrefix)
	if _, present := object["imported"]; present {
		t.Fatalf("a pipeline's working copy carries the flag: %v", object)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "imported") {
		t.Fatalf("a pipeline's working copy names the flag: %s", raw)
	}
	report, err := w.store.Apply(location, revision)
	if err != nil {
		t.Fatal(err)
	}
	if _, object := w.storedJSON(snapshotPrefix); object["imported"] != nil {
		t.Fatalf("a pipeline's snapshot carries the flag: %v", object)
	}
	if readFile(t, filepath.Join(root, "app", "src", "main.py")) != "x\n" {
		t.Fatal("not applied")
	}
	if _, err := w.store.Restore(location, report.Snapshot); err != nil {
		t.Fatal(err)
	}
	if readFile(t, filepath.Join(root, "app", "src", "main.py")) != "print('hi')\n" {
		t.Fatal("not restored")
	}
}

func TestAFlagFlippedByHandIsRefusedAndNeverWrites(t *testing.T) {
	t.Parallel()
	t.Run("a pipeline's working copy made imported", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		root, location := w.pipeline()
		revision := w.stage(location, Change{Path: "src/main.py", Text: []byte("x\n")})
		path, object := w.storedJSON(copyPrefix)
		object["imported"] = true
		rewrite(t, path, object)
		before := sourcetest.Snapshot(t, root)
		_, err := w.store.Apply(location, revision)
		_ = kindIs(t, err, KindChanged)
		sameTree(t, before, sourcetest.Snapshot(t, root))
		if snapshots := w.store.storedSnapshots(location); len(snapshots) != 0 {
			t.Fatalf("a refused apply took a snapshot: %d", len(snapshots))
		}
	})
	t.Run("an import's working copy made a pipeline's", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		root, location := w.imported()
		revision := w.stageImported(location, Change{Path: "src/main.py", Text: []byte("x\n")})
		path, object := w.storedJSON(copyPrefix)
		object["imported"] = false
		rewrite(t, path, object)
		before := sourcetest.Snapshot(t, root)
		_, err := w.store.Apply(location, revision)
		_ = kindIs(t, err, KindNotFound)
		sameTree(t, before, sourcetest.Snapshot(t, root))
	})
	t.Run("an import's working copy staging pipeline.yaml", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		root, location := w.pipeline()
		revision := w.stage(location, Change{Path: "pipeline.yaml", Text: []byte("id: app\nname: x\n")})
		path, object := w.storedJSON(copyPrefix)
		object["imported"] = true
		rewrite(t, path, object)
		if err := os.Remove(filepath.Join(root, "app", "pipeline.yaml")); err != nil {
			t.Fatal(err)
		}
		before := sourcetest.Snapshot(t, root)
		// The entry is refused when the copy is read: it is moved aside.
		_, err := w.store.Apply(location, revision)
		_ = kindIs(t, err, KindChanged)
		sameTree(t, before, sourcetest.Snapshot(t, root))
		if review, err := w.store.Review(location); err == nil {
			t.Fatalf("an import nothing imported was reviewed: %+v", review)
		}
	})
	t.Run("an import's snapshot made a pipeline's, and back", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		root, location := w.imported()
		revision := w.stageImported(location, Change{Path: "src/main.py", Text: []byte("x\n")})
		report, err := w.store.Apply(location, revision)
		if err != nil {
			t.Fatal(err)
		}
		path, object := w.storedJSON(snapshotPrefix)
		delete(object, "imported")
		rewrite(t, path, object)
		before := sourcetest.Snapshot(t, root)
		_, err = w.store.Restore(location, report.Snapshot)
		_ = kindIs(t, err, KindNotFound)
		sameTree(t, before, sourcetest.Snapshot(t, root))

		// A pipeline's snapshot made imported, once the directory is a
		// pipeline, is refused the same way.
		write(t, filepath.Join(root, "app", "pipeline.yaml"), pipelineYAML)
		object["imported"] = true
		rewrite(t, path, object)
		before = sourcetest.Snapshot(t, root)
		_, err = w.store.Restore(location, report.Snapshot)
		_ = kindIs(t, err, KindChanged)
		sameTree(t, before, sourcetest.Snapshot(t, root))
	})
}

func TestAWorkingCopyOfTheOtherKindIsChangedAndNothingIsStaged(t *testing.T) {
	t.Parallel()
	t.Run("an import that became a pipeline", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		root, location := w.imported()
		revision := w.stageImported(location, Change{Path: "src/main.py", Text: []byte("x\n")})
		write(t, filepath.Join(root, "app", "pipeline.yaml"), pipelineYAML)
		before := sourcetest.Snapshot(t, root)
		_, err := w.store.Stage(location, Change{Path: "src/main.py", Text: []byte("y\n")})
		_ = kindIs(t, err, KindChanged)
		_, err = w.store.StageImported(location, Change{Path: "src/main.py", Text: []byte("y\n")})
		_ = kindIs(t, err, KindChanged)
		_, err = w.store.Review(location)
		_ = kindIs(t, err, KindChanged)
		list, err := w.store.List()
		if err != nil || len(list.Copies) != 1 || list.Copies[0].Available || list.Copies[0].Reason != KindChanged || list.Copies[0].Revision != revision {
			t.Fatalf("List = %+v, %v", list, err)
		}
		_, err = w.store.Apply(location, revision)
		_ = kindIs(t, err, KindChanged)
		sameTree(t, before, sourcetest.Snapshot(t, root))
		if count, err := w.store.Discard(location, revision); err != nil || count != 1 {
			t.Fatalf("Discard = %d, %v", count, err)
		}
		// Discarded, the directory is staged into as the pipeline it is.
		w.stage(location, Change{Path: "src/main.py", Text: []byte("y\n")})
	})
	t.Run("a pipeline that became an import", func(t *testing.T) {
		t.Parallel()
		w := newWorld(t)
		root, location := w.pipeline()
		revision := w.stage(location, Change{Path: "src/main.py", Text: []byte("x\n")})
		if err := os.Remove(filepath.Join(root, "app", "pipeline.yaml")); err != nil {
			t.Fatal(err)
		}
		before := sourcetest.Snapshot(t, root)
		_, err := w.store.StageImported(location, Change{Path: "src/main.py", Text: []byte("y\n")})
		_ = kindIs(t, err, KindChanged)
		if review, err := w.store.Review(location); err == nil {
			t.Fatalf("reviewed %+v", review)
		}
		list, err := w.store.List()
		if err != nil || len(list.Copies) != 1 || list.Copies[0].Available || list.Copies[0].Reason != KindNotFound || list.Copies[0].Revision != revision {
			t.Fatalf("List = %+v, %v", list, err)
		}
		sameTree(t, before, sourcetest.Snapshot(t, root))
		if _, err := w.store.Discard(location, revision); err != nil {
			t.Fatal(err)
		}
		w.stageImported(location, Change{Path: "src/main.py", Text: []byte("y\n")})
	})
}

func TestAPipelineYAMLThatAppearsBeforeTheWriteWritesNothing(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"between stage and apply", "between the check and the write"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			root, location := w.imported()
			revision := w.stageImported(location, Change{Path: "src/main.py", Text: []byte("x\n")}, Change{Path: "src/new.py", Text: []byte("new\n")})
			appear := func() { write(t, filepath.Join(root, "app", "pipeline.yaml"), pipelineYAML) }
			if when == "between stage and apply" {
				appear()
			} else {
				w.store.hook.afterCheck = appear
			}
			// The snapshot is taken after the pipeline.yaml appears.
			before := sourcetest.Snapshot(t, root)
			if when != "between stage and apply" {
				write(t, filepath.Join(root, "app", "pipeline.yaml"), pipelineYAML)
				before = sourcetest.Snapshot(t, root)
				if err := os.Remove(filepath.Join(root, "app", "pipeline.yaml")); err != nil {
					t.Fatal(err)
				}
			}
			_, err := w.store.Apply(location, revision)
			_ = kindIs(t, err, KindChanged)
			sameTree(t, before, sourcetest.Snapshot(t, root))
			if snapshots := w.store.storedSnapshots(location); len(snapshots) != 0 {
				t.Fatalf("a refused apply took a snapshot: %d", len(snapshots))
			}
		})
	}
}

func TestAnImportedApplyStillRefusesDrift(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root, location := w.imported()
	revision := w.stageImported(location, Change{Path: "src/main.py", Text: []byte("x\n")}, Change{Path: "src/new.py", Text: []byte("new\n")})
	write(t, filepath.Join(root, "app", "src", "main.py"), "edited by hand\n")
	write(t, filepath.Join(root, "app", "src", "new.py"), "made by hand\n")
	before := sourcetest.Snapshot(t, root)
	_, err := w.store.Apply(location, revision)
	fault := kindIs(t, err, KindDrift)
	if len(fault.Drift) != 2 || fault.Drift[0] != (Drift{Path: "src/main.py", Now: Changed}) || fault.Drift[1] != (Drift{Path: "src/new.py", Now: Created}) {
		t.Fatalf("drift %+v", fault.Drift)
	}
	sameTree(t, before, sourcetest.Snapshot(t, root))
}

func TestADirectoryNeverStagedIntoStaysNotFound(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root, location := w.imported()
	_, err := w.store.Review(location)
	_ = kindIs(t, err, KindNotFound)

	// A pipeline's snapshot does not make its directory reviewable once it
	// is no longer a pipeline.
	_, pipeline := w.pipelineAt(root, "orders")
	revision := w.stage(pipeline, Change{Path: "src/main.py", Text: []byte("x\n")})
	if _, err := w.store.Apply(pipeline, revision); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "orders", "pipeline.yaml")); err != nil {
		t.Fatal(err)
	}
	_, err = w.store.Review(pipeline)
	_ = kindIs(t, err, KindNotFound)
}

// pipelineAt makes the pipeline directory name in the authorized root.
func (w *world) pipelineAt(root, name string) (string, catalog.Location) {
	w.t.Helper()
	write(w.t, filepath.Join(root, name, "pipeline.yaml"), pipelineYAML)
	write(w.t, filepath.Join(root, name, "src", "main.py"), "print('hi')\n")
	return root, catalog.Location{Root: root, Directory: name}
}

// sha is the SHA-256 of text, as a basis names it.
func sha(text string) string { return digest([]byte(text)) }

// A change with a basis is staged only while the project file and the staged
// text are still what it was derived from, and its base then moves to the
// project file as it is now, so an apply after an outside edit goes through
// once the text has been derived again from that edit.
func TestABasisIsCheckedAndMovesTheBase(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root, location := w.imported()
	main := filepath.Join(root, "app", "src", "main.py")
	before := sourcetest.Snapshot(t, root)

	// A basis that matches: nothing staged yet, the project as it is.
	w.stageImported(location, Change{Path: "src/main.py", Text: []byte("one\n"), Basis: &Basis{Project: sha("print('hi')\n")}})
	if got := w.review(location).Files[0]; got.State != Ready || string(got.Base) != "print('hi')\n" || string(got.Staged) != "one\n" {
		t.Fatalf("the first staged text: %+v", got)
	}

	// The staged text changed: the basis names a text that is no longer
	// staged, and nothing is staged.
	_, err := w.store.StageImported(location, Change{Path: "src/main.py", Text: []byte("two\n"), Basis: &Basis{Project: sha("print('hi')\n")}})
	_ = kindIs(t, err, KindChanged)
	if got := w.review(location).Files[0]; string(got.Staged) != "one\n" {
		t.Fatalf("a refused basis staged %q", got.Staged)
	}

	// The project file changed: the same.
	write(t, main, "edited outside\n")
	_, err = w.store.StageImported(location, Change{Path: "src/main.py", Text: []byte("two\n"), Basis: &Basis{Project: sha("print('hi')\n"), Staged: sha("one\n")}})
	_ = kindIs(t, err, KindChanged)
	if got := w.review(location).Files[0]; got.State != Changed {
		t.Fatalf("the staged file after the outside edit: %+v", got)
	}

	// Derived again from the outside edit, the base moves to it, and the
	// apply then goes through.
	revision := w.stageImported(location, Change{Path: "src/main.py", Text: []byte("edited outside, and by the graph\n"),
		Basis: &Basis{Project: sha("edited outside\n"), Staged: sha("one\n")}})
	if got := w.review(location).Files[0]; got.State != Ready || string(got.Base) != "edited outside\n" {
		t.Fatalf("the base did not move: %+v", got)
	}
	report, err := w.store.Apply(location, revision)
	if err != nil || !report.Complete {
		t.Fatalf("Apply = %+v, %v", report, err)
	}
	if got := readFile(t, main); got != "edited outside, and by the graph\n" {
		t.Fatalf("src/main.py is %q", got)
	}
	sameTree(t, before, sourcetest.Snapshot(t, root), "app/src/main.py")
}

func TestATextEqualToTheNewBaseUnstages(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root, location := w.imported()
	w.stageImported(location, Change{Path: "src/main.py", Text: []byte("one\n"), Basis: &Basis{Project: sha("print('hi')\n")}})
	write(t, filepath.Join(root, "app", "src", "main.py"), "edited outside\n")
	w.stageImported(location, Change{Path: "src/main.py", Text: []byte("edited outside\n"), Basis: &Basis{Project: sha("edited outside\n"), Staged: sha("one\n")}})
	// Nothing is staged and nothing was applied, so the import is not
	// reviewable at all.
	_, err := w.store.Review(location)
	_ = kindIs(t, err, KindNotFound)
	for _, name := range w.treeFiles() {
		if strings.HasPrefix(name, copyPrefix) {
			t.Fatalf("a text equal to the new base is still staged: %v", w.treeFiles())
		}
	}
}

func TestABasisIsOnlyForAnImportedText(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	root, location := w.imported()
	_, pipeline := w.pipelineAt(root, "orders")
	before := sourcetest.Snapshot(t, root)
	_, err := w.store.Stage(pipeline, Change{Path: "src/main.py", Text: []byte("x\n"), Basis: &Basis{Project: sha("print('hi')\n")}})
	_ = kindIs(t, err, KindInvalid)
	_, err = w.store.StageImported(location, Change{Path: "src/old.py", Delete: true, Basis: &Basis{Project: sha("old\n")}})
	_ = kindIs(t, err, KindInvalid)
	if files := w.treeFiles(); len(files) != 0 {
		t.Fatalf("a refused basis stored %v", files)
	}
	sameTree(t, before, sourcetest.Snapshot(t, root))
}
