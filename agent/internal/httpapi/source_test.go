// Structural tests: facts about this package's own source that a behavioural
// test cannot reach.
//
// Three of this task's constraints are about how the code is written, not only
// about what it answers. "The comparison is constant-time" would pass for ==
// if the only test were that a wrong token is rejected. "The token comes from a
// cryptographic source" would pass for math/rand. "No route reads the
// filesystem" is not observable from a response at all. So those three are
// asserted against the package's syntax tree, which is the only place they are
// visible.

package httpapi

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// parsePackage parses this package's non-test files, keyed by file name. The
// test files are left out on purpose: a test may import anything, including
// the os this file needs to find them, and what matters is what the shipped
// code does.
func parsePackage(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	fileSet, files := sourcetest.Files(t, ".")
	for name, file := range files {
		if file.Name.Name != "httpapi" {
			t.Fatalf("%s is in package %s, not httpapi", name, file.Name.Name)
		}
	}
	if len(files) < 2 {
		t.Fatalf("only %d source files parsed, so this test is looking at the wrong thing", len(files))
	}
	return fileSet, files
}

// source renders a piece of syntax back to Go, so an assertion can be made
// about what an expression is written as rather than about where it is.
func source(t *testing.T, fileSet *token.FileSet, node ast.Node) string {
	t.Helper()
	var out strings.Builder
	if err := printer.Fprint(&out, fileSet, node); err != nil {
		t.Fatalf("print a node: %v", err)
	}
	return out.String()
}

// The token has to come from a cryptographic source. math/rand would pass
// every behavioural test in this package: the tokens would all differ, they
// would be the right length, and a wrong one would be rejected. The only way
// to tell is to look at what is imported.
func TestTheTokenSourceIsCryptographic(t *testing.T) {
	t.Parallel()
	_, files := parsePackage(t)

	banned := map[string]string{
		"math/rand":    "a predictable random source",
		"math/rand/v2": "a predictable random source",
	}
	cryptographic := false
	for name, file := range files {
		for _, path := range sourcetest.ImportPaths(t, file) {
			if why, forbidden := banned[path]; forbidden {
				t.Errorf("%s imports %s, which is %s", name, path, why)
			}
			if path == "crypto/rand" {
				cryptographic = true
			}
		}
	}
	if !cryptographic {
		t.Error("no file in this package imports crypto/rand, so the token comes from somewhere else")
	}
}

// No route may reach the filesystem except through internal/projectfs, which
// is where every path is checked (#6), or start a process (#37). A response cannot show this, so the
// imports do: nothing here imports a package that opens a file, and the
// directory browsing endpoint (#7) reads through a projectfs.Browser only.
func TestNothingInThisPackageCanReachTheFilesystem(t *testing.T) {
	t.Parallel()
	_, files := parsePackage(t)

	// internal/process is banned beside os/exec: a route never starts a
	// process, not even a fixed-table one (#37). The parser, detect and
	// mapping packages are banned beside pipeline: the import routes
	// (#96) reach all three only through internal/importer, as the
	// deploy route reaches codegen only through internal/deploy.
	banned := []string{"os", "io/fs", "io/ioutil", "path/filepath", "embed", "os/exec", "github.com/zssvaidar/kpv/agent/internal/process", "github.com/zssvaidar/kpv/agent/internal/pipeline", "github.com/zssvaidar/kpv/agent/internal/codegen", "github.com/zssvaidar/kpv/agent/internal/parser", "github.com/zssvaidar/kpv/agent/internal/detect", "github.com/zssvaidar/kpv/agent/internal/mapping"}
	for name, file := range files {
		for _, path := range sourcetest.ImportPaths(t, file) {
			for _, forbidden := range banned {
				if path == forbidden {
					t.Errorf("%s imports %s, so a route here could reach the filesystem without going through the path guard in internal/projectfs, or start a process", name, path)
				}
			}
		}
	}
}

// The home directory is browsable without being authorized (#7), and the way
// that stays a browse allowance rather than becoming a write path is that this
// package is never handed anything that writes. It holds a projectfs.Browser,
// which only lists, and a projectfs.Roots (#63), which authorizes, revokes and
// lists roots and hands back strings. It never names the Guard or a Path,
// which are the types that read and write files. This lists every projectfs
// name the package's source uses and fails on any outside those two sets, so
// a route that grows a write, or a handle to one, has to change this list in
// plain sight first.
func TestThisPackageUsesOnlyTheReadOnlyAndAuthorizationPartsOfProjectfs(t *testing.T) {
	t.Parallel()
	fileSet, files := parsePackage(t)

	readOnly := map[string]bool{
		"projectfs.Browser": true, "projectfs.Listing": true, "projectfs.MaxListing": true,
		"projectfs.KindOf": true, "projectfs.KindForbidden": true, "projectfs.KindNotFound": true,
		"projectfs.KindUnreadable": true, "projectfs.KindNotDirectory": true, "projectfs.KindInvalid": true,
	}
	// Authorizing, revoking and listing roots (#63), and the kinds and the
	// one detail their refusals carry. None of them reads or writes a file
	// under a root: Roots hands back RootStatus values and strings.
	authorization := map[string]bool{
		"projectfs.Roots": true, "projectfs.RootStatus": true, "projectfs.OverlappedRoot": true,
		"projectfs.KindTooBroad": true, "projectfs.KindOverlaps": true,
	}
	// Written out so the diff shows they are still refused, by name.
	writes := []string{
		"projectfs.Guard", "projectfs.Path", "projectfs.New", "projectfs.NewBrowser", "projectfs.OpenRoots",
		"projectfs.OpenPrivateFile", "projectfs.PrivateFile", "projectfs.OpenPrivateTree", "projectfs.PrivateTree",
	}
	used := map[string]bool{}
	for name, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := selector.X.(*ast.Ident); !ok || pkg.Name != "projectfs" {
				return true
			}
			written := source(t, fileSet, selector)
			used[written] = true
			if !readOnly[written] && !authorization[written] {
				t.Errorf("%s uses %s, which is neither the read-only browsing surface nor the root authorization one; this package must not be able to write a file", name, written)
			}
			return true
		})
	}
	for _, write := range writes {
		if readOnly[write] || authorization[write] || used[write] {
			t.Errorf("%s is allowed or used here, and it reaches files", write)
		}
	}
	// Non-vacuity: both endpoints do use projectfs, so finding no use at all
	// means this is looking at the wrong thing.
	if !used["projectfs.Browser"] || !used["projectfs.KindOf"] || !used["projectfs.Roots"] {
		t.Fatalf("found only %v from projectfs; this test is not seeing the browsing and root endpoints", used)
	}
}

// The token comparison has to be the constant-time one. This looks at how
// `matches` is written, because a == would satisfy every other test here.
func TestTheTokenComparisonIsTheConstantTimeOne(t *testing.T) {
	t.Parallel()
	fileSet, files := parsePackage(t)

	var matches *ast.FuncDecl
	for _, file := range files {
		for _, decl := range file.Decls {
			function, ok := decl.(*ast.FuncDecl)
			if ok && function.Name.Name == "matches" && function.Recv != nil {
				matches = function
			}
		}
	}
	if matches == nil {
		t.Fatal("Token.matches no longer exists under that name, so this test is not checking the comparison any more")
	}

	constantTime := false
	ast.Inspect(matches.Body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		if source(t, fileSet, call.Fun) == "subtle.ConstantTimeCompare" {
			constantTime = true
		}
		return true
	})
	if !constantTime {
		t.Error("Token.matches does not call subtle.ConstantTimeCompare")
	}

	// Nothing derived from what the client presented may be compared with an
	// operator: that is the leak the constant-time compare exists to close,
	// and a length check in front of it leaks the length just as surely.
	ast.Inspect(matches.Body, func(node ast.Node) bool {
		comparison, ok := node.(*ast.BinaryExpr)
		if !ok {
			return true
		}
		switch comparison.Op {
		case token.EQL, token.NEQ, token.LSS, token.GTR, token.LEQ, token.GEQ:
		default:
			return true
		}
		written := source(t, fileSet, comparison)
		if strings.Contains(written, "subtle.ConstantTimeCompare") {
			// Reading the constant-time compare's own result is the point of
			// it, not a leak: the comparison already happened in constant
			// time and this is the 1 it reports.
			return true
		}
		for _, derived := range []string{"presented", "digest", "len("} {
			if strings.Contains(written, derived) {
				t.Errorf("Token.matches compares %q, which leaks something about the presented value", written)
			}
		}
		return true
	})

	// And no sloppy equality anywhere near the token, in any file.
	for name, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch source(t, fileSet, call.Fun) {
			case "bytes.Equal", "strings.Compare", "subtle.ConstantTimeEq":
				t.Errorf("%s calls %s; the token comparison is subtle.ConstantTimeCompare", name, source(t, fileSet, call.Fun))
			}
			return true
		})
	}
}

// The checks cannot be forgotten because there is one mux, it is built in one
// function, and that function wraps it in the guard before returning it. This
// asserts the shape that makes that true: nothing else creates a mux, and
// nothing else registers a pattern on one.
func TestOnlyNewHandlerBuildsAMuxAndItWrapsIt(t *testing.T) {
	t.Parallel()
	fileSet, files := parsePackage(t)

	type site struct {
		file, enclosing, written string
	}
	var muxes, registrations []site
	var newHandler *ast.FuncDecl

	for name, file := range files {
		functions := map[*ast.FuncDecl]bool{}
		for _, decl := range file.Decls {
			if function, ok := decl.(*ast.FuncDecl); ok {
				functions[function] = true
				if function.Name.Name == "newHandler" {
					newHandler = function
				}
			}
		}
		enclosing := func(pos token.Pos) string {
			for function := range functions {
				if pos >= function.Pos() && pos <= function.End() {
					return function.Name.Name
				}
			}
			return "no function"
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			written := source(t, fileSet, call.Fun)
			switch {
			case written == "http.NewServeMux":
				muxes = append(muxes, site{name, enclosing(call.Pos()), written})
			case strings.HasSuffix(written, ".Handle"), strings.HasSuffix(written, ".HandleFunc"):
				registrations = append(registrations, site{name, enclosing(call.Pos()), written})
			}
			return true
		})
	}

	if len(muxes) != 1 {
		t.Fatalf("http.NewServeMux is called %d times, want exactly once: %+v", len(muxes), muxes)
	}
	if muxes[0].enclosing != "newHandler" {
		t.Errorf("the mux is created in %s, not in newHandler", muxes[0].enclosing)
	}
	for _, registration := range registrations {
		if registration.enclosing != "newHandler" {
			t.Errorf("%s registers a route with %s in %s; routes belong in the table newHandler builds the mux from, or they can miss the checks", registration.file, registration.written, registration.enclosing)
		}
	}

	if newHandler == nil {
		t.Fatal("newHandler no longer exists, so nothing here is checking how the handler is built")
	}
	for _, problem := range newHandlerReturnProblems(t, fileSet, newHandler) {
		t.Error(problem)
	}
}

// wrappedMux is the one expression newHandler may return, compared as
// written: the mux it built, wrapped in the guard and nothing else. A
// substring check would pass sideDoor(g.wrap(mux)), which serves a path of
// its own ahead of the guard (#4's QA, #46).
const wrappedMux = "g.wrap(mux)"

// newHandlerReturnProblems is every way newHandler's return differs from
// exactly one return of wrappedMux.
func newHandlerReturnProblems(t *testing.T, fileSet *token.FileSet, newHandler *ast.FuncDecl) []string {
	t.Helper()
	var problems []string
	returned := 0
	ast.Inspect(newHandler.Body, func(node ast.Node) bool {
		statement, ok := node.(*ast.ReturnStmt)
		if !ok {
			return true
		}
		returned++
		written := ""
		if len(statement.Results) == 1 {
			written = source(t, fileSet, statement.Results[0])
		}
		if written != wrappedMux {
			problems = append(problems, fmt.Sprintf("newHandler returns %q, which is not exactly %s", written, wrappedMux))
		}
		return true
	})
	if returned != 1 {
		problems = append(problems, fmt.Sprintf("newHandler has %d return statements, want one, so there is one thing it can hand back", returned))
	}
	return problems
}

// The return check against planted newHandlers: the escape #4's QA found,
// returning sideDoor(g.wrap(mux)), fails it, as do the mux itself and a
// second return; the real shape passes.
func TestTheReturnCheckRefusesAPlantedSideDoor(t *testing.T) {
	t.Parallel()
	for body, wantProblems := range map[string]bool{
		"mux := http.NewServeMux()\nreturn g.wrap(mux)":                                false,
		"mux := http.NewServeMux()\nreturn sideDoor(g.wrap(mux))":                      true,
		"mux := http.NewServeMux()\nreturn mux":                                        true,
		"mux := http.NewServeMux()\nreturn g.wrap(other)":                              true,
		"mux := http.NewServeMux()\nif x {\nreturn g.wrap(mux)\n}\nreturn g.wrap(mux)": true,
	} {
		fileSet := token.NewFileSet()
		file, err := parser.ParseFile(fileSet, "planted.go", "package httpapi\nfunc newHandler(g *guard, routes []route) http.Handler {\n"+body+"\n}\n", 0)
		if err != nil {
			t.Fatalf("parse the planted newHandler: %v", err)
		}
		problems := newHandlerReturnProblems(t, fileSet, file.Decls[0].(*ast.FuncDecl))
		if (len(problems) != 0) != wantProblems {
			t.Errorf("a newHandler of %q gave problems %v", body, problems)
		}
	}
}

// What the server serves. The test above makes it impossible to register a
// route outside the guard; this one makes it impossible to serve a handler
// that is not the guarded one, which is the other half of "the checks cannot
// be forgotten". Without it, replacing the Handler field with a hand-rolled
// router that never calls .Handle would serve an unguarded path with the whole
// suite still green.
func TestTheServedHandlerIsExactlyTheGuardedOne(t *testing.T) {
	t.Parallel()
	fileSet, files := parsePackage(t)

	// The one expression allowed to be the served handler. It is compared as
	// written, so anything wrapping it, replacing it, or adding to it fails.
	const guardedHandler = "newHandler(g, apiRoutes())"

	var servers, assignments []string
	for name, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.CompositeLit:
				if typed.Type == nil {
					// An element of a slice or map literal, which spells its
					// type once on the outside: nothing to print here.
					return true
				}
				if source(t, fileSet, typed.Type) != "http.Server" {
					return true
				}
				servers = append(servers, name)
				for _, element := range typed.Elts {
					field, ok := element.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					if key, ok := field.Key.(*ast.Ident); !ok || key.Name != "Handler" {
						continue
					}
					written := source(t, fileSet, field.Value)
					assignments = append(assignments, written)
					if written != guardedHandler {
						t.Errorf("%s serves %q as the handler, want exactly %q; anything else can bypass the guard", name, written, guardedHandler)
					}
				}
			case *ast.AssignStmt:
				// An assignment to a Handler field after the fact would
				// replace the guarded handler just as effectively.
				for _, target := range typed.Lhs {
					if written := source(t, fileSet, target); strings.HasSuffix(written, ".Handler") {
						t.Errorf("%s assigns to %s after construction; the served handler is set once, in New", name, written)
					}
				}
			}
			return true
		})
	}

	if len(servers) != 1 {
		t.Fatalf("there are %d http.Server literals in this package, want exactly one: %v", len(servers), servers)
	}
	if len(assignments) != 1 {
		t.Fatalf("the http.Server literal sets Handler %d times, want once: %v", len(assignments), assignments)
	}
	// A nil Handler is the worst case of all: net/http falls back to
	// http.DefaultServeMux, which anything in the process can register on.
	if assignments[0] == "nil" {
		t.Fatal("the server serves a nil handler, which means http.DefaultServeMux")
	}
}

// The generated Connection and ConnectionUpdate hold the credentials as
// strings, so no handler decodes into them: connection bodies are read token
// by token into a connections.Draft, credentials as secrets.Secret (#24). And
// the store's in-process read with credentials, Get, is for #68 and #25,
// never a handler.
//
// #32's refinement, stated: a field *named* Connection on a deploy shape
// (deploy.Problem's, and the generated DeployProblem's it fills) holds a
// connection's name, never its credentials, so a selector's field name is
// not the generated type. What stays refused is the type itself: a bare
// Connection/ConnectionUpdate, or connections.Connection selecting it.
func TestNoHandlerHoldsACredentialAsAString(t *testing.T) {
	t.Parallel()
	fileSet, files := parsePackage(t)
	sawDraft := false
	for name, file := range files {
		if strings.HasSuffix(name, "_gen.go") {
			continue
		}
		selectors := map[*ast.Ident]bool{}
		ast.Inspect(file, func(node ast.Node) bool {
			switch typed := node.(type) {
			case *ast.SelectorExpr:
				selectors[typed.Sel] = true
				if (typed.Sel.Name == "Connection" || typed.Sel.Name == "ConnectionUpdate") &&
					isIdentNamed(typed.X, "connections") {
					t.Errorf("%s uses the generated %s, which holds credentials as strings", name, typed.Sel.Name)
				}
				written := source(t, fileSet, typed)
				if typed.Sel.Name == "Get" && strings.Contains(written, "connections") {
					t.Errorf("%s calls %s, the in-process read with credentials", name, written)
				}
				if written == "connections.Draft" {
					sawDraft = true
				}
			case *ast.Ident:
				if (typed.Name == "Connection" || typed.Name == "ConnectionUpdate") && !selectors[typed] {
					t.Errorf("%s uses the generated %s, which holds credentials as strings", name, typed.Name)
				}
			}
			return true
		})
	}
	if !sawDraft {
		t.Fatal("no file builds a connections.Draft, so this test is looking at the wrong thing")
	}
}

// isIdentNamed reports whether expression is the bare identifier name.
func isIdentNamed(expression ast.Expr, name string) bool {
	ident, ok := expression.(*ast.Ident)
	return ok && ident.Name == name
}
