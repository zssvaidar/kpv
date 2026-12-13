// Structural tests: what this package may use. They read the source, because
// an import is not observable from behaviour.

package goparser

import (
	"go/ast"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

const module = "github.com/zssvaidar/kpv/agent"

// The standard library packages this parser is built on. The test below
// fails if it stops importing them, so the claims about them cannot go
// stale.
var required = []string{"go/ast", "go/parser", "go/token", "go/build/constraint"}

func TestThisPackageImportsOnlyParserFromTheAgent(t *testing.T) {
	t.Parallel()
	found := sourcetest.Imports(t, ".")
	allowed := map[string]bool{module + "/internal/parser": true}
	for path := range found {
		switch {
		case strings.HasPrefix(path, module) && !allowed[path]:
			t.Errorf("internal/goparser imports %s; it imports internal/parser and nothing else in the agent", path)
		case !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], "."):
			t.Errorf("internal/goparser imports %s, which is not the standard library", path)
		case path == "os", path == "path/filepath", path == "io/fs", path == "io/ioutil", path == "embed":
			t.Errorf("internal/goparser imports %s; it is handed one file's bytes, never a path or a tree", path)
		case path == "os/exec", path == "syscall", path == module+"/internal/process":
			t.Errorf("internal/goparser imports %s; it parses in process and starts nothing", path)
		case path == "go/build", path == "go/importer", path == "go/types":
			t.Errorf("internal/goparser imports %s; it reads syntax only, and needs no Go toolchain, build or module download", path)
		}
	}
	for _, path := range required {
		if !found[path] {
			t.Errorf("internal/goparser no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/goparser no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

// One exported name: New, a function answering a *parser.Parser.
func TestThePackageExportsOneConstructor(t *testing.T) {
	t.Parallel()
	var exported []string
	_, files := sourcetest.Files(t, ".")
	for _, file := range files {
		for _, decl := range file.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Name.IsExported() {
					exported = append(exported, d.Name.Name)
					results := d.Type.Results
					star, ok := ast.Expr(nil), false
					if results != nil && len(results.List) == 1 {
						star = results.List[0].Type
					}
					if s, isStar := star.(*ast.StarExpr); isStar {
						if sel, isSel := s.X.(*ast.SelectorExpr); isSel {
							ok = sel.Sel.Name == "Parser" && sel.X.(*ast.Ident).Name == "parser"
						}
					}
					if !ok || d.Recv != nil {
						t.Errorf("%s does not answer a *parser.Parser", d.Name.Name)
					}
				}
			case *ast.GenDecl:
				for _, spec := range d.Specs {
					switch s := spec.(type) {
					case *ast.ValueSpec:
						for _, name := range s.Names {
							if name.IsExported() {
								exported = append(exported, name.Name)
							}
						}
					case *ast.TypeSpec:
						if s.Name.IsExported() {
							exported = append(exported, s.Name.Name)
						}
					}
				}
			}
		}
	}
	if len(exported) != 1 || exported[0] != "New" {
		t.Fatalf("exported %v, want only New", exported)
	}
}

// internal/httpapi neither imports this package nor embeds anything: no
// route serves the parser until #96.
func TestHTTPAPIDoesNotImportItOrEmbed(t *testing.T) {
	t.Parallel()
	found := sourcetest.Imports(t, "../httpapi")
	if found[module+"/internal/goparser"] || found["embed"] {
		t.Fatalf("internal/httpapi imports %v", found)
	}
	_, files := sourcetest.Files(t, "../httpapi")
	for _, file := range files {
		for _, group := range file.Comments {
			if strings.Contains(group.Text(), "go:embed") {
				t.Fatal("internal/httpapi has a go:embed directive")
			}
		}
	}
}

// inspect is a seam for one test and nothing else: no other file assigns it,
// so the recognizer production runs is always the real one.
func TestOnlyTheBoundaryTestReplacesTheRecognizer(t *testing.T) {
	t.Parallel()
	_, files := sourcetest.FilesIncludingTests(t, ".")
	assigned := 0
	for name, file := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		ast.Inspect(file, func(node ast.Node) bool {
			assign, ok := node.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for _, left := range assign.Lhs {
				if name, ok := left.(*ast.Ident); ok && name.Name == "inspect" {
					assigned++
				}
			}
			return true
		})
	}
	if assigned != 0 {
		t.Fatalf("a non-test file assigns inspect %d times", assigned)
	}
}
