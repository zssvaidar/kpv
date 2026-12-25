package conflicts

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// checkWorld is a scratch home holding one authorized root with the Go
// pipeline orders, and a conflicts store over a real catalog with the
// languages given. Nothing is derived for anything in it.
type checkWorld struct {
	home, root string
	roots      *projectfs.Roots
	store      *Store
}

const checkPipelineYAML = "id: orders\nname: Orders\nlanguage: go\nsource:\n  id: in\n  type: kafkaSource\n  topic: in\n" +
	"destination:\n  id: out\n  type: kafkaDestination\n  topic: out\nruntimeConfiguration:\n  networkMode: docker\n"

func newCheckWorld(t *testing.T, languages []LanguageParser) *checkWorld {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	world := &checkWorld{home: filepath.Join(base, "home")}
	world.root = filepath.Join(world.home, "code")
	orders := filepath.Join(world.root, "orders")
	if err := os.MkdirAll(filepath.Join(orders, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orders, "pipeline.yaml"), []byte(checkPipelineYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orders, "src", "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.DiscardHandler)
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, world.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	world.roots, err = projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), logger)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := world.roots.Authorize(world.root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(world.roots, guard, logger)
	if err != nil {
		t.Fatal(err)
	}
	world.store, err = New(pipelines, languages, logger)
	if err != nil {
		t.Fatal(err)
	}
	return world
}

func goOnly() []LanguageParser {
	return []LanguageParser{{Language: pipeline.LanguageGo, Parser: goparser.New(parser.Options{})}}
}

// TestCheckValidatesTheLocationEvenWhenNothingIsTracked: a pipeline nothing
// has been derived for is still opened through the catalog, so Check answers
// a location the catalog refuses exactly as every other pipeline route does,
// rather than an empty report echoing a root outside the roots.
func TestCheckValidatesTheLocationEvenWhenNothingIsTracked(t *testing.T) {
	t.Parallel()
	for _, kase := range []struct {
		name      string
		languages []LanguageParser
		location  func(t *testing.T, world *checkWorld) catalog.Location
		want      ErrorKind
	}{
		{"a root not authorized", nil, func(_ *testing.T, world *checkWorld) catalog.Location {
			return catalog.Location{Root: world.home, Directory: "code"}
		}, KindNotAuthorized},
		{"a renamed root", nil, func(t *testing.T, world *checkWorld) catalog.Location {
			if err := os.Rename(world.root, world.root+"-moved"); err != nil {
				t.Fatal(err)
			}
			return catalog.Location{Root: world.root, Directory: "orders"}
		}, KindRootUnavailable},
		{"a missing directory", nil, func(_ *testing.T, world *checkWorld) catalog.Location {
			return catalog.Location{Root: world.root, Directory: "nowhere"}
		}, KindNotFound},
		{"an unwired language", []LanguageParser{{Language: pipeline.LanguagePython, Parser: goparser.New(parser.Options{})}}, func(_ *testing.T, world *checkWorld) catalog.Location {
			return catalog.Location{Root: world.root, Directory: "orders"}
		}, KindUnavailable},
	} {
		t.Run(kase.name, func(t *testing.T) {
			t.Parallel()
			languages := kase.languages
			if languages == nil {
				languages = goOnly()
			}
			world := newCheckWorld(t, languages)
			location := kase.location(t, world)
			report, err := world.store.Check(context.Background(), location, nil)
			if KindOf(err) != kase.want {
				t.Fatalf("Check answered %+v, %v; want %s", report, err, kase.want)
			}
			if report != nil {
				t.Fatalf("a refused Check answered a report too: %+v", report)
			}
		})
	}

	// The same pipeline, valid and with nothing derived, is the empty report.
	world := newCheckWorld(t, goOnly())
	report, err := world.store.Check(context.Background(), catalog.Location{Root: world.root, Directory: "orders"}, nil)
	if err != nil || len(report.Files) != 0 || report.Blocked {
		t.Fatalf("a valid pipeline with nothing derived answered %+v, %v; want the empty report", report, err)
	}
}
