// The generated service's wiring validation: the pairs cmd/agent passes
// are refused in plain sight at startup when they are wrong, because a
// service that selects by language cannot guess its way out of a bad
// pairing later. Behaviour through the routes is held in
// internal/httpapi/generated_test.go.

package generated

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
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
	// will add; it is accepted beside the first.
	if _, err := New(pipelines, guard, []LanguageGenerator{
		python,
		{Language: pipeline.LanguageTypescript, Generator: generator()},
	}, discardLogger()); err != nil {
		t.Fatalf("two languages beside each other: %v", err)
	}
}
