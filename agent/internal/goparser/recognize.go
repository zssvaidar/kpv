package goparser

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/build/constraint"
	astparse "go/parser"
	"go/scanner"
	"go/token"
	"slices"
	"strconv"
	"strings"
)

// checkEvery is how many AST nodes the walk visits between two looks at the
// context, so the harness's timeout (and any cancellation) stops the walk
// rather than only being waited out.
const checkEvery = 512

// recognize reads source as one Go file and answers the contract document.
// The only error it returns is the context's: everything else about the file,
// a syntax error included, is a warning in the document.
func recognize(ctx context.Context, source []byte) (document, error) {
	if err := ctx.Err(); err != nil {
		return document{}, err
	}
	set := token.NewFileSet()
	file, err := astparse.ParseFile(set, "source.go", source, astparse.ParseComments|astparse.SkipObjectResolution)
	if err != nil {
		// A partial tree from a file with a syntax error is never read: a
		// stage recognized in half a file would be a stage the deployed
		// program does not hold.
		return unparseableDocument(source, syntaxMessage(err)), nil
	}
	if line, where, found := buildConstraint(set, file); found {
		answer := newDocument(statusParsed)
		answer.Unrecognized = regions(source, nil)
		answer.Warnings = append(answer.Warnings, docWarning{Message: fmt.Sprintf(constraintSentence, line), Range: &where})
		return answer, nil
	}

	name, warnings := clientImports(set, file)
	walk := &walker{ctx: ctx, set: set, client: name, bindings: map[string][]binding{}, enclosing: map[ast.Node]ast.Node{}}
	if name != "" {
		walk.file(file)
		if walk.err != nil {
			return document{}, walk.err
		}
	}
	stages := walk.stages()

	answer := newDocument(statusParsed)
	answer.Stages = stages
	answer.Unrecognized = regions(source, stages)
	answer.Warnings = append(answer.Warnings, warnings...)
	if len(stages) == 0 && len(answer.Warnings) == 0 {
		answer.Warnings = append(answer.Warnings, docWarning{Message: noClientSentence})
	}
	return answer, nil
}

// syntaxMessage is a parse failure as a warning: the first error of the
// scanner's list with its line, as the other parsers write their language's
// message, or the package's fixed sentence for a failure with no position.
func syntaxMessage(err error) string {
	var list scanner.ErrorList
	if errors.As(err, &list) && len(list) > 0 {
		list.Sort()
		return fmt.Sprintf("%s (line %d)", withoutSource(list[0].Msg), list[0].Pos.Line)
	}
	return fmt.Sprintf(failureSentence, err)
}

// withoutSource is one of Go's messages with the file's own text cut off. Go
// ends two kinds of message with text it copied from the file: an identifier
// or a whole literal, raw strings of any length included, after ", found ",
// and the rest of a comment after an invalid //line directive. A warning is
// shown and served, so it names what Go expected and the line, never the text.
func withoutSource(message string) string {
	for _, directive := range []string{"invalid line number", "invalid column number"} {
		if strings.HasPrefix(message, directive+": ") {
			return directive
		}
	}
	expected, found, cut := strings.Cut(message, ", found ")
	if !cut || found == "newline" {
		return message
	}
	for kind := token.ILLEGAL; kind <= token.TILDE; kind++ {
		if found == "'"+kind.String()+"'" {
			return message
		}
	}
	return expected
}

// buildConstraint is the first //go:build or // +build line above the
// package clause, with its comment's range. Which constraints hold is the
// deploy target's, not this parser's, so a constrained file is never read as
// active code (CLAUDE.md).
func buildConstraint(set *token.FileSet, file *ast.File) (string, span, bool) {
	for _, group := range file.Comments {
		if group.End() > file.Package {
			break
		}
		for _, comment := range group.List {
			if constraint.IsGoBuild(comment.Text) || constraint.IsPlusBuild(comment.Text) {
				return comment.Text, offsets(set, comment), true
			}
		}
	}
	return "", span{}, false
}

// clientImports answers the local name the covered client's package is
// imported under, and a warning for every import of a client outside the
// covered set. The name is empty when the file does not import the covered
// package exactly once under a usable name, so nothing is recognized.
func clientImports(set *token.FileSet, file *ast.File) (string, []docWarning) {
	name, found := "", 0
	var warnings []docWarning
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		if path == coveredPackage {
			found++
			name = defaultPackageName
			if spec.Name != nil {
				name = spec.Name.Name
			}
			continue
		}
		if client, ok := unsupportedClient(path); ok {
			warnings = append(warnings, unsupportedWarning(client, path, offsets(set, spec)))
		}
	}
	if found != 1 || name == "_" || name == "." {
		return "", warnings
	}
	return name, warnings
}

// binding is one place a name is bound in the file.
type binding struct {
	// owner is the nearest enclosing function (an *ast.FuncDecl or an
	// *ast.FuncLit), nil at file level.
	owner ast.Node
	// construction is the covered client's NewClient call this binding's
	// value is, nil for every other binding of the name.
	construction *ast.CallExpr
	// statement is the whole statement or declaration the construction is
	// in, which is a kafkaSource stage's range.
	statement ast.Node
}

// produce is one candidate destination: a produce call that is its own
// statement, on a plain name, with one record literal naming one topic.
type produce struct {
	name      string
	owner     ast.Node
	statement ast.Node
	topic     string
}

// walker collects the bindings and the candidate stages of one file.
type walker struct {
	ctx      context.Context
	set      *token.FileSet
	client   string
	bindings map[string][]binding
	// enclosing is each function's own enclosing function, nil at file
	// level, so a name a closure uses is looked for outwards as Go looks
	// for it.
	enclosing map[ast.Node]ast.Node
	produces  []produce
	owner     ast.Node
	nodes     int
	err       error
}

func (w *walker) file(file *ast.File) {
	for _, decl := range file.Decls {
		ast.Inspect(decl, w.visit)
	}
}

func (w *walker) visit(node ast.Node) bool {
	if node == nil || w.err != nil {
		return false
	}
	w.nodes++
	if w.nodes%checkEvery == 0 {
		if err := w.ctx.Err(); err != nil {
			w.err = err
			return false
		}
	}
	switch n := node.(type) {
	case *ast.FuncDecl:
		w.function(n, n.Recv, n.Type, n.Body)
		return false
	case *ast.FuncLit:
		w.function(n, nil, n.Type, n.Body)
		return false
	case *ast.AssignStmt:
		w.assign(n)
	case *ast.GenDecl:
		w.declare(n)
	case *ast.RangeStmt:
		if n.Tok == token.DEFINE {
			w.bind(n.Key, binding{owner: w.owner})
			w.bind(n.Value, binding{owner: w.owner})
		}
	case *ast.ExprStmt:
		w.statement(n)
	}
	return true
}

// function records the names a function binds in its own scope and walks its
// body with itself as the owner, so a client declared in an enclosing
// function is not one a closure's statement may use (CLAUDE.md).
func (w *walker) function(node ast.Node, recv *ast.FieldList, signature *ast.FuncType, body *ast.BlockStmt) {
	if decl, ok := node.(*ast.FuncDecl); ok && decl.Recv == nil {
		w.bind(decl.Name, binding{})
	}
	for _, list := range []*ast.FieldList{recv, signature.Params, signature.Results} {
		if list == nil {
			continue
		}
		for _, field := range list.List {
			for _, name := range field.Names {
				w.bind(name, binding{owner: node})
			}
		}
	}
	if body == nil {
		return
	}
	previous := w.owner
	w.enclosing[node] = previous
	w.owner = node
	ast.Inspect(body, w.visit)
	w.owner = previous
}

func (w *walker) bind(expr ast.Expr, where binding) {
	name, ok := expr.(*ast.Ident)
	if !ok || name.Name == "_" {
		return
	}
	w.bindings[name.Name] = append(w.bindings[name.Name], where)
}

// assign records what an assignment binds. Its first name is a client when
// the whole right-hand side is one NewClient call, whether the assignment
// declares the name or writes over it: a name bound twice is not recognized
// either way.
func (w *walker) assign(node *ast.AssignStmt) {
	call, isClient := w.construction(node.Rhs)
	for i, left := range node.Lhs {
		where := binding{owner: w.owner}
		if isClient && i == 0 {
			where.construction, where.statement = call, node
		}
		w.bind(left, where)
	}
}

// declare records what a var, const or type declaration binds. A client is
// recognized only in a declaration of its own (`var c, err =
// kgo.NewClient(...)`), not in a parenthesized group, whose range would be
// the group's rather than the client's.
func (w *walker) declare(node *ast.GenDecl) {
	if node.Tok == token.TYPE {
		for _, spec := range node.Specs {
			if named, ok := spec.(*ast.TypeSpec); ok {
				w.bind(named.Name, binding{owner: w.owner})
			}
		}
		return
	}
	if node.Tok != token.VAR && node.Tok != token.CONST {
		return
	}
	alone := node.Lparen == token.NoPos && len(node.Specs) == 1
	for _, spec := range node.Specs {
		value, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		call, isClient := w.construction(value.Values)
		isClient = isClient && alone && node.Tok == token.VAR
		for i, name := range value.Names {
			where := binding{owner: w.owner}
			if isClient && i == 0 {
				where.construction, where.statement = call, node
			}
			w.bind(name, where)
		}
	}
}

// statement records a produce call that is its own expression statement.
func (w *walker) statement(node *ast.ExprStmt) {
	call, ok := node.X.(*ast.CallExpr)
	if !ok {
		return
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || (selector.Sel.Name != "Produce" && selector.Sel.Name != "ProduceSync") {
		return
	}
	target, ok := selector.X.(*ast.Ident)
	if !ok {
		return
	}
	topic, ok := w.recordTopic(call.Args)
	if !ok {
		return
	}
	w.produces = append(w.produces, produce{name: target.Name, owner: w.owner, statement: node, topic: topic})
}

// construction answers the NewClient call a right-hand side is, when it is
// exactly one.
func (w *walker) construction(right []ast.Expr) (*ast.CallExpr, bool) {
	if len(right) != 1 {
		return nil, false
	}
	call, ok := right[0].(*ast.CallExpr)
	if !ok || !w.selects(call.Fun, "NewClient") {
		return nil, false
	}
	return call, true
}

// selects reports whether expr is <the client package>.<name>, under the
// local name the import bound.
func (w *walker) selects(expr ast.Expr, name string) bool {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	ident, ok := selector.X.(*ast.Ident)
	return ok && ident.Name == w.client
}

// consumeTopic is the one topic a client's options subscribe to: exactly one
// ConsumeTopics with one plain string literal, no spread, and no
// ConsumeRegex, whose pattern is not a topic.
func (w *walker) consumeTopic(call *ast.CallExpr) (string, bool) {
	if call.Ellipsis != token.NoPos {
		return "", false
	}
	topic, found := "", 0
	for _, argument := range call.Args {
		option, ok := argument.(*ast.CallExpr)
		if !ok {
			continue
		}
		if w.selects(option.Fun, "ConsumeRegex") {
			return "", false
		}
		if !w.selects(option.Fun, "ConsumeTopics") {
			continue
		}
		found++
		if len(option.Args) != 1 || option.Ellipsis != token.NoPos {
			return "", false
		}
		text, ok := stringLiteral(option.Args[0])
		if !ok {
			return "", false
		}
		topic = text
	}
	return topic, found == 1
}

// recordTopic is the topic of the one record literal among a produce call's
// arguments.
func (w *walker) recordTopic(arguments []ast.Expr) (string, bool) {
	topic, found := "", 0
	for _, argument := range arguments {
		address, ok := argument.(*ast.UnaryExpr)
		if !ok || address.Op != token.AND {
			continue
		}
		literal, ok := address.X.(*ast.CompositeLit)
		if !ok || !w.selects(literal.Type, "Record") {
			continue
		}
		found++
		text, ok := recordLiteralTopic(literal)
		if !ok {
			return "", false
		}
		topic = text
	}
	return topic, found == 1
}

// recordLiteralTopic is a record literal's Topic: exactly one Topic field,
// keyed, a plain string literal, in a literal whose every field is keyed by
// a name.
func recordLiteralTopic(literal *ast.CompositeLit) (string, bool) {
	topic, found := "", 0
	for _, element := range literal.Elts {
		pair, ok := element.(*ast.KeyValueExpr)
		if !ok {
			return "", false
		}
		key, ok := pair.Key.(*ast.Ident)
		if !ok {
			return "", false
		}
		if key.Name != "Topic" {
			continue
		}
		found++
		text, ok := stringLiteral(pair.Value)
		if !ok {
			return "", false
		}
		topic = text
	}
	return topic, found == 1
}

// stringLiteral is one plain, non-empty string literal, interpreted (a raw
// literal included): not a concatenation, a name or a conversion.
func stringLiteral(expr ast.Expr) (string, bool) {
	literal, ok := expr.(*ast.BasicLit)
	if !ok || literal.Kind != token.STRING {
		return "", false
	}
	text, err := strconv.Unquote(literal.Value)
	if err != nil || text == "" {
		return "", false
	}
	return text, true
}

// scoped are the bindings of a name in one scope.
func (w *walker) scoped(name string, owner ast.Node) []binding {
	var found []binding
	for _, where := range w.bindings[name] {
		if where.owner == owner {
			found = append(found, where)
		}
	}
	return found
}

// isClient reports whether a name is, where it is used, one covered client
// bound exactly once: in the function the use is in, or, when that function
// binds it nowhere, in the nearest function out that does, or at file level.
// The innermost scope that binds the name at all is the one that answers, as
// in Go, so a client shadowed where it is used is not the outer one.
func (w *walker) isClient(name string, owner ast.Node) bool {
	for {
		if found := w.scoped(name, owner); len(found) > 0 {
			return len(found) == 1 && found[0].construction != nil
		}
		if owner == nil {
			return false
		}
		owner = w.enclosing[owner]
	}
}

// stages are the file's recognized stages, sorted by start, with any stage
// inside another dropped: the contract refuses two stages that overlap, and
// a produce statement can sit inside a client's own construction.
func (w *walker) stages() []docStage {
	found := []docStage{}
	if w.client == "" || len(w.bindings[w.client]) > 0 {
		// Nothing was imported, or this file binds the package's own name to
		// something else, so no selector on it can be read.
		return found
	}
	for name, list := range w.bindings {
		for _, where := range list {
			if where.construction == nil || len(w.scoped(name, where.owner)) != 1 {
				continue
			}
			topic, ok := w.consumeTopic(where.construction)
			if !ok {
				continue
			}
			found = append(found, topicStage(stageKafkaSource, offsets(w.set, where.statement), topic))
		}
	}
	for _, call := range w.produces {
		if !w.isClient(call.name, call.owner) {
			continue
		}
		found = append(found, topicStage(stageKafkaDestination, offsets(w.set, call.statement), call.topic))
	}
	slices.SortFunc(found, func(a, b docStage) int { return a.Range.Start - b.Range.Start })
	kept := []docStage{}
	end := 0
	for _, stage := range found {
		if len(kept) > 0 && stage.Range.Start < end {
			continue
		}
		kept = append(kept, stage)
		end = stage.Range.End
	}
	return kept
}

// offsets is a node's range: byte offsets into the source as given, so a
// non-ASCII character before or inside a stage moves it exactly as its bytes
// do.
func offsets(set *token.FileSet, node ast.Node) span {
	return span{Start: set.Position(node.Pos()).Offset, End: set.Position(node.End()).Offset}
}
