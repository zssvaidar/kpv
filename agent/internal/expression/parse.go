package expression

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// MaxLength is the longest text, in bytes, either parse accepts.
const MaxLength = 4096

// MaxDepth is the deepest nesting an expression may have: the number of
// operators and parenthesis pairs enclosing any one operand.
const MaxDepth = 64

// Message is one parse error message. The set is fixed and listed in
// CLAUDE.md; a message never holds any of the text.
type Message string

// The parse error messages.
const (
	MsgEmpty               Message = "the text is empty"
	MsgTooLong             Message = "the text is too long"
	MsgInvalidUTF8         Message = "the text is not valid UTF-8"
	MsgTooDeep             Message = "the nesting is too deep"
	MsgUnexpectedCharacter Message = "an unexpected character"
	MsgUnterminatedString  Message = "a string is not terminated"
	MsgLineFeedInString    Message = "a line feed in a string"
	MsgUnknownEscape       Message = "an unknown escape in a string"
	MsgNoFractionDigit     Message = "a number has no digit after its point"
	MsgNumberOutOfRange    Message = "a number is out of range"
	MsgMissingName         Message = "a field path has no name after a point"
	MsgReservedName        Message = "true, false and null are not field names"
	MsgExpectedOperand     Message = "an operand is expected"
	MsgExpectedClose       Message = "a closing parenthesis is expected"
	MsgExpectedOperator    Message = "an operator is expected"
	MsgChainedComparison   Message = "comparisons do not chain"
)

// Messages lists every parse error message, in the order CLAUDE.md lists
// them.
func Messages() []Message {
	return []Message{
		MsgEmpty, MsgTooLong, MsgInvalidUTF8, MsgTooDeep, MsgUnexpectedCharacter,
		MsgUnterminatedString, MsgLineFeedInString, MsgUnknownEscape,
		MsgNoFractionDigit, MsgNumberOutOfRange, MsgMissingName, MsgReservedName,
		MsgExpectedOperand, MsgExpectedClose, MsgExpectedOperator, MsgChainedComparison,
	}
}

// ParseError is a text that does not parse: the byte offset into the text
// where the problem is, and one fixed message.
type ParseError struct {
	Offset  int
	Message Message
}

func (e *ParseError) Error() string {
	return "offset " + strconv.Itoa(e.Offset) + ": " + string(e.Message)
}

func fail(offset int, message Message) *ParseError {
	return &ParseError{Offset: offset, Message: message}
}

// ParseExpression parses a step expression (a filter's expression, a
// transform mapping's expression).
func ParseExpression(text string) (Node, error) {
	if err := checkText(text); err != nil {
		return nil, err
	}
	if strings.Trim(text, " \t\r\n") == "" {
		return nil, fail(0, MsgEmpty)
	}
	p := &parser{src: text}
	if err := p.advance(); err != nil {
		return nil, err
	}
	n, _, err := p.or(0)
	if err != nil {
		return nil, err
	}
	if p.tok.kind != tokEnd {
		return nil, fail(p.tok.offset, MsgExpectedOperator)
	}
	return n, nil
}

// ParseFieldPath parses a field path (a mapping's targetField, a validation
// rule's field). It is only a field path: no whitespace, no literal, no
// operator.
func ParseFieldPath(text string) (Path, error) {
	if err := checkText(text); err != nil {
		return Path{}, err
	}
	if strings.Trim(text, " \t\r\n") == "" {
		return Path{}, fail(0, MsgEmpty)
	}
	if !nameStart(text[0]) {
		return Path{}, fail(0, MsgUnexpectedCharacter)
	}
	segments, end, err := scanPath(text, 0)
	if err != nil {
		return Path{}, err
	}
	if end != len(text) {
		return Path{}, fail(end, MsgUnexpectedCharacter)
	}
	for i, offset := range segmentOffsets(segments, 0) {
		if reserved(segments[i]) {
			return Path{}, fail(offset, MsgReservedName)
		}
	}
	return Path{Segments: segments}, nil
}

func checkText(text string) error {
	if len(text) > MaxLength {
		return fail(MaxLength, MsgTooLong)
	}
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && size <= 1 {
			return fail(i, MsgInvalidUTF8)
		}
		i += size
	}
	return nil
}

func nameStart(c byte) bool {
	return c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func nameByte(c byte) bool {
	return nameStart(c) || digit(c)
}

func digit(c byte) bool {
	return c >= '0' && c <= '9'
}

func reserved(name string) bool {
	return name == "true" || name == "false" || name == "null"
}

// scanPath reads names joined by '.' from start, which holds a name start.
func scanPath(src string, start int) ([]string, int, error) {
	var segments []string
	i := start
	for {
		j := i
		for j < len(src) && nameByte(src[j]) {
			j++
		}
		segments = append(segments, src[i:j])
		if j >= len(src) || src[j] != '.' {
			return segments, j, nil
		}
		if j+1 >= len(src) || !nameStart(src[j+1]) {
			return nil, 0, fail(j+1, MsgMissingName)
		}
		i = j + 1
	}
}

func segmentOffsets(segments []string, start int) []int {
	offsets := make([]int, len(segments))
	at := start
	for i, s := range segments {
		offsets[i] = at
		at += len(s) + 1
	}
	return offsets
}

type tokenKind int

const (
	tokEnd tokenKind = iota
	tokLiteral
	tokPath
	tokOp
	tokOpen
	tokClose
)

type token struct {
	kind   tokenKind
	offset int
	op     Op
	value  any
	path   []string
}

type parser struct {
	src string
	pos int
	tok token
}

var twoByteOps = map[string]Op{
	"||": OpOr, "&&": OpAnd, "==": OpEqual, "!=": OpNotEqual, "<=": OpLessEqual, ">=": OpGreaterEqual,
}

var oneByteOps = map[byte]Op{
	'<': OpLess, '>': OpGreater, '+': OpPlus, '-': OpMinus, '*': OpTimes, '/': OpDivide, '!': OpNot,
}

func (p *parser) advance() error {
	for p.pos < len(p.src) && strings.IndexByte(" \t\r\n", p.src[p.pos]) >= 0 {
		p.pos++
	}
	start := p.pos
	if start >= len(p.src) {
		p.tok = token{kind: tokEnd, offset: start}
		return nil
	}
	c := p.src[start]
	switch {
	case c == '(':
		p.pos++
		p.tok = token{kind: tokOpen, offset: start}
	case c == ')':
		p.pos++
		p.tok = token{kind: tokClose, offset: start}
	case c == '\'' || c == '"':
		s, end, err := scanString(p.src, start)
		if err != nil {
			return err
		}
		p.pos = end
		p.tok = token{kind: tokLiteral, offset: start, value: s}
	case digit(c):
		v, end, err := scanNumber(p.src, start)
		if err != nil {
			return err
		}
		p.pos = end
		p.tok = token{kind: tokLiteral, offset: start, value: v}
	case nameStart(c):
		segments, end, err := scanPath(p.src, start)
		if err != nil {
			return err
		}
		p.pos = end
		if len(segments) == 1 && reserved(segments[0]) {
			var v any
			switch segments[0] {
			case "true":
				v = true
			case "false":
				v = false
			}
			p.tok = token{kind: tokLiteral, offset: start, value: v}
			return nil
		}
		for i, offset := range segmentOffsets(segments, start) {
			if reserved(segments[i]) {
				return fail(offset, MsgReservedName)
			}
		}
		p.tok = token{kind: tokPath, offset: start, path: segments}
	default:
		if start+1 < len(p.src) {
			if op, ok := twoByteOps[p.src[start:start+2]]; ok {
				p.pos += 2
				p.tok = token{kind: tokOp, offset: start, op: op}
				return nil
			}
		}
		op, ok := oneByteOps[c]
		if !ok {
			return fail(start, MsgUnexpectedCharacter)
		}
		p.pos++
		p.tok = token{kind: tokOp, offset: start, op: op}
	}
	return nil
}

func scanString(src string, start int) (string, int, error) {
	quote := src[start]
	var b strings.Builder
	for i := start + 1; i < len(src); {
		c := src[i]
		switch c {
		case quote:
			return b.String(), i + 1, nil
		case '\n':
			return "", 0, fail(i, MsgLineFeedInString)
		case '\\':
			if i+1 >= len(src) {
				return "", 0, fail(start, MsgUnterminatedString)
			}
			switch src[i+1] {
			case '\\':
				b.WriteByte('\\')
			case '\'':
				b.WriteByte('\'')
			case '"':
				b.WriteByte('"')
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				return "", 0, fail(i, MsgUnknownEscape)
			}
			i += 2
		default:
			b.WriteByte(c)
			i++
		}
	}
	return "", 0, fail(start, MsgUnterminatedString)
}

func scanNumber(src string, start int) (float64, int, error) {
	i := start
	for i < len(src) && digit(src[i]) {
		i++
	}
	if i < len(src) && src[i] == '.' {
		if i+1 >= len(src) || !digit(src[i+1]) {
			return 0, 0, fail(i+1, MsgNoFractionDigit)
		}
		i++
		for i < len(src) && digit(src[i]) {
			i++
		}
	}
	v, err := strconv.ParseFloat(src[start:i], 64)
	if err != nil || math.IsInf(v, 0) {
		return 0, 0, fail(start, MsgNumberOutOfRange)
	}
	return v, i, nil
}

// Each level returns its node and its depth: the most operators and
// parenthesis pairs enclosing an operand inside it. outer is how many are
// known to enclose it, a lower bound, so the recursion stops at MaxDepth.

func (p *parser) binaryLevel(outer int, ops []Op, next func(int) (Node, int, error)) (Node, int, error) {
	left, depth, err := next(outer)
	if err != nil {
		return nil, 0, err
	}
	for p.tok.kind == tokOp && contains(ops, p.tok.op) {
		at, op := p.tok.offset, p.tok.op
		if err := p.advance(); err != nil {
			return nil, 0, err
		}
		right, rightDepth, err := next(outer + 1)
		if err != nil {
			return nil, 0, err
		}
		depth = max(depth, rightDepth) + 1
		if outer+depth > MaxDepth {
			return nil, 0, fail(at, MsgTooDeep)
		}
		left = Binary{Op: op, Left: left, Right: right}
	}
	return left, depth, nil
}

// comparisonLevel is a level that does not chain: one operator at most.
func (p *parser) comparisonLevel(outer int, ops []Op, next func(int) (Node, int, error)) (Node, int, error) {
	left, depth, err := next(outer)
	if err != nil {
		return nil, 0, err
	}
	if p.tok.kind != tokOp || !contains(ops, p.tok.op) {
		return left, depth, nil
	}
	at, op := p.tok.offset, p.tok.op
	if err := p.advance(); err != nil {
		return nil, 0, err
	}
	right, rightDepth, err := next(outer + 1)
	if err != nil {
		return nil, 0, err
	}
	depth = max(depth, rightDepth) + 1
	if outer+depth > MaxDepth {
		return nil, 0, fail(at, MsgTooDeep)
	}
	if p.tok.kind == tokOp && contains(ops, p.tok.op) {
		return nil, 0, fail(p.tok.offset, MsgChainedComparison)
	}
	return Binary{Op: op, Left: left, Right: right}, depth, nil
}

func contains(ops []Op, op Op) bool {
	for _, o := range ops {
		if o == op {
			return true
		}
	}
	return false
}

func (p *parser) or(outer int) (Node, int, error) {
	return p.binaryLevel(outer, []Op{OpOr}, p.and)
}

func (p *parser) and(outer int) (Node, int, error) {
	return p.binaryLevel(outer, []Op{OpAnd}, p.equality)
}

func (p *parser) equality(outer int) (Node, int, error) {
	return p.comparisonLevel(outer, []Op{OpEqual, OpNotEqual}, p.relational)
}

func (p *parser) relational(outer int) (Node, int, error) {
	return p.comparisonLevel(outer, []Op{OpLess, OpLessEqual, OpGreater, OpGreaterEqual}, p.additive)
}

func (p *parser) additive(outer int) (Node, int, error) {
	return p.binaryLevel(outer, []Op{OpPlus, OpMinus}, p.multiplicative)
}

func (p *parser) multiplicative(outer int) (Node, int, error) {
	return p.binaryLevel(outer, []Op{OpTimes, OpDivide}, p.unary)
}

func (p *parser) unary(outer int) (Node, int, error) {
	if p.tok.kind == tokOp && (p.tok.op == OpNot || p.tok.op == OpMinus) {
		at, op := p.tok.offset, p.tok.op
		if outer+1 > MaxDepth {
			return nil, 0, fail(at, MsgTooDeep)
		}
		if err := p.advance(); err != nil {
			return nil, 0, err
		}
		operand, depth, err := p.unary(outer + 1)
		if err != nil {
			return nil, 0, err
		}
		return Unary{Op: op, Operand: operand}, depth + 1, nil
	}
	return p.primary(outer)
}

func (p *parser) primary(outer int) (Node, int, error) {
	tok := p.tok
	switch tok.kind {
	case tokLiteral:
		if err := p.advance(); err != nil {
			return nil, 0, err
		}
		return Literal{Value: tok.value}, 0, nil
	case tokPath:
		if err := p.advance(); err != nil {
			return nil, 0, err
		}
		return Path{Segments: tok.path}, 0, nil
	case tokOpen:
		if outer+1 > MaxDepth {
			return nil, 0, fail(tok.offset, MsgTooDeep)
		}
		if err := p.advance(); err != nil {
			return nil, 0, err
		}
		inner, depth, err := p.or(outer + 1)
		if err != nil {
			return nil, 0, err
		}
		if p.tok.kind != tokClose {
			return nil, 0, fail(p.tok.offset, MsgExpectedClose)
		}
		if err := p.advance(); err != nil {
			return nil, 0, err
		}
		if outer+depth+1 > MaxDepth {
			return nil, 0, fail(tok.offset, MsgTooDeep)
		}
		return inner, depth + 1, nil
	default:
		return nil, 0, fail(tok.offset, MsgExpectedOperand)
	}
}
