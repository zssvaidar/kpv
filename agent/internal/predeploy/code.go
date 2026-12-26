package predeploy

import (
	"context"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// parserFailurePrefixes are the first warnings a parser answers when it
// failed itself on a file, as opposed to finding a syntax error in it: a
// Python or Node exception while parsing or walking the tree (nesting deep
// enough to exhaust the parser, which valid code can do), Go's recovered
// panic or failure without a position, and the TypeScript type stripper
// changing the code's length. Each comes with status unparseable, although
// the file may be valid, so it is a warning that the check could not run,
// never a syntax error. They are the parsers' own sentences
// (pythonparser/sidecar.py, tsparser/sidecar.mjs, goparser/document.go).
var parserFailurePrefixes = []string{
	"Python could not parse this file (",
	"Node could not parse this file (",
	"Go could not parse this file (",
	"Stripping the TypeScript types moved the code",
}

// codeOutcome is what one custom-code file came to: the finding every step
// naming it gets, or none.
type codeOutcome struct {
	found   bool
	level   Level
	kind    Kind
	message string
}

// customCodeFindings reads and parses the file each custom-code step names
// and answers its findings in step order. Only a customCode step with a
// non-empty string customCode.path is checked, and a path no generator
// takes is left to its requiredConfig finding and not read. Each distinct path is read
// and parsed once, and every step naming it gets its own finding. Nothing
// is checked, and nothing says so, when read is nil. Once ctx is done,
// nothing more is read or parsed, and every step not yet checked gets the
// syntaxUnchecked warning. The code is parsed, never run, imported or
// built.
func customCodeFindings(ctx context.Context, document map[string]any, read func(string) ([]byte, error), parsers map[pipeline.Language]*parser.Parser) []Finding {
	if read == nil {
		return nil
	}
	steps, ok := document["processingSteps"].([]any)
	if !ok {
		return nil
	}
	language, _ := document["language"].(string)
	codeParser := parsers[pipeline.Language(language)]
	outcomes := map[string]codeOutcome{}
	findings := make([]Finding, 0)
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if typ, _ := step["type"].(string); typ != "customCode" {
			continue
		}
		path := referencePath(step)
		if path == "" || referenceProblem(path, language) != "" {
			continue
		}
		outcome, checked := outcomes[path]
		if !checked {
			if ctx.Err() != nil {
				outcome = unchecked()
			} else {
				outcome = checkCode(ctx, path, read, codeParser)
				outcomes[path] = outcome
			}
		}
		if outcome.found {
			findings = append(findings, Finding{
				Level: outcome.level, Kind: outcome.kind, BlockID: blockIDOf(step), Message: outcome.message,
			})
		}
	}
	return findings
}

// checkCode reads one file and parses it with codeParser.
func checkCode(ctx context.Context, path string, read func(string) ([]byte, error), codeParser *parser.Parser) codeOutcome {
	source, err := read(path)
	if err != nil {
		return codeOutcome{found: true, level: LevelError, kind: KindSource, message: readMessage(err)}
	}
	if codeParser == nil || ctx.Err() != nil {
		return unchecked()
	}
	result, err := codeParser.Parse(ctx, source)
	if err != nil || result == nil {
		return unchecked()
	}
	if result.Status != parser.ParserStatusUnparseable {
		return codeOutcome{}
	}
	if len(result.Warnings) > 0 && parserFailed(result.Warnings[0].Message) {
		return unchecked()
	}
	return codeOutcome{found: true, level: LevelError, kind: KindSyntax, message: messageSyntax}
}

// unchecked is the warning for a file whose syntax check could not run. It
// must not read as a pass.
func unchecked() codeOutcome {
	return codeOutcome{found: true, level: LevelWarning, kind: KindSyntaxUnchecked, message: messageSyntaxUnchecked}
}

// parserFailed reports whether warning is a parser's own failure rather
// than a syntax error in the file (parserFailurePrefixes).
func parserFailed(warning string) bool {
	for _, prefix := range parserFailurePrefixes {
		if strings.HasPrefix(warning, prefix) {
			return true
		}
	}
	return false
}

// readMessage chooses the sentence for a read error by its catalog kind,
// never by its text.
func readMessage(err error) string {
	switch catalog.KindOf(err) {
	case catalog.KindNotFound:
		return messageSourceNotFound
	case catalog.KindLink:
		return messageSourceLink
	case catalog.KindNotRegularFile:
		return messageSourceNotRegularFile
	case catalog.KindTooLarge:
		return messageSourceTooLarge
	case catalog.KindNotText:
		return messageSourceNotText
	case catalog.KindReserved:
		return messageSourceReserved
	default:
		return messageSourceUnreadable
	}
}
