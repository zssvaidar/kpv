package predeploy

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// Input is the opened pipeline document a check runs over.
type Input struct {
	// JSON is the pipeline as a JSON document (catalog.Document.JSON): the
	// bytes pipeline.Validate checks and the pipeline model is decoded
	// from. An empty document has no findings.
	JSON []byte
}

// Check reports every finding for input: schema findings first, ordered
// by instance location then keyword location, then the required-
// configuration findings in step order. A nil or empty result means the
// pipeline is clean; warnings may be returned while the deploy proceeds.
func Check(ctx context.Context, input Input) []Finding {
	_ = ctx
	findings := make([]Finding, 0)
	if len(input.JSON) == 0 {
		return findings
	}
	document, decoded := decodeDocument(input.JSON)
	findings = append(findings, schemaFindings(input.JSON, document)...)
	if decoded {
		findings = append(findings, requiredConfigFindings(document)...)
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
// the pipeline schema states, the same list the generators refuse during
// generation, in step order: a custom-code step without customCode, a
// custom-code step with an empty entrypoint, and a validate step routing
// invalid messages to a dead-letter topic without naming one.
func requiredConfigFindings(document map[string]any) []Finding {
	steps, ok := document["processingSteps"].([]any)
	if !ok {
		return nil
	}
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
		configuration, _ := step["configuration"].(map[string]any)
		switch typ, _ := step["type"].(string); typ {
		case "customCode":
			if customCode, ok := step["customCode"]; !ok || customCode == nil {
				appendFinding(messageNoCustomCode)
			}
			if entrypoint, ok := configuration["entrypoint"].(string); ok && entrypoint == "" {
				appendFinding(messageNoEntrypoint)
			}
		case "validate":
			if onInvalid, _ := configuration["onInvalid"].(string); onInvalid == "deadLetter" {
				if topic, ok := configuration["deadLetterTopic"].(string); !ok || topic == "" {
					appendFinding(messageNoDeadLetterTopic)
				}
			}
		}
	}
	return findings
}
