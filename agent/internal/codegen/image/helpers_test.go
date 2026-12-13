package image

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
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
	return snapshot(t, p.root, filepath.Join(p.pipe, codegen.GeneratedDir))
}

// snapshot is everything under dir, byte for byte, skipping the subtrees
// named in skip; the same as the other codegen packages' helpers_test.go.
func snapshot(t *testing.T, dir string, skip ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		for _, skipped := range skip {
			if path == skipped {
				if entry.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		description := info.Mode().String()
		switch {
		case info.Mode()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			description += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			description += " " + string(data)
		}
		out[path] = description
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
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
