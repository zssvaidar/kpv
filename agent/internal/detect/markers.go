package detect

import (
	"regexp"
	"strings"
)

// marker is how a source file is seen to import one recognized client: a
// text match on its import lines, not a parse.
type marker struct {
	language Language
	// reason is the fixed sentence a candidate carries for it.
	reason  string
	imports func(text string) bool
}

// markers is one per client in manifests.Clients(), keyed by the table's
// name, written out in CLAUDE.md. markers_test.go fails when a client has
// none, or a marker no client.
var markers = map[string]marker{
	"confluent-kafka": {
		language: Python,
		reason:   "it imports confluent_kafka",
		imports:  importsConfluentKafka,
	},
	"@confluentinc/kafka-javascript": {
		language: TypeScript,
		reason:   "it imports @confluentinc/kafka-javascript",
		imports:  javascriptImport.MatchString,
	},
	"github.com/twmb/franz-go": {
		language: Go,
		reason:   "it imports github.com/twmb/franz-go",
		imports:  importsFranzGo,
	},
}

// importsConfluentKafka is a Python statement, at the start of a line or
// after a ;, that is "import confluent_kafka" (or a submodule of it, among
// other modules, with or without "as") or "from confluent_kafka import"
// (or from a submodule).
func importsConfluentKafka(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if hash := strings.IndexByte(line, '#'); hash >= 0 {
			line = line[:hash]
		}
		for _, statement := range strings.Split(line, ";") {
			statement = strings.TrimSpace(statement)
			if rest, ok := keyword(statement, "from"); ok {
				if isConfluentKafka(firstWord(rest)) {
					return true
				}
				continue
			}
			if rest, ok := keyword(statement, "import"); ok {
				for _, module := range strings.Split(rest, ",") {
					if isConfluentKafka(firstWord(module)) {
						return true
					}
				}
			}
		}
	}
	return false
}

// keyword is the rest of statement after word and whitespace, when it starts
// with that word.
func keyword(statement, word string) (string, bool) {
	rest, ok := strings.CutPrefix(statement, word)
	if !ok || rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

func firstWord(text string) string {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func isConfluentKafka(module string) bool {
	return module == "confluent_kafka" || strings.HasPrefix(module, "confluent_kafka.")
}

// javascriptImport is the package, or a path inside it, quoted after "from"
// (an import or export ... from), after "import" (a bare or dynamic import)
// or in a require(...) call.
var javascriptImport = regexp.MustCompile(
	`(?:\bfrom\s*|\bimport\s*\(?\s*|\brequire\s*\(\s*)['"]@confluentinc/kafka-javascript(?:/[^'"\s]*)?['"]`)

// goImportPath is an import spec for the module's path or a package below it,
// with or without a name.
const goImportPath = `(?:[\p{L}_][\p{L}\p{N}_]*\s+|\.\s+)?"github\.com/twmb/franz-go(?:/[^"\s]*)?"`

var (
	goSingleImport = regexp.MustCompile(`(?m)^\s*import\s+` + goImportPath)
	goImportBlock  = regexp.MustCompile(`(?ms)^\s*import\s*\((.*?)\)`)
	goBlockSpec    = regexp.MustCompile(`(?m)^\s*` + goImportPath)
)

// importsFranzGo is an import declaration, single or a block, whose path is
// github.com/twmb/franz-go or starts github.com/twmb/franz-go/.
func importsFranzGo(text string) bool {
	if goSingleImport.MatchString(text) {
		return true
	}
	for _, block := range goImportBlock.FindAllStringSubmatch(text, -1) {
		if goBlockSpec.MatchString(block[1]) {
			return true
		}
	}
	return false
}
