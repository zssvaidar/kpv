package image

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// project is one authorized root in a scratch directory holding a pipeline
// directory: pipeline.yaml, the user's files, and generated/ once run.
type project struct {
	root  string
	pipe  string
	guard *projectfs.Guard
	dir   projectfs.Path
}

// newProject writes document as pipeline.yaml and files (paths relative to
// the pipeline directory) into a fresh pipeline directory.
func newProject(t *testing.T, document []byte, files map[string]string) *project {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "project")
	pipe := filepath.Join(root, "pipe")
	yaml, err := pipeline.JSONToYAML(document)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(pipe, "pipeline.yaml"), string(yaml))
	for name, content := range files {
		writeFile(t, filepath.Join(pipe, filepath.FromSlash(name)), content)
	}
	guard, err := projectfs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	dir, err := guard.Resolve(pipe)
	if err != nil {
		t.Fatal(err)
	}
	return &project{root: root, pipe: pipe, guard: guard, dir: dir}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func parse(t *testing.T, document []byte) *pipeline.Pipeline {
	t.Helper()
	model, _, err := pipeline.Parse(document)
	if err != nil {
		t.Fatalf("the pipeline does not parse: %v", err)
	}
	return model
}

func (p *project) outside(t *testing.T) map[string]string {
	t.Helper()
	skip, err := filepath.Rel(p.root, filepath.Join(p.pipe, codegen.GeneratedDir))
	if err != nil {
		t.Fatal(err)
	}
	return sourcetest.Snapshot(t, p.root, skip)
}

func sameSnapshot(t *testing.T, what string, before, after map[string]string) {
	t.Helper()
	var differences []string
	for path, description := range before {
		if after[path] != description {
			differences = append(differences, fmt.Sprintf("%s: %q -> %q", path, description, after[path]))
		}
	}
	for path, description := range after {
		if _, ok := before[path]; !ok {
			differences = append(differences, fmt.Sprintf("%s: created %q", path, description))
		}
	}
	if len(differences) > 0 {
		sort.Strings(differences)
		t.Fatalf("%s changed:\n%s", what, strings.Join(differences, "\n"))
	}
}

// runGenerators runs codegen.Run with the given generators.
func (p *project) runGenerators(t *testing.T, model *pipeline.Pipeline, generators ...codegen.Generator) (codegen.Report, error) {
	t.Helper()
	return codegen.Run(context.Background(), p.dir, model, generators...)
}

func (p *project) runOK(t *testing.T, model *pipeline.Pipeline, generators ...codegen.Generator) codegen.Report {
	t.Helper()
	report, err := p.runGenerators(t, model, generators...)
	if err != nil {
		t.Fatalf("run: %v; report %+v", err, report)
	}
	return report
}
