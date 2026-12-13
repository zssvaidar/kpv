// The generated service's wiring validation: the pairs cmd/agent passes
// are refused in plain sight at startup when they are wrong, because a
// service that selects by language cannot guess its way out of a bad
// pairing later. Behaviour through the routes is held in
// internal/httpapi/generated_test.go.

package generated

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	codegencompose "github.com/zssvaidar/kpv/agent/internal/codegen/compose"
	codegengolang "github.com/zssvaidar/kpv/agent/internal/codegen/golang"
	codegenimage "github.com/zssvaidar/kpv/agent/internal/codegen/image"
	codegenpython "github.com/zssvaidar/kpv/agent/internal/codegen/python"
	codegentypescript "github.com/zssvaidar/kpv/agent/internal/codegen/typescript"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func generator() codegen.Generator {
	return codegen.GeneratorFunc("test", func(*pipeline.Pipeline) ([]codegen.File, error) { return nil, nil })
}

// noAlwaysOn is a factory that adds nothing beside the runtime generator,
// for wiring tests that are not about selection.
func noAlwaysOn(catalog.Location) []codegen.Generator { return nil }

// composeAlwaysOn is the factory cmd/agent wires (#21): the compose
// generator bound to the location being served.
func composeAlwaysOn(location catalog.Location) []codegen.Generator {
	return []codegen.Generator{codegencompose.NewFor(location.Root, location.Directory)}
}

// wired returns a real catalog and guard over a scratch home, for the one
// case New accepts.
func wired(t *testing.T) (*catalog.Catalog, *projectfs.Guard) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	return pipelines, guard
}

func TestNewRefusesBadWiring(t *testing.T) {
	t.Parallel()
	pipelines, guard := wired(t)
	python := LanguageGenerator{Language: pipeline.LanguagePython, Generator: generator()}

	for name, attempt := range map[string]func() error{
		"a nil catalog": func() error {
			_, err := New(nil, guard, []LanguageGenerator{python}, noAlwaysOn, nil)
			return err
		},
		"a nil guard": func() error {
			_, err := New(pipelines, nil, []LanguageGenerator{python}, noAlwaysOn, nil)
			return err
		},
		"no pairs": func() error {
			_, err := New(pipelines, guard, nil, noAlwaysOn, nil)
			return err
		},
		"a nil generator": func() error {
			_, err := New(pipelines, guard, []LanguageGenerator{{Language: pipeline.LanguagePython}}, noAlwaysOn, nil)
			return err
		},
		"an empty language": func() error {
			_, err := New(pipelines, guard, []LanguageGenerator{{Generator: generator()}}, noAlwaysOn, nil)
			return err
		},
		"a duplicate language": func() error {
			_, err := New(pipelines, guard, []LanguageGenerator{python, python}, noAlwaysOn, nil)
			return err
		},
		"a nil always-on factory": func() error {
			_, err := New(pipelines, guard, []LanguageGenerator{python}, nil, nil)
			return err
		},
	} {
		if err := attempt(); KindOf(err) != KindInvalid {
			t.Errorf("%s: want kind invalid, got %v", name, err)
		}
	}

	store, err := New(pipelines, guard, []LanguageGenerator{python}, noAlwaysOn, nil)
	if err != nil || store == nil {
		t.Fatalf("the Python pair alone: store %v, err %v", store, err)
	}
	// A second language with its own generator is the wiring #18 and #19
	// added beside Python's; it is accepted beside the first.
	if _, err := New(pipelines, guard, []LanguageGenerator{
		python,
		{Language: pipeline.LanguageTypescript, Generator: generator()},
	}, noAlwaysOn, discardLogger()); err != nil {
		t.Fatalf("two languages beside each other: %v", err)
	}
}

// TestTypeScriptPipelineSelectsTheRealGenerator is the selection #18 adds:
// with the real Python and TypeScript generators wired — a TypeScript
// pipeline's preview runs against the real TypeScript output instead of
// answering unavailable, while a Go pipeline (no pair wired in this
// store) still answers unavailable.
func TestTypeScriptPipelineSelectsTheRealGenerator(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	root := filepath.Join(home, "code")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	store, err := New(pipelines, guard, []LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: codegenpython.New()},
		{Language: pipeline.LanguageTypescript, Generator: codegentypescript.New()},
	}, composeAlwaysOn, discardLogger())
	if err != nil {
		t.Fatal(err)
	}

	document := []byte(`{"id": "orders", "language": "typescript",
		"source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
		"destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
		"runtimeConfiguration": {"networkMode": "docker"}}`)
	model, _, err := pipeline.Parse(document)
	if err != nil {
		t.Fatal(err)
	}
	want, err := codegentypescript.New().Generate(model)
	if err != nil {
		t.Fatal(err)
	}
	var wantMain string
	for _, file := range want {
		if file.Path == "main.ts" {
			wantMain = string(file.Content)
		}
	}
	if wantMain == "" {
		t.Fatal("the TypeScript generator emitted no main.ts")
	}
	yaml, err := pipeline.JSONToYAML(document)
	if err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(root, "orders")
	if err := os.MkdirAll(filepath.Join(pipe, "generated"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pipe, "pipeline.yaml"), yaml, 0o644); err != nil {
		t.Fatal(err)
	}
	const handEdit = "// my hand edit\n"
	if err := os.WriteFile(filepath.Join(pipe, "generated", "main.ts"), []byte(handEdit), 0o644); err != nil {
		t.Fatal(err)
	}

	preview, err := store.Preview(context.Background(), catalog.Location{Root: root, Directory: "orders"})
	if err != nil {
		t.Fatalf("a TypeScript preview: %v (kind %s)", err, KindOf(err))
	}
	var found *File
	for i := range preview.Files {
		if preview.Files[i].Path == "main.ts" {
			found = &preview.Files[i]
		}
	}
	if found == nil {
		t.Fatalf("the preview holds %d files, none main.ts: %+v", len(preview.Files), preview.Files)
	}
	if found.DiskText == nil || *found.DiskText != handEdit {
		t.Errorf("main.ts disk text is %v, want the hand edit", found.DiskText)
	}
	if found.GeneratedText == nil || *found.GeneratedText != wantMain {
		t.Errorf("main.ts generated text is not the real generator's output")
	}

	goPipe := filepath.Join(root, "gopipe")
	if err := os.MkdirAll(goPipe, 0o755); err != nil {
		t.Fatal(err)
	}
	goDocument := []byte(`{"id": "orders", "language": "go",
		"source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
		"destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
		"runtimeConfiguration": {"networkMode": "docker"}}`)
	goYAML, err := pipeline.JSONToYAML(goDocument)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goPipe, "pipeline.yaml"), goYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Preview(context.Background(), catalog.Location{Root: root, Directory: "gopipe"}); KindOf(err) != KindUnavailable {
		t.Errorf("a Go preview: kind %s (%v), want unavailable with no Go pair wired", KindOf(err), err)
	}
}

// TestGoPipelineNoLongerAnswersUnavailable is #19's wiring at the service
// level, with the real Python and Go generators wired: a Go pipeline
// previews and resolves through its generator, a Python one still does,
// and a TypeScript one (no pair wired in this store) still answers
// unavailable.
func TestGoPipelineNoLongerAnswersUnavailable(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	root := filepath.Join(home, "code")
	writePipeline := func(directory, language string) {
		t.Helper()
		document := []byte(`{"id": "` + directory + `", "language": "` + language + `",
			"source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
			"destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
			"runtimeConfiguration": {"networkMode": "docker"}}`)
		yaml, err := pipeline.JSONToYAML(document)
		if err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(root, directory)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pipeline.yaml"), yaml, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writePipeline("orders-go", "go")
	writePipeline("orders-python", "python")
	writePipeline("orders-typescript", "typescript")

	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	store, err := New(pipelines, guard, []LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: codegenpython.New()},
		{Language: pipeline.LanguageGo, Generator: codegengolang.New()},
	}, composeAlwaysOn, discardLogger())
	if err != nil {
		t.Fatal(err)
	}

	for _, directory := range []string{"orders-go", "orders-python"} {
		location := catalog.Location{Root: root, Directory: directory}
		preview, err := store.Preview(context.Background(), location)
		if err != nil {
			t.Fatalf("%s preview: %v", directory, err)
		}
		if len(preview.Files) != 0 {
			t.Errorf("%s preview on a fresh tree conflicts: %+v", directory, preview.Files)
		}
		report, err := store.Resolve(context.Background(), location, preview.PipelineSHA256, nil)
		if err != nil {
			t.Fatalf("%s resolve: %v", directory, err)
		}
		if report.Problem != nil || !report.ManifestWritten {
			t.Errorf("%s resolve: %+v", directory, report)
		}
	}
	generatedMod, err := os.ReadFile(filepath.Join(root, "orders-go", "generated", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(generatedMod), "module kpv.local/runtime") {
		t.Errorf("the Go resolve wrote go.mod %q", generatedMod)
	}
	if _, err := store.Preview(context.Background(), catalog.Location{Root: root, Directory: "orders-typescript"}); KindOf(err) != KindUnavailable {
		t.Errorf("a TypeScript pipeline: err %v, want unavailable with no TypeScript pair wired", err)
	}
}

// TestComposeJoinsTheSelection is the selection #21 adds and #20 joins:
// with the real Python, compose and image generators, a Run's compose.yaml
// (and image files) preview clean — never a false orphan or unowned — and a
// Resolve after the pipeline ID changes regenerates compose.yaml under its
// new project name. A root that is itself the pipeline selects compose for
// directory "" alike, and a factory answering a nil generator is refused
// before anything runs.
func TestComposeJoinsTheSelection(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	root := filepath.Join(home, "code")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	alwaysOn := func(location catalog.Location) []codegen.Generator {
		return []codegen.Generator{codegenimage.New(), codegencompose.NewFor(location.Root, location.Directory)}
	}
	store, err := New(pipelines, guard, []LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: codegenpython.New()},
		{Language: pipeline.LanguageTypescript, Generator: codegentypescript.New()},
	}, alwaysOn, discardLogger())
	if err != nil {
		t.Fatal(err)
	}

	location := catalog.Location{Root: root, Directory: "orders"}
	document := []byte(`{"id": "orders", "language": "python",
		"source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
		"destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
		"runtimeConfiguration": {"networkMode": "docker"}}`)
	yamlBytes, err := pipeline.JSONToYAML(document)
	if err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(root, "orders")
	if err := os.MkdirAll(pipe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pipe, "pipeline.yaml"), yamlBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	opened, err := pipelines.Open(location)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := guard.Resolve(opened.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := codegen.Run(context.Background(), dir, opened.Pipeline,
		codegenpython.New(), codegenimage.New(), codegencompose.NewFor(root, "orders")); err != nil {
		t.Fatalf("the selection's run: %v", err)
	}
	for _, path := range []string{"Dockerfile", "Dockerfile.dockerignore"} {
		data, err := os.ReadFile(filepath.Join(pipe, "generated", path))
		if err != nil {
			t.Fatalf("the run wrote no %s: %v", path, err)
		}
		want, err := codegenimage.New().Generate(opened.Pipeline)
		if err != nil {
			t.Fatal(err)
		}
		matched := false
		for _, file := range want {
			if file.Path == path && string(file.Content) == string(data) {
				matched = true
			}
		}
		if !matched {
			t.Errorf("the run's %s differs from the real image generator's output", path)
		}
	}
	preview, err := store.Preview(context.Background(), location)
	if err != nil {
		t.Fatalf("a preview after the run: %v (kind %s)", err, KindOf(err))
	}
	if len(preview.Files) != 0 {
		t.Fatalf("a preview after the run shows %+v, want no false orphan/unowned for compose.yaml or the image files", preview.Files)
	}

	// The ID changes: compose.yaml is a regenerated file, not a conflict,
	// and Resolve regenerates it under the new project name.
	renamed := []byte(`{"id": "orders-renamed", "language": "python",
		"source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
		"destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
		"runtimeConfiguration": {"networkMode": "docker"}}`)
	renamedYAML, err := pipeline.JSONToYAML(renamed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pipe, "pipeline.yaml"), renamedYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	reopened, err := pipelines.Open(location)
	if err != nil {
		t.Fatal(err)
	}
	preview, err = store.Preview(context.Background(), location)
	if err != nil {
		t.Fatalf("a preview after the rename: %v (kind %s)", err, KindOf(err))
	}
	if len(preview.Files) != 0 {
		t.Fatalf("a preview after the rename shows %+v, want no conflict for the regenerated compose.yaml", preview.Files)
	}
	report, err := store.Resolve(context.Background(), location, reopened.SHA256, nil)
	if err != nil {
		t.Fatalf("a resolve after the rename: %v (kind %s)", err, KindOf(err))
	}
	if report.Problem != nil {
		t.Fatalf("a resolve after the rename reports %+v", report.Problem)
	}
	var composeStatus string
	for _, file := range report.Files {
		if file.Path == "compose.yaml" {
			composeStatus = file.Status
		}
	}
	if composeStatus != string(codegen.StatusWritten) {
		t.Errorf("the resolve's compose.yaml is %q, want written replacing the unchanged generated file (%+v)", composeStatus, report.Files)
	}
	wantFiles, err := codegencompose.NewFor(root, "orders").Generate(reopened.Pipeline)
	if err != nil {
		t.Fatal(err)
	}
	onDisk, err := os.ReadFile(filepath.Join(pipe, "generated", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != string(wantFiles[0].Content) {
		t.Errorf("the regenerated compose.yaml is\n%s\nwant\n%s", onDisk, wantFiles[0].Content)
	}
	if project := codegencompose.ProjectName(root, "orders", "orders-renamed"); !strings.Contains(string(onDisk), "name: "+project) {
		t.Errorf("the regenerated compose.yaml does not name project %s", project)
	}
	preview, err = store.Preview(context.Background(), location)
	if err != nil || len(preview.Files) != 0 {
		t.Fatalf("a preview after the resolve: %v %+v", err, preview)
	}

	// A factory answering a nil generator refuses before anything runs.
	badStore, err := New(pipelines, guard, []LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: codegenpython.New()},
	}, func(catalog.Location) []codegen.Generator { return []codegen.Generator{nil} }, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(pipe, "generated", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := badStore.Preview(context.Background(), location); KindOf(err) != KindGenerator {
		t.Errorf("a nil always-on generator previews as kind %s (%v), want generator", KindOf(err), err)
	}
	if _, err := badStore.Resolve(context.Background(), location, reopened.SHA256, nil); KindOf(err) != KindGenerator {
		t.Errorf("a nil always-on generator resolves as kind %s (%v), want generator", KindOf(err), err)
	}
	after, err := os.ReadFile(filepath.Join(pipe, "generated", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Error("a nil always-on generator changed compose.yaml")
	}

	// A root that is itself the pipeline selects compose for "" alike.
	rootPipe := filepath.Join(home, "rootpipe")
	if err := os.MkdirAll(rootPipe, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(rootPipe); err != nil {
		t.Fatal(err)
	}
	rootDocument := []byte(`{"id": "rootpipe", "language": "python",
		"source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
		"destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
		"runtimeConfiguration": {"networkMode": "docker"}}`)
	rootYAML, err := pipeline.JSONToYAML(rootDocument)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPipe, "pipeline.yaml"), rootYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	rootLocation := catalog.Location{Root: rootPipe}
	rootOpened, err := pipelines.Open(rootLocation)
	if err != nil {
		t.Fatal(err)
	}
	rootReport, err := store.Resolve(context.Background(), rootLocation, rootOpened.SHA256, nil)
	if err != nil {
		t.Fatalf("a root-is-pipeline resolve: %v (kind %s)", err, KindOf(err))
	}
	if rootReport.Problem != nil {
		t.Fatalf("a root-is-pipeline resolve reports %+v", rootReport.Problem)
	}
	rootWant, err := codegencompose.NewFor(rootPipe, "").Generate(rootOpened.Pipeline)
	if err != nil {
		t.Fatal(err)
	}
	rootOnDisk, err := os.ReadFile(filepath.Join(rootPipe, "generated", "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(rootOnDisk) != string(rootWant[0].Content) {
		t.Errorf("a root-is-pipeline compose.yaml is\n%s\nwant\n%s", rootOnDisk, rootWant[0].Content)
	}
}

// TestImageJoinsTheSelection is #20's wiring at the service level: with the
// three real runtime pairs and the real always-on factory cmd/agent wires
// (compose, then image), a pipeline of each language resolves its image
// files as owned — the preview after shows no false orphan or unowned for
// Dockerfile or Dockerfile.dockerignore — and the bytes on disk are the
// real image generator's.
func TestImageJoinsTheSelection(t *testing.T) {
	t.Parallel()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	root := filepath.Join(home, "code")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	store, err := New(pipelines, guard, []LanguageGenerator{
		{Language: pipeline.LanguagePython, Generator: codegenpython.New()},
		{Language: pipeline.LanguageTypescript, Generator: codegentypescript.New()},
		{Language: pipeline.LanguageGo, Generator: codegengolang.New()},
	}, func(location catalog.Location) []codegen.Generator {
		return []codegen.Generator{codegencompose.NewFor(location.Root, location.Directory), codegenimage.New()}
	}, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	for _, language := range []string{"python", "typescript", "go"} {
		directory := "orders-" + language
		document := []byte(`{"id": "` + directory + `", "language": "` + language + `",
			"source": {"id": "in", "type": "kafkaSource", "topic": "orders"},
			"destination": {"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
			"runtimeConfiguration": {"networkMode": "docker"}}`)
		yamlBytes, err := pipeline.JSONToYAML(document)
		if err != nil {
			t.Fatal(err)
		}
		pipe := filepath.Join(root, directory)
		if err := os.MkdirAll(pipe, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pipe, "pipeline.yaml"), yamlBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		location := catalog.Location{Root: root, Directory: directory}
		opened, err := pipelines.Open(location)
		if err != nil {
			t.Fatal(err)
		}
		preview, err := store.Preview(context.Background(), location)
		if err != nil {
			t.Fatalf("%s preview: %v", language, err)
		}
		if len(preview.Files) != 0 {
			t.Fatalf("%s preview on a fresh tree conflicts: %+v", language, preview.Files)
		}
		report, err := store.Resolve(context.Background(), location, preview.PipelineSHA256, nil)
		if err != nil {
			t.Fatalf("%s resolve: %v", language, err)
		}
		if report.Problem != nil || !report.ManifestWritten {
			t.Errorf("%s resolve: %+v", language, report)
		}
		want, err := codegenimage.New().Generate(opened.Pipeline)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range want {
			onDisk, err := os.ReadFile(filepath.Join(pipe, "generated", file.Path))
			if err != nil {
				t.Fatalf("%s resolve wrote no %s: %v", language, file.Path, err)
			}
			if string(onDisk) != string(file.Content) {
				t.Errorf("%s %s on disk differs from the real image generator's output", language, file.Path)
			}
		}
		preview, err = store.Preview(context.Background(), location)
		if err != nil {
			t.Fatalf("%s preview after the resolve: %v", language, err)
		}
		if len(preview.Files) != 0 {
			t.Errorf("%s preview after the resolve shows %+v, want no false orphan/unowned for the image files", language, preview.Files)
		}
	}
}
