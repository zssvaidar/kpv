package mapping_test

// The safety argument for the gap rule in mapping.go rests on an invariant
// stated nowhere a sidecar author would see it: every parser's region trim set
// must be a subset of the runes unicode.IsSpace calls whitespace. mapping's
// holdsCode scans a gap with unicode.IsSpace, so a trim set that trims a rune
// outside that subset lets a real parser drop a byte the mapping then mints a
// spurious unsupportedCode block for. The test below reads each sidecar's own
// trim definition from its source rather than a copied list that can drift
// independently.

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// outsideIsSpace is the trim set's runes that unicode.IsSpace rejects; an
// empty answer is the invariant holding.
func outsideIsSpace(trimSet []rune) []rune {
	var outside []rune
	for _, character := range trimSet {
		if !unicode.IsSpace(character) {
			outside = append(outside, character)
		}
	}
	return outside
}

var (
	pythonWhitespace = regexp.MustCompile(`(?m)^WHITESPACE\s*=\s*b"((?:[^"\\]|\\.)*)"\s*$`)
	pythonStripCall  = regexp.MustCompile(`\.(lstrip|rstrip|strip)\(([^)]*)\)`)
	tsWhitespace     = regexp.MustCompile(`const\s+kpvWhitespace\s*=\s*new\s+Set\(\[([^\]]*)\]\)`)
	tsNumber         = regexp.MustCompile(`0[xX][0-9a-fA-F]+|\d+`)
	jsTrimCall       = regexp.MustCompile(`\.(?:trim|trimStart|trimEnd)\(`)
)

// pythonTrimSet reads pythonparser's WHITESPACE byte literal and checks its
// trim calls still pass WHITESPACE rather than Python's bare str.strip(),
// which strips \x1c-\x1f that unicode.IsSpace rejects.
func pythonTrimSet(source string) ([]rune, error) {
	literal := pythonWhitespace.FindStringSubmatch(source)
	if literal == nil {
		return nil, errors.New("no WHITESPACE = b\"...\" literal found")
	}
	decoded, err := strconv.Unquote(`"` + literal[1] + `"`)
	if err != nil {
		return nil, fmt.Errorf("decode WHITESPACE literal %q: %w", literal[1], err)
	}
	trimSet := make([]rune, 0, len(decoded))
	for _, b := range []byte(decoded) {
		trimSet = append(trimSet, rune(b))
	}
	calls := pythonStripCall.FindAllStringSubmatch(source, -1)
	if len(calls) == 0 {
		return nil, errors.New("no lstrip/rstrip call found, so the trim set cannot be tied to the trimming")
	}
	for _, call := range calls {
		if strings.TrimSpace(call[2]) != "WHITESPACE" {
			return nil, fmt.Errorf("trim call %q does not pass WHITESPACE; a bare %s widens Python's trim set to \\x1c-\\x1f, which unicode.IsSpace rejects", call[0], call[1])
		}
	}
	return trimSet, nil
}

// typescriptTrimSet reads tsparser's kpvWhitespace Set literal and checks the
// trimming still consults it rather than String.prototype.trim().
func typescriptTrimSet(source string) ([]rune, error) {
	literal := tsWhitespace.FindStringSubmatch(source)
	if literal == nil {
		return nil, errors.New("no kpvWhitespace = new Set([...]) literal found")
	}
	numbers := tsNumber.FindAllString(literal[1], -1)
	if len(numbers) == 0 {
		return nil, fmt.Errorf("kpvWhitespace Set %q holds no numbers", literal[1])
	}
	trimSet := make([]rune, 0, len(numbers))
	for _, number := range numbers {
		value, err := strconv.ParseInt(number, 0, 32)
		if err != nil {
			return nil, fmt.Errorf("parse kpvWhitespace entry %q: %w", number, err)
		}
		trimSet = append(trimSet, rune(value))
	}
	if !strings.Contains(source, "kpvWhitespace.has(") {
		return nil, errors.New("kpvTrimmed no longer checks kpvWhitespace.has(...)")
	}
	if call := jsTrimCall.FindString(source); call != "" {
		return nil, fmt.Errorf("found %s, a bare JS trim that trims beyond kpvWhitespace", call)
	}
	return trimSet, nil
}

// goTrimSet reads goparser's isSpace byte comparisons: the rune literals in
// its body are the trim set.
func goTrimSet(source string) ([]rune, error) {
	file, err := parser.ParseFile(token.NewFileSet(), "document.go", source, 0)
	if err != nil {
		return nil, fmt.Errorf("parse document.go: %w", err)
	}
	var isSpace *ast.FuncDecl
	for _, declaration := range file.Decls {
		function, ok := declaration.(*ast.FuncDecl)
		if ok && function.Recv == nil && function.Name.Name == "isSpace" {
			isSpace = function
			break
		}
	}
	if isSpace == nil || isSpace.Body == nil {
		return nil, errors.New("no func isSpace declared")
	}
	var trimSet []rune
	var literalErr error
	ast.Inspect(isSpace.Body, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.CHAR || literalErr != nil {
			return literalErr == nil
		}
		value, err := strconv.Unquote(literal.Value)
		if err != nil {
			literalErr = fmt.Errorf("decode rune literal %s: %w", literal.Value, err)
			return false
		}
		for _, character := range value {
			trimSet = append(trimSet, character)
		}
		return true
	})
	if literalErr != nil {
		return nil, literalErr
	}
	if len(trimSet) == 0 {
		return nil, errors.New("isSpace holds no rune literals; this test reads its literal trim set")
	}
	return trimSet, nil
}

func TestEveryParsersTrimSetStaysWithinUnicodeIsSpace(t *testing.T) {
	t.Parallel()
	parsers := []struct {
		name string
		path string
		read func(string) ([]rune, error)
	}{
		{"pythonparser", "../pythonparser/sidecar.py", pythonTrimSet},
		{"tsparser", "../tsparser/sidecar.mjs", typescriptTrimSet},
		{"goparser", "../goparser/document.go", goTrimSet},
	}
	for _, sidecar := range parsers {
		t.Run(sidecar.name, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.FromSlash(sidecar.path))
			if err != nil {
				t.Fatalf("read %s: %v", sidecar.path, err)
			}
			trimSet, err := sidecar.read(string(raw))
			if err != nil {
				t.Fatalf("read %s's trim set: %v", sidecar.name, err)
			}
			for _, character := range outsideIsSpace(trimSet) {
				t.Errorf("%s trims %U (%q), which unicode.IsSpace rejects; a parser trimming a rune outside unicode.IsSpace lets mapping mint spurious gap blocks",
					sidecar.name, character, character)
			}
		})
	}
}

// The demonstrated regression is Python's bare str.strip(): it strips
// \x1c-\x1f, which unicode.IsSpace rejects, so a sidecar changing
// `piece.lstrip(WHITESPACE)` to `piece.lstrip()` silently widens its trim set
// past the invariant. The \x1c case stays here as a named negative example so
// the failure mode is visible and the check is proven not to pass vacuously.
func TestTheTrimSetInvariantRejectsTheControlCharacterStrip(t *testing.T) {
	t.Parallel()
	widened := []rune{' ', '\t', '\r', '\n', '\f', 0x1c}
	if outside := outsideIsSpace(widened); !reflect.DeepEqual(outside, []rune{0x1c}) {
		t.Errorf("a trim set widened to 0x1c reports %v outside unicode.IsSpace, want [0x1c]", outside)
	}

	const bareStrip = "WHITESPACE = b\" \\t\\r\\n\\f\"\n" +
		"def _trimmed(piece):\n" +
		"    return piece.lstrip(), piece.rstrip()\n"
	if _, err := pythonTrimSet(bareStrip); err == nil {
		t.Errorf("a python sidecar trimming with bare lstrip()/rstrip() was accepted, want a refusal because it strips \\x1c-\\x1f")
	}

	const widenedLiteral = "WHITESPACE = b\" \\t\\r\\n\\f\\x1c\"\n" +
		"piece.lstrip(WHITESPACE)\n" +
		"piece.rstrip(WHITESPACE)\n"
	trimSet, err := pythonTrimSet(widenedLiteral)
	if err != nil {
		t.Fatalf("read a python sidecar with \\x1c in WHITESPACE: %v", err)
	}
	if outside := outsideIsSpace(trimSet); !reflect.DeepEqual(outside, []rune{0x1c}) {
		t.Errorf("the python reader reports %v outside unicode.IsSpace for a literal holding \\x1c, want [0x1c]", outside)
	}
}
