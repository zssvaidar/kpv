// Package expression is the step expression and field path language (#90):
// a filter's expression, a transform mapping's expression and every field
// path (a mapping's targetField, a validation rule's field) are parsed here
// into one tree, which the Python, TypeScript and Go generators (#17-#19)
// render. CLAUDE.md holds the grammar, the tree, the limits, the parse
// error messages and what an expression means.
package expression

// Node is one node of a parsed expression: a Literal, a Path, a Unary or a
// Binary, and nothing else.
type Node interface {
	node()
}

// Literal is a number (a float64), a string, a bool, or nil for null.
type Literal struct {
	Value any
}

// Path is a field path: its segments, in order, at least one.
type Path struct {
	Segments []string
}

// Op is an operator's spelling in the source.
type Op string

// The operators. OpMinus is both the unary minus (in a Unary) and the binary
// one (in a Binary).
const (
	OpOr           Op = "||"
	OpAnd          Op = "&&"
	OpEqual        Op = "=="
	OpNotEqual     Op = "!="
	OpLess         Op = "<"
	OpLessEqual    Op = "<="
	OpGreater      Op = ">"
	OpGreaterEqual Op = ">="
	OpPlus         Op = "+"
	OpMinus        Op = "-"
	OpTimes        Op = "*"
	OpDivide       Op = "/"
	OpNot          Op = "!"
)

// Unary is OpNot or OpMinus applied to one operand.
type Unary struct {
	Op      Op
	Operand Node
}

// Binary is a binary operator applied to two operands, evaluated left first.
type Binary struct {
	Op    Op
	Left  Node
	Right Node
}

func (Literal) node() {}
func (Path) node()    {}
func (Unary) node()   {}
func (Binary) node()  {}
