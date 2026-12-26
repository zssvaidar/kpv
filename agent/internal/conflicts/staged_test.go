// An imported file's staged edits (#97): Staged, Applied, the compare's rows
// for a staged edit, Resolve with a Writer and Refresh. The staged texts are
// written here by hand and mapped with the real parsers; the writer is a
// fake that answers the text a test gives it.

package conflicts

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/mapping"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// goApp is a franz-go entry point consuming source and producing to each
// destination in order, one statement each.
func goApp(source string, destinations ...string) string {
	var produce strings.Builder
	for _, destination := range destinations {
		produce.WriteString("\t\t\tclient.Produce(ctx, &kgo.Record{Topic: \"" + destination + "\", Value: record.Value}, nil)\n")
	}
	return "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n" +
		"\tctx := context.Background()\n" +
		"\tclient, err := kgo.NewClient(kgo.SeedBrokers(\"localhost:9092\"), kgo.ConsumeTopics(\"" + source + "\"), kgo.ConsumerGroup(\"kpv\"))\n" +
		"\tif err != nil {\n\t\tpanic(err)\n\t}\n\tdefer client.Close()\n\tfor {\n\t\tfetches := client.PollFetches(ctx)\n" +
		"\t\tfetches.EachRecord(func(record *kgo.Record) {\n" + produce.String() + "\t\t})\n\t}\n}\n"
}

// mainStaged says main.go is staged.
func mainStaged(path string) bool { return path == "main.go" }

// stagedText is text as a staged text of path derived from the project text
// base, mapped with the parser of language.
func (w *importWorld) stagedText(t *testing.T, language pipeline.Language, path, base, text string) StagedText {
	t.Helper()
	result, err := w.store.parsers[language].Parse(context.Background(), []byte(text))
	if err != nil {
		t.Fatal(err)
	}
	mapped, err := mapping.Map(result, []byte(text), language)
	if err != nil {
		t.Fatal(err)
	}
	return StagedText{Path: path, Base: digestOf([]byte(base)), Text: []byte(text), Mapped: mapped}
}

// startGo derives main.go as text.
func (w *importWorld) startGo(t *testing.T, text string) {
	t.Helper()
	w.write(t, "main.go", text)
	if report := w.derive(t, pipeline.LanguageGo, "main.go", nil); len(fileOf(t, report, "main.go").Findings) != 0 {
		t.Fatalf("the first derivation found %+v", report)
	}
}

// stage records text as main.go's staged text, derived from base, replacing
// the staged text previous ("" for none).
func (w *importWorld) stage(t *testing.T, base, previous, text string, kind EditKind, blockID string) StagedText {
	t.Helper()
	staged := w.stagedText(t, pipeline.LanguageGo, "main.go", base, text)
	sum := ""
	if previous != "" {
		sum = digestOf([]byte(previous))
	}
	w.store.Staged(w.app, staged, sum, kind, blockID)
	return staged
}

func (w *importWorld) check(t *testing.T, staged func(string) bool) *Report {
	t.Helper()
	report, err := w.store.Check(context.Background(), w.app, staged)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	return report
}

// fakeWriter records the plans it is handed and answers, for each final
// plan, the text the test gave for its path, or err.
type fakeWriter struct {
	calls int
	plans []Plan
	texts map[string]StagedText
	err   error
}

func (f *fakeWriter) write(plans []Plan) ([]StagedText, error) {
	f.calls++
	f.plans = plans
	if f.err != nil {
		return nil, f.err
	}
	out := []StagedText{}
	for _, plan := range plans {
		if plan.Final {
			out = append(out, f.texts[plan.Path])
		}
	}
	return out, nil
}

// projectWriter is a writer that answers every final plan with the project
// text as it is on disk, which stages nothing.
func (w *importWorld) projectWriter(t *testing.T) Writer {
	return func(plans []Plan) ([]StagedText, error) {
		out := []StagedText{}
		for _, plan := range plans {
			text, err := os.ReadFile(filepath.Join(w.root, "app", filepath.FromSlash(plan.Path)))
			if err != nil {
				t.Error(err)
				return nil, err
			}
			if plan.Final {
				out = append(out, StagedText{Path: plan.Path, Base: plan.Project, Text: text})
			}
		}
		return out, nil
	}
}

// conflicts is the block ids of a file's conflicts, in order.
func conflictsOf(file File) []string {
	out := []string{}
	for _, finding := range file.Findings {
		if finding.Outcome == Conflict {
			out = append(out, finding.BlockID)
		}
	}
	return out
}

func TestAStagedEditInsertAndDeleteAreNoFinding(t *testing.T) {
	t.Parallel()
	project := goApp("orders", "paid", "late")
	for name, test := range map[string]struct {
		text    string
		kind    EditKind
		blockID string
	}{
		"an edit":   {goApp("orders", "paid.v2", "late"), EditChange, "kafkaDestination-1"},
		"an insert": {goApp("orders", "paid", "late", "fresh"), EditInsert, ""},
		"a delete":  {goApp("orders", "late"), EditDelete, "kafkaDestination-1"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newImportWorld(t)
			w.startGo(t, project)
			w.stage(t, project, "", test.text, test.kind, test.blockID)
			if !w.store.HasEdit(w.app, "main.go") {
				t.Fatal("the staged edit was not recorded")
			}
			for _, run := range []func(context.Context, catalog.Location, func(string) bool) (*Report, error){w.store.Precheck, w.store.Check} {
				report, err := run(context.Background(), w.app, mainStaged)
				if err != nil || report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 {
					t.Fatalf("the user's own edit was found: %+v, %v", report, err)
				}
			}
		})
	}
}

func TestAStagedEditInPythonIsNoFinding(t *testing.T) {
	t.Parallel()
	needPython(t)
	w := newImportWorld(t)
	w.derive(t, pipeline.LanguagePython, "worker.py", nil)
	project := pythonSource("jobs")
	edited := strings.Replace(project, `produce("paid"`, `produce("paid.v2"`, 1)
	w.store.Staged(w.app, w.stagedText(t, pipeline.LanguagePython, "worker.py", project, edited), "", EditChange, "kafkaDestination-1")
	report := w.check(t, func(path string) bool { return path == "worker.py" })
	if report.Blocked || len(fileOf(t, report, "worker.py").Findings) != 0 {
		t.Fatalf("the user's own edit was found: %+v", report)
	}
	// An outside edit to that stage is a conflict, with the edited version
	// on the graph side.
	w.write(t, "worker.py", strings.Replace(project, `produce("paid"`, `produce("paid.x"`, 1))
	finding := onlyFinding(t, fileOf(t, w.check(t, func(path string) bool { return path == "worker.py" }), "worker.py"))
	if finding.Reason != ReasonStagedChange || finding.Graph["topic"] != "paid.v2" || finding.Source["topic"] != "paid.x" {
		t.Fatalf("the outside edit: %+v", finding)
	}
}

func TestAnAppliedStagedTextIsNoFinding(t *testing.T) {
	t.Parallel()
	project := goApp("orders", "paid", "late")
	edited := goApp("orders", "paid.v2", "late")
	t.Run("seen by a check", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
		w.write(t, "main.go", edited)
		// The apply took the working copy, so nothing is staged any more.
		report := w.check(t, nil)
		if report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 || w.store.HasEdit(w.app, "main.go") {
			t.Fatalf("the applied text: %+v", report)
		}
	})
	t.Run("told by Applied", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
		w.write(t, "main.go", edited)
		w.store.Applied(w.app, []string{"main.go", "none.go"})
		if report := w.store.Report(w.app); fileOf(t, report, "main.go").SHA256 != digestOf([]byte(edited)) || w.store.HasEdit(w.app, "main.go") {
			t.Fatalf("after Applied: %+v", report)
		}
		// An outside edit before any trigger is found against the applied
		// text, and it is an update, not a conflict.
		w.write(t, "main.go", goApp("orders.v2", "paid.v2", "late"))
		finding := onlyFinding(t, fileOf(t, w.check(t, nil), "main.go"))
		if finding.Outcome != AutoUpdated || finding.BlockID != "kafkaSource-1" || finding.Graph["topic"] != "orders" || finding.Source["topic"] != "orders.v2" {
			t.Fatalf("the outside edit after the apply: %+v", finding)
		}
		if report := w.check(t, nil); len(fileOf(t, report, "main.go").Findings) != 0 {
			t.Fatalf("the destination's edit is not the graph's: %+v", report)
		}
	})
}

func TestADiscardedStagedEditPutsTheGraphBack(t *testing.T) {
	t.Parallel()
	project := goApp("orders", "paid", "late")
	w := newImportWorld(t)
	w.startGo(t, project)
	w.stage(t, project, "", goApp("orders", "late"), EditDelete, "kafkaDestination-1")
	// Discarded: nothing is staged and the disk is the project's.
	if report := w.check(t, nil); report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 || w.store.HasEdit(w.app, "main.go") {
		t.Fatalf("after the discard: %+v", report)
	}
	// An outside edit made meanwhile auto-updates.
	w2 := newImportWorld(t)
	w2.startGo(t, project)
	w2.stage(t, project, "", goApp("orders", "paid.v2", "late"), EditChange, "kafkaDestination-1")
	w2.write(t, "main.go", goApp("orders.v2", "paid", "late"))
	finding := onlyFinding(t, fileOf(t, w2.check(t, nil), "main.go"))
	if finding.Outcome != AutoUpdated || finding.BlockID != "kafkaSource-1" {
		t.Fatalf("the outside edit after the discard: %+v", finding)
	}
	if report := w2.check(t, nil); len(fileOf(t, report, "main.go").Findings) != 0 {
		t.Fatalf("the discarded edit is still the graph's: %+v", report)
	}
}

func TestAnOutsideEditUnderAStagedEdit(t *testing.T) {
	t.Parallel()
	project := goApp("orders", "paid", "late")
	edited := goApp("orders", "paid.v2", "late")
	t.Run("to the stage the user edited", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
		w.write(t, "main.go", goApp("orders", "paid.x", "late"))
		report := w.check(t, mainStaged)
		finding := onlyFinding(t, fileOf(t, report, "main.go"))
		if finding.Reason != ReasonStagedChange || finding.BlockID != "kafkaDestination-1" ||
			finding.Graph["topic"] != "paid.v2" || finding.Source["topic"] != "paid.x" || !report.Blocked {
			t.Fatalf("the outside edit: %+v", finding)
		}
	})
	t.Run("to another stage", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
		w.write(t, "main.go", goApp("orders.v2", "paid", "late"))
		file := fileOf(t, w.check(t, mainStaged), "main.go")
		if got := conflictsOf(file); !reflect.DeepEqual(got, []string{"kafkaSource-1"}) {
			t.Fatalf("conflicts %v, want only the source's: %+v", got, file)
		}
	})
	t.Run("to a deleted stage", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", goApp("orders", "late"), EditDelete, "kafkaDestination-1")
		outside := goApp("orders", "paid.x", "late")
		w.write(t, "main.go", outside)
		finding := onlyFinding(t, fileOf(t, w.check(t, mainStaged), "main.go"))
		if finding.Reason != ReasonStagedChange || finding.BlockID != "kafkaDestination-1" || finding.HasGraph || finding.Source["topic"] != "paid.x" {
			t.Fatalf("the deleted stage changed outside: %+v", finding)
		}
		writer := &fakeWriter{texts: map[string]StagedText{"main.go": w.stagedText(t, pipeline.LanguageGo, "main.go", outside, goApp("orders", "late"))}}
		report, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: KeepGraph}}, writer.write)
		if err != nil || report.Blocked {
			t.Fatalf("keepGraph on the deleted stage: %+v, %v", report, err)
		}
		want := []PlannedEdit{{Kind: EditDelete, BlockID: "kafkaDestination-1"}}
		if len(writer.plans) != 1 || !reflect.DeepEqual(writer.plans[0].Edits, want) || !writer.plans[0].Final {
			t.Fatalf("plans %+v", writer.plans)
		}
		if report := w.check(t, mainStaged); report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 {
			t.Fatalf("after the resolve: %+v", report)
		}
	})
}

func TestTheResolvePlans(t *testing.T) {
	t.Parallel()
	project := goApp("orders", "paid", "late")
	edited := goApp("orders", "paid.v2", "late")
	outside := goApp("orders", "paid.x", "late")
	t.Run("keepGraph", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
		w.write(t, "main.go", outside)
		finding := onlyFinding(t, fileOf(t, w.check(t, mainStaged), "main.go"))
		writer := &fakeWriter{texts: map[string]StagedText{"main.go": w.stagedText(t, pipeline.LanguageGo, "main.go", outside, edited)}}
		report, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: KeepGraph}}, writer.write)
		if err != nil || report.Blocked {
			t.Fatalf("keepGraph: %+v, %v", report, err)
		}
		// The settings are the whole graph version, not only the topic.
		want := []PlannedEdit{{Kind: EditChange, BlockID: "kafkaDestination-1", Settings: finding.Graph}}
		plan := writer.plans[0]
		if len(writer.plans) != 1 || plan.Path != "main.go" || plan.Language != pipeline.LanguageGo || !plan.Final ||
			plan.Project != digestOf([]byte(outside)) || plan.Staged != digestOf([]byte(edited)) ||
			!reflect.DeepEqual(plan.Edits, want) || plan.Edits[0].Settings["topic"] != "paid.v2" {
			t.Fatalf("the keepGraph plan: %+v", writer.plans)
		}
		if _, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: KeepGraph}}, writer.write); KindOf(err) != KindNotFound {
			t.Fatalf("a second resolve of the same conflict: %v", err)
		}
		if report := w.check(t, mainStaged); report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 {
			t.Fatalf("after keepGraph: %+v", report)
		}
	})
	t.Run("keepSource", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
		w.write(t, "main.go", outside)
		w.check(t, mainStaged)
		writer := &fakeWriter{texts: map[string]StagedText{"main.go": w.stagedText(t, pipeline.LanguageGo, "main.go", outside, outside)}}
		report, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: KeepSource}}, writer.write)
		if err != nil || report.Blocked {
			t.Fatalf("keepSource: %+v, %v", report, err)
		}
		if plan := writer.plans[0]; len(plan.Edits) != 0 || !plan.Final {
			t.Fatalf("the keepSource plan: %+v", plan)
		}
		if w.store.HasEdit(w.app, "main.go") {
			t.Fatal("a text equal to the project's is still a staged edit")
		}
		// The writer staged nothing, so nothing is staged.
		if report := w.check(t, nil); report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 {
			t.Fatalf("after keepSource: %+v", report)
		}
	})
	t.Run("one of two conflicts", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
		w.write(t, "main.go", goApp("orders.v2", "paid.x", "late"))
		if got := conflictsOf(fileOf(t, w.check(t, mainStaged), "main.go")); !reflect.DeepEqual(got, []string{"kafkaSource-1", "kafkaDestination-1"}) {
			t.Fatalf("conflicts %v", got)
		}
		writer := &fakeWriter{}
		report, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: KeepGraph}}, writer.write)
		if err != nil || !report.Blocked {
			t.Fatalf("one resolved: %+v, %v", report, err)
		}
		want := []PlannedEdit{{Kind: EditChange, BlockID: "kafkaDestination-1", Settings: writer.plans[0].Edits[0].Settings}}
		if plan := writer.plans[0]; plan.Final || !reflect.DeepEqual(plan.Edits, want) || plan.Edits[0].Settings["topic"] != "paid.v2" {
			t.Fatalf("the plan with a conflict left: %+v", writer.plans)
		}
		// The choice holds at the next check, and the other conflict stands.
		if got := conflictsOf(fileOf(t, w.check(t, mainStaged), "main.go")); !reflect.DeepEqual(got, []string{"kafkaSource-1"}) {
			t.Fatalf("conflicts after one resolve %v", got)
		}
	})
	t.Run("a delete and an insert", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		first := goApp("orders", "late")
		w.stage(t, project, "", first, EditDelete, "kafkaDestination-1")
		w.stage(t, project, first, goApp("orders", "late", "fresh"), EditInsert, "")
		if report := w.check(t, mainStaged); len(fileOf(t, report, "main.go").Findings) != 0 {
			t.Fatalf("the two edits were found: %+v", report)
		}
		changed := goApp("orders.v2", "paid", "late")
		w.write(t, "main.go", changed)
		if got := conflictsOf(fileOf(t, w.check(t, mainStaged), "main.go")); !reflect.DeepEqual(got, []string{"kafkaSource-1"}) {
			t.Fatalf("conflicts %v", got)
		}
		writer := &fakeWriter{texts: map[string]StagedText{"main.go": w.stagedText(t, pipeline.LanguageGo, "main.go", changed, goApp("orders.v2", "late", "fresh"))}}
		if _, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaSource-1", Choice: KeepSource}}, writer.write); err != nil {
			t.Fatal(err)
		}
		want := []PlannedEdit{
			{Kind: EditInsert, Type: "kafkaDestination", Settings: map[string]any{"topic": "fresh"}},
			{Kind: EditDelete, BlockID: "kafkaDestination-1"},
		}
		if plan := writer.plans[0]; !plan.Final || !reflect.DeepEqual(plan.Edits, want) {
			t.Fatalf("the plan %+v, want %+v", plan.Edits, want)
		}
		if report := w.check(t, mainStaged); report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 {
			t.Fatalf("after the resolve: %+v", report)
		}
	})
}

func TestAWriteErrorRecordsNothing(t *testing.T) {
	t.Parallel()
	project := goApp("orders", "paid", "late")
	edited := goApp("orders", "paid.v2", "late")
	outside := goApp("orders", "paid.x", "late")
	w := newImportWorld(t)
	w.startGo(t, project)
	w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
	w.write(t, "main.go", outside)
	before := w.check(t, mainStaged)
	resolution := []Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: KeepGraph}}
	failing := &fakeWriter{err: &Error{Kind: KindChanged}}
	if _, err := w.store.Resolve(w.app, resolution, failing.write); KindOf(err) != KindChanged {
		t.Fatalf("a writer's changed: %v", err)
	}
	if _, err := w.store.Resolve(w.app, resolution, (&fakeWriter{err: errors.New("not ours")}).write); KindOf(err) != KindIO {
		t.Fatalf("a writer's own error: %v", err)
	}
	if after := w.store.Report(w.app); !reflect.DeepEqual(after, before) {
		t.Fatalf("a failed write recorded something:\n%+v\n%+v", after, before)
	}
	writer := &fakeWriter{texts: map[string]StagedText{"main.go": w.stagedText(t, pipeline.LanguageGo, "main.go", outside, edited)}}
	if report, err := w.store.Resolve(w.app, resolution, writer.write); err != nil || report.Blocked {
		t.Fatalf("the same resolve again: %+v, %v", report, err)
	}
}

func TestAResolveThatCannotBeWrittenIsRefused(t *testing.T) {
	t.Parallel()
	project := goApp("orders", "paid", "late")
	t.Run("an opaque stage", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, goApp("orders", "paid", "bad topic"))
		w.write(t, "main.go", goApp("orders", "paid", "bad topic two"))
		report := w.check(t, nil)
		finding := onlyFinding(t, fileOf(t, report, "main.go"))
		if finding.Reason != ReasonUnreliableSource {
			t.Fatalf("the opaque stage's change: %+v", finding)
		}
		writer := &fakeWriter{}
		if _, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: finding.BlockID, Choice: KeepGraph}}, writer.write); KindOf(err) != KindInvalid || writer.calls != 0 {
			t.Fatalf("keepGraph on an opaque stage: %v, %d writes", err, writer.calls)
		}
	})
	t.Run("a stage gone from the source", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.write(t, "main.go", goApp("orders", "late"))
		if got := conflictsOf(fileOf(t, w.check(t, nil), "main.go")); !reflect.DeepEqual(got, []string{"kafkaDestination-1", "kafkaDestination-2"}) {
			t.Fatalf("conflicts %v", got)
		}
		writer := &fakeWriter{}
		if _, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaDestination-2", Choice: KeepGraph}}, writer.write); KindOf(err) != KindInvalid || writer.calls != 0 {
			t.Fatalf("keepGraph on a stage gone from the source: %v", err)
		}
	})
	t.Run("a staged edit that is not known", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", goApp("orders", "paid.v2", "late"), "", "")
		w.write(t, "main.go", goApp("orders", "paid.x", "late"))
		finding := onlyFinding(t, fileOf(t, w.check(t, mainStaged), "main.go"))
		if finding.Reason != ReasonStagedChange || finding.Graph["topic"] != "paid" {
			t.Fatalf("the outside edit under an unknown staged edit: %+v", finding)
		}
		writer := &fakeWriter{}
		for _, choice := range []Choice{KeepGraph, KeepSource} {
			if _, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: choice}}, writer.write); KindOf(err) != KindInvalid || writer.calls != 0 {
				t.Fatalf("%s with an unknown staged edit: %v", choice, err)
			}
		}
		// Discarding the staged change is the way out.
		finding = onlyFinding(t, fileOf(t, w.check(t, nil), "main.go"))
		if finding.Outcome != AutoUpdated {
			t.Fatalf("after the discard: %+v", finding)
		}
	})
	t.Run("no writer", func(t *testing.T) {
		t.Parallel()
		w := newImportWorld(t)
		w.startGo(t, project)
		w.stage(t, project, "", goApp("orders", "paid.v2", "late"), EditChange, "kafkaDestination-1")
		w.write(t, "main.go", goApp("orders", "paid.x", "late"))
		w.check(t, mainStaged)
		if _, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaDestination-1", Choice: KeepSource}}, nil); KindOf(err) != KindUnavailable {
			t.Fatalf("a resolve with no writer: %v", err)
		}
	})
}

func TestRefreshPlansTheEditAgainAfterAnOutsideChange(t *testing.T) {
	t.Parallel()
	project := goApp("orders", "paid", "late")
	edited := goApp("orders", "paid.v2", "late")
	// A blank line between the two destinations changes no stage, and no
	// opaque block either: a comment would, because the mapping makes an
	// opaque block of every gap holding anything but whitespace.
	blankLine := func(text string) string {
		return strings.Replace(text, "nil)\n\t\t\tclient.Produce", "nil)\n\n\t\t\tclient.Produce", 1)
	}
	w := newImportWorld(t)
	w.startGo(t, project)
	w.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
	writer := &fakeWriter{texts: map[string]StagedText{"main.go": w.stagedText(t, pipeline.LanguageGo, "main.go", blankLine(project), blankLine(edited))}}
	// Nothing changed outside: nothing to do.
	if err := w.store.Refresh(w.app, "main.go", writer.write); err != nil || writer.calls != 0 {
		t.Fatalf("Refresh with nothing changed: %v, %d writes", err, writer.calls)
	}
	w.write(t, "main.go", blankLine(project))
	if report := w.check(t, mainStaged); report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 {
		t.Fatalf("a comment added outside: %+v", report)
	}
	if err := w.store.Refresh(w.app, "main.go", writer.write); err != nil {
		t.Fatal(err)
	}
	plan := writer.plans[0]
	if writer.calls != 1 || !plan.Final || plan.Project != digestOf([]byte(blankLine(project))) || plan.Staged != digestOf([]byte(edited)) ||
		len(plan.Edits) != 1 || plan.Edits[0].Kind != EditChange || plan.Edits[0].Settings["topic"] != "paid.v2" {
		t.Fatalf("the refresh plan: %+v", writer.plans)
	}
	// The staged text is now derived from the project as it is, so a second
	// refresh has nothing to do and a check finds nothing.
	if err := w.store.Refresh(w.app, "main.go", writer.write); err != nil || writer.calls != 1 {
		t.Fatalf("a second Refresh: %v, %d writes", err, writer.calls)
	}
	if report := w.check(t, mainStaged); report.Blocked || len(fileOf(t, report, "main.go").Findings) != 0 {
		t.Fatalf("after the refresh: %+v", report)
	}

	// With a conflict in the file it does nothing.
	conflicted := newImportWorld(t)
	conflicted.startGo(t, project)
	conflicted.stage(t, project, "", edited, EditChange, "kafkaDestination-1")
	conflicted.write(t, "main.go", goApp("orders", "paid.x", "late"))
	conflicted.check(t, mainStaged)
	other := &fakeWriter{}
	if err := conflicted.store.Refresh(conflicted.app, "main.go", other.write); err != nil || other.calls != 0 {
		t.Fatalf("Refresh with a conflict: %v, %d writes", err, other.calls)
	}
}
