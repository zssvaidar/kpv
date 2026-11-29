package manifests

import (
	"strconv"
	"strings"
)

// goDirectives are the go.mod verbs; only require is reported, the others
// are read past.
var goDirectives = map[string]bool{
	"module": true, "go": true, "toolchain": true, "require": true, "replace": true,
	"exclude": true, "retract": true, "tool": true, "godebug": true, "ignore": true,
}

// goToken is one token of a go.mod line: an identifier, a quoted string
// (unquoted), or ( or ).
type goToken struct {
	text   string
	quoted bool
}

// lexGoLine splits a go.mod line into its tokens and its // comment; ok is
// false for an unterminated or invalid quoted string.
func lexGoLine(line string) ([]goToken, string, bool) {
	var tokens []goToken
	for i := 0; i < len(line); {
		c := line[i]
		switch {
		case isSpace(c) || c == '\r':
			i++
		case strings.HasPrefix(line[i:], "//"):
			return tokens, strings.TrimSpace(line[i+2:]), true
		case c == '(' || c == ')':
			tokens = append(tokens, goToken{text: line[i : i+1]})
			i++
		case c == '"' || c == '`':
			end := i + 1
			for end < len(line) && line[end] != c {
				if c == '"' && line[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(line) {
				return nil, "", false
			}
			text, err := strconv.Unquote(line[i : end+1])
			if err != nil {
				return nil, "", false
			}
			tokens = append(tokens, goToken{text: text, quoted: true})
			i = end + 1
		default:
			end := i
			for end < len(line) && !isSpace(line[end]) && !strings.ContainsRune("\r\"`()", rune(line[end])) &&
				!strings.HasPrefix(line[end:], "//") {
				end++
			}
			tokens = append(tokens, goToken{text: line[i:end]})
			i = end
		}
	}
	return tokens, "", true
}

func isGoPunct(token goToken, text string) bool { return !token.quoted && token.text == text }

// goIndirect is whether a require's comment marks it // indirect, as the go
// command reads it.
func goIndirect(comment string) bool {
	return comment == "indirect" || strings.HasPrefix(comment, "indirect;")
}

// parseGoMod reads the module paths of every require, on one line or in a
// block, quoted or not, with whether each is // indirect. The other
// directives are read past. ok is false for a line it cannot read: an
// unknown directive, a require that is not a path and a version, a stray
// parenthesis, a bad quoted string, or a block never closed.
func parseGoMod(text string) ([]Dependency, bool) {
	var out []Dependency
	require := func(tokens []goToken, comment string) bool {
		if len(tokens) != 2 || tokens[0].text == "" || tokens[1].text == "" ||
			isGoPunct(tokens[0], "(") || isGoPunct(tokens[0], ")") ||
			isGoPunct(tokens[1], "(") || isGoPunct(tokens[1], ")") {
			return false
		}
		out = append(out, Dependency{Name: tokens[0].text, Indirect: goIndirect(comment)})
		return true
	}
	block := ""
	for _, line := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		tokens, comment, ok := lexGoLine(line)
		if !ok {
			return nil, false
		}
		if len(tokens) == 0 {
			continue
		}
		if block != "" {
			switch {
			case len(tokens) == 1 && isGoPunct(tokens[0], ")"):
				block = ""
			case block == "require":
				if !require(tokens, comment) {
					return nil, false
				}
			}
			continue
		}
		verb := tokens[0]
		if verb.quoted || !goDirectives[verb.text] {
			return nil, false
		}
		rest := tokens[1:]
		switch {
		case len(rest) == 1 && isGoPunct(rest[0], "("):
			block = verb.text
		case len(rest) == 2 && isGoPunct(rest[0], "(") && isGoPunct(rest[1], ")"):
		case verb.text == "require":
			if !require(rest, comment) {
				return nil, false
			}
		}
	}
	if block != "" {
		return nil, false
	}
	return out, true
}
