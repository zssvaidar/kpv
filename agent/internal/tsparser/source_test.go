// Structural tests: what this package and its script may use. They read the
// source, because an import is not observable from behaviour.

package tsparser

import (
	"encoding/json"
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
			t.Errorf("internal/tsparser imports %s; it imports internal/parser and internal/process and nothing else in the agent", path)
		case !strings.HasPrefix(path, module) && strings.Contains(strings.SplitN(path, "/", 2)[0], "."):
			t.Errorf("internal/tsparser imports %s, which is not the standard library", path)
		case path == "os", path == "path/filepath", path == "io/fs", path == "io/ioutil":
			t.Errorf("internal/tsparser imports %s; it is handed bytes, never a path", path)
		}
	}
	for path := range allowed {
		if !found[path] {
			t.Errorf("internal/tsparser no longer imports %s, so this test is looking at the wrong thing", path)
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
	if found[module+"/internal/tsparser"] || found["embed"] {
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

// The sidecar imports only node: built-ins, one per line at the top, and
// names nothing that reads a file, runs code, starts a process, looks in
// node_modules or reaches the network.
func TestTheSidecarImportsOnlyNodeBuiltinsAndReadsNoFile(t *testing.T) {
	t.Parallel()
	allowed := map[string]bool{"node:buffer": true, "node:module": true, "node:process": true, "node:util": true}
	importLine := regexp.MustCompile(`^import \{?[\w ,]+\}? from '([^']+)';$`)
	imported := 0
	for number, line := range strings.Split(string(sidecar), "\n") {
		if !strings.HasPrefix(strings.TrimLeft(line, " \t"), "import") {
			continue
		}
		match := importLine.FindStringSubmatch(line)
		if match == nil || !allowed[match[1]] {
			t.Errorf("line %d imports %q; the sidecar imports only %v, one per line at the top level", number+1, line, allowed)
			continue
		}
		imported++
	}
	if imported != len(allowed) {
		t.Errorf("the sidecar has %d import lines, want %d", imported, len(allowed))
	}
	banned := regexp.MustCompile(`(^|[^.\w])(require|eval|Function|fetch|import|readFile\w*|openSync|spawn\w*|exec\w*)\s*\(|\b(node_modules|child_process|node:fs|node:net|node:http|node:https|node:vm|node:worker_threads|WebAssembly|globalThis|process\.(env|argv|stdin|binding|dlopen|chdir|cwd))\b`)
	for number, line := range strings.Split(string(sidecar), "\n") {
		code, _, _ := strings.Cut(line, "//")
		if match := banned.FindString(code); match != "" {
			t.Errorf("line %d of the sidecar names %s: %q", number+1, match, line)
		}
	}
	if !strings.Contains(string(sidecar), "export function kpv_parse(encoded) {") {
		t.Error("the sidecar does not define kpv_parse, parser.ScriptEntry")
	}
}

// acorn.mjs is acorn's distributed module at the exact version the root
// package.json pins, with no import, no require and nothing that runs code,
// and scripts/check-generated.mjs lists it, so a hand edit or a stale copy
// fails pnpm generate:check.
func TestAcornIsTheGeneratedCopyOfThePinnedVersion(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../../package.json")
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	version := manifest.DevDependencies["acorn"]
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(version) {
		t.Fatalf("the root package.json pins acorn at %q, want an exact version", version)
	}
	if !strings.Contains(string(acorn), "\nvar version = \""+version+"\";\n") {
		t.Errorf("acorn.mjs is not acorn %s; run pnpm generate", version)
	}
	if !strings.HasPrefix(string(acorn), "// This file was generated. Do not modify manually!\n") {
		t.Error("acorn.mjs does not start as acorn's dist/acorn.mjs does")
	}
	banned := regexp.MustCompile(`^\s*import\b|\brequire\s*\(|\beval\s*\(|\bnew Function\b|\bglobalThis\b|\bfetch\s*\(|\bprocess\.\w`)
	for number, line := range strings.Split(string(acorn), "\n") {
		if match := banned.FindString(line); match != "" {
			t.Errorf("line %d of acorn.mjs names %s: %q", number+1, match, line)
		}
	}
	check, err := os.ReadFile("../../../scripts/check-generated.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(check), "'agent/internal/tsparser/acorn.mjs'") {
		t.Error("scripts/check-generated.mjs does not list agent/internal/tsparser/acorn.mjs in generatedPaths")
	}
}

// The NodeParser entry is node --input-type=module - and nothing else,
// passing through no variable: no flag that evaluates a string or loads a
// file. Read from programs.go, because a Program's fields are unexported.
func TestTheNodeParserEntryReadsOnlyStdin(t *testing.T) {
	t.Parallel()
	file, err := parser.ParseFile(token.NewFileSet(), "../process/programs.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var entry *ast.CallExpr
	ast.Inspect(file, func(node ast.Node) bool {
		if kv, ok := node.(*ast.KeyValueExpr); ok {
			if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "NodeParser" {
				entry, _ = kv.Value.(*ast.CallExpr)
			}
		}
		return true
	})
	if entry == nil || len(entry.Args) != 4 {
		t.Fatal("programs.go has no NodeParser entry built with newProgram")
	}
	literal := func(expr ast.Expr) string {
		value, ok := expr.(*ast.BasicLit)
		if !ok {
			t.Fatalf("%T is not a literal", expr)
		}
		text, err := strconv.Unquote(value.Value)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	if literal(entry.Args[0]) != "node" {
		t.Errorf("NodeParser runs %s, want node", literal(entry.Args[0]))
	}
	args, ok := entry.Args[1].(*ast.CompositeLit)
	var got []string
	if ok {
		for _, arg := range args.Elts {
			got = append(got, literal(arg))
		}
	}
	if strings.Join(got, " ") != "--input-type=module -" {
		t.Errorf("NodeParser's arguments are %q, want --input-type=module -", got)
	}
	if env, ok := entry.Args[2].(*ast.Ident); !ok || env.Name != "nil" {
		t.Error("NodeParser passes through variables; it passes through nothing but PATH")
	}
}
