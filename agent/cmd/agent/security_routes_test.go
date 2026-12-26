//go:build unix

// Which routes the security suite attacks, and what each one takes. The
// routes are discovered from what newHandler in internal/httpapi/routes.go
// registers, never listed here; routeTable says what each takes, and
// TestSecurityTableHasARowForEveryRegisteredRoute fails when the two
// disagree in either direction. A new route is one row.

package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// httpapiDir is the package whose routes.go registers the routes.
const httpapiDir = "../../internal/httpapi"

// registeredRoute is one pattern newHandler registers.
type registeredRoute struct {
	pattern, method, path string
}

// discoverRoutes reads routes.go and resolves what newHandler registers: each
// mux.Handle or HandleFunc in it, whose pattern is a string or a constant of
// the package, and, for the loop over the routes it is handed, each row of
// apiRoutes(), which is what the server hands it
// (TestTheServedHandlerIsExactlyTheGuardedOne in httpapi holds that). The
// package's other files are read only for their constant declarations, which
// is where the pattern constants are.
func discoverRoutes(t *testing.T) []registeredRoute {
	t.Helper()
	routes, problems := discoverRoutesIn(httpapiDir)
	for _, problem := range problems {
		t.Error(problem)
	}
	return routes
}

// discoverRoutesIn is discoverRoutes over any directory, answering what it
// could not resolve as problems rather than failing, so a planted package
// can be checked too.
func discoverRoutesIn(dir string) ([]registeredRoute, []string) {
	var problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	set := token.NewFileSet()
	constants := map[string]string{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, []string{fmt.Sprintf("read %s: %v", dir, err)}
	}
	var routesFile *ast.File
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(set, filepath.Join(dir, name), nil, 0)
		if err != nil {
			return nil, []string{fmt.Sprintf("parse %s: %v", name, err)}
		}
		if name == "routes.go" {
			routesFile = file
		}
		for _, decl := range file.Decls {
			general, ok := decl.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, spec := range general.Specs {
				value := spec.(*ast.ValueSpec)
				for i, ident := range value.Names {
					if i < len(value.Values) {
						if literal, ok := value.Values[i].(*ast.BasicLit); ok && literal.Kind == token.STRING {
							text, _ := strconv.Unquote(literal.Value)
							constants[ident.Name] = text
						}
					}
				}
			}
		}
	}
	if routesFile == nil {
		return nil, []string{"internal/httpapi has no routes.go, so the suite cannot find what is registered"}
	}
	resolve := func(expression ast.Expr) (string, bool) {
		switch e := expression.(type) {
		case *ast.BasicLit:
			text, err := strconv.Unquote(e.Value)
			return text, err == nil && e.Kind == token.STRING
		case *ast.Ident:
			text, ok := constants[e.Name]
			return text, ok
		}
		return "", false
	}

	functions := map[string]*ast.FuncDecl{}
	for _, decl := range routesFile.Decls {
		if function, ok := decl.(*ast.FuncDecl); ok && function.Recv == nil {
			functions[function.Name.Name] = function
		}
	}
	newHandler, apiRoutes := functions["newHandler"], functions["apiRoutes"]
	if newHandler == nil || apiRoutes == nil {
		return nil, []string{"routes.go has no newHandler or no apiRoutes, so the suite cannot find what is registered"}
	}

	var patterns []string
	newHandlerPatterns, handlerProblems := readNewHandler(newHandler, resolve)
	patterns = append(patterns, newHandlerPatterns...)
	problems = append(problems, handlerProblems...)
	tablePatterns, tableProblems := readAPIRoutes(apiRoutes, resolve)
	patterns = append(patterns, tablePatterns...)
	problems = append(problems, tableProblems...)

	var out []registeredRoute
	seen := map[string]bool{}
	for _, pattern := range patterns {
		method, path, found := strings.Cut(pattern, " ")
		if !found || method == "" || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "{} ") {
			fail("the pattern %q is not a method and a literal path, which the suite does not know how to attack", pattern)
			continue
		}
		if seen[pattern] {
			fail("the pattern %q is registered twice", pattern)
		}
		seen[pattern] = true
		out = append(out, registeredRoute{pattern, method, path})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].pattern < out[j].pattern })
	return out, problems
}

// readNewHandler reads newHandler statement by statement, and accepts only
// the shapes it can resolve: the one mux := http.NewServeMux(), one loop
// "for _, r := range routes { mux.Handle(r.pattern, r.handler) }" over the
// table it is handed, mux.Handle or mux.HandleFunc calls whose pattern is a
// string or a constant and whose handler does not name the mux or the
// table, and the return of g.wrap(mux). Any other statement, or the mux
// named anywhere else, is a problem, so a route registered some other way
// (h := mux.Handle; h(...), a helper handed the mux) fails the suite rather
// than going unattacked.
func readNewHandler(newHandler *ast.FuncDecl, resolve func(ast.Expr) (string, bool)) ([]string, []string) {
	var patterns, problems []string
	fail := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	params := newHandler.Type.Params.List
	if len(params) != 2 || len(params[1].Names) != 1 {
		return nil, []string{"newHandler does not take (guard, routes), so the suite cannot read it"}
	}
	table := params[1].Names[0].Name
	isIdent := func(e ast.Expr, name string) bool {
		ident, ok := e.(*ast.Ident)
		return ok && ident.Name == name
	}
	names := func(node ast.Node, name string) bool {
		found := false
		ast.Inspect(node, func(n ast.Node) bool {
			if ident, ok := n.(*ast.Ident); ok && ident.Name == name {
				found = true
			}
			return !found
		})
		return found
	}
	// handle reads mux.Handle(a, b) or mux.HandleFunc(a, b).
	handle := func(stmt ast.Stmt) (*ast.CallExpr, bool) {
		expression, ok := stmt.(*ast.ExprStmt)
		if !ok {
			return nil, false
		}
		call, ok := expression.X.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return nil, false
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || !isIdent(selector.X, "mux") || (selector.Sel.Name != "Handle" && selector.Sel.Name != "HandleFunc") {
			return nil, false
		}
		return call, true
	}
	muxes, loops, returns := 0, 0, 0
	for i, stmt := range newHandler.Body.List {
		switch statement := stmt.(type) {
		case *ast.AssignStmt:
			call, ok := singleCall(statement)
			if ok && i == 0 && statement.Tok == token.DEFINE && isIdent(statement.Lhs[0], "mux") && len(call.Args) == 0 && isSelector(call.Fun, "http", "NewServeMux") {
				muxes++
				continue
			}
		case *ast.RangeStmt:
			if isIdent(statement.X, table) && isIdent(statement.Key, "_") && statement.Value != nil && len(statement.Body.List) == 1 {
				row, _ := statement.Value.(*ast.Ident)
				call, ok := handle(statement.Body.List[0])
				if row != nil && ok && isSelector(call.Args[0], row.Name, "pattern") && isSelector(call.Args[1], row.Name, "handler") {
					loops++
					continue
				}
			}
		case *ast.ExprStmt:
			if call, ok := handle(statement); ok {
				pattern, resolved := resolve(call.Args[0])
				switch {
				case !resolved:
					fail("newHandler registers a pattern the suite cannot resolve to a method and path")
				case names(call.Args[1], "mux") || names(call.Args[1], table):
					fail("newHandler hands the mux or the table to the handler for %s, which could register what the suite does not see", pattern)
				default:
					patterns = append(patterns, pattern)
				}
				continue
			}
		case *ast.ReturnStmt:
			if i == len(newHandler.Body.List)-1 && len(statement.Results) == 1 {
				if call, ok := statement.Results[0].(*ast.CallExpr); ok && isSelector(call.Fun, "g", "wrap") && len(call.Args) == 1 && isIdent(call.Args[0], "mux") {
					returns++
					continue
				}
			}
		}
		fail("newHandler's statement %d is not a registration shape the suite reads (mux := http.NewServeMux(), the loop over %s, mux.Handle with a constant pattern, return g.wrap(mux)), so a route it adds would go unattacked", i+1, table)
	}
	if muxes != 1 || loops != 1 || returns != 1 {
		fail("newHandler makes %d muxes, loops %d times over its table and returns %d times, want one of each", muxes, loops, returns)
	}
	return patterns, problems
}

// readAPIRoutes reads apiRoutes, which must be exactly one return of a
// []route literal whose rows each start with a pattern the suite resolves.
// Anything else (a row in a variable, append, a loop) is a problem.
func readAPIRoutes(apiRoutes *ast.FuncDecl, resolve func(ast.Expr) (string, bool)) ([]string, []string) {
	refuse := []string{"apiRoutes is not exactly one return of a []route literal, so a row it adds another way would go unattacked"}
	if len(apiRoutes.Body.List) != 1 {
		return nil, refuse
	}
	statement, ok := apiRoutes.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(statement.Results) != 1 {
		return nil, refuse
	}
	literal, ok := statement.Results[0].(*ast.CompositeLit)
	if !ok {
		return nil, refuse
	}
	if _, isArray := literal.Type.(*ast.ArrayType); !isArray {
		return nil, refuse
	}
	var patterns, problems []string
	for _, element := range literal.Elts {
		row, ok := element.(*ast.CompositeLit)
		if !ok || len(row.Elts) == 0 {
			problems = append(problems, "an apiRoutes row is not a route literal")
			continue
		}
		first := row.Elts[0]
		if pair, ok := first.(*ast.KeyValueExpr); ok {
			first = pair.Value
		}
		pattern, ok := resolve(first)
		if !ok {
			problems = append(problems, "an apiRoutes row has a pattern the suite cannot resolve")
			continue
		}
		patterns = append(patterns, pattern)
	}
	if len(patterns) == 0 {
		problems = append(problems, "apiRoutes has no rows the suite can read")
	}
	return patterns, problems
}

func singleCall(statement *ast.AssignStmt) (*ast.CallExpr, bool) {
	if len(statement.Lhs) != 1 || len(statement.Rhs) != 1 {
		return nil, false
	}
	call, ok := statement.Rhs[0].(*ast.CallExpr)
	return call, ok
}

func isSelector(e ast.Expr, x, name string) bool {
	selector, ok := e.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	ident, ok := selector.X.(*ast.Ident)
	return ok && ident.Name == x
}

// routeRow is what one route takes. Every corpus is applied through it:
// query and body are its inputs, cap its body cap, paths the inputs that are
// paths and strs the inputs that are strings (paths included), kinds the
// error kinds it documents, and valid a value for every input that makes a
// request the route serves against the suite's fixture.
type routeRow struct {
	query []string
	body  []string
	cap   int
	paths []string
	strs  []string
	kinds []string
	// text is the string input the body corpus writes invalid UTF-8, a lone
	// surrogate and a NUL into.
	text  string
	valid func(f *fixture) map[string]any
	// channel marks the WebSocket handshake route.
	channel bool
}

// The error kinds each schema documents.
var (
	directoryKinds    = []string{"invalid", "forbidden", "notFound", "unreadable", "notDirectory", "io"}
	rootsKinds        = []string{"invalid", "forbidden", "tooBroad", "notFound", "notDirectory", "unreadable", "overlaps", "io", "agentSettings"}
	pipelinesKinds    = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "unreadable", "rootIsPipeline", "changed", "tooLarge", "noFreeID", "io"}
	sourceKinds       = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "reserved", "generated", "link", "changed", "exists", "notRegularFile", "tooLarge", "notText", "unreadable", "io"}
	sourceFilesKinds  = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "notDirectory", "link", "changed", "unreadable", "io"}
	connectionsKinds  = []string{"invalid", "notFound", "duplicateName", "referenced", "io"}
	probeKinds        = []string{"invalid", "notFound", "prerequisites", "io"}
	generatedKinds    = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "unreadable", "unavailable", "changed", "generator", "io"}
	deployKinds       = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "unreadable", "unavailable", "prerequisites", "busy", "io"}
	downKinds         = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "unreadable", "busy", "io"}
	deployStatusKinds = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "unreadable", "io"}
	importKinds       = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "alreadyPipeline", "noCandidate", "noSupportedLanguage", "notCandidate", "tooLarge", "notText", "unavailable", "parseFailed", "io"}
	sampleKinds       = []string{"invalid", "notFound", "topicMissing", "dns", "tls", "auth", "advertisedListener", "timeout", "busy", "io"}
	replayKinds       = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "unreadable", "busy", "io"}
	messagesKinds     = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "unreadable", "changed", "exists", "tooLarge", "io"}
	workcopyKinds     = []string{"invalid", "unavailable", "notAuthorized", "rootUnavailable", "notFound", "link", "changed", "unreadable",
		"generated", "reserved", "notRegularFile", "tooLarge", "notText", "tooMany", "drift", "snapshot", "io"}
	conflictKinds = []string{"invalid", "notAuthorized", "rootUnavailable", "notFound", "reserved", "generated", "link", "changed",
		"notRegularFile", "tooLarge", "notText", "unreadable", "unavailable", "conflict", "io"}
	// The import graph and edit routes (#97) answer every import kind and
	// the write-back's and staging's own; an edit the file's conflict
	// report stops answers the conflicts schema's kind conflict.
	importGraphKinds = append(append([]string{}, importKinds...), "changed", "refused", "link", "generated", "reserved",
		"notRegularFile", "unreadable", "tooMany")
	importEditKinds = append(append([]string{}, importGraphKinds...), "conflict")
	// The apply route answers either shape: the working-copy kinds for its
	// own refusals, and the conflict gate's (#44), which runs before
	// workcopy.Apply is called: conflict when an unresolved conflict stops
	// it, and the catalog's location kinds, every one also a working-copy
	// kind, when the gate's check refuses the location first.
	workcopyApplyKinds = append(append([]string{}, workcopyKinds...), "conflict")
)

// The body caps, from the issue and each handler's comment.
const (
	rootsCap       = 4096
	createCap      = 8192
	sourceCap      = 6*(1<<20) + 16384
	saveCap        = 6*(1<<20) + 16384
	connectionsCap = 262144
	probeCap       = 8192
	generatedCap   = 262144
	deployCap      = 8192
	sampleCap      = 8192
	importCap      = 8192
	importEditCap  = 65536
	// The replay body carries the messages themselves: at most 100 of at
	// most 128 KiB each, plus 65536 bytes for the location and JSON's
	// punctuation (maxReplayRequestBytes in internal/httpapi/replay.go).
	replayCap    = 100*(128<<10) + 65536
	workcopyCap  = 8192
	conflictsCap = 262144
	// The saved message set bodies carry a whole-file set
	// (maxMessagesRequestBytes in internal/httpapi/messages.go).
	messagesCap = 6*(1<<20) + 16384
)

// A revision and a snapshot id of the shapes the working-copy routes take,
// naming nothing staged.
const (
	noRevision = "00000000000000000000000000000000"
	noSnapshot = "20260101T000000Z-00000000"
)

// workcopyRow is a working-copy route whose body is root, directory and one
// pattern-checked field.
func workcopyRow(field, value string) routeRow {
	return routeRow{
		body: []string{"root", "directory", field}, cap: workcopyCap, paths: []string{"root", "directory"},
		strs: []string{"root", "directory", field}, kinds: workcopyKinds, text: field,
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, field: value}
		},
	}
}

// applyRow is the apply route, which is workcopyRow's shape with the conflict
// gate's kind added (#44).
func applyRow() routeRow {
	row := workcopyRow("revision", noRevision)
	row.kinds = workcopyApplyKinds
	return row
}

func noInputs(*fixture) map[string]any { return map[string]any{} }

// routeTable is every route the suite attacks, keyed by its pattern. The
// connection routes take no path: a PEM field is text
// (schema/connection.schema.json).
var routeTable = map[string]routeRow{
	"GET /api/health":            {valid: noInputs},
	"GET /api/version":           {valid: noInputs},
	"GET /api/channel":           {valid: noInputs, channel: true},
	"GET /api/roots":             {valid: noInputs},
	"GET /api/pipelines":         {valid: noInputs},
	"GET /api/connections":       {valid: noInputs},
	"GET /api/connections/names": {valid: noInputs},
	"GET /api/directories": {
		query: []string{"path"}, paths: []string{"path"}, strs: []string{"path"}, kinds: directoryKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"path": f.root} },
	},
	"POST /api/roots": {
		body: []string{"path"}, cap: rootsCap, paths: []string{"path"}, strs: []string{"path"}, kinds: rootsKinds, text: "path",
		valid: func(f *fixture) map[string]any { return map[string]any{"path": f.root} },
	},
	"DELETE /api/roots": {
		body: []string{"path"}, cap: rootsCap, paths: []string{"path"}, strs: []string{"path"}, kinds: rootsKinds, text: "path",
		// Not a stored root, so the valid request revokes nothing.
		valid: func(f *fixture) map[string]any { return map[string]any{"path": f.notARoot} },
	},
	"GET /api/pipelines/open": {
		query: []string{"root", "directory"}, paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: pipelinesKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	"POST /api/pipelines": {
		body: []string{"root", "name", "language", "sourceTopic", "destinationTopic", "networkMode"}, cap: createCap,
		paths: []string{"root", "name"}, strs: []string{"root", "name", "sourceTopic", "destinationTopic"}, kinds: pipelinesKinds, text: "name",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "name": "Attack target", "language": "go", "sourceTopic": "in.v1", "destinationTopic": "out.v1", "networkMode": "docker"}
		},
	},
	// A save (#78) names a hash the fixture's pipeline.yaml does not have, so
	// the valid request answers changed and writes nothing.
	"PUT /api/pipelines": {
		body: []string{"root", "directory", "pipeline", "expectedSha256"}, cap: saveCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory", "expectedSha256"},
		// expectedSha256 is the string the body corpus writes its encodings
		// into: a hash with any of them in it fails its pattern and is
		// invalid, where a directory name with a lone surrogate in it is a
		// well-formed request for a directory that is not there (#106 is the
		// create name's version of that).
		kinds: pipelinesKinds, text: "expectedSha256",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, "pipeline": attackPipeline(),
				"expectedSha256": "0000000000000000000000000000000000000000000000000000000000000000"}
		},
	},
	"GET /api/pipelines/source": {
		query: []string{"root", "directory", "path"}, paths: []string{"root", "directory", "path"}, strs: []string{"root", "directory", "path"}, kinds: sourceKinds,
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, "path": f.sourcePath}
		},
	},
	"GET /api/pipelines/files": {
		query: []string{"root", "directory", "path"}, paths: []string{"root", "directory", "path"}, strs: []string{"root", "directory", "path"}, kinds: sourceFilesKinds,
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, "path": "src"}
		},
	},
	// The generated-files preview and resolve (#70). The fixture's pipeline
	// is Python, the wired language, so a valid preview answers it and a
	// valid resolve (its pipelineSha256 naming nothing) answers changed.
	"GET /api/pipelines/generated/preview": {
		query: []string{"root", "directory"}, paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: generatedKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	"POST /api/pipelines/generated/resolve": {
		body: []string{"root", "directory", "pipelineSha256", "choices"}, cap: generatedCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory", "pipelineSha256"},
		kinds: generatedKinds, text: "pipelineSha256",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory,
				"pipelineSha256": "0000000000000000000000000000000000000000000000000000000000000000",
				"choices":        []any{}}
		},
	},
	// The deploy endpoint (#32). Its valid request passes the fixture
	// pipeline's prerequisites against the suite's stand-in docker, then
	// stops at the environment step: the fixture pipeline's blocks name
	// no connection and its .env holds no bootstrap variable, so the
	// answer is a 200 report and nothing is generated or written.
	"POST /api/pipelines/deploy": {
		body: []string{"root", "directory"}, cap: deployCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: deployKinds, text: "directory",
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	// The stop (#33). Its valid request stops the fixture pipeline, which
	// was never deployed: a 200 report whose down step is ok, and no
	// docker is started.
	"POST /api/pipelines/down": {
		body: []string{"root", "directory"}, cap: deployCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: downKinds, text: "directory",
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	// The recreate (#33). Its valid request stops at the environment
	// step as the deploy's does, before its down.
	"POST /api/pipelines/recreate": {
		body: []string{"root", "directory"}, cap: deployCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: deployKinds, text: "directory",
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	// The deploy status query and cancel (#32, slice 2). The valid
	// status answers running:false for the fixture pipeline; the valid
	// cancel answers notFound, nothing running.
	"GET /api/pipelines/deploy": {
		query: []string{"root", "directory"}, paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: deployStatusKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	// The container log snapshot query (#34, slice 1). The valid query
	// answers following:false for the fixture pipeline, which has no
	// follower until a deploy succeeds; failures are the same location
	// kinds the status query answers.
	"GET /api/pipelines/logs": {
		query: []string{"root", "directory"}, paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: deployStatusKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	"POST /api/pipelines/deploy/cancel": {
		body: []string{"root", "directory"}, cap: deployCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: deployStatusKinds, text: "directory",
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	// The replay endpoint (#29, slice 1). The valid request replays one
	// message through the fixture pipeline, which has no processing
	// steps: it answers a 200 result that produces nothing anywhere.
	"POST /api/pipelines/replay": {
		body: []string{"root", "directory", "messages", "setName"}, cap: replayCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: replayKinds, text: "directory",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, "messages": []any{map[string]any{
				"key": nil, "value": "{}", "headers": []any{},
				"timestamp": "2026-12-17T00:00:00.000Z", "partition": 0, "offset": 0,
			}}}
		},
	},
	// The import endpoints (#96, slice B). Their valid requests run
	// against the fixture's first root itself, which holds no
	// pipeline.yaml: the list answers it, a detection over it finds the
	// fixture pipeline's Go file but no candidate (it imports no Kafka
	// client), and an import naming a path there stops at that
	// detection — noCandidate, nothing parsed, nothing written.
	"GET /api/imports": {valid: noInputs},
	"GET /api/imports/detect": {
		query: []string{"root", "directory"}, paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: importKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root} },
	},
	"POST /api/imports": {
		body: []string{"root", "directory", "entryPoint"}, cap: importCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory", "entryPoint"}, kinds: importKinds, text: "entryPoint",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "entryPoint": "src/main.go"}
		},
	},
	// The import graph and edit routes (#97) take the same location and
	// entry point, so their valid requests stop at the same detection:
	// noCandidate, nothing parsed, nothing staged, nothing written.
	"POST /api/imports/graph": {
		body: []string{"root", "directory", "entryPoint"}, cap: importCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory", "entryPoint"}, kinds: importGraphKinds, text: "entryPoint",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "entryPoint": "src/main.go"}
		},
	},
	"POST /api/imports/edit": {
		body: []string{"root", "directory", "entryPoint", "sha256", "action", "blockId", "type", "settings"}, cap: importEditCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory", "entryPoint", "sha256", "action", "blockId"},
		kinds: importEditKinds, text: "entryPoint",
		valid: func(f *fixture) map[string]any {
			return map[string]any{
				"root": f.root, "entryPoint": "src/main.go", "sha256": strings.Repeat("0", 64),
				"action": "delete", "blockId": "kafkaDestination-1",
			}
		},
	},
	// The conflict query (#44, slice 1). The fixture pipeline is Python, a
	// wired language, so a valid query over it derives nothing (no path
	// named, nothing tracked yet) and answers an empty report. The check
	// still opens the pipeline through the catalog first, so a root outside
	// the roots is the same notAuthorized as on every other pipeline route
	// and no answer echoes a location the catalog refuses.
	"GET /api/pipelines/conflicts": {
		query: []string{"root", "directory", "path"}, paths: []string{"root", "directory", "path"},
		strs: []string{"root", "directory", "path"}, kinds: conflictKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	// The conflict resolve (#44, slice 1). The suite has no per-row setup,
	// so nothing is ever tracked for the fixture pipeline: a valid resolve
	// is well formed and names a stage no standing report holds a conflict
	// for, which is notFound (404, "there is no such pipeline, source file
	// or conflict"), not invalid, with nothing resolved and nothing
	// written. So the valid body padded to the cap answers notFound and
	// never the text/plain baseline's invalid.
	"POST /api/pipelines/conflicts/resolve": {
		body: []string{"root", "directory", "resolutions"}, cap: conflictsCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: conflictKinds, text: "directory",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory,
				"resolutions": []any{map[string]any{"path": f.sourcePath, "blockId": "kafkaSource-1", "choice": "keepGraph"}}}
		},
	},
	"PUT /api/pipelines/source": {
		body: []string{"root", "directory", "path", "text", "expectedAbsent", "expectedSha256"}, cap: sourceCap,
		paths: []string{"root", "directory", "path"}, strs: []string{"root", "directory", "path", "text"}, kinds: sourceKinds, text: "path",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, "path": "src/attack.go", "text": "package main\n", "expectedAbsent": true}
		},
	},
	// The saved message set routes (#28). The valid save creates the
	// fixture pipeline's kpv-messages.json, or once it exists answers
	// exists; the valid delete names a hash no file has and a set no file
	// holds, so it deletes nothing (notFound, or changed once a save made
	// the file).
	"GET /api/pipelines/messages": {
		query: []string{"root", "directory"}, paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: messagesKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	"GET /api/pipelines/messages/set": {
		query: []string{"root", "directory", "name"}, paths: []string{"root", "directory"}, strs: []string{"root", "directory", "name"},
		kinds: messagesKinds, text: "name",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, "name": "attack"}
		},
	},
	"PUT /api/pipelines/messages/set": {
		body: []string{"root", "directory", "name", "messages", "expectedAbsent", "expectedSha256"}, cap: messagesCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory", "name"}, kinds: messagesKinds, text: "name",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, "name": "attack", "messages": []any{}, "expectedAbsent": true}
		},
	},
	"DELETE /api/pipelines/messages/set": {
		body: []string{"root", "directory", "name", "expectedSha256"}, cap: messagesCap,
		paths: []string{"root", "directory"}, strs: []string{"root", "directory", "name"}, kinds: messagesKinds, text: "name",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"root": f.root, "directory": f.directory, "name": "no-such-set",
				"expectedSha256": "0000000000000000000000000000000000000000000000000000000000000000"}
		},
	},
	"POST /api/connections": {
		body: connectionFields, cap: connectionsCap, strs: []string{"name", "bootstrapServers", "saslUsername"}, kinds: connectionsKinds, text: "name",
		valid: func(*fixture) map[string]any {
			return map[string]any{"name": "attack", "bootstrapServers": []any{"localhost:9092"}, "securityProtocol": "SASL_PLAINTEXT",
				"saslMechanism": "PLAIN", "saslUsername": "user", "saslPassword": "attack-password"}
		},
	},
	"PUT /api/connections": {
		body: append([]string{"current", "remove", "confirm"}, connectionFields...), cap: connectionsCap,
		strs: []string{"current", "name", "bootstrapServers", "saslUsername"}, kinds: connectionsKinds, text: "current",
		valid: func(f *fixture) map[string]any {
			return map[string]any{"current": f.spare, "name": f.spare, "bootstrapServers": []any{"localhost:9092"}, "securityProtocol": "SASL_PLAINTEXT",
				"saslMechanism": "PLAIN", "saslUsername": "user", "saslPassword": "attack-password"}
		},
	},
	"DELETE /api/connections": {
		body: []string{"name", "confirm"}, cap: connectionsCap, strs: []string{"name"}, kinds: connectionsKinds, text: "name",
		// No such connection, so the valid request deletes nothing.
		valid: func(*fixture) map[string]any { return map[string]any{"name": "no-such-connection"} },
	},
	"POST /api/connections/sample": {
		body: []string{"name", "topic", "count"}, cap: sampleCap, strs: []string{"name", "topic"}, kinds: sampleKinds, text: "name",
		// No such connection, so the valid request samples nothing and
		// dials nothing (#26).
		valid: func(*fixture) map[string]any { return map[string]any{"name": "no-such-connection", "topic": "events"} },
	},
	// The connectivity probe (#25). The suite's PATH holds recording
	// stand-ins, not a Docker daemon, so the valid request names a
	// connection that is not stored: the route answers its fixed notFound
	// and never reaches the engine, exactly as DELETE above deletes
	// nothing. What the engine does with a runnable daemon is
	// internal/probe's tests.
	"POST /api/connections/probe": {
		body: []string{"name", "topic"}, cap: probeCap, strs: []string{"name", "topic"}, kinds: probeKinds, text: "name",
		valid: func(*fixture) map[string]any {
			return map[string]any{"name": "no-such-connection", "topic": "in.v1"}
		},
	},
	// The working-copy routes (#43). No route stages, so against the fixture
	// they review nothing and find no revision or snapshot to act on.
	"GET /api/workcopies": {valid: noInputs},
	"GET /api/workcopies/review": {
		query: []string{"root", "directory"}, paths: []string{"root", "directory"}, strs: []string{"root", "directory"}, kinds: workcopyKinds,
		valid: func(f *fixture) map[string]any { return map[string]any{"root": f.root, "directory": f.directory} },
	},
	"POST /api/workcopies/apply":      applyRow(),
	"POST /api/workcopies/restore":    workcopyRow("snapshot", noSnapshot),
	"POST /api/workcopies/discard":    workcopyRow("revision", noRevision),
	"DELETE /api/workcopies/snapshot": workcopyRow("snapshot", noSnapshot),
}

// attackPipeline is a pipeline the pipeline schema accepts, so a save of it
// gets past the validation that happens before anything on disk is touched
// and is answered by the hash check instead.
func attackPipeline() map[string]any {
	return map[string]any{
		"id": "attack-target", "language": "go",
		"source":               map[string]any{"id": "source", "type": "kafkaSource", "topic": "in.v1"},
		"destination":          map[string]any{"id": "destination", "type": "kafkaDestination", "topic": "out.v1"},
		"runtimeConfiguration": map[string]any{"networkMode": "docker"},
	}
}

var connectionFields = []string{"name", "bootstrapServers", "securityProtocol", "saslMechanism", "saslUsername", "saslPassword",
	"tlsCaCertificate", "tlsClientCertificate", "tlsClientKey"}

// attackRoute is a registered route with its row.
type attackRoute struct {
	registeredRoute
	row routeRow
}

// takesBody reports whether the route reads a JSON body.
func (r attackRoute) takesBody() bool { return r.row.cap > 0 }

// changesState is every route that is not a GET or HEAD.
func (r attackRoute) changesState() bool { return r.method != "GET" && r.method != "HEAD" }

// build turns input values into a request: the row's query inputs into the
// query, its body inputs into a JSON object. A value for an input the row
// does not list is an error in the suite.
func (r attackRoute) build(t *testing.T, values map[string]any) (target string, body []byte) {
	t.Helper()
	query := url.Values{}
	object := map[string]any{}
	for name, value := range values {
		switch {
		case contains(r.row.query, name):
			text, ok := value.(string)
			if !ok {
				t.Fatalf("%s: query input %s is not a string", r.pattern, name)
			}
			query.Set(name, text)
		case contains(r.row.body, name):
			object[name] = value
		default:
			t.Fatalf("%s: the table lists no input %s", r.pattern, name)
		}
	}
	target = r.path
	if len(query) != 0 {
		target += "?" + query.Encode()
	}
	if r.takesBody() {
		var err error
		body, err = json.Marshal(object)
		if err != nil {
			t.Fatalf("%s: marshal the body: %v", r.pattern, err)
		}
	}
	return target, body
}

// with is the route's valid values with one input set to value. A list input
// (bootstrapServers) gets value as its one element.
func (r attackRoute) with(f *fixture, name string, value string) map[string]any {
	values := r.row.valid(f)
	if _, isList := values[name].([]any); isList {
		values[name] = []any{value}
	} else {
		values[name] = value
	}
	return values
}

func contains(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}

// attackRoutes is every registered route with its row; a route without one,
// or a row for nothing registered, fails t naming it.
func attackRoutes(t *testing.T) []attackRoute {
	t.Helper()
	registered := discoverRoutes(t)
	var out []attackRoute
	seen := map[string]bool{}
	for _, route := range registered {
		seen[route.pattern] = true
		row, ok := routeTable[route.pattern]
		if !ok {
			t.Errorf("%s is registered by newHandler and has no row in routeTable (security_routes_test.go), so no attack reaches it; add one", route.pattern)
			continue
		}
		for _, name := range append(append([]string(nil), row.paths...), row.strs...) {
			if !contains(row.query, name) && !contains(row.body, name) {
				t.Errorf("%s: the row names %s as a path or string input that is neither a query nor a body input", route.pattern, name)
			}
		}
		if (row.cap > 0) != (len(row.body) > 0) {
			t.Errorf("%s: the row has body inputs without a cap, or a cap without body inputs", route.pattern)
		}
		if row.cap > 0 && !contains(row.strs, row.text) {
			t.Errorf("%s: the row takes a body and names no string input for the body corpus's encodings", route.pattern)
		}
		out = append(out, attackRoute{route, row})
	}
	for pattern := range routeTable {
		if !seen[pattern] {
			t.Errorf("routeTable has a row for %s, which newHandler no longer registers; remove it", pattern)
		}
	}
	return out
}

func TestSecurityTableHasARowForEveryRegisteredRoute(t *testing.T) {
	t.Parallel()
	routes := attackRoutes(t)
	// The 23 routes newHandler registered when the suite was written: #46's
	// 17 and #43's six. More is a new route, which needs only its row; fewer
	// is the discovery breaking, which this catches.
	if len(routes) < 23 {
		t.Errorf("discovered %d routes, fewer than the 23 registered when the suite was written: %v", len(routes), routes)
	}
}

// The discovery is what makes a new route attacked, so it is checked against
// planted packages: a constant, a literal and a table row each come back, a
// route added by a new Handle call is found without anything else changing,
// and a pattern it cannot resolve is a problem rather than a route quietly
// left out.
func TestSecurityRouteDiscoveryResolvesEveryRegistrationShape(t *testing.T) {
	t.Parallel()
	plant := func(t *testing.T, routes string) ([]string, []string) {
		t.Helper()
		dir := t.TempDir()
		mustWrite(t, filepath.Join(dir, "consts.go"), "package httpapi\nconst (\n\tfooPattern = \"POST /api/foo\"\n\thealthPattern = \"GET /api/health\"\n)\n", 0o644)
		mustWrite(t, filepath.Join(dir, "routes.go"), "package httpapi\n"+routes, 0o644)
		found, problems := discoverRoutesIn(dir)
		var patterns []string
		for _, route := range found {
			patterns = append(patterns, route.pattern)
		}
		return patterns, problems
	}
	const table = "func apiRoutes() []route { return []route{{healthPattern, h}, {\"GET /api/version\", h}} }\n"
	got, problems := plant(t, table+"func newHandler(g *guard, routes []route) http.Handler {\n\tmux := http.NewServeMux()\n\tfor _, r := range routes { mux.Handle(r.pattern, r.handler) }\n\tmux.Handle(fooPattern, x)\n\tmux.HandleFunc(\"DELETE /api/bar\", y)\n\treturn g.wrap(mux)\n}\n")
	if len(problems) != 0 || strings.Join(got, ",") != "DELETE /api/bar,GET /api/health,GET /api/version,POST /api/foo" {
		t.Errorf("discovery of a planted newHandler found %v with problems %v", got, problems)
	}
	_, problems = plant(t, table+"func newHandler(g *guard, routes []route) http.Handler {\n\tmux := http.NewServeMux()\n\tfor _, r := range routes { mux.Handle(r.pattern, r.handler) }\n\tmux.Handle(prefix+\"/x\", x)\n\treturn g.wrap(mux)\n}\n")
	if len(problems) == 0 {
		t.Error("a pattern built at run time was not reported, so a route registered that way would go unattacked")
	}
	_, problems = plant(t, table+"func newHandler(g *guard, routes []route) http.Handler {\n\tmux := http.NewServeMux()\n\tmux.Handle(\"GET /api/{name}\", x)\n\treturn g.wrap(mux)\n}\n")
	if len(problems) < 2 {
		t.Errorf("a wildcard pattern and a missing table loop were not both reported: %v", problems)
	}
	// Registrations in shapes the suite does not read are refused, never
	// left out: each of these serves a route with no row.
	const handler = "func newHandler(g *guard, routes []route) http.Handler {\n\tmux := http.NewServeMux()\n\tfor _, r := range routes { mux.Handle(r.pattern, r.handler) }\n%s\n\treturn g.wrap(mux)\n}\n"
	for name, body := range map[string]string{
		"a method value":        "\th := mux.Handle\n\th(\"GET /api/extra\", x)",
		"a helper handed mux":   "\tregisterMore(mux)",
		"a handler handed mux":  "\tmux.Handle(healthPattern, more(mux))",
		"a deferred register":   "\tdefer mux.Handle(\"GET /api/extra\", x)",
		"a register in a block": "\tif true {\n\t\tmux.Handle(\"GET /api/extra\", x)\n\t}",
		"a second loop":         "\tfor _, r := range routes { mux.Handle(r.pattern, r.handler) }",
	} {
		if _, problems := plant(t, table+fmt.Sprintf(handler, body)); len(problems) == 0 {
			t.Errorf("newHandler registering with %s was not refused", name)
		}
	}
	for name, rows := range map[string]string{
		"a row in a variable appended": "func apiRoutes() []route {\n\textra := route{\"GET /api/extra\", h}\n\treturn append([]route{{healthPattern, h}}, extra)\n}\n",
		"a table built in a loop":      "func apiRoutes() []route {\n\tvar out []route\n\tfor _, p := range []string{\"GET /api/extra\"} { out = append(out, route{p, h}) }\n\treturn out\n}\n",
		"a table from a function":      "func apiRoutes() []route { return more() }\n",
	} {
		if _, problems := plant(t, rows+fmt.Sprintf(handler, "")); len(problems) == 0 {
			t.Errorf("apiRoutes with %s was not refused", name)
		}
	}

	routes := discoverRoutes(t)
	var found []string
	for _, route := range routes {
		found = append(found, route.pattern)
	}
	for _, want := range []string{"GET /api/health", "GET /api/channel", "PUT /api/pipelines/source", "DELETE /api/connections"} {
		if !contains(found, want) {
			t.Errorf("discovery did not find %s in %v", want, found)
		}
	}
}
