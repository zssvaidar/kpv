# internal/expression

The step expression and field path language (#90). A filter's `expression`, a
transform mapping's `expression` and every field path (a mapping's
`targetField`, a validation rule's `field`; `pipeline.schema.json`
`$defs/expression` and `$defs/fieldPath`) are parsed here, once, into a tree.
The Python, TypeScript and Go generators (#17, #18, #19) render that tree;
none of them evaluates an expression string. The cases all three run are
`testdata/cases.json`. What a filter, a transform or a validation does with a
value, and how a failure ends a runtime, is #89's
(`internal/runtimecontract/CLAUDE.md`), not restated here.

The package imports nothing from the agent and only the standard library, and
no file, process or network package (`source_test.go`), so any package may
import it.

- `ParseExpression(text) (Node, error)` parses an expression
- `ParseFieldPath(text) (Path, error)` parses a field path, and only a field
  path
- `Resolve(path, payload) (value, present)` resolves a field path against a
  payload
- `Evaluate(node, payload) (any, error)` is the reference evaluator the cases
  run against. A payload is in Go's JSON terms (`map[string]any`, `[]any`,
  `string`, `float64`, `bool`, `nil`); a `text` payload is a `string`

## The tree

A `Node` is one of four types, and nothing else:

- `Literal{Value}`: `Value` is a `float64`, a `string`, a `bool`, or `nil`
  for `null`. A number literal is already the double its digits round to
- `Path{Segments}`: the names of a field path, in order, at least one
- `Unary{Op, Operand}`: `Op` is `!` (`OpNot`) or `-` (`OpMinus`)
- `Binary{Op, Left, Right}`: `Op` is one of `||`, `&&`, `==`, `!=`, `<`,
  `<=`, `>`, `>=`, `+`, `-`, `*`, `/`. `Left` is evaluated before `Right`

Parentheses leave no node: `(a + b) * c` is `Binary{*, Binary{+, a, b}, c}`.
A renderer parenthesizes every unary and binary node it writes, so the
target language's precedence never decides anything.

In `testdata/cases.json` a tree is written `{"literal": v}`,
`{"path": ["a", "b"]}`, `{"unary": "!", "operand": t}` and
`{"binary": "+", "left": t, "right": t}`.

## The grammar

```ebnf
expression     = ws , or , ws ;
or             = and , { ws , "||" , ws , and } ;
and            = equality , { ws , "&&" , ws , equality } ;
equality       = relational , [ ws , ( "==" | "!=" ) , ws , relational ] ;
relational     = additive , [ ws , ( "<=" | "<" | ">=" | ">" ) , ws , additive ] ;
additive       = multiplicative , { ws , ( "+" | "-" ) , ws , multiplicative } ;
multiplicative = unary , { ws , ( "*" | "/" ) , ws , unary } ;
unary          = ( "!" | "-" ) , ws , unary | primary ;
primary        = number | string | "true" | "false" | "null" | fieldPath
               | "(" , ws , or , ws , ")" ;

(* tokens: no whitespace inside one *)
fieldPath      = name , { "." , name } ;
name           = ( letter | "_" ) , { letter | "_" | digit } ;
                 (* and none of "true", "false", "null" *)
number         = digit , { digit } , [ "." , digit , { digit } ] ;
string         = "'" , { char - ( "'" | "\" ) | '"' | escape } , "'"
               | '"' , { char - ( '"' | "\" ) | "'" | escape } , '"' ;
escape         = "\" , ( "\" | "'" | '"' | "n" | "t" ) ;
char           = ? any Unicode scalar value but a line feed (U+000A) ? ;
letter         = "A" | ... | "Z" | "a" | ... | "z" ;
digit          = "0" | ... | "9" ;
ws             = { " " | "\t" | "\r" | "\n" } ;
```

- a field path is one token: `a . b` does not parse. `true`, `false` and
  `null` alone are literals; as any segment of a longer path they are an
  error. Names are case sensitive, so `True` is a name
- `==` and `!=` do not chain, and neither do `<`, `<=`, `>`, `>=`: `a < b < c`
  and `a == b == c` are errors. The two levels mix: `a < b == c` is
  `(a < b) == c`. Every other binary level is left-associative
- `-` after an operand is binary, otherwise unary: `1--2` is `1 - (-2)`
- an `expression` may have whitespace around it; a field path has none
  (`ParseFieldPath(" a")` is an error). An empty or whitespace-only text is
  an error for both
- nothing else parses: no exponent (`1e5`), no sign in a number (`-1` is
  unary minus), no `%`, no function call, no index, no quoted segment (#118)
- Cases: `precedence-or-and`, `precedence-equality-relational`,
  `left-associative-minus`, `chained-less`, `chained-equal`,
  `binary-then-unary-minus`, `path-spaces-around-point`,
  `field-path-leading-space`, `whitespace-only`, `number-exponent`,
  `literal-escapes`, `unknown-escape`, `line-feed-in-string`

## Parse errors

A parse error is a `*ParseError`: `Offset`, a byte offset into the text, and
`Message`, one of the fixed set below. Neither ever holds any of the text.
The text is checked in this order: its length, then that it is UTF-8 (the
offset of the first byte that is not), then the tokens and the grammar, the
first problem from the left winning. The messages, in `Messages()` order:

- message `the text is empty`: empty or whitespace only, offset 0
- message `the text is too long`: longer than the limit, offset 4096
- message `the text is not valid UTF-8`: the first invalid byte
- message `the nesting is too deep`: the operator or `(` that goes past the
  limit
- message `an unexpected character`: a byte that starts no token (`=`, `&`,
  `|`, `%`, `[`, `.`, a non-ASCII letter outside a string), or anything after
  or around a field path in `ParseFieldPath`
- message `a string is not terminated`: the opening quote
- message `a line feed in a string`: the raw line feed
- message `an unknown escape in a string`: the backslash
- message `a number has no digit after its point`: the byte after the point
- message `a number is out of range`: the first digit of a number whose
  double is infinite (`1` followed by 309 zeros)
- message `a field path has no name after a point`: the byte after the point
- message `true, false and null are not field names`: the segment
- message `an operand is expected`: the token where one was expected, or the
  end of the text
- message `a closing parenthesis is expected`: the token in its place
- message `an operator is expected`: a token after a complete expression
  (`a b`, `len(a)`, `a)`)
- message `comparisons do not chain`: the second comparison operator

## The limits

- a text is at most 4096 bytes (`MaxLength`), for both parses
- an expression may not be nested deeper than 64 (`MaxDepth`): the number of
  operators and parenthesis pairs enclosing any one operand. `a` alone is 0,
  `-a * 2` is 2 for `a`, `(a)` is 1, and a left chain `a + a + ... + a` with
  64 operators is 64. The parser stops at the 65th opener, so no text,
  however long, reaches a stack overflow, and a rendered expression nests at
  most 64 parentheses
- Cases: `length-at-limit-expression`, `length-over-limit-expression`,
  `length-at-limit-field-path`, `length-over-limit-field-path`,
  `depth-at-limit-parentheses`, `depth-over-limit-parentheses`,
  `depth-at-limit-unary`, `depth-over-limit-unary`,
  `depth-at-limit-left-chain`, `depth-over-limit-left-chain`,
  `depth-at-limit-mixed`, `depth-over-limit-mixed`

## What it means

Values are those of JSON: `null`, booleans, numbers, strings, objects and
arrays. The value of an expression may be any of them.

- a field path is resolved member by member from the payload. A missing
  member, or a segment applied to anything that is not an object (an array,
  a string, a number, a boolean, `null`), yields `null`. A `text` payload is
  a string, so every path on it yields `null`. Cases: `path-member`,
  `path-missing-member`, `path-through-array`, `path-through-string`,
  `path-through-null`, `path-on-text-payload`,
  `path-on-text-payload-filter`, `path-yields-object`
- a segment names only a member the payload itself holds, never a property a
  runtime's object inherits: `constructor`, `toString`, `__proto__`,
  `hasOwnProperty` and `valueOf`, first or later in a path, yield `null` on a
  payload lacking them, and a payload's own `__proto__` member resolves.
  Cases: `path-js-constructor`, `path-js-to-string`, `path-js-proto`,
  `path-js-has-own-property`, `path-js-value-of`,
  `path-js-constructor-nested`, `path-js-proto-nested`,
  `path-js-proto-chain`, `path-own-proto-member`,
  `path-own-proto-member-nested`, `path-own-proto-member-not-inherited`
- a validation rule's `field` is resolved the same way, and it is present
  (#89) when its last segment names a member, whatever the member holds
  (`Resolve`'s `present`; `fixtures_test.go`)
- every number, a literal or from the payload, is an IEEE-754 double:
  `9007199254740993` in a payload is `9007199254740992`. Cases:
  `number-above-2-53`, `number-above-2-53-value`, `number-double-addition`
- `==` and `!=`: an object or array on either side, `null` on the other
  included, is `notComparable`. Otherwise `null` equals only `null`; two
  strings (by their code points, no normalization), two numbers or two
  booleans compare by value; operands of different types are unequal. Cases:
  `equal-number-string`, `equal-null-false`, `equal-null-null`,
  `equal-missing-is-null`, `equal-strings-no-normalization`,
  `equal-object-null`, `equal-array-number`, `not-equal-types`
- `<`, `<=`, `>`, `>=`: two numbers compare numerically. Otherwise an object
  or array on either side is `notOrdered`; otherwise `null` on either side,
  or two operands of different types, is `false`; two strings or two booleans
  are `notOrdered` (#118 orders strings). Cases: `less-numbers`,
  `greater-numbers`, `less-null-number`, `less-string-number`,
  `less-strings`, `greater-booleans`, `less-object-number`, `less-null-array`
- `+`, `-`, `*`, `/` and unary `-` take numbers only; anything else, `null`
  and strings included, is `notNumber`. A result that is not finite (division
  by zero, overflow) is `notFinite`. Cases: `times-fixture`,
  `precedence-times-over-plus`, `plus-strings`, `plus-null`,
  `unary-minus-string`, `divide-by-zero`, `divide-zero-by-zero`,
  `times-overflow`
- `&&`, `||` and `!` take booleans only; anything else is `notBoolean`.
  `&&` and `||` short-circuit: the right operand of `false && x` and of
  `true || x` is never evaluated, so neither its error nor its type matters.
  Cases: `and-false`, `or-true`, `not-true`, `and-number`, `or-right-number`,
  `not-null`, `and-short-circuit`, `or-short-circuit`,
  `and-short-circuit-skips-type`, `and-evaluates-right-when-true`
- a left operand of `&&` or `||` that is not a boolean is `notBoolean` before
  the right operand is evaluated, so an error in the right operand never wins
  over it: `1 && (1 / 0 > 0)` is `notBoolean`, not `notFinite`. Cases:
  `and-left-number-right-error`, `or-left-null-right-error`,
  `and-left-missing-right-error`, `or-left-string-right-error`
- the left operand is evaluated before the right, and the first error wins;
  an operand's error comes before the operator's own check. Cases:
  `left-error-first`, `right-error-after-left`,
  `comparison-operand-error-before-type`
- a string literal holds exactly what its escapes say, so a renderer must
  escape it for its language. Cases: `escapes-survive-rendering`,
  `escapes-survive-rendering-double-quoted`

The five error kinds, in `ErrorKinds()` order. #89's failure rule makes each
a `stepFailure` with `expression`:

- kind `notComparable`
- kind `notOrdered`
- kind `notNumber`
- kind `notFinite`
- kind `notBoolean`

## The cases

`testdata/cases.json`:

- `parse`: each a `name`, a `kind` (`expression` or `fieldPath`), the text in
  `text` or, for bytes that are not UTF-8, `textBase64`, and `expect`: a
  `tree` or an `error` (`offset`, `message`). Run only by this package
  (`cases_test.go`)
- `evaluate`: each a `name`, a `rule` (the rule above it holds, or the error
  kind), an `expression`, a `messageFormat` (`json` or `text`), a `value` in
  #89's byte encoding (`{"json": ...}` or `{"text": ...}`) and `expect`: a
  `value`, compared by value with numbers as doubles, or an `error` kind.
  `cases_test.go` runs every one with `Evaluate`; #17, #18 and #19 run every
  one against their rendering of the parsed tree
- `cases_test.go` also holds that every rule and every error kind has an
  evaluate case, every message a parse case, and that this page lists
  exactly the code's messages and kinds and cites only cases that exist.
  `fixtures_test.go` parses every `expression`, `targetField` and `field` in
  `schema/fixtures/pipelines.json` and #89's cases
