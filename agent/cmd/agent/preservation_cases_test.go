//go:build unix

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	codegencompose "github.com/zssvaidar/kpv/agent/internal/codegen/compose"
	codegengolang "github.com/zssvaidar/kpv/agent/internal/codegen/golang"
	codegenpython "github.com/zssvaidar/kpv/agent/internal/codegen/python"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
)

// The slice-1 models. V2 differs from V1 only in the filter expression, so
// exactly pipeline.py (Python) or pipeline/pipeline.go (Go) is regenerated.
// The Go V2 differs only in the pipeline id, which (with the compose
// generator) changes exactly compose.yaml and pipeline/pipeline.go.
const preservationPythonV1 = `{"id": "orders", "language": "python", "source": {"id": "in", "type": "kafkaSource", "topic": "orders-in", "connection": "local-dev"}, "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"}, "runtimeConfiguration": {"networkMode": "docker"}, "processingSteps": [{"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}}, {"id": "shape", "type": "transform", "configuration": {"mappings": [{"targetField": "customer.total", "expression": "total * 2"}]}}]}`

const preservationPythonV2 = `{"id": "orders", "language": "python", "source": {"id": "in", "type": "kafkaSource", "topic": "orders-in", "connection": "local-dev"}, "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"}, "runtimeConfiguration": {"networkMode": "docker"}, "processingSteps": [{"id": "paid", "type": "filter", "configuration": {"expression": "status == 'refunded'"}}, {"id": "shape", "type": "transform", "configuration": {"mappings": [{"targetField": "customer.total", "expression": "total * 2"}]}}]}`

// preservationPythonTopicChanged is V1 with another destination topic, for
// the pipeline.yaml case 4 stages.
const preservationPythonTopicChanged = `{"id": "orders", "language": "python", "source": {"id": "in", "type": "kafkaSource", "topic": "orders-in", "connection": "local-dev"}, "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out-2", "connection": "local-dev"}, "runtimeConfiguration": {"networkMode": "docker"}, "processingSteps": [{"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}}, {"id": "shape", "type": "transform", "configuration": {"mappings": [{"targetField": "customer.total", "expression": "total * 2"}]}}]}`

const preservationGoV1 = `{"id": "orders", "language": "go", "source": {"id": "in", "type": "kafkaSource", "topic": "orders-in", "connection": "local-dev"}, "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"}, "runtimeConfiguration": {"networkMode": "docker"}, "processingSteps": [{"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}}, {"id": "shape", "type": "transform", "configuration": {"mappings": [{"targetField": "customer.total", "expression": "total * 2"}]}}]}`

const preservationGoV2 = `{"id": "orders-v2", "language": "go", "source": {"id": "in", "type": "kafkaSource", "topic": "orders-in", "connection": "local-dev"}, "destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out", "connection": "local-dev"}, "runtimeConfiguration": {"networkMode": "docker"}, "processingSteps": [{"id": "paid", "type": "filter", "configuration": {"expression": "status == 'paid'"}}, {"id": "shape", "type": "transform", "configuration": {"mappings": [{"targetField": "customer.total", "expression": "total * 2"}]}}]}`

// Case 1: repeated regeneration over hand-edited generated files. Untouched
// set: everything outside generated/ (snapshot-identical throughout), the
// hand edits, and the user's own file under generated/. Defined touches:
// first run writes the emitted set; the step tweak rewrites pipeline.py
// only; the three conflicted runs touch nothing at all.
func TestPreservationRepeatedRegenerationOverHandEdits(t *testing.T) {
	t.Parallel()
	f := newPreservationFixture(t, []byte(preservationPythonV1))
	modelV1 := preservationParseModel(t, []byte(preservationPythonV1))
	modelV2 := preservationParseModel(t, []byte(preservationPythonV2))
	outsideBefore := f.outside(t)

	contentsV1 := preservationGeneratedContents(t, codegenpython.New(), modelV1)
	contentsV2 := preservationGeneratedContents(t, codegenpython.New(), modelV2)

	// First generation writes exactly the emitted set; a second writes
	// nothing; a step tweak regenerates pipeline.py only.
	report := f.runOK(t, modelV1)
	for path := range contentsV1 {
		if got := preservationStatus(t, report, path); got != codegen.StatusWritten {
			t.Fatalf("first run: %s is %s, want written", path, got)
		}
	}
	f.assertBlob(t)
	f.assertManifestMatchesDisk(t)
	preservationAssertSameTree(t, "outside generated/", outsideBefore, f.outside(t))

	report = f.runOK(t, modelV1)
	for path := range contentsV1 {
		if got := preservationStatus(t, report, path); got != codegen.StatusUnchanged {
			t.Fatalf("second run: %s is %s, want unchanged", path, got)
		}
	}
	f.assertBlob(t)
	preservationAssertSameTree(t, "outside generated/", outsideBefore, f.outside(t))

	report = f.runOK(t, modelV2)
	want := map[string]codegen.Status{}
	for path := range contentsV1 {
		want[path] = codegen.StatusUnchanged
	}
	want["pipeline.py"] = codegen.StatusWritten
	preservationWantStatuses(t, report, want)
	for path, contents := range contentsV2 {
		if got := preservationRead(t, f.generatedPath(path)); !bytes.Equal(got, contents) {
			t.Fatalf("after the tweak: %s does not hold the regenerated bytes", path)
		}
	}
	f.assertBlob(t)
	f.assertManifestMatchesDisk(t)
	preservationAssertSameTree(t, "outside generated/", outsideBefore, f.outside(t))

	// Hand-edit two generated files and add a user file under generated/.
	editPipeline := append(bytes.Clone(preservationRead(t, f.generatedPath("pipeline.py"))), []byte("# hand edit one\n")...)
	editRuntime := append(bytes.Clone(preservationRead(t, f.generatedPath("runtime.py"))), []byte("# hand edit two\n")...)
	preservationWrite(t, f.generatedPath("pipeline.py"), editPipeline)
	preservationWrite(t, f.generatedPath("runtime.py"), editRuntime)
	preservationWrite(t, f.generatedPath("user-notes.txt"), []byte("the user's, under generated/\n"))
	planted := f.whole(t)

	// Repeated regeneration (model unchanged, unchanged again, tweaked
	// back) reports both conflicts and writes nothing, each time.
	want = map[string]codegen.Status{}
	for path := range contentsV1 {
		want[path] = codegen.StatusUnchanged
	}
	want["pipeline.py"] = codegen.StatusModified
	want["runtime.py"] = codegen.StatusModified
	for _, model := range []*pipeline.Pipeline{modelV2, modelV2, modelV1} {
		report, err := f.run(t, model)
		preservationProblem(t, report, err, codegen.ProblemConflicts)
		preservationWantStatuses(t, report, want)
		if got := preservationRead(t, f.generatedPath("pipeline.py")); !bytes.Equal(got, editPipeline) {
			t.Fatal("a conflicted run overwrote the hand edit in pipeline.py")
		}
		if got := preservationRead(t, f.generatedPath("runtime.py")); !bytes.Equal(got, editRuntime) {
			t.Fatal("a conflicted run overwrote the hand edit in runtime.py")
		}
		f.assertBlob(t)
		preservationAssertSameTree(t, "the whole tree", planted, f.whole(t))
		preservationAssertSameTree(t, "outside generated/", outsideBefore, f.outside(t))
	}
}

// Case 2: a clobber attempt goes through #70's Run/Resolve path only. Plain
// Run reports and writes nothing; keep and omission keep the hand edit and
// a following Run reports it again; discard with the previewed hash is the
// only overwrite route, replacing exactly that file (and the manifest).
func TestPreservationClobberOnlyThroughResolve(t *testing.T) {
	t.Parallel()
	f := newPreservationFixture(t, []byte(preservationPythonV1))
	model := preservationParseModel(t, []byte(preservationPythonV1))
	outsideBefore := f.outside(t)
	f.runOK(t, model)
	f.assertBlob(t)

	edited := append(bytes.Clone(preservationRead(t, f.generatedPath("pipeline.py"))), []byte("# hand edit\n")...)
	preservationWrite(t, f.generatedPath("pipeline.py"), edited)
	planted := f.whole(t)

	previewHash := func() string {
		t.Helper()
		files, err := codegen.Preview(context.Background(), f.dir, model, codegenpython.New())
		if err != nil {
			t.Fatalf("preview: %v", err)
		}
		if len(files) != 1 || files[0].Path != "pipeline.py" || files[0].Status != codegen.StatusModified {
			t.Fatalf("preview %+v, want the one modified pipeline.py", files)
		}
		if want := preservationSHA256(edited); files[0].ExpectedSHA256 != want {
			t.Fatalf("preview hash %s, want the hand edit's %s", files[0].ExpectedSHA256, want)
		}
		preservationAssertSameTree(t, "the whole tree after preview", planted, f.whole(t))
		f.assertBlob(t)
		return files[0].ExpectedSHA256
	}

	// Plain Run: reported, intact, nothing written.
	report, err := f.run(t, model)
	preservationProblem(t, report, err, codegen.ProblemConflicts)
	if got := preservationStatus(t, report, "pipeline.py"); got != codegen.StatusModified {
		t.Fatalf("plain run: pipeline.py is %s, want modified", got)
	}
	preservationAssertSameTree(t, "the whole tree", planted, f.whole(t))
	f.assertBlob(t)

	// Keep (with the previewed hash), then omission: still intact, and a
	// following Run reports each again.
	for _, choices := range [][]codegen.Choice{
		{{Path: "pipeline.py", Action: codegen.ResolveKeep, ExpectedSHA256: previewHash()}},
		nil,
	} {
		resolved, err := codegen.Resolve(context.Background(), f.dir, model, choices, codegenpython.New())
		preservationProblem(t, resolved, err, codegen.ProblemConflicts)
		if got := preservationStatus(t, resolved, "pipeline.py"); got != codegen.StatusModified {
			t.Fatalf("resolve: pipeline.py is %s, want modified (kept)", got)
		}
		preservationAssertSameTree(t, "the whole tree after resolve-keep", planted, f.whole(t))
		f.assertBlob(t)

		report, err := f.run(t, model)
		preservationProblem(t, report, err, codegen.ProblemConflicts)
		if got := preservationStatus(t, report, "pipeline.py"); got != codegen.StatusModified {
			t.Fatalf("run after resolve: pipeline.py is %s, want modified", got)
		}
		preservationAssertSameTree(t, "the whole tree", planted, f.whole(t))
		f.assertBlob(t)
	}

	// Discard with the previewed hash: pipeline.py alone (and the manifest
	// describing it) changes, to exactly the generated bytes.
	beforeDiscard := f.whole(t)
	resolved, err := codegen.Resolve(context.Background(), f.dir, model,
		[]codegen.Choice{{Path: "pipeline.py", Action: codegen.ResolveDiscard, ExpectedSHA256: previewHash()}}, codegenpython.New())
	if err != nil {
		t.Fatalf("resolve discard: %v; report %+v", err, resolved)
	}
	if got := preservationStatus(t, resolved, "pipeline.py"); got != codegen.StatusDiscarded {
		t.Fatalf("discard: pipeline.py is %s, want discarded", got)
	}
	generated := preservationGeneratedContents(t, codegenpython.New(), model)["pipeline.py"]
	if got := preservationRead(t, f.generatedPath("pipeline.py")); !bytes.Equal(got, generated) {
		t.Fatal("discard did not replace pipeline.py with the generated bytes")
	}
	f.assertManifestMatchesDisk(t)
	preservationAssertSameTree(t, "the whole tree after discard", beforeDiscard, f.whole(t),
		"app/generated/pipeline.py", "app/generated/"+codegen.ManifestName)
	preservationAssertSameTree(t, "outside generated/", outsideBefore, f.outside(t))
	f.assertBlob(t)

	// Clean again: a following Run writes nothing.
	report = f.runOK(t, model)
	for _, file := range report.Files {
		if file.Status != codegen.StatusUnchanged {
			t.Fatalf("run after discard: %s is %s, want unchanged", file.Path, file.Status)
		}
	}
	f.assertBlob(t)
}

// Case 3: interruption, by the deterministic mechanisms reachable from
// cmd/agent. Every file ends at its previous complete bytes or its new
// complete bytes — never truncated — outside generated/ is untouched, and
// the manifest parses and matches exactly the landed set (asserted where
// the landed manifest is expected to describe the disk).
func TestPreservationInterruption(t *testing.T) {
	t.Parallel()

	t.Run("cancelled during generation writes nothing", func(t *testing.T) {
		f := newPreservationFixture(t, []byte(preservationPythonV1))
		modelV1 := preservationParseModel(t, []byte(preservationPythonV1))
		modelV2 := preservationParseModel(t, []byte(preservationPythonV2))
		f.runOK(t, modelV1)
		f.assertBlob(t)
		before := f.whole(t)
		outsideBefore := f.outside(t)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		wrapper := cancellingGenerator{inner: codegenpython.New(), cancel: cancel}
		report, err := codegen.Run(ctx, f.dir, modelV2, wrapper)
		if problem := preservationProblem(t, report, err, codegen.ProblemInterrupted); !errors.Is(err, context.Canceled) {
			t.Fatalf("problem %+v, err %v: want the cancelled context", problem, err)
		}
		want := map[string]codegen.Status{}
		for path := range preservationGeneratedContents(t, codegenpython.New(), modelV1) {
			want[path] = codegen.StatusUnchanged
		}
		want["pipeline.py"] = codegen.StatusNotWritten
		preservationWantStatuses(t, report, want)
		if report.ManifestWritten {
			t.Fatal("a cancelled run wrote a manifest")
		}
		preservationAssertSameTree(t, "the whole tree", before, f.whole(t))
		preservationAssertSameTree(t, "outside generated/", outsideBefore, f.outside(t))
		f.assertManifestMatchesDisk(t)
		f.assertBlob(t)
	})

	// A blocker file planted where a later output's parent directory must
	// be is caught by the landed examine step, before any write: the run
	// reports the blocked files as conflicts and writes nothing, so every
	// file keeps its previous complete bytes and the manifest is
	// unchanged. (Verified against landed codegen: examine classifies a
	// not-a-directory parent as blocked, and a conflict stops the run
	// before the write loop — the prefix-landing shape is the next
	// sub-case's write-phase failure.)
	t.Run("blocker file where a directory must be", func(t *testing.T) {
		f := newPreservationFixture(t, []byte(preservationGoV1))
		f.runOK(t, preservationParseModel(t, []byte(preservationGoV1)))
		f.assertBlob(t)
		outsideBefore := f.outside(t)
		manifestBefore := preservationRead(t, f.generatedPath(codegen.ManifestName))

		if err := os.RemoveAll(f.generatedPath("kpv")); err != nil {
			t.Fatal(err)
		}
		preservationWrite(t, f.generatedPath("kpv"), []byte("blocker\n"))
		planted := f.whole(t)

		report, err := f.run(t, preservationParseModel(t, []byte(preservationGoV2)))
		preservationProblem(t, report, err, codegen.ProblemConflicts)
		preservationWantStatuses(t, report, map[string]codegen.Status{
			"adapter/adapter.go":   codegen.StatusUnchanged,
			"go.mod":               codegen.StatusUnchanged,
			"go.sum":               codegen.StatusUnchanged,
			"go.work":              codegen.StatusUnchanged,
			"kpv/config.go":        codegen.StatusBlocked,
			"kpv/expr.go":          codegen.StatusBlocked,
			"kpv/kpv.go":           codegen.StatusBlocked,
			"kpv/run.go":           codegen.StatusBlocked,
			"main.go":              codegen.StatusUnchanged,
			"pipeline/pipeline.go": codegen.StatusNotWritten,
		})
		if got := preservationRead(t, f.generatedPath("kpv")); string(got) != "blocker\n" {
			t.Fatalf("the blocker is %q, want untouched", got)
		}
		if got := preservationRead(t, f.generatedPath(codegen.ManifestName)); !bytes.Equal(got, manifestBefore) {
			t.Fatal("the blocked run changed the manifest")
		}
		preservationAssertSameTree(t, "the whole tree", planted, f.whole(t))
		preservationAssertSameTree(t, "outside generated/", outsideBefore, f.outside(t))
		f.assertBlob(t)
	})

	// A write failing between writes: generated/pipeline/ made unwritable,
	// so the run lands every earlier file completely, fails pipeline.go,
	// and writes the manifest last describing exactly that landed set.
	// The fixture is Go plus the always-on compose generator main.go
	// wires beside a runtime: the id tweak changes compose.yaml (sorts
	// before pipeline/pipeline.go, so it lands new) and
	// pipeline/pipeline.go (in the unwritable directory, so it keeps its
	// previous bytes). Python's flat layout has no parent directory to
	// block between writes, which is why this sub-case's fixture is Go.
	t.Run("write failure between files", func(t *testing.T) {
		preservationSkipIfRoot(t)
		f := newPreservationFixture(t, []byte(preservationGoV1))
		compose := codegencompose.NewFor(f.root, f.directory)
		gens := []codegen.Generator{codegengolang.New(), compose}
		modelV1 := preservationParseModel(t, []byte(preservationGoV1))
		modelV2 := preservationParseModel(t, []byte(preservationGoV2))
		f.runOK(t, modelV1, gens...)
		f.assertBlob(t)
		outsideBefore := f.outside(t)

		oldContents := preservationGeneratedContents(t, codegengolang.New(), modelV1)
		for path, data := range preservationGeneratedContents(t, compose, modelV1) {
			oldContents[path] = data
		}
		newContents := preservationGeneratedContents(t, codegengolang.New(), modelV2)
		for path, data := range preservationGeneratedContents(t, compose, modelV2) {
			newContents[path] = data
		}
		// The tweak's defined set, exactly: these two, and no other byte.
		for path := range newContents {
			changed := !bytes.Equal(oldContents[path], newContents[path])
			if changed != (path == "compose.yaml" || path == "pipeline/pipeline.go") {
				t.Fatalf("probe assumption broken: %s changed=%v", path, changed)
			}
		}

		if err := os.Chmod(f.generatedPath("pipeline"), 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(f.generatedPath("pipeline"), 0o755) })

		report, err := f.run(t, modelV2, gens...)
		problem := preservationProblem(t, report, err, codegen.ProblemWriteFailed)
		if problem.GuardKind != projectfs.KindUnreadable {
			t.Fatalf("problem %+v, want guard kind unreadable", problem)
		}
		if !report.ManifestWritten {
			t.Fatal("the failed run wrote no manifest for what landed")
		}
		want := map[string]codegen.Status{}
		for path := range newContents {
			want[path] = codegen.StatusUnchanged
		}
		want["compose.yaml"] = codegen.StatusWritten
		want["pipeline/pipeline.go"] = codegen.StatusFailed
		preservationWantStatuses(t, report, want)

		// Every file holds its complete new bytes or its complete previous
		// bytes, never anything else (never truncated): before the failure
		// the new bytes, at and after it the previous.
		paths := make([]string, 0, len(newContents))
		for path := range newContents {
			paths = append(paths, path)
		}
		sort.Strings(paths)
		for _, path := range paths {
			got := preservationRead(t, f.generatedPath(path))
			wantBytes := newContents[path]
			if path == "pipeline/pipeline.go" {
				wantBytes = oldContents[path]
			}
			if !bytes.Equal(got, wantBytes) {
				t.Fatalf("%s holds neither its complete new bytes nor its previous ones (sha256 %s)", path, preservationSHA256(got))
			}
		}
		entries, err := os.ReadDir(f.generatedPath("pipeline"))
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "pipeline.go" {
			t.Fatalf("generated/pipeline/ holds %v, want pipeline.go alone (no temporary left)", entries)
		}
		f.assertManifestMatchesDisk(t)
		preservationAssertSameTree(t, "outside generated/", outsideBefore, f.outside(t))
		f.assertBlob(t)
	})
}

// Case 4: workcopy apply touches only the staged set. Staged: pipeline.yaml
// (a topic tweak) and the one user source file. Untouched: everything else
// in the root, hand-edited generated files included; nothing created or
// deleted. Staging itself touches nothing in the project.
func TestPreservationWorkcopyApplyTouchesOnlyStagedSet(t *testing.T) {
	t.Parallel()
	f := newPreservationFixture(t, []byte(preservationPythonV1))
	model := preservationParseModel(t, []byte(preservationPythonV1))
	f.runOK(t, model)
	f.assertBlob(t)

	edited := append(bytes.Clone(preservationRead(t, f.generatedPath("pipeline.py"))), []byte("# hand edit\n")...)
	preservationWrite(t, f.generatedPath("pipeline.py"), edited)
	beforeStage := f.whole(t)

	stagedYAML, err := pipeline.MarshalYAML(preservationParseModel(t, []byte(preservationPythonTopicChanged)))
	if err != nil {
		t.Fatal(err)
	}
	stagedUser := []byte(preservationUserCode + "# staged change\n")
	revision, err := f.workcopies.Stage(f.location,
		workcopy.Change{Path: "pipeline.yaml", Text: stagedYAML},
		workcopy.Change{Path: f.userCodeRel, Text: stagedUser})
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	preservationAssertSameTree(t, "the whole tree after staging", beforeStage, f.whole(t))
	f.assertBlob(t)

	report, err := f.workcopies.Apply(f.location, revision)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if !report.Complete {
		t.Fatalf("apply report %+v is not complete", report)
	}
	wantOutcomes := []workcopy.Outcome{
		{Path: "pipeline.yaml", Result: workcopy.Written},
		{Path: f.userCodeRel, Result: workcopy.Written},
	}
	if len(report.Files) != len(wantOutcomes) {
		t.Fatalf("apply outcomes %+v, want %+v", report.Files, wantOutcomes)
	}
	for i, want := range wantOutcomes {
		if report.Files[i] != want {
			t.Fatalf("apply outcome %d is %+v, want %+v", i, report.Files[i], want)
		}
	}
	if got := preservationRead(t, f.pipePath("pipeline.yaml")); !bytes.Equal(got, stagedYAML) {
		t.Fatal("pipeline.yaml does not hold the staged bytes")
	}
	if got := preservationRead(t, f.pipePath(f.userCodeRel)); !bytes.Equal(got, stagedUser) {
		t.Fatal("the staged source file does not hold the staged bytes")
	}
	if got := preservationRead(t, f.generatedPath("pipeline.py")); !bytes.Equal(got, edited) {
		t.Fatal("apply touched the hand-edited generated file")
	}
	preservationAssertSameTree(t, "the whole tree after apply", beforeStage, f.whole(t),
		"app/pipeline.yaml", "app/"+filepath.ToSlash(f.userCodeRel))
	f.assertBlob(t)
}
