package expression

import "math"

// ErrorKind is one of the five ways an expression fails to evaluate.
type ErrorKind string

// The evaluation error kinds (CLAUDE.md, "What it means").
const (
	NotComparable ErrorKind = "notComparable"
	NotOrdered    ErrorKind = "notOrdered"
	NotNumber     ErrorKind = "notNumber"
	NotFinite     ErrorKind = "notFinite"
	NotBoolean    ErrorKind = "notBoolean"
)

// ErrorKinds lists the five kinds in the order CLAUDE.md lists them.
func ErrorKinds() []ErrorKind {
	return []ErrorKind{NotComparable, NotOrdered, NotNumber, NotFinite, NotBoolean}
}

// EvalError is an expression that failed to evaluate.
type EvalError struct {
	Kind ErrorKind
}

func (e *EvalError) Error() string {
	return "expression failed: " + string(e.Kind)
}

// Resolve resolves a field path against a payload in Go's JSON terms
// (map[string]any, []any, string, float64, bool, nil): member by member, a
// missing member or a segment applied to anything that is not an object
// giving null. present is true when the last segment named a member,
// whatever it holds.
func Resolve(path Path, payload any) (value any, present bool) {
	current := payload
	for _, segment := range path.Segments {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[segment]
		if !ok {
			return nil, false
		}
	}
	return current, true
}

// Evaluate is the reference evaluator: the value of an expression against a
// payload in Go's JSON terms (a text payload is a string). Operands are
// evaluated left first; the first error wins.
func Evaluate(n Node, payload any) (any, error) {
	switch n := n.(type) {
	case Literal:
		return n.Value, nil
	case Path:
		v, _ := Resolve(n, payload)
		return v, nil
	case Unary:
		v, err := Evaluate(n.Operand, payload)
		if err != nil {
			return nil, err
		}
		if n.Op == OpNot {
			b, ok := v.(bool)
			if !ok {
				return nil, &EvalError{Kind: NotBoolean}
			}
			return !b, nil
		}
		f, ok := v.(float64)
		if !ok {
			return nil, &EvalError{Kind: NotNumber}
		}
		return -f, nil
	case Binary:
		return evaluateBinary(n, payload)
	}
	panic("expression: unknown node")
}

func evaluateBinary(n Binary, payload any) (any, error) {
	left, err := Evaluate(n.Left, payload)
	if err != nil {
		return nil, err
	}
	if n.Op == OpAnd || n.Op == OpOr {
		l, ok := left.(bool)
		if !ok {
			return nil, &EvalError{Kind: NotBoolean}
		}
		if (n.Op == OpAnd && !l) || (n.Op == OpOr && l) {
			return l, nil
		}
		right, err := Evaluate(n.Right, payload)
		if err != nil {
			return nil, err
		}
		r, ok := right.(bool)
		if !ok {
			return nil, &EvalError{Kind: NotBoolean}
		}
		return r, nil
	}
	right, err := Evaluate(n.Right, payload)
	if err != nil {
		return nil, err
	}
	switch n.Op {
	case OpEqual, OpNotEqual:
		if structured(left) || structured(right) {
			return nil, &EvalError{Kind: NotComparable}
		}
		return (left == right) == (n.Op == OpEqual), nil
	case OpLess, OpLessEqual, OpGreater, OpGreaterEqual:
		return order(n.Op, left, right)
	}
	l, lok := left.(float64)
	r, rok := right.(float64)
	if !lok || !rok {
		return nil, &EvalError{Kind: NotNumber}
	}
	var v float64
	switch n.Op {
	case OpPlus:
		v = l + r
	case OpMinus:
		v = l - r
	case OpTimes:
		v = l * r
	case OpDivide:
		v = l / r
	}
	if math.IsInf(v, 0) || math.IsNaN(v) {
		return nil, &EvalError{Kind: NotFinite}
	}
	return v, nil
}

func order(op Op, left, right any) (any, error) {
	l, lok := left.(float64)
	r, rok := right.(float64)
	if lok && rok {
		switch op {
		case OpLess:
			return l < r, nil
		case OpLessEqual:
			return l <= r, nil
		case OpGreater:
			return l > r, nil
		default:
			return l >= r, nil
		}
	}
	if structured(left) || structured(right) {
		return nil, &EvalError{Kind: NotOrdered}
	}
	if left == nil || right == nil || typeOf(left) != typeOf(right) {
		return false, nil
	}
	return nil, &EvalError{Kind: NotOrdered}
}

func structured(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

func typeOf(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case string:
		return "string"
	}
	return "structured"
}
