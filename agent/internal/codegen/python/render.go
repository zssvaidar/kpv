package python

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/expression"
)

// operators maps each binary operator to the runtime.py function that
// applies it. && and || take their right operand as a lambda, so it is
// evaluated only when the left one does not decide.
var operators = map[expression.Op]string{
	expression.OpOr:           "op_or",
	expression.OpAnd:          "op_and",
	expression.OpEqual:        "op_equal",
	expression.OpNotEqual:     "op_not_equal",
	expression.OpLess:         "op_less",
	expression.OpLessEqual:    "op_less_equal",
	expression.OpGreater:      "op_greater",
	expression.OpGreaterEqual: "op_greater_equal",
	expression.OpPlus:         "op_plus",
	expression.OpMinus:        "op_minus",
	expression.OpTimes:        "op_times",
	expression.OpDivide:       "op_divide",
}

// Render writes #90's tree as one Python expression over the variable named
// payload, every node a call into runtime.py (imported as _r), so Python's
// own precedence and truthiness decide nothing. Operands are written left
// first, which is the order Python evaluates arguments in. A tree nested 64
// deep (expression.MaxDepth) is 64 nested calls.
func Render(node expression.Node, payload string) string {
	switch n := node.(type) {
	case expression.Literal:
		return pyLiteral(n.Value)
	case expression.Path:
		return fmt.Sprintf("_r.path(%s, %s)", payload, pyTuple(n.Segments))
	case expression.Unary:
		function := "op_negate"
		if n.Op == expression.OpNot {
			function = "op_not"
		}
		return fmt.Sprintf("_r.%s(%s)", function, Render(n.Operand, payload))
	case expression.Binary:
		right := Render(n.Right, payload)
		if n.Op == expression.OpAnd || n.Op == expression.OpOr {
			right = "lambda: " + right
		}
		return fmt.Sprintf("_r.%s(%s, %s)", operators[n.Op], Render(n.Left, payload), right)
	}
	panic(fmt.Sprintf("python generator: an unknown expression node %T", node))
}

func pyLiteral(value any) string {
	switch v := value.(type) {
	case nil:
		return "None"
	case bool:
		return pyBool(v)
	case string:
		return pyString(v)
	case float64:
		text := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(text, ".eEn") {
			text += ".0"
		}
		return text
	}
	panic(fmt.Sprintf("python generator: an unknown literal %T", value))
}

// pyString is a double-quoted Python string literal holding exactly s:
// printable ASCII as itself but for the quote and the backslash, everything
// else as an escape, so no model text can end the literal or the line.
func pyString(s string) string {
	var out strings.Builder
	out.WriteByte('"')
	for i, w := 0, 0; i < len(s); i += w {
		r, width := utf8.DecodeRuneInString(s[i:])
		w = width
		switch {
		case r == utf8.RuneError && width == 1:
			// Not UTF-8; the parsed text never holds this, a model string
			// might. The byte is kept as the code point it would be in
			// latin-1 rather than dropped.
			fmt.Fprintf(&out, `\x%02x`, s[i])
		case r == '"' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r >= 0x20 && r < 0x7f:
			out.WriteRune(r)
		case r < 0x100:
			fmt.Fprintf(&out, `\x%02x`, r)
		case r < 0x10000:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			fmt.Fprintf(&out, `\U%08x`, r)
		}
	}
	out.WriteByte('"')
	return out.String()
}
