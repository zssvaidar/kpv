package compose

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
// directory (directory "" when the root itself is the pipeline): the
// document as pipeline.yaml, the user's files, and generated/ once run.
// Nothing here is the real home or the real config directory.
type project struct {
	root      string // the authorized root
	pipe      string // the pipeline directory, root/directory (root itself when directory is "")
	directory string // the catalog directory name, "" for a root that is itself the pipeline
	guard     *projectfs.Guard
	dir       projectfs.Path
}

// newProject writes document as pipeline.yaml and files (paths relative to
// the pipeline directory) into a fresh root's pipeline directory directory.
func newProject(t *testing.T, directory string, document []byte, files map[string]string) *project {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "project")
	p := &project{root: root, directory: directory}
	p.pipe = root
	if directory != "" {
		p.pipe = filepath.Join(root, directory)
	}
	p.writePipeline(t, document, files)
	guard, err := projectfs.New(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	p.guard = guard
	p.resolve(t)
	return p
}

// pipeline adds a second pipeline directory to the same authorized root, as
// two directories holding the same or different ids sit in one root (#48).
func (p *project) pipeline(t *testing.T, directory string, document []byte, files map[string]string) *project {
	t.Helper()
	sibling := &project{root: p.root, pipe: filepath.Join(p.root, directory), directory: directory, guard: p.guard}
	sibling.writePipeline(t, document, files)
	sibling.resolve(t)
	return sibling
}

func (p *project) writePipeline(t *testing.T, document []byte, files map[string]string) {
	t.Helper()
	yaml, err := pipeline.JSONToYAML(document)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(p.pipe, "pipeline.yaml"), string(yaml))
	for name, content := range files {
		writeFile(t, filepath.Join(p.pipe, filepath.FromSlash(name)), content)
	}
}

func (p *project) resolve(t *testing.T) {
	t.Helper()
	dir, err := p.guard.Resolve(p.pipe)
	if err != nil {
		t.Fatal(err)
	}
	p.dir = dir
}

// runOK runs codegen.Run over the pipeline directory and fails the test on
// any refusal.
func (p *project) runOK(t *testing.T, model *pipeline.Pipeline, generators ...codegen.Generator) codegen.Report {
	t.Helper()
	report, err := codegen.Run(context.Background(), p.dir, model, generators...)
	if err != nil {
		t.Fatalf("run: %v; report %+v", err, report)
	}
	return report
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

// generatorFor is the location-bound compose generator for this pipeline,
// exactly as cmd/agent's always-on factory builds it from the location.
func (p *project) generatorFor() codegen.Generator {
	return NewFor(p.root, p.directory)
}

// snapshot is everything under dir, byte for byte, skipping the subtrees
// named in skip; the same as internal/codegen's helpers_test.go.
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

// outside is a snapshot of the whole authorized root except this pipeline's
// generated/.
func (p *project) outside(t *testing.T) map[string]string {
	t.Helper()
	return snapshot(t, p.root, filepath.Join(p.pipe, codegen.GeneratedDir))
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
