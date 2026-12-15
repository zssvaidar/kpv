// Structural tests: which packages this one may use, which may use it, and
// where it reveals a credential. They read the non-test source, because none
// of the three is observable from behaviour.

package sample

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/zssvaidar/kpv/agent"

func sourceFiles(t *testing.T, directory string) map[string]*ast.File {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*ast.File{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(directory, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		out[name] = file
	}
	if len(out) == 0 {
		t.Fatalf("no source files in %s", directory)
	}
	return out
}

func importsOf(t *testing.T, directory string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, file := range sourceFiles(t, directory) {
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			out[path] = true
		}
	}
	return out
}

// The sampler reads the stored record and speaks to a broker. From the agent
// it may use internal/connections only (the record and its store), and no
// filesystem or process package at all: sampling writes no file, which is
// asserted behaviourally in the live and httpapi tests and structurally here
// by these bans.
func TestThisPackageImportsOnlyConnectionsFromTheAgent(t *testing.T) {
	t.Parallel()
	allowed := module + "/internal/connections"
	found := importsOf(t, ".")
	for path := range found {
		if strings.HasPrefix(path, module) && path != allowed {
			t.Errorf("internal/sample imports %s", path)
		}
		if strings.HasPrefix(path, "github.com/twmb/franz-go") {
			continue
		}
		if !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], ".") {
			t.Errorf("internal/sample imports %s, which is not the standard library or franz-go", path)
		}
		if path == "os" || path == "path/filepath" || path == "os/exec" || path == "syscall" || path == "io/fs" || path == "io/ioutil" {
			t.Errorf("internal/sample imports %s; it writes no file and starts no process", path)
		}
	}
	if !found[allowed] {
		t.Errorf("internal/sample no longer imports %s, so this test is looking at the wrong thing", allowed)
	}
	if !found["github.com/twmb/franz-go/pkg/kgo"] {
		t.Error("internal/sample no longer imports franz-go's kgo, so this test is looking at the wrong thing")
	}
}

// Only httpapi (which holds a *Sampler) and cmd/agent (which wires one) may
// import this package. No lower package may: the sampler sits above the
// connections store it reads.
func TestTheLowerPackagesDoNotImportThisPackage(t *testing.T) {
	t.Parallel()
	for _, directory := range []string{"../projectfs", "../pipeline", "../catalog", "../codegen", "../secrets", "../channel", "../connections", "../process", "../runtimecontract"} {
		if importsOf(t, directory)[module+"/internal/sample"] {
			t.Errorf("%s imports internal/sample", directory)
		}
	}
}

// Resolved credential values are revealed only to build the client's TLS
// config and SASL mechanism, in the two mapping helpers.
func TestOnlyTheClientOptionBuildersRevealACredential(t *testing.T) {
	t.Parallel()
	callers := map[string]bool{}
	for _, file := range sourceFiles(t, ".") {
		for _, decl := range file.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if !ok || function.Body == nil {
				continue
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "Reveal" {
					callers[function.Name.Name] = true
				}
				return true
			})
		}
	}
	if len(callers) != 2 || !callers["tlsConfigFor"] || !callers["saslFor"] {
		t.Fatalf("Reveal is called from %v, want tlsConfigFor and saslFor only", callers)
	}
}
