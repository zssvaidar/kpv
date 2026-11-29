// Structural tests: what this package and its script may use. They read the
// source, because an import is not observable from behaviour.

package pythonparser

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/zssvaidar/kpv/agent"

func goFiles(t *testing.T, directory string) []*ast.File {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(directory, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	if len(files) == 0 {
		t.Fatalf("no source files in %s", directory)
	}
	return files
}

func importsOf(t *testing.T, directory string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, file := range goFiles(t, directory) {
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

func TestThisPackageImportsOnlyParserAndProcessFromTheAgent(t *testing.T) {
	t.Parallel()
	found := importsOf(t, ".")
	allowed := map[string]bool{module + "/internal/parser": true, module + "/internal/process": true}
	for path := range found {
		switch {
		case strings.HasPrefix(path, module) && !allowed[path]:
			t.Errorf("internal/pythonparser imports %s; it imports internal/parser and internal/process and nothing else in the agent", path)
		case !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], "."):
			t.Errorf("internal/pythonparser imports %s, which is not the standard library", path)
		case path == "os", path == "path/filepath", path == "io/fs", path == "io/ioutil":
			t.Errorf("internal/pythonparser imports %s; it is handed bytes, never a path", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/pythonparser no longer imports %s, so this test is looking at the wrong thing", path)
		}
	}
}

// One exported name: New, a function answering a *parser.Parser.
func TestThePackageExportsOneConstructor(t *testing.T) {
	t.Parallel()
	var exported []string
	for _, file := range goFiles(t, ".") {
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
	found := importsOf(t, "../httpapi")
	if found[module+"/internal/pythonparser"] || found["embed"] {
		t.Fatalf("internal/httpapi imports %v", found)
	}
	for _, file := range goFiles(t, "../httpapi") {
		for _, group := range file.Comments {
			if strings.Contains(group.Text(), "go:embed") {
				t.Fatal("internal/httpapi has a go:embed directive")
			}
		}
	}
}

// The script imports only the standard library modules it needs, all at
// the top of the file, and names nothing that reads a file, runs code or
// starts a process.
func TestTheScriptImportsOnlyTheStandardLibraryAndReadsNoFile(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{"ast": true, "base64": true, "io": true, "json": true, "re": true, "sys": true, "tokenize": true}
	importLine := regexp.MustCompile(`^\s*(import|from)\s`)
	imported := 0
	for number, line := range strings.Split(string(script), "\n") {
		if !importLine.MatchString(line) {
			continue
		}
		fields := strings.Fields(line)
		if line != strings.TrimLeft(line, " \t") || fields[0] != "import" || len(fields) != 2 || !allowed[fields[1]] {
			t.Errorf("line %d imports %q; the script imports only %v, one per line at the top level", number+1, line, allowed)
		}
		imported++
	}
	if imported != len(allowed) {
		t.Errorf("the script has %d import lines, want %d", imported, len(allowed))
	}
	banned := regexp.MustCompile(`(^|[^.\w])(open|exec|eval|compile|__import__|input|breakpoint|globals|locals)\s*\(|\b(importlib|subprocess|os|builtins|__builtins__|sys\.stdin)\b`)
	for number, line := range strings.Split(string(script), "\n") {
		code, _, _ := strings.Cut(line, "#")
		if match := banned.FindString(code); match != "" {
			t.Errorf("line %d of the script names %s: %q", number+1, match, line)
		}
	}
	if !strings.Contains(string(script), "def kpv_parse(encoded):") {
		t.Error("the script does not define kpv_parse, parser.ScriptEntry")
	}
}
