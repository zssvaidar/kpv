// testdata/cases.json run against this package: every parse case against
// ParseExpression or ParseFieldPath, every evaluate case against the
// reference evaluator. #17, #18 and #19 run the evaluate cases against their
// own rendering of the tree.

package expression_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/expression"
)

type parseCase struct {
	Name       string  `json:"name"`
	Kind       string  `json:"kind"`
	Text       *string `json:"text"`
	TextBase64 *string `json:"textBase64"`
	Expect     struct {
		Tree  json.RawMessage `json:"tree"`
		Error *struct {
			Offset  int    `json:"offset"`
			Message string `json:"message"`
		} `json:"error"`
	} `json:"expect"`
}

type evaluateCase struct {
	Name          string                     `json:"name"`
	Rule          string                     `json:"rule"`
	Expression    string                     `json:"expression"`
	MessageFormat string                     `json:"messageFormat"`
	Value         map[string]json.RawMessage `json:"value"`
	Expect        map[string]json.RawMessage `json:"expect"`
}

type caseFile struct {
	Description string         `json:"description"`
	Parse       []parseCase    `json:"parse"`
	Evaluate    []evaluateCase `json:"evaluate"`
}

func loadCases(t *testing.T) caseFile {
	t.Helper()
	raw, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	var cases caseFile
	if err := decoder.Decode(&cases); err != nil {
		t.Fatalf("testdata/cases.json: %v", err)
	}
	seen := map[string]bool{}
	for _, c := range cases.Parse {
		if seen["parse/"+c.Name] {
			t.Errorf("parse case %q is listed twice", c.Name)
		}
		seen["parse/"+c.Name] = true
	}
	for _, c := range cases.Evaluate {
		if seen["evaluate/"+c.Name] {
			t.Errorf("evaluate case %q is listed twice", c.Name)
		}
		seen["evaluate/"+c.Name] = true
	}
	return cases
}

// treeJSON is the tree in the cases' form: {"literal": v}, {"path": [...]},
// {"unary": op, "operand": t}, {"binary": op, "left": t, "right": t}.
func treeJSON(n expression.Node) any {
	switch n := n.(type) {
	case expression.Literal:
		return map[string]any{"literal": n.Value}
	case expression.Path:
		segments := make([]any, len(n.Segments))
		for i, s := range n.Segments {
			segments[i] = s
		}
		return map[string]any{"path": segments}
	case expression.Unary:
		return map[string]any{"unary": string(n.Op), "operand": treeJSON(n.Operand)}
	case expression.Binary:
		return map[string]any{"binary": string(n.Op), "left": treeJSON(n.Left), "right": treeJSON(n.Right)}
	}
	panic(fmt.Sprintf("unknown node %T", n))
}

func decodeValue(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

func TestEveryParseCase(t *testing.T) {
	t.Parallel()
	cases := loadCases(t)
	if len(cases.Parse) == 0 {
		t.Fatal("no parse cases")
	}
	for _, c := range cases.Parse {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			var text string
			switch {
			case c.Text != nil && c.TextBase64 == nil:
				text = *c.Text
			case c.TextBase64 != nil && c.Text == nil:
				decoded, err := base64.StdEncoding.DecodeString(*c.TextBase64)
				if err != nil {
					t.Fatal(err)
				}
				text = string(decoded)
			default:
				t.Fatal("a parse case has exactly one of text and textBase64")
			}
			if (c.Expect.Tree == nil) == (c.Expect.Error == nil) {
				t.Fatal("a parse case expects exactly one of tree and error")
			}
			var node expression.Node
			var err error
			switch c.Kind {
			case "expression":
				node, err = expression.ParseExpression(text)
			case "fieldPath":
				var path expression.Path
				path, err = expression.ParseFieldPath(text)
				node = path
			default:
				t.Fatalf("kind %q is neither expression nor fieldPath", c.Kind)
			}
			if c.Expect.Error != nil {
				var parseErr *expression.ParseError
				if !errors.As(err, &parseErr) {
					t.Fatalf("parsed (%v), want the error at %d: %s", err, c.Expect.Error.Offset, c.Expect.Error.Message)
				}
				if parseErr.Offset != c.Expect.Error.Offset || string(parseErr.Message) != c.Expect.Error.Message {
					t.Fatalf("error at %d: %s, want at %d: %s", parseErr.Offset, parseErr.Message, c.Expect.Error.Offset, c.Expect.Error.Message)
				}
				if !slices.Contains(expression.Messages(), parseErr.Message) {
					t.Fatalf("message %q is not in the fixed set", parseErr.Message)
				}
				return
			}
			if err != nil {
				t.Fatalf("does not parse: %v", err)
			}
			got := treeJSON(node)
			want := decodeValue(t, c.Expect.Tree)
			gotRaw, _ := json.Marshal(got)
			gotBack := decodeValue(t, gotRaw)
			if !reflect.DeepEqual(gotBack, want) {
				t.Fatalf("tree %s, want %s", gotRaw, c.Expect.Tree)
			}
		})
	}
}

func TestEveryEvaluateCase(t *testing.T) {
	t.Parallel()
	cases := loadCases(t)
	if len(cases.Evaluate) == 0 {
		t.Fatal("no evaluate cases")
	}
	for _, c := range cases.Evaluate {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			node, err := expression.ParseExpression(c.Expression)
			if err != nil {
				t.Fatalf("an evaluate case's expression must parse: %v", err)
			}
			if len(c.Value) != 1 {
				t.Fatalf("value %v is one of {\"json\": ...} and {\"text\": ...}", c.Value)
			}
			var payload any
			switch c.MessageFormat {
			case "json":
				raw, ok := c.Value["json"]
				if !ok {
					t.Fatal("a json case's value is {\"json\": ...}")
				}
				payload = decodeValue(t, raw)
			case "text":
				raw, ok := c.Value["text"]
				if !ok {
					t.Fatal("a text case's value is {\"text\": ...}")
				}
				var s string
				if err := json.Unmarshal(raw, &s); err != nil {
					t.Fatalf("a text value is a string: %v", err)
				}
				payload = s
			default:
				t.Fatalf("messageFormat %q is neither json nor text", c.MessageFormat)
			}
			wantValue, hasValue := c.Expect["value"]
			wantKind, hasError := c.Expect["error"]
			if hasValue == hasError || len(c.Expect) != 1 {
				t.Fatal("an evaluate case expects exactly one of value and error")
			}
			got, err := expression.Evaluate(node, payload)
			if hasError {
				var kind string
				if err := json.Unmarshal(wantKind, &kind); err != nil {
					t.Fatal(err)
				}
				var evalErr *expression.EvalError
				if !errors.As(err, &evalErr) || string(evalErr.Kind) != kind {
					t.Fatalf("got %v (%v), want the error %s", got, err, kind)
				}
				return
			}
			if err != nil {
				t.Fatalf("error %v, want %s", err, wantValue)
			}
			if !reflect.DeepEqual(got, decodeValue(t, wantValue)) {
				t.Fatalf("got %#v, want %s", got, wantValue)
			}
		})
	}
}

// rules are the evaluate cases' rule names, each a semantic rule of
// CLAUDE.md; every one has a case and every case names one.
var rules = []string{
	"path", "value", "escape", "number", "equality", "ordering", "arithmetic",
	"boolean", "shortCircuit", "order",
	"notComparable", "notOrdered", "notNumber", "notFinite", "notBoolean",
}

func TestEveryRuleAndErrorKindHasACase(t *testing.T) {
	t.Parallel()
	cases := loadCases(t)
	byRule := map[string]int{}
	kinds := map[string]bool{}
	for _, c := range cases.Evaluate {
		if !slices.Contains(rules, c.Rule) {
			t.Errorf("evaluate case %q names the rule %q, which is not one", c.Name, c.Rule)
		}
		byRule[c.Rule]++
		if raw, ok := c.Expect["error"]; ok {
			var kind string
			_ = json.Unmarshal(raw, &kind)
			kinds[kind] = true
		}
	}
	for _, rule := range rules {
		if byRule[rule] == 0 {
			t.Errorf("no evaluate case for the rule %q", rule)
		}
	}
	for _, kind := range expression.ErrorKinds() {
		if !kinds[string(kind)] {
			t.Errorf("no evaluate case expects the error %s", kind)
		}
	}
	messages := map[string]bool{}
	for _, c := range cases.Parse {
		if c.Expect.Error != nil {
			messages[c.Expect.Error.Message] = true
		}
	}
	for _, message := range expression.Messages() {
		if !messages[string(message)] {
			t.Errorf("no parse case expects the message %q", message)
		}
	}
}

// The escaping case #90 asks for: one string literal holding both quotes,
// backslashes, a line feed, ${, a backtick, */ and """.
func TestTheEscapingCaseHoldsEveryHazard(t *testing.T) {
	t.Parallel()
	cases := loadCases(t)
	for _, c := range cases.Evaluate {
		if c.Name != "escapes-survive-rendering" {
			continue
		}
		var want string
		if err := json.Unmarshal(c.Expect["value"], &want); err != nil {
			t.Fatal(err)
		}
		for _, hazard := range []string{"'", `"`, `\`, "\n", "${", "`", "*/", `"""`} {
			if !strings.Contains(want, hazard) {
				t.Errorf("the escaping case's value lacks %q", hazard)
			}
		}
		return
	}
	t.Fatal("no case escapes-survive-rendering")
}

// CLAUDE.md lists the fixed messages and the error kinds exactly, and every
// case it cites exists.
func TestTheGuideAgreesWithTheCode(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("CLAUDE.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := string(raw)
	listed := regexp.MustCompile("(?m)^- message `([^`]+)`").FindAllStringSubmatch(guide, -1)
	var messages []expression.Message
	for _, m := range listed {
		messages = append(messages, expression.Message(m[1]))
	}
	if !slices.Equal(messages, expression.Messages()) {
		t.Errorf("CLAUDE.md lists the messages %q, the code %q", messages, expression.Messages())
	}
	listedKinds := regexp.MustCompile("(?m)^- kind `([^`]+)`").FindAllStringSubmatch(guide, -1)
	var kinds []expression.ErrorKind
	for _, m := range listedKinds {
		kinds = append(kinds, expression.ErrorKind(m[1]))
	}
	if !slices.Equal(kinds, expression.ErrorKinds()) {
		t.Errorf("CLAUDE.md lists the error kinds %q, the code %q", kinds, expression.ErrorKinds())
	}
	if !strings.Contains(guide, fmt.Sprintf("%d bytes", expression.MaxLength)) || !strings.Contains(guide, fmt.Sprintf("deeper than %d", expression.MaxDepth)) {
		t.Errorf("CLAUDE.md does not state the limits %d bytes and deeper than %d", expression.MaxLength, expression.MaxDepth)
	}
	cases := loadCases(t)
	names := map[string]bool{}
	for _, c := range cases.Parse {
		names[c.Name] = true
	}
	for _, c := range cases.Evaluate {
		names[c.Name] = true
	}
	cited := 0
	for _, line := range regexp.MustCompile("Cases: ((?:`[^`]+`,?\\s*)+)").FindAllStringSubmatch(strings.ReplaceAll(guide, "\n", " "), -1) {
		for _, name := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(line[1], -1) {
			cited++
			if !names[name[1]] {
				t.Errorf("CLAUDE.md cites the case %q, which does not exist", name[1])
			}
		}
	}
	if cited == 0 {
		t.Error("CLAUDE.md cites no case")
	}
}
