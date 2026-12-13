package codegen

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

func resolveOK(t *testing.T, p *project, m *pipeline.Pipeline, choices []Choice, generators ...Generator) Report {
	t.Helper()
	report, err := Resolve(context.Background(), p.dir, m, choices, generators...)
	if err != nil {
		t.Fatalf("resolve: %v; report %+v", err, report)
	}
	return report
}

func TestDiscardingAModifiedFileRegeneratesItAndRecordsIt(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1", "clean.txt": "c1"}))
	write(t, p.generated("a.txt"), "my edit\n")
	before := p.outside(t)

	report := resolveOK(t, p, model("orders"), []Choice{
		{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("my edit\n"))},
	}, emitting(map[string]string{"a.txt": "a2", "clean.txt": "c2", "new.txt": "n"}))

	wantStatuses(t, report, map[string]Status{"a.txt": StatusDiscarded, "clean.txt": StatusWritten, "new.txt": StatusWritten})
	if !report.ManifestWritten {
		t.Fatal("the resolve did not write a manifest")
	}
	if got := read(t, p.generated("a.txt")); got != "a2" {
		t.Fatalf("a.txt %q", got)
	}
	document := readManifestFile(t, p)
	if len(document.Files) != 3 || document.Files[0].Path != "a.txt" || document.Files[0].SHA256 != hashOf([]byte("a2")) {
		t.Fatalf("manifest %+v", document)
	}
	sameSnapshot(t, "the tree outside generated/", before, p.outside(t))

	// The discarded file is the tool's again: the next run finds nothing
	// to report.
	wantStatuses(t, runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a2", "clean.txt": "c2", "new.txt": "n"})),
		map[string]Status{"a.txt": StatusUnchanged, "clean.txt": StatusUnchanged, "new.txt": StatusUnchanged})
}

func TestKeepingAModifiedFileLeavesItByteForByteAndWritesTheRest(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"explicit.txt": "e1", "omitted.txt": "o1", "clean.txt": "c1"}))
	write(t, p.generated("explicit.txt"), "my explicit edit")
	write(t, p.generated("omitted.txt"), "my omitted edit")
	next := emitting(map[string]string{"explicit.txt": "e2", "omitted.txt": "o2", "clean.txt": "c2"})

	// Explicit keep, with the hash of what was shown; omission keeps too.
	// The explicit keep's hash is stale (the file was edited again after
	// it was shown), which marks it staleChoice but still keeps it:
	// keeping destroys nothing.
	write(t, p.generated("explicit.txt"), "my newer explicit edit")
	report, err := Resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "explicit.txt", Action: ResolveKeep, ExpectedSHA256: hashOf([]byte("my explicit edit"))},
	}, next)

	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"explicit.txt": StatusModified, "omitted.txt": StatusModified, "clean.txt": StatusWritten})
	if reason := entryOf(t, report, "explicit.txt").Reason; reason != ReasonStaleChoice {
		t.Fatalf("explicit keep reason %q", reason)
	}
	if reason := entryOf(t, report, "omitted.txt").Reason; reason != "" {
		t.Fatalf("omitted keep reason %q", reason)
	}
	if read(t, p.generated("explicit.txt")) != "my newer explicit edit" || read(t, p.generated("omitted.txt")) != "my omitted edit" {
		t.Fatal("a kept file was changed")
	}
	if read(t, p.generated("clean.txt")) != "c2" {
		t.Fatal("the unconflicted file was not written")
	}
	document := readManifestFile(t, p)
	if document.Files[0].SHA256 != hashOf([]byte("c2")) || document.Files[1].SHA256 != hashOf([]byte("e1")) || document.Files[2].SHA256 != hashOf([]byte("o1")) {
		t.Fatalf("manifest %+v", document)
	}

	// Keeping leaves the report for next time: a plain run reports both
	// files modified again and writes nothing.
	before := p.whole(t)
	report, err = Run(context.Background(), p.dir, model("orders"), next)
	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"explicit.txt": StatusModified, "omitted.txt": StatusModified, "clean.txt": StatusUnchanged})
	sameSnapshot(t, "the whole tree", before, p.whole(t))
}

func TestDiscardingAnUnownedFileAndKeepingAnother(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"owned.txt": "o"}))
	write(t, p.generated("discard-me.txt"), "written by hand")
	write(t, p.generated("keep-me.txt"), "also mine")

	report, err := Resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "discard-me.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("written by hand"))},
	}, emitting(map[string]string{"owned.txt": "o", "discard-me.txt": "generated", "keep-me.txt": "generated too"}))

	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"discard-me.txt": StatusDiscarded, "keep-me.txt": StatusUnowned, "owned.txt": StatusUnchanged})
	if read(t, p.generated("discard-me.txt")) != "generated" || read(t, p.generated("keep-me.txt")) != "also mine" {
		t.Fatal("the wrong hand-written file was touched")
	}
	if got := manifestPaths(t, p); strings.Join(got, " ") != "discard-me.txt owned.txt" {
		t.Fatalf("manifest %v", got)
	}
}

func TestDeletingAnOrphanDropsItAndKeepingOneKeepsItOrphaned(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"keep.txt": "k", "sub/drop.txt": "d", "also-drop.txt": "d2"}))
	runOK(t, p, model("orders"), emitting(map[string]string{"keep.txt": "k"}))
	before := p.outside(t)

	report, err := Resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "sub/drop.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("d"))},
		// Keeping an orphan whose bytes changed since they were shown
		// still keeps it, and says so.
		{Path: "also-drop.txt", Action: ResolveKeep, ExpectedSHA256: hashOf([]byte("an earlier d2"))},
	}, emitting(map[string]string{"keep.txt": "k"}))

	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"also-drop.txt": StatusOrphaned, "sub/drop.txt": StatusDeleted, "keep.txt": StatusUnchanged})
	if reason := entryOf(t, report, "also-drop.txt").Reason; reason != ReasonStaleChoice {
		t.Fatalf("also-drop.txt reason %q", reason)
	}
	if exists(p.generated("sub", "drop.txt")) {
		t.Fatal("the chosen orphan is still there")
	}
	if read(t, p.generated("also-drop.txt")) != "d2" {
		t.Fatal("the unchosen orphan was touched")
	}
	document := readManifestFile(t, p)
	if len(document.Files) != 2 || document.Files[0].Path != "also-drop.txt" || !document.Files[0].Orphaned || document.Files[1].Path != "keep.txt" {
		t.Fatalf("manifest %+v", document)
	}
	sameSnapshot(t, "the tree outside generated/", before, p.outside(t))

	// Deleting the last orphan completes the regeneration.
	report = resolveOK(t, p, model("orders"), []Choice{
		{Path: "also-drop.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("d2"))},
	}, emitting(map[string]string{"keep.txt": "k"}))
	wantStatuses(t, report, map[string]Status{"also-drop.txt": StatusDeleted, "keep.txt": StatusUnchanged})
	if got := manifestPaths(t, p); len(got) != 1 || got[0] != "keep.txt" {
		t.Fatalf("manifest %v", got)
	}
}

func TestNothingIsDiscardedOrDeletedWithoutAChoice(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"mod.txt": "m1", "orp.txt": "o1"}))
	write(t, p.generated("mod.txt"), "my edit")
	// Orphan orp.txt and leave mod.txt modified, as the run that
	// reported them left them (that run wrote nothing, manifest
	// included).
	if _, err := Run(context.Background(), p.dir, model("orders"), emitting(map[string]string{"mod.txt": "m2"})); err == nil {
		t.Fatal("want the run to report conflicts")
	}
	before := p.outside(t)

	report, err := Resolve(context.Background(), p.dir, model("orders"), nil, emitting(map[string]string{"mod.txt": "m2"}))

	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"mod.txt": StatusModified, "orp.txt": StatusOrphaned})
	if read(t, p.generated("mod.txt")) != "my edit" || read(t, p.generated("orp.txt")) != "o1" {
		t.Fatal("a file with no choice was discarded or deleted")
	}
	document := readManifestFile(t, p)
	if len(document.Files) != 2 || document.Files[0].SHA256 != hashOf([]byte("m1")) || document.Files[1].Path != "orp.txt" || !document.Files[1].Orphaned {
		t.Fatalf("manifest %+v", document.Files)
	}
	sameSnapshot(t, "the tree outside generated/", before, p.outside(t))
}

func TestAChoiceMadeOnStaleBytesIsReportedAgainAndTheRestStillApply(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1", "b.txt": "b1", "c.txt": "c1", "keep.txt": "k", "sub/orp.txt": "o1", "sub/orp2.txt": "o2"}))
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1", "b.txt": "b1", "c.txt": "c1", "keep.txt": "k"}))
	write(t, p.generated("a.txt"), "a shown")
	write(t, p.generated("b.txt"), "b shown")
	write(t, p.generated("c.txt"), "c shown")
	write(t, p.generated("sub", "orp.txt"), "orp shown")
	before := p.outside(t)

	report, err := Resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("a shown"))},
		// b changed again after it was shown.
		{Path: "b.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("b earlier"))},
		// Delete is not discard's verb for an emitted file, and two
		// orphans were edited after their hashes were taken.
		{Path: "c.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("c shown"))},
		{Path: "sub/orp.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("o1"))},
		{Path: "sub/orp2.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("o2"))},
		// keep.txt holds exactly what would be generated, so there is
		// nothing to discard: stale, unchanged, and recorded as it was.
		{Path: "keep.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("an earlier k"))},
	}, emitting(map[string]string{"a.txt": "a2", "b.txt": "b2", "c.txt": "c2", "keep.txt": "k"}))

	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{
		"a.txt": StatusDiscarded, "b.txt": StatusModified, "c.txt": StatusModified, "keep.txt": StatusUnchanged,
		"sub/orp.txt": StatusOrphaned, "sub/orp2.txt": StatusOrphaned,
	})
	for _, path := range []string{"b.txt", "c.txt", "keep.txt", "sub/orp.txt", "sub/orp2.txt"} {
		if reason := entryOf(t, report, path).Reason; reason != ReasonStaleChoice {
			t.Fatalf("%s reason %q", path, reason)
		}
	}
	if read(t, p.generated("a.txt")) != "a2" {
		t.Fatal("the valid discard was not applied")
	}
	if read(t, p.generated("b.txt")) != "b shown" || read(t, p.generated("c.txt")) != "c shown" {
		t.Fatal("a stale choice overwrote a file")
	}
	if read(t, p.generated("sub", "orp.txt")) != "orp shown" || read(t, p.generated("sub", "orp2.txt")) != "o2" {
		t.Fatal("a stale choice deleted an orphan")
	}
	document := readManifestFile(t, p)
	byPath := map[string]manifestEntry{}
	for _, entry := range document.Files {
		byPath[entry.Path] = entry
	}
	if byPath["a.txt"].SHA256 != hashOf([]byte("a2")) || byPath["b.txt"].SHA256 != hashOf([]byte("b1")) ||
		!byPath["sub/orp.txt"].Orphaned || !byPath["sub/orp2.txt"].Orphaned {
		t.Fatalf("manifest %+v", document.Files)
	}
	sameSnapshot(t, "the tree outside generated/", before, p.outside(t))
}

func TestAFileChangedWhileResolveIsWritingItIsNotOverwrittenOrDeleted(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1", "b.txt": "b1", "keep.txt": "k", "sub/orp.txt": "o1"}))
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1", "b.txt": "b1", "keep.txt": "k"}))
	write(t, p.generated("a.txt"), "a shown")
	write(t, p.generated("b.txt"), "b shown")

	raced := hooks{
		beforeWrite: func(path string) {
			if path == "a.txt" {
				write(t, p.generated("a.txt"), "a raced edit")
			}
		},
		beforeDelete: func(path string) {
			if path == "sub/orp.txt" {
				write(t, p.generated("sub", "orp.txt"), "orp raced edit")
			}
		},
	}
	report, err := resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("a shown"))},
		{Path: "b.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("b shown"))},
		{Path: "sub/orp.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("o1"))},
	}, []Generator{emitting(map[string]string{"a.txt": "a2", "b.txt": "b2", "keep.txt": "k"})}, raced)

	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"a.txt": StatusModified, "b.txt": StatusDiscarded, "keep.txt": StatusUnchanged, "sub/orp.txt": StatusOrphaned})
	if reason := entryOf(t, report, "a.txt").Reason; reason != ReasonStaleChoice {
		t.Fatalf("a.txt reason %q", reason)
	}
	if reason := entryOf(t, report, "sub/orp.txt").Reason; reason != ReasonStaleChoice {
		t.Fatalf("sub/orp.txt reason %q", reason)
	}
	if read(t, p.generated("a.txt")) != "a raced edit" || read(t, p.generated("b.txt")) != "b2" {
		t.Fatal("the raced discard overwrote, or the sound one was not applied")
	}
	if read(t, p.generated("sub", "orp.txt")) != "orp raced edit" {
		t.Fatal("the raced orphan was deleted")
	}
}

func TestAFileDeletedWhileResolveIsDiscardingItIsReportedNotWritten(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1", "b.txt": "b1", "keep.txt": "k"}))
	write(t, p.generated("a.txt"), "a shown")
	write(t, p.generated("b.txt"), "b shown")
	// u.txt is unowned: a hand-written file at a path the resolve
	// emits, with no manifest entry.
	write(t, p.generated("u.txt"), "u shown")
	before := p.outside(t)

	raced := hooks{beforeWrite: func(path string) {
		if path == "a.txt" || path == "u.txt" {
			if err := os.Remove(p.generated(path)); err != nil {
				t.Error(err)
			}
		}
	}}
	report, err := resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("a shown"))},
		{Path: "b.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("b shown"))},
		{Path: "u.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("u shown"))},
	}, []Generator{emitting(map[string]string{"a.txt": "a2", "b.txt": "b2", "keep.txt": "k", "u.txt": "u2"})}, raced)

	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{
		"a.txt": StatusNotWritten, "b.txt": StatusDiscarded, "keep.txt": StatusUnchanged, "u.txt": StatusNotWritten,
	})
	for _, path := range []string{"a.txt", "u.txt"} {
		entry := entryOf(t, report, path)
		if entry.Reason != ReasonStaleChoice {
			t.Fatalf("%s reason %q", path, entry.Reason)
		}
		if entry.Kind != "" {
			t.Fatalf("%s kind %s", path, entry.Kind)
		}
		if exists(p.generated(path)) {
			t.Fatalf("%s reappeared from a stale discard", path)
		}
	}
	if read(t, p.generated("b.txt")) != "b2" {
		t.Fatal("the sound discard was not applied")
	}
	document := readManifestFile(t, p)
	byPath := map[string]manifestEntry{}
	for _, entry := range document.Files {
		byPath[entry.Path] = entry
	}
	// a.txt keeps its previous entry (the next run regenerates the
	// absent file), u.txt gains none, and b.txt records its new hash.
	if byPath["a.txt"].SHA256 != hashOf([]byte("a1")) || byPath["b.txt"].SHA256 != hashOf([]byte("b2")) ||
		byPath["keep.txt"].SHA256 != hashOf([]byte("k")) {
		t.Fatalf("manifest %+v", document.Files)
	}
	if _, ok := byPath["u.txt"]; ok {
		t.Fatalf("manifest %+v", document.Files)
	}
	sameSnapshot(t, "the tree outside generated/", before, p.outside(t))
}

func TestAnOrphanDeletedWhileResolveIsDeletingItIsDroppedAndNotReported(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"keep.txt": "k", "sound.txt": "s", "sub/gone.txt": "g"}))
	runOK(t, p, model("orders"), emitting(map[string]string{"keep.txt": "k"}))
	before := p.outside(t)

	raced := hooks{beforeDelete: func(path string) {
		if path == "sub/gone.txt" {
			if err := os.Remove(p.generated("sub", "gone.txt")); err != nil {
				t.Error(err)
			}
		}
	}}
	report, err := resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "sub/gone.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("g"))},
		{Path: "sound.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("s"))},
	}, []Generator{emitting(map[string]string{"keep.txt": "k"})}, raced)

	if err != nil {
		t.Fatalf("resolve: %v; report %+v", err, report)
	}
	// The raced orphan is gone, so like an orphan already gone when the
	// resolve is examined it is dropped and not reported at all, and
	// the resolve is clean.
	wantStatuses(t, report, map[string]Status{"keep.txt": StatusUnchanged, "sound.txt": StatusDeleted})
	if exists(p.generated("sound.txt")) || exists(p.generated("sub", "gone.txt")) {
		t.Fatal("an orphan is still there")
	}
	if got := manifestPaths(t, p); len(got) != 1 || got[0] != "keep.txt" {
		t.Fatalf("manifest %v", got)
	}
	sameSnapshot(t, "the tree outside generated/", before, p.outside(t))
}

func TestANotRegularFileCanBeNeitherDiscardedNorDeleted(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"dirfile.txt": "d1", "linkorp.txt": "l1", "clean.txt": "c1"}))
	runOK(t, p, model("orders"), emitting(map[string]string{"dirfile.txt": "d1", "clean.txt": "c1"}))
	if err := os.Remove(p.generated("dirfile.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(p.generated("dirfile.txt"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, p.generated("dirfile.txt", "inside.txt"), "inside")
	target := filepath.Join(p.root, "target.txt")
	write(t, target, "outside generated")
	if err := os.Remove(p.generated("linkorp.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, p.generated("linkorp.txt")); err != nil {
		t.Fatal(err)
	}
	before := p.outside(t)

	report, err := Resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "dirfile.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("anything"))},
		{Path: "linkorp.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("anything"))},
	}, emitting(map[string]string{"dirfile.txt": "d2", "clean.txt": "c2"}))

	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"clean.txt": StatusWritten, "dirfile.txt": StatusNotRegularFile, "linkorp.txt": StatusOrphaned})
	if info, err := os.Lstat(p.generated("dirfile.txt")); err != nil || !info.IsDir() {
		t.Fatalf("dirfile.txt is no longer the directory put there: %v %v", info, err)
	}
	if read(t, p.generated("dirfile.txt", "inside.txt")) != "inside" || read(t, target) != "outside generated" {
		t.Fatal("something outside the chosen paths was touched")
	}
	sameSnapshot(t, "the tree outside generated/", before, p.outside(t))
}

func TestAChoiceNamingAFileThatIsNotTheToolsRefusesTheWholeOperation(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1", "orp.txt": "o1"}))
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1"}))
	write(t, p.generated("a.txt"), "a shown")
	write(t, p.generated("notes.md"), "mine")
	before := p.whole(t)

	report, err := Resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("a shown"))},
		{Path: "notes.md", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("mine"))},
		{Path: "orp.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("o1"))},
	}, emitting(map[string]string{"a.txt": "a2"}))

	if problemOf(t, report, err).Kind != ProblemInvalidChoice {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"a.txt": StatusModified, "notes.md": StatusRefused, "orp.txt": StatusOrphaned})
	if reason := entryOf(t, report, "notes.md").Reason; reason != ReasonInvalidChoice {
		t.Fatalf("notes.md reason %q", reason)
	}
	// Neither the sound discard nor the sound delete happened.
	sameSnapshot(t, "the whole tree", before, p.whole(t))
}

func TestMalformedChoicesRefuseBeforeAnythingIsWritten(t *testing.T) {
	valid := hashOf([]byte("shown"))
	cases := map[string][]Choice{
		"a discard without a hash":     {{Path: "a.txt", Action: ResolveDiscard}},
		"a delete with a short hash":   {{Path: "a.txt", Action: ResolveDelete, ExpectedSHA256: valid[:10]}},
		"an upper-case hash":           {{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: strings.Repeat("A", 64)}},
		"the same path twice":          {{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: valid}, {Path: "a.txt", Action: ResolveKeep}},
		"one path in two cases":        {{Path: "A.txt", Action: ResolveDiscard, ExpectedSHA256: valid}, {Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: valid}},
		"a path escaping generated":    {{Path: "../escape.txt", Action: ResolveDiscard, ExpectedSHA256: valid}},
		"the manifest itself":          {{Path: ManifestName, Action: ResolveDelete, ExpectedSHA256: valid}},
		"an unknown action":            {{Path: "a.txt", Action: ResolveAction("explode"), ExpectedSHA256: valid}},
		"a keep with a malformed hash": {{Path: "a.txt", Action: ResolveKeep, ExpectedSHA256: "nope"}},
	}
	for name, choices := range cases {
		t.Run(name, func(t *testing.T) {
			p := newProject(t)
			before := p.outside(t)

			report, err := Resolve(context.Background(), p.dir, model("orders"), choices, emitting(map[string]string{"a.txt": "a1"}))

			if problemOf(t, report, err).Kind != ProblemInvalidChoice {
				t.Fatalf("problem %+v", report.Problem)
			}
			for _, file := range report.Files {
				if file.Status != StatusRefused {
					t.Fatalf("report %+v", report.Files)
				}
			}
			if exists(p.generated()) {
				t.Fatal("generated/ was created for a malformed choice set")
			}
			sameSnapshot(t, "the tree outside generated/", before, p.outside(t))
		})
	}
}

func TestResolveOnAFreshDirectoryAndOnChoicesForFilesAlreadyGone(t *testing.T) {
	t.Parallel()
	fresh := newProject(t)
	report := resolveOK(t, fresh, model("orders"), nil, emitting(map[string]string{"a.txt": "a1"}))
	wantStatuses(t, report, map[string]Status{"a.txt": StatusWritten})
	if read(t, fresh.generated("a.txt")) != "a1" {
		t.Fatal("a.txt was not written")
	}

	// Discarding a file that is not there acts on nothing: it is
	// reported notWritten and stale, and no bytes appear.
	absent := newProject(t)
	report, err := Resolve(context.Background(), absent.dir, model("orders"), []Choice{
		{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("shown"))},
	}, emitting(map[string]string{"a.txt": "a1"}))
	if problemOf(t, report, err).Kind != ProblemConflicts {
		t.Fatalf("problem %+v", report.Problem)
	}
	wantStatuses(t, report, map[string]Status{"a.txt": StatusNotWritten})
	if reason := entryOf(t, report, "a.txt").Reason; reason != ReasonStaleChoice {
		t.Fatalf("a.txt reason %q", reason)
	}
	if exists(absent.generated("a.txt")) {
		t.Fatal("a.txt appeared from a stale discard")
	}

	// Deleting an orphan the user already removed needs nothing: like
	// Run, it is dropped from the manifest and not reported.
	gone := newProject(t)
	runOK(t, gone, model("orders"), emitting(map[string]string{"keep.txt": "k", "drop.txt": "d"}))
	runOK(t, gone, model("orders"), emitting(map[string]string{"keep.txt": "k"}))
	if err := os.Remove(gone.generated("drop.txt")); err != nil {
		t.Fatal(err)
	}
	report = resolveOK(t, gone, model("orders"), []Choice{
		{Path: "drop.txt", Action: ResolveDelete, ExpectedSHA256: hashOf([]byte("d"))},
	}, emitting(map[string]string{"keep.txt": "k"}))
	wantStatuses(t, report, map[string]Status{"keep.txt": StatusUnchanged})
	if got := manifestPaths(t, gone); len(got) != 1 || got[0] != "keep.txt" {
		t.Fatalf("manifest %v", got)
	}
}

func TestResolveWithAnUnreadableManifestOrAFailingGeneratorWritesNothing(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1"}))
	write(t, p.generated("a.txt"), "a shown")
	write(t, p.generated(ManifestName), "not a manifest\n")
	before := p.whole(t)

	report, err := Resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("a shown"))},
	}, emitting(map[string]string{"a.txt": "a2"}))
	if problemOf(t, report, err).Kind != ProblemManifestInvalid {
		t.Fatalf("problem %+v", report.Problem)
	}
	sameSnapshot(t, "the whole tree", before, p.whole(t))

	q := newProject(t)
	cause := errors.New("template exploded")
	broken := GeneratorFunc("broken", func(*pipeline.Pipeline) ([]File, error) { return nil, cause })
	report, err = Resolve(context.Background(), q.dir, model("orders"), nil, broken)
	problem := problemOf(t, report, err)
	if problem.Kind != ProblemGeneratorFailed || problem.Generator != "broken" || !errors.Is(err, cause) || exists(q.generated()) {
		t.Fatalf("problem %+v err %v", problem, err)
	}

	r := newProject(t)
	report, err = Resolve(context.Background(), r.dir, nil, nil, emitting(map[string]string{"a.txt": "a1"}))
	if problem := problemOf(t, report, err); problem.Kind != ProblemInvalidModel || exists(r.generated()) {
		t.Fatalf("problem %+v", problem)
	}
	report, err = Resolve(context.Background(), r.dir, model("orders"), nil, emitting(map[string]string{"../escape.txt": "x"}))
	if problem := problemOf(t, report, err); problem.Kind != ProblemInvalidOutput || exists(r.generated()) {
		t.Fatalf("problem %+v", problem)
	}
}

func TestARootRevokedWhileResolveIsDiscardingStopsItWithTheGuardsForbidden(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	runOK(t, p, model("orders"), emitting(map[string]string{"a.txt": "a1", "b.txt": "b1"}))
	write(t, p.generated("a.txt"), "a shown")
	write(t, p.generated("b.txt"), "b shown")
	before := p.outside(t)
	revoke := hooks{beforeWrite: func(path string) {
		if path == "a.txt" {
			if _, err := p.guard.Revoke(p.root); err != nil {
				t.Error(err)
			}
		}
	}}

	report, err := resolve(context.Background(), p.dir, model("orders"), []Choice{
		{Path: "a.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("a shown"))},
		{Path: "b.txt", Action: ResolveDiscard, ExpectedSHA256: hashOf([]byte("b shown"))},
	}, []Generator{emitting(map[string]string{"a.txt": "a2", "b.txt": "b2"})}, revoke)

	problem := problemOf(t, report, err)
	if problem.Kind != ProblemWriteFailed || problem.GuardKind != projectfs.KindForbidden {
		t.Fatalf("problem %+v", problem)
	}
	wantStatuses(t, report, map[string]Status{"a.txt": StatusFailed, "b.txt": StatusModified})
	if kind := entryOf(t, report, "a.txt").Kind; kind != projectfs.KindForbidden {
		t.Fatalf("kind %s", kind)
	}
	if report.ManifestWritten {
		t.Fatal("a manifest was written through a revoked root")
	}
	if read(t, p.generated("a.txt")) != "a shown" || read(t, p.generated("b.txt")) != "b shown" {
		t.Fatal("a file lost its bytes")
	}
	sameSnapshot(t, "the tree outside generated/", before, p.outside(t))
}

func TestResolveWaitsForARunOnTheSameDirectory(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	started := make(chan string, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := Run(context.Background(), p.dir, model("orders"), blocking(started, release, "first", map[string]string{"x.txt": "first"}))
		done <- err
	}()
	<-started

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	report, err := Resolve(ctx, p.dir, model("orders"), nil, emitting(map[string]string{"x.txt": "second"}))
	if problemOf(t, report, err).Kind != ProblemInterrupted || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("report %+v err %v", report, err)
	}
	if exists(p.generated()) {
		t.Fatal("something was written while the run held the directory")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
