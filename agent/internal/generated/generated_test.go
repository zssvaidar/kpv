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
	codegengolang "github.com/zssvaidar/kpv/agent/internal/codegen/golang"
	codegenpython "github.com/zssvaidar/kpv/agent/internal/codegen/python"
	codegentypescript "github.com/zssvaidar/kpv/agent/internal/codegen/typescript"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func generator() codegen.Generator {
	return codegen.GeneratorFunc("test", func(*pipeline.Pipeline) ([]codegen.File, error) { return nil, nil })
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
			_, err := New(nil, guard, []LanguageGenerator{python}, nil)
			return err
		},
		"a nil guard": func() error {
			_, err := New(pipelines, nil, []LanguageGenerator{python}, nil)
			return err
		},
		"no pairs": func() error {
			_, err := New(pipelines, guard, nil, nil)
			return err
		},
		"a nil generator": func() error {
			_, err := New(pipelines, guard, []LanguageGenerator{{Language: pipeline.LanguagePython}}, nil)
			return err
		},
		"an empty language": func() error {
			_, err := New(pipelines, guard, []LanguageGenerator{{Generator: generator()}}, nil)
			return err
		},
		"a duplicate language": func() error {
			_, err := New(pipelines, guard, []LanguageGenerator{python, python}, nil)
			return err
		},
	} {
		if err := attempt(); KindOf(err) != KindInvalid {
			t.Errorf("%s: want kind invalid, got %v", name, err)
		}
	}

	store, err := New(pipelines, guard, []LanguageGenerator{python}, nil)
	if err != nil || store == nil {
		t.Fatalf("the Python pair alone: store %v, err %v", store, err)
	}
	// A second language with its own generator is the wiring #18 and #19
	// added beside Python's; it is accepted beside the first.
	if _, err := New(pipelines, guard, []LanguageGenerator{
		python,
		{Language: pipeline.LanguageTypescript, Generator: generator()},
	}, discardLogger()); err != nil {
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
	}, discardLogger())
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
	}, discardLogger())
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
