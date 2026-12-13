package golang

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/expression"
)

// operators maps each binary operator to the core function that applies
// it. && and || take their right operand as a thunk, so it is evaluated
// only when the left one does not decide.
var operators = map[expression.Op]string{
	expression.OpOr:           "OpOr",
	expression.OpAnd:          "OpAnd",
	expression.OpEqual:        "OpEqual",
	expression.OpNotEqual:     "OpNotEqual",
	expression.OpLess:         "OpLess",
	expression.OpLessEqual:    "OpLessEqual",
	expression.OpGreater:      "OpGreater",
	expression.OpGreaterEqual: "OpGreaterEqual",
	expression.OpPlus:         "OpPlus",
	expression.OpMinus:        "OpMinus",
	expression.OpTimes:        "OpTimes",
	expression.OpDivide:       "OpDivide",
}

// Render writes #90's tree as one Go expression over the variable named
// payload, every node a call into the core (kpv.OpPlus, kpv.Path, ...), so
// Go's own precedence decides nothing. Operands are written left first,
// which is the order Go evaluates arguments in. A tree nested 64 deep
// (expression.MaxDepth) is 64 nested calls.
func Render(node expression.Node, payload string) string {
	switch n := node.(type) {
	case expression.Literal:
		return goLiteral(n.Value)
	case expression.Path:
		quoted := make([]string, len(n.Segments))
		for i, segment := range n.Segments {
			quoted[i] = strconv.Quote(segment)
		}
		return fmt.Sprintf("kpv.Path(%s, %s)", payload, strings.Join(quoted, ", "))
	case expression.Unary:
		function := "OpNegate"
		if n.Op == expression.OpNot {
			function = "OpNot"
		}
		return fmt.Sprintf("kpv.%s(%s)", function, Render(n.Operand, payload))
	case expression.Binary:
		right := Render(n.Right, payload)
		if n.Op == expression.OpAnd || n.Op == expression.OpOr {
			right = "func() any { return " + right + " }"
		}
		return fmt.Sprintf("kpv.%s(%s, %s)", operators[n.Op], Render(n.Left, payload), right)
	}
	panic(fmt.Sprintf("golang generator: an unknown expression node %T", node))
}

func goLiteral(value any) string {
	switch v := value.(type) {
	case nil:
		return "nil"
	case bool:
		return strconv.FormatBool(v)
	case string:
		return strconv.Quote(v)
	case float64:
		text := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(text, ".eEnN") {
			text += ".0"
		}
		return text
	}
	panic(fmt.Sprintf("golang generator: an unknown literal %T", value))
}

// goString is a Go string literal holding exactly s, for the templates.
func goString(s string) string {
	return strconv.Quote(s)
}
