package predeploy

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/expression"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// Input is the opened pipeline document a check runs over, and what the
// check needs to look past it: the connection refusals already answered,
// a reader for the custom-code files and a parser per language.
type Input struct {
	// JSON is the pipeline as a JSON document (catalog.Document.JSON): the
	// bytes pipeline.Validate checks and the pipeline model is decoded
	// from. An empty document has no findings.
	JSON []byte
	// What connectionenv.Mapping.Check answered.
	ConnectionProblems []*connectionenv.Error
	// Reads one custom-code file by its path in the pipeline. Nil: custom code is not checked
	// and no finding says so, so internal/deploy must always set it (deploy.New and run ensure it).
	ReadSource func(path string) ([]byte, error)
	// The parser for each pipeline language.
	Parsers map[pipeline.Language]*parser.Parser
}

// Check reports every finding for input: schema findings first, ordered
// by instance location then keyword location, then the required-
// configuration findings in step order (expressions and field paths that
// do not parse among them), then the connection findings in the order
// given, then the custom-code findings in step order. A nil or empty
// result means the pipeline is clean; warnings may be returned while the
// deploy proceeds.
//
// It opens no file and starts no process itself: custom code is read
// through input.ReadSource and parsed through input.Parsers, never run,
// imported or built. When ctx is done, no further file is read or parsed.
func Check(ctx context.Context, input Input) []Finding {
	findings := make([]Finding, 0)
	if len(input.JSON) == 0 {
		return findings
	}
	document, decoded := decodeDocument(input.JSON)
	findings = append(findings, schemaFindings(input.JSON, document)...)
	if decoded {
		findings = append(findings, requiredConfigFindings(document)...)
	}
	findings = append(findings, connectionFindings(input.ConnectionProblems)...)
	if decoded {
		findings = append(findings, customCodeFindings(ctx, document, input.ReadSource, input.Parsers)...)
	}
	return findings
}

// decodeDocument decodes the document as plain JSON for block attribution.
// A document that does not decode yields the schema's error instead;
// decoded reports whether the generic decode succeeded.
func decodeDocument(data []byte) (map[string]any, bool) {
	var document any
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, false
	}
	object, ok := document.(map[string]any)
	if !ok {
		return nil, true
	}
	return object, true
}

// schemaFindings runs the pipeline schema validation (pipeline.Parse
// reuses #2/#3's validator and its duplicate-identifier rule) and turns
// every failure into a fixed-sentence schema finding attributed through
// its instance location's JSON Pointer.
func schemaFindings(data []byte, document map[string]any) []Finding {
	_, _, err := pipeline.Parse(data)
	if err == nil {
		return nil
	}
	var problems pipeline.ValidationErrors
	if !errors.As(err, &problems) {
		return []Finding{{
			Level:   LevelError,
			Kind:    KindSchema,
			Message: messageSchemaUnchecked,
		}}
	}
	ordered := make(pipeline.ValidationErrors, len(problems))
	copy(ordered, problems)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].InstanceLocation != ordered[j].InstanceLocation {
			return ordered[i].InstanceLocation < ordered[j].InstanceLocation
		}
		return ordered[i].KeywordLocation < ordered[j].KeywordLocation
	})
	findings := make([]Finding, 0, len(ordered))
	seen := make(map[string]bool, len(ordered))
	for _, problem := range ordered {
		key := problem.InstanceLocation + "\x00" + problem.KeywordLocation
		if seen[key] {
			continue
		}
		seen[key] = true
		findings = append(findings, Finding{
			Level:   LevelError,
			Kind:    KindSchema,
			BlockID: blockIDFor(problem.InstanceLocation, document),
			Message: schemaMessage(problem.KeywordLocation),
		})
	}
	return findings
}

// schemaMessage maps a keyword location to its fixed sentence: the
// keyword alone decides the sentence, never the validator's text.
func schemaMessage(keywordLocation string) string {
	keyword := keywordLocation
	if at := strings.LastIndex(keyword, "/"); at >= 0 {
		keyword = keyword[at+1:]
	}
	switch keyword {
	case "required":
		return messageRequired
	case "type":
		return messageType
	case "enum":
		return messageEnum
	case "pattern":
		return messagePattern
	case "minLength":
		return messageMinLength
	case "maxLength":
		return messageMaxLength
	case "minimum":
		return messageMinimum
	case "maximum":
		return messageMaximum
	case "const":
		return messageConst
	case "minItems":
		return messageMinItems
	case "uniqueItems":
		return messageUniqueItems
	case "additionalProperties":
		return messageAdditional
	case "x-kpv-uniqueBy":
		return messageUniqueBy
	default:
		return messageSchema
	}
}

// blockIDFor names the block a schema error belongs to from its instance
// location: a pointer into source, destination or one processing step
// belongs to that block, and anything else (the root, runtime
// configuration, an unknown shape) belongs to no block.
func blockIDFor(pointer string, document map[string]any) *string {
	if document == nil || !strings.HasPrefix(pointer, "/") {
		return nil
	}
	tokens := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	for i := range tokens {
		tokens[i] = unescapePointerToken(tokens[i])
	}
	switch tokens[0] {
	case "source":
		return blockIDOf(document["source"])
	case "destination":
		return blockIDOf(document["destination"])
	case "processingSteps":
		if len(tokens) < 2 {
			return nil
		}
		index, err := strconv.Atoi(tokens[1])
		if err != nil || index < 0 {
			return nil
		}
		steps, ok := document["processingSteps"].([]any)
		if !ok || index >= len(steps) {
			return nil
		}
		return blockIDOf(steps[index])
	default:
		return nil
	}
}

// blockIDOf reads a block's non-empty id as a pointer, or nil when the
// block has none.
func blockIDOf(value any) *string {
	object, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	id, ok := object["id"].(string)
	if !ok || id == "" {
		return nil
	}
	return &id
}

// unescapePointerToken reverses RFC 6901's escaping of a reference token.
func unescapePointerToken(token string) string {
	return strings.ReplaceAll(strings.ReplaceAll(token, "~1", "/"), "~0", "~")
}

// requiredConfigFindings reports the required configuration beyond what
// the pipeline schema states, in step order. It is what the generators
// (internal/codegen/python, typescript and golang) would refuse later on
// a step the schema allows: a custom-code step without customCode, a
// customCode.path on any step that no generator takes (referenceProblem),
// an empty entrypoint or, in Go, one that is not exported, a validate step
// routing invalid messages to a dead-letter topic without naming one, and
// an expression or field path that does not parse (expressionFindings).
// This package imports no generator, so the rules are written again here;
// TestTheGeneratorsRefuseWhatRequiredConfigReports holds the two together.
func requiredConfigFindings(document map[string]any) []Finding {
	steps, ok := document["processingSteps"].([]any)
	if !ok {
		return nil
	}
	language, _ := document["language"].(string)
	findings := make([]Finding, 0)
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		blockID := blockIDOf(step)
		appendFinding := func(message string) {
			findings = append(findings, Finding{
				Level:   LevelError,
				Kind:    KindRequiredConfig,
				BlockID: blockID,
				Message: message,
			})
		}
		if message := referenceProblem(referencePath(step), language); message != "" {
			appendFinding(message)
		}
		configuration, _ := step["configuration"].(map[string]any)
		switch typ, _ := step["type"].(string); typ {
		case "customCode":
			if customCode, ok := step["customCode"]; !ok || customCode == nil {
				appendFinding(messageNoCustomCode)
			}
			if entrypoint, ok := configuration["entrypoint"].(string); ok {
				switch {
				case entrypoint == "":
					appendFinding(messageNoEntrypoint)
				case language == string(pipeline.LanguageGo) && !unicode.IsUpper(rune(entrypoint[0])):
					appendFinding(messageGoEntrypoint)
				}
			}
		case "validate":
			if onInvalid, _ := configuration["onInvalid"].(string); onInvalid == "deadLetter" {
				if topic, ok := configuration["deadLetterTopic"].(string); !ok || topic == "" {
					appendFinding(messageNoDeadLetterTopic)
				}
			}
		}
		for _, message := range expressionFindings(step) {
			appendFinding(message)
		}
	}
	return findings
}

// sourceExtensions is the extension a custom-code file needs in each
// language.
var sourceExtensions = map[string]string{
	string(pipeline.LanguagePython):     ".py",
	string(pipeline.LanguageTypescript): ".ts",
	string(pipeline.LanguageGo):         ".go",
}

// referencePath is the customCode.path of a step of any type, or "" when
// it has none that is a non-empty string.
func referencePath(step map[string]any) string {
	customCode, _ := step["customCode"].(map[string]any)
	name, _ := customCode["path"].(string)
	return name
}

// referenceProblem answers the sentence for a customCode.path every
// generator refuses, or "" for one they take: a path under generated/ or
// pipeline.yaml itself, ignoring letter case because the disk may, or a
// path without the language's extension. An empty path and an unknown
// language are the schema's findings.
func referenceProblem(name, language string) string {
	if name == "" {
		return ""
	}
	first, _, _ := strings.Cut(name, "/")
	extension, known := sourceExtensions[language]
	switch {
	case strings.EqualFold(first, "generated"):
		return messageGeneratedCode
	case strings.EqualFold(name, "pipeline.yaml"):
		return messagePipelineFile
	case known && path.Ext(name) != extension:
		return messageWrongExtension
	}
	return ""
}

// expressionFindings answers the sentences for one step's expressions and
// field paths that do not parse, at most one of each: a filter's
// expression, each transform mapping's expression and targetField, and
// each validate rule's field. Every generator parses these on every such
// step, so they are checked whatever else the step holds. A value that is
// missing, not a string or empty is the schema finding's, and is skipped.
func expressionFindings(step map[string]any) []string {
	configuration, _ := step["configuration"].(map[string]any)
	badExpression, badFieldPath := false, false
	expressionOf := func(object map[string]any, key string) {
		if text, ok := object[key].(string); ok && text != "" {
			if _, err := expression.ParseExpression(text); err != nil {
				badExpression = true
			}
		}
	}
	fieldPathOf := func(object map[string]any, key string) {
		if text, ok := object[key].(string); ok && text != "" {
			if _, err := expression.ParseFieldPath(text); err != nil {
				badFieldPath = true
			}
		}
	}
	switch typ, _ := step["type"].(string); typ {
	case "filter":
		expressionOf(configuration, "expression")
	case "transform":
		mappings, _ := configuration["mappings"].([]any)
		for _, raw := range mappings {
			if mapping, ok := raw.(map[string]any); ok {
				expressionOf(mapping, "expression")
				fieldPathOf(mapping, "targetField")
			}
		}
	case "validate":
		rules, _ := configuration["rules"].([]any)
		for _, raw := range rules {
			if rule, ok := raw.(map[string]any); ok {
				fieldPathOf(rule, "field")
			}
		}
	}
	var out []string
	if badExpression {
		out = append(out, messageBadExpression)
	}
	if badFieldPath {
		out = append(out, messageBadFieldPath)
	}
	return out
}
