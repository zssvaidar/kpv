package typescript

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/expression"
)

// operators maps each binary operator to the runtime.ts function that
// applies it. && and || take their right operand as a thunk, so it is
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

// Render writes #90's tree as one TypeScript expression over the variable
// named payload, every node a call into runtime.ts (imported as _r), so the
// language's own precedence and truthiness decide nothing. Operands are
// written left first, which is the order JavaScript evaluates arguments in.
// A tree nested 64 deep (expression.MaxDepth) is 64 nested calls.
func Render(node expression.Node, payload string) string {
	switch n := node.(type) {
	case expression.Literal:
		return tsLiteral(n.Value)
	case expression.Path:
		return fmt.Sprintf("_r.path(%s, %s)", payload, tsStringArray(n.Segments))
	case expression.Unary:
		function := "op_negate"
		if n.Op == expression.OpNot {
			function = "op_not"
		}
		return fmt.Sprintf("_r.%s(%s)", function, Render(n.Operand, payload))
	case expression.Binary:
		right := Render(n.Right, payload)
		if n.Op == expression.OpAnd || n.Op == expression.OpOr {
			right = "() => " + right
		}
		return fmt.Sprintf("_r.%s(%s, %s)", operators[n.Op], Render(n.Left, payload), right)
	}
	panic(fmt.Sprintf("typescript generator: an unknown expression node %T", node))
}

func tsLiteral(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case bool:
		return tsBool(v)
	case string:
		return tsString(v)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
	panic(fmt.Sprintf("typescript generator: an unknown literal %T", value))
}

// tsString is a double-quoted TypeScript string literal holding exactly s:
// printable ASCII as itself but for the quote and the backslash, everything
// else as a unicode escape, so no model text can end the literal or the
// line, and no \u escape sequence in it can be misread by the stripper.
func tsString(s string) string {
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
			fmt.Fprintf(&out, `\u%04x`, s[i])
		case r == '"' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r >= 0x20 && r < 0x7f:
			out.WriteRune(r)
		case r < 0x10000:
			fmt.Fprintf(&out, `\u%04x`, r)
		default:
			fmt.Fprintf(&out, `\u{%x}`, r)
		}
	}
	out.WriteByte('"')
	return out.String()
}
