package expression_test

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/expression"
)

// Every expression and field path already written in the shared pipeline
// fixtures and #89's runtime cases parses.
func TestEveryExistingExpressionAndFieldPathParses(t *testing.T) {
	t.Parallel()
	for _, file := range []string{
		"../../../schema/fixtures/pipelines.json",
		"../runtimecontract/testdata/cases.json",
	} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var document any
		if err := json.Unmarshal(raw, &document); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		expressions, paths := 0, 0
		var walk func(v any, where string)
		walk = func(v any, where string) {
			switch v := v.(type) {
			case map[string]any:
				for key, member := range v {
					text, isString := member.(string)
					switch {
					case isString && key == "expression":
						expressions++
						if _, err := expression.ParseExpression(text); err != nil {
							t.Errorf("%s %s/expression %q: %v", file, where, text, err)
						}
					case isString && (key == "targetField" || key == "field"):
						paths++
						if _, err := expression.ParseFieldPath(text); err != nil {
							t.Errorf("%s %s/%s %q: %v", file, where, key, text, err)
						}
					default:
						walk(member, where+"/"+key)
					}
				}
			case []any:
				for _, member := range v {
					walk(member, where+"/[]")
				}
			}
		}
		walk(document, "")
		if expressions == 0 || paths == 0 {
			t.Errorf("%s: found %d expressions and %d field paths, so this test reads the wrong file", file, expressions, paths)
		}
	}
}

// A parse error never holds any of the text.
func TestAParseErrorHoldsNoneOfTheText(t *testing.T) {
	t.Parallel()
	const canary = "zqxcanary"
	for _, text := range []string{
		canary + " ==", "'" + canary, "'" + canary + "\n'", "'\\" + canary + "'", canary + "." + "true",
		canary + " " + canary, "(" + canary, canary + " < 1 < 2", canary + "%", canary + strings.Repeat(" ", expression.MaxLength),
	} {
		_, err := expression.ParseExpression(text)
		var parseErr *expression.ParseError
		if !errors.As(err, &parseErr) {
			t.Fatalf("%q parsed", text)
		}
		if strings.Contains(err.Error(), canary) || strings.Contains(string(parseErr.Message), canary) {
			t.Errorf("the error for %q holds the text: %v", text, err)
		}
	}
	_, err := expression.ParseFieldPath(canary + "+")
	if err == nil || strings.Contains(err.Error(), canary) {
		t.Errorf("field path error %v", err)
	}
}

// A validation rule's field is present when it resolves to a member,
// whatever the member holds (#89).
func TestResolveSaysWhetherAMemberIsPresent(t *testing.T) {
	t.Parallel()
	payload := map[string]any{
		"a":        nil,
		"customer": map[string]any{"id": 7.0, "tags": []any{"x"}},
		"s":        "text",
	}
	for _, c := range []struct {
		path    string
		payload any
		value   any
		present bool
	}{
		{"a", payload, nil, true},
		{"customer.id", payload, 7.0, true},
		{"customer.tags", payload, []any{"x"}, true},
		{"customer.missing", payload, nil, false},
		{"a.b", payload, nil, false},
		{"s.length", payload, nil, false},
		{"customer.tags.x", payload, nil, false},
		{"missing", payload, nil, false},
		{"id", "id", nil, false},
		{"id", nil, nil, false},
	} {
		path, err := expression.ParseFieldPath(c.path)
		if err != nil {
			t.Fatal(err)
		}
		value, present := expression.Resolve(path, c.payload)
		if present != c.present || !reflect.DeepEqual(value, c.value) {
			t.Errorf("Resolve(%s) = %v, %v; want %v, %v", c.path, value, present, c.value, c.present)
		}
	}
}

// Nothing deeper or longer than the limits reaches the recursion: a very
// long run of openers is refused, not a stack overflow.
func TestTheLimitsStopTheRecursion(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		strings.Repeat("(", expression.MaxLength),
		strings.Repeat("!", expression.MaxLength),
		strings.Repeat("-", expression.MaxLength-1) + "1",
		strings.Repeat("(", 1<<20),
	} {
		_, err := expression.ParseExpression(text)
		var parseErr *expression.ParseError
		if !errors.As(err, &parseErr) {
			t.Fatalf("a text of %d bytes parsed", len(text))
		}
		if parseErr.Message != expression.MsgTooDeep && parseErr.Message != expression.MsgTooLong {
			t.Errorf("a text of %d bytes: %v", len(text), err)
		}
	}
}
