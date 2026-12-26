// An importable directory in the conflict check (#97): DeriveImported, and
// Check, Precheck and Resolve on a location that holds no pipeline.yaml.
// Each imported file keeps the language it was derived with, so one import
// can have entry points in several languages.

package conflicts

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
)

// importGo is a franz-go entry point: one consumer and one produce. %s is
// the consumed topic.
const importGo = "package main\n\nimport (\n\t\"context\"\n\n\t\"github.com/twmb/franz-go/pkg/kgo\"\n)\n\nfunc main() {\n" +
	"\tctx := context.Background()\n" +
	"\tclient, err := kgo.NewClient(kgo.SeedBrokers(\"localhost:9092\"), kgo.ConsumeTopics(\"%s\"), kgo.ConsumerGroup(\"kpv\"))\n" +
	"\tif err != nil {\n\t\tpanic(err)\n\t}\n\tdefer client.Close()\n\tfor {\n\t\tfetches := client.PollFetches(ctx)\n" +
	"\t\tfetches.EachRecord(func(record *kgo.Record) {\n\t\t\tclient.Produce(ctx, &kgo.Record{Topic: \"paid\", Value: record.Value}, nil)\n\t\t})\n\t}\n}\n"

// importPython is a confluent-kafka entry point; %s is the consumed topic.
const importPython = "from confluent_kafka import Consumer, Producer\n\nconsumer = Consumer({\"group.id\": \"g\"})\n" +
	"consumer.subscribe([\"%s\"])\nproducer = Producer({})\nproducer.produce(\"paid\", value=b\"x\")\n"

func goSource(topic string) string     { return strings.Replace(importGo, "%s", topic, 1) }
func pythonSource(topic string) string { return strings.Replace(importPython, "%s", topic, 1) }

func needPython(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH, so the Python parser sidecar cannot be run")
	}
}

// importWorld is checkWorld with the importable directory app beside the
// pipeline orders: app/main.go and app/worker.py, no pipeline.yaml.
type importWorld struct {
	*checkWorld
	app catalog.Location
}

func newImportWorld(t *testing.T) *importWorld {
	t.Helper()
	world := newCheckWorld(t, []LanguageParser{
		{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})},
		{Language: pipeline.LanguagePython, Parser: pythonparser.New(parser.Options{})},
	})
	out := &importWorld{checkWorld: world, app: catalog.Location{Root: world.root, Directory: "app"}}
	out.write(t, "main.go", goSource("orders"))
	out.write(t, "worker.py", pythonSource("jobs"))
	return out
}

func (w *importWorld) write(t *testing.T, path, text string) {
	t.Helper()
	at := filepath.Join(w.root, "app", filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (w *importWorld) derive(t *testing.T, language pipeline.Language, path string, staged func(string) bool) *Report {
	t.Helper()
	report, err := w.store.DeriveImported(context.Background(), w.app, language, path, staged)
	if err != nil {
		t.Fatalf("DeriveImported %s: %v", path, err)
	}
	return report
}

// fileOf is the report's file at path.
func fileOf(t *testing.T, report *Report, path string) File {
	t.Helper()
	for _, file := range report.Files {
		if file.Path == path {
			return file
		}
	}
	t.Fatalf("no file %s in %+v", path, report)
	return File{}
}

// onlyFinding is the one finding of a file besides the warnings that the
// change is next to an opaque block.
func onlyFinding(t *testing.T, file File) Finding {
	t.Helper()
	var found []Finding
	for _, finding := range file.Findings {
		if finding.Reason != ReasonOpaqueAdjacent {
			found = append(found, finding)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%s has findings %+v, want one", file.Path, file.Findings)
	}
	return found[0]
}

func TestAFirstDeriveImportedFindsNothingAndAnExternalEditIsAutoUpdated(t *testing.T) {
	t.Parallel()
	w := newImportWorld(t)
	first := w.derive(t, pipeline.LanguageGo, "main.go", nil)
	if file := fileOf(t, first, "main.go"); file.State != Parsed || len(file.Findings) != 0 || first.Blocked || len(first.Files) != 1 {
		t.Fatalf("the first derivation: %+v", first)
	}
	w.write(t, "main.go", goSource("orders.v2"))
	again := w.derive(t, pipeline.LanguageGo, "main.go", nil)
	finding := onlyFinding(t, fileOf(t, again, "main.go"))
	if finding.Outcome != AutoUpdated || finding.Reason != ReasonUpdated || finding.BlockID != "kafkaSource-1" ||
		finding.Graph["topic"] != "orders" || finding.Source["topic"] != "orders.v2" || again.Blocked {
		t.Fatalf("the external edit: %+v", again)
	}
	// DeriveImported took no update, because its caller shows nobody the
	// report: the next check reports it once and takes it, and the one after
	// finds the two sides equal.
	report, err := w.store.Check(context.Background(), w.app, nil)
	if err != nil || onlyFinding(t, fileOf(t, report, "main.go")).Outcome != AutoUpdated {
		t.Fatalf("Check after the derivation: %+v, %v", report, err)
	}
	report, err = w.store.Check(context.Background(), w.app, nil)
	if err != nil || len(fileOf(t, report, "main.go").Findings) != 0 {
		t.Fatalf("Check after the update: %+v, %v", report, err)
	}
}

func TestTheSameEditInAStagedImportedFileIsAStagedChangeConflict(t *testing.T) {
	t.Parallel()
	w := newImportWorld(t)
	w.derive(t, pipeline.LanguageGo, "main.go", nil)
	w.write(t, "main.go", goSource("orders.v2"))
	staged := func(path string) bool { return path == "main.go" }
	report, err := w.store.Check(context.Background(), w.app, staged)
	if err != nil {
		t.Fatal(err)
	}
	finding := onlyFinding(t, fileOf(t, report, "main.go"))
	if finding.Outcome != Conflict || finding.Reason != ReasonStagedChange || !report.Blocked {
		t.Fatalf("a staged file's external edit: %+v", report)
	}
	// The import's conflict is resolved in the import, through a writer.
	resolved, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaSource-1", Choice: KeepSource}}, w.projectWriter(t))
	if err != nil || resolved.Blocked || hasConflict(fileOf(t, resolved, "main.go")) {
		t.Fatalf("Resolve = %+v, %v", resolved, err)
	}
}

// hasConflict reports whether a file has a conflict finding.
func hasConflict(file File) bool {
	for _, finding := range file.Findings {
		if finding.Outcome == Conflict {
			return true
		}
	}
	return false
}

func TestTwoFilesOfTwoLanguagesInOneImport(t *testing.T) {
	t.Parallel()
	needPython(t)
	w := newImportWorld(t)
	w.derive(t, pipeline.LanguageGo, "main.go", nil)
	both := w.derive(t, pipeline.LanguagePython, "worker.py", nil)
	if len(both.Files) != 2 || both.Blocked {
		t.Fatalf("two derived files: %+v", both)
	}
	w.write(t, "worker.py", pythonSource("jobs.v2"))
	w.write(t, "main.go", goSource("orders.v2"))
	report, err := w.store.Precheck(context.Background(), w.app, nil)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string][2]string{"main.go": {"orders", "orders.v2"}, "worker.py": {"jobs", "jobs.v2"}} {
		finding := onlyFinding(t, fileOf(t, report, path))
		if finding.Outcome != AutoUpdated || finding.Graph["topic"] != want[0] || finding.Source["topic"] != want[1] {
			t.Fatalf("%s, each reparsed with its own language: %+v", path, finding)
		}
	}
	// A file derived with one language is not derived again with another.
	_, err = w.store.DeriveImported(context.Background(), w.app, pipeline.LanguageGo, "worker.py", nil)
	if KindOf(err) != KindInvalid {
		t.Fatalf("a re-derive with another language answered %v, want invalid", err)
	}
	// and the file keeps the language it had.
	again, err := w.store.Check(context.Background(), w.app, nil)
	if err != nil || fileOf(t, again, "worker.py").State != Parsed {
		t.Fatalf("after the refused re-derive: %+v, %v", again, err)
	}
}

func TestAnImportWithNothingTrackedIsAnEmptyReport(t *testing.T) {
	t.Parallel()
	w := newImportWorld(t)
	for name, run := range map[string]func(context.Context, catalog.Location, func(string) bool) (*Report, error){
		"Check": w.store.Check, "Precheck": w.store.Precheck,
	} {
		report, err := run(context.Background(), w.app, nil)
		if err != nil || report == nil || len(report.Files) != 0 || report.Blocked || report.Location != w.app {
			t.Fatalf("%s on an import with nothing tracked: %+v, %v", name, report, err)
		}
		// A missing directory stays notFound.
		if _, err := run(context.Background(), catalog.Location{Root: w.root, Directory: "nowhere"}, nil); KindOf(err) != KindNotFound {
			t.Fatalf("%s on a missing directory: %v", name, err)
		}
	}
	_, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaSource-1", Choice: KeepSource}}, nil)
	if KindOf(err) != KindNotFound {
		t.Fatalf("a resolve in an import with nothing tracked: %v", err)
	}
}

func TestDeriveImportedRefusesWhatIsNotAnImport(t *testing.T) {
	t.Parallel()
	w := newImportWorld(t)
	orders := catalog.Location{Root: w.root, Directory: "orders"}
	for name, test := range map[string]struct {
		location catalog.Location
		language pipeline.Language
		path     string
		want     ErrorKind
	}{
		"a pipeline directory": {orders, pipeline.LanguageGo, "src/main.go", KindChanged},
		"a missing directory":  {catalog.Location{Root: w.root, Directory: "nowhere"}, pipeline.LanguageGo, "main.go", KindNotFound},
		"an unwired language":  {w.app, pipeline.LanguageTypescript, "main.go", KindUnavailable},
		"no language":          {w.app, "", "main.go", KindInvalid},
		"pipeline.yaml":        {w.app, pipeline.LanguageGo, "pipeline.yaml", KindReserved},
		"generated/":           {w.app, pipeline.LanguageGo, "generated/main.go", KindGenerated},
		"a traversing path":    {w.app, pipeline.LanguageGo, "../orders/src/main.go", KindInvalid},
		"a missing file":       {w.app, pipeline.LanguageGo, "none.go", KindNotFound},
	} {
		if _, err := w.store.DeriveImported(context.Background(), test.location, test.language, test.path, nil); KindOf(err) != test.want {
			t.Errorf("%s: %v, want %s", name, err, test.want)
		}
	}
	if report := w.store.Report(w.app); len(report.Files) != 0 {
		t.Fatalf("a refused derivation tracked %+v", report)
	}
}

func TestAPipelineYAMLThatAppearsLaterEndsTheImport(t *testing.T) {
	t.Parallel()
	w := newImportWorld(t)
	w.derive(t, pipeline.LanguageGo, "main.go", nil)
	w.write(t, "pipeline.yaml", checkPipelineYAML)

	// It is a pipeline now: the import is refused, and the pipeline's
	// checks leave the import's files out.
	if _, err := w.store.DeriveImported(context.Background(), w.app, pipeline.LanguageGo, "main.go", nil); KindOf(err) != KindChanged {
		t.Fatalf("DeriveImported in a directory that became a pipeline: %v", err)
	}
	report, err := w.store.Check(context.Background(), w.app, nil)
	if err != nil || len(report.Files) != 0 || report.Blocked {
		t.Fatalf("Check in the new pipeline: %+v, %v", report, err)
	}
	if _, err := w.store.Resolve(w.app, []Resolution{{Path: "main.go", BlockID: "kafkaSource-1", Choice: KeepSource}}, nil); KindOf(err) != KindNotFound {
		t.Fatalf("a resolve of the import's file in the pipeline: %v", err)
	}

	// The import's files were ignored, not dropped: with pipeline.yaml gone
	// again the import's check sees them.
	if err := os.Remove(filepath.Join(w.root, "app", "pipeline.yaml")); err != nil {
		t.Fatal(err)
	}
	report, err = w.store.Check(context.Background(), w.app, nil)
	if err != nil || len(report.Files) != 1 || fileOf(t, report, "main.go").State != Parsed {
		t.Fatalf("Check in the import again: %+v, %v", report, err)
	}

	// Derived as a pipeline, the import's files are dropped.
	w.write(t, "pipeline.yaml", checkPipelineYAML)
	derived, err := w.store.Derive(context.Background(), w.app, "worker.go", nil)
	if KindOf(err) != KindNotFound || derived != nil {
		t.Fatalf("Derive of a missing file: %+v, %v", derived, err)
	}
	if report := w.store.Report(w.app); len(report.Files) != 0 {
		t.Fatalf("the import's files are still tracked: %+v", report)
	}
}

func TestAPipelineThatBecameAnImportIsNotFoundUntilDerivedAgain(t *testing.T) {
	t.Parallel()
	w := newImportWorld(t)
	orders := catalog.Location{Root: w.root, Directory: "orders"}
	if _, err := w.store.Derive(context.Background(), orders, "src/main.go", nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.root, "orders", "pipeline.yaml")); err != nil {
		t.Fatal(err)
	}
	// A pipeline that went away answers as before.
	for name, run := range map[string]func(context.Context, catalog.Location, func(string) bool) (*Report, error){
		"Check": w.store.Check, "Precheck": w.store.Precheck,
	} {
		if report, err := run(context.Background(), orders, nil); KindOf(err) != KindNotFound || report != nil {
			t.Fatalf("%s: %+v, %v", name, report, err)
		}
	}
	// Derived as an import, the pipeline's files are dropped.
	report, err := w.store.DeriveImported(context.Background(), orders, pipeline.LanguageGo, "src/main.go", nil)
	if err != nil || len(report.Files) != 1 || len(report.Files[0].Findings) != 0 {
		t.Fatalf("DeriveImported: %+v, %v", report, err)
	}
	if report, err := w.store.Check(context.Background(), orders, nil); err != nil || len(report.Files) != 1 {
		t.Fatalf("Check of the import: %+v, %v", report, err)
	}
}
