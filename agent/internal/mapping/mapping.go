// Package mapping turns a parser's answer about one source file (#37) into a
// mapped pipeline the graph can draw (#42): each recognized stage becomes the
// block of its type, and every region the parser did not recognize, every gap
// between ranges that holds code, and every stage whose configuration makes no
// valid block, becomes an opaque unsupported-code block holding its source
// text byte for byte.
//
// Map is a pure transform. It is handed the result and the bytes the result
// was parsed from, reads no file and starts no process, and imports no agent
// package but internal/parser and internal/pipeline (source_test.go).
//
// The answer is the generated pipeline.MappedPipeline
// (schema/pipeline.schema.json $defs/mappedPipeline). Pipeline itself is
// untouched: a mapped pipeline may lack a source or a destination and may hold
// opaque blocks, so it is never written as a pipeline.yaml.
package mapping

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
	"golang.org/x/text/language"
	"golang.org/x/text/message"

	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// UnsupportedCode is the opaque block's type discriminator.
const UnsupportedCode = string(pipeline.UnsupportedCodeBlockTypeUnsupportedCode)

// blockDefinitions names, for each stage type a parser reports, the
// pipeline.schema.json definition its block is checked against.
var blockDefinitions = map[parser.ParserStageType]string{
	parser.ParserStageTypeKafkaSource:      "kafkaSourceBlock",
	parser.ParserStageTypeFilter:           "filterStep",
	parser.ParserStageTypeTransform:        "transformStep",
	parser.ParserStageTypeValidate:         "validateStep",
	parser.ParserStageTypeCustomCode:       "customCodeStep",
	parser.ParserStageTypeKafkaDestination: "kafkaDestinationBlock",
}

// Map maps result, parsed from source, onto graph blocks for a pipeline in
// lang. result must be one parser.Parser.Parse answered for exactly these
// bytes; a result whose reported ranges fall outside source, split a
// character or overlap is refused with an error, because no block could keep
// their text. The gaps withGaps mints between those ranges are not re-checked:
// on invalid UTF-8 source (which parser.Parse never hands on to Map) a minted
// gap range may split a character.
// A stage whose configuration makes no valid block never fails the mapping: it
// becomes an opaque block with a warning saying why.
//
// No code is left out: a maximal gap between the ranges a parser answered
// that holds a non-whitespace rune becomes an opaque block of its own, so a
// function a parser skipped is drawn rather than silently dropped (#96,
// decision (a)).
//
// The same input always maps to the same blocks, ids and ranges. Ids are the
// block's type and its ordinal among the blocks of that type, in source order:
// kafkaSource-1, filter-1, filter-2, unsupportedCode-1.
func Map(result *parser.Result, source []byte, lang pipeline.Language) (*pipeline.MappedPipeline, error) {
	if result == nil {
		return nil, errors.New("mapping: no parser result")
	}
	if !validLanguage(lang) {
		return nil, fmt.Errorf("mapping: unknown language %q", lang)
	}

	mapped := &pipeline.MappedPipeline{
		Language: lang,
		Blocks:   []pipeline.MappedBlock{},
		Warnings: make([]pipeline.MappedWarning, 0, len(result.Warnings)),
	}
	for _, warning := range result.Warnings {
		carried := pipeline.MappedWarning{Message: warning.Message}
		if warning.Range != nil {
			if err := checkRange(*warning.Range, source); err != nil {
				return nil, fmt.Errorf("mapping: warning %q: %w", warning.Message, err)
			}
			carried.Range = &pipeline.BlockRange{Start: warning.Range.Start, End: warning.Range.End}
		}
		mapped.Warnings = append(mapped.Warnings, carried)
	}
	if result.Status == parser.ParserStatusUnparseable {
		return mapped, nil
	}

	regions, err := orderedRegions(result, source)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	nextID := func(blockType string) pipeline.Identifier {
		counts[blockType]++
		return pipeline.Identifier(blockType + "-" + strconv.Itoa(counts[blockType]))
	}
	var own []pipeline.MappedWarning
	for _, region := range withGaps(regions, source) {
		span := pipeline.BlockRange{Start: region.span.Start, End: region.span.End}
		if region.stage != nil {
			block, why := stageBlock(*region.stage)
			if why == "" {
				block["id"] = string(nextID(string(region.stage.Type)))
				mapped.Blocks = append(mapped.Blocks, pipeline.MappedBlock{Block: block, Range: span})
				continue
			}
			id := nextID(UnsupportedCode)
			mapped.Blocks = append(mapped.Blocks, pipeline.MappedBlock{
				Block: opaque(id, source, span, ""),
				Range: span,
			})
			own = append(own, pipeline.MappedWarning{
				Message: fmt.Sprintf("The %s stage at bytes %d to %d makes no valid %s block, so it is kept as unsupported code: %s",
					region.stage.Type, span.Start, span.End, region.stage.Type, why),
				Range:   &pipeline.BlockRange{Start: span.Start, End: span.End},
				BlockID: &id,
			})
			continue
		}
		mapped.Blocks = append(mapped.Blocks, pipeline.MappedBlock{
			Block: opaque(nextID(UnsupportedCode), source, span, region.reason),
			Range: span,
		})
	}
	mapped.Warnings = append(mapped.Warnings, own...)
	return mapped, nil
}

func validLanguage(lang pipeline.Language) bool {
	switch lang {
	case pipeline.LanguagePython, pipeline.LanguageTypescript, pipeline.LanguageGo:
		return true
	}
	return false
}

// region is one stage or one unrecognized region of the source.
type region struct {
	span   parser.ParserRange
	stage  *parser.ParserStage
	reason string
}

// orderedRegions puts the stages and the unrecognized regions in one list in
// source order, refusing a range no block could keep the text of.
func orderedRegions(result *parser.Result, source []byte) ([]region, error) {
	regions := make([]region, 0, len(result.Stages)+len(result.Unrecognized))
	for index := range result.Stages {
		regions = append(regions, region{span: result.Stages[index].Range, stage: &result.Stages[index]})
	}
	for _, unrecognized := range result.Unrecognized {
		reason := ""
		if unrecognized.Reason != nil {
			reason = *unrecognized.Reason
		}
		regions = append(regions, region{span: unrecognized.Range, reason: reason})
	}
	sort.SliceStable(regions, func(i, j int) bool { return regions[i].span.Start < regions[j].span.Start })
	for index, current := range regions {
		if err := checkRange(current.span, source); err != nil {
			return nil, fmt.Errorf("mapping: %w", err)
		}
		if index > 0 && regions[index-1].span.End > current.span.Start {
			return nil, fmt.Errorf("mapping: ranges %d..%d and %d..%d overlap",
				regions[index-1].span.Start, regions[index-1].span.End, current.span.Start, current.span.End)
		}
	}
	return regions, nil
}

// withGaps adds an unrecognized region for each maximal gap between the
// ordered regions — before the first, between two successive ones, and after
// the last — that holds a rune which is not whitespace, so that code no
// parser range covers is drawn as an opaque block instead of belonging to no
// block at all (#96, decision (a), settled 2026-12-13). The gap is taken
// whole, byte for byte, surrounding whitespace included. A gap of whitespace
// alone becomes no block, so the newlines between stages add nothing.
//
// The regions are already ordered and checked, so each gap's bounds are the
// checked end of one region and the checked start of the next, or the start
// and end of the source as minted here; withGaps does not re-check them. On
// invalid UTF-8 a minted gap range may split a character, though the harness
// refuses invalid UTF-8 source, so a result from parser.Parse never reaches
// Map with it.
func withGaps(regions []region, source []byte) []region {
	placed := make([]region, 0, 2*len(regions)+1)
	at := 0
	for _, current := range regions {
		if holdsCode(source[at:current.span.Start]) {
			placed = append(placed, region{span: parser.ParserRange{Start: at, End: current.span.Start}})
		}
		placed = append(placed, current)
		at = current.span.End
	}
	if holdsCode(source[at:]) {
		placed = append(placed, region{span: parser.ParserRange{Start: at, End: len(source)}})
	}
	return placed
}

// holdsCode answers whether gap holds a rune that unicode.IsSpace does not
// call whitespace. Bytes that are not valid UTF-8 decode to U+FFFD, which is
// not whitespace, so such a gap is kept in a block rather than dropped; what
// its sourceText then says is #114's rule, not this one's.
func holdsCode(gap []byte) bool {
	for len(gap) > 0 {
		character, width := utf8.DecodeRune(gap)
		if !unicode.IsSpace(character) {
			return true
		}
		gap = gap[width:]
	}
	return false
}

func checkRange(span parser.ParserRange, source []byte) error {
	if span.Start < 0 || span.Start >= span.End || span.End > len(source) {
		return fmt.Errorf("range %d..%d is not inside the %d-byte source", span.Start, span.End, len(source))
	}
	if !boundary(source, span.Start) || !boundary(source, span.End) {
		return fmt.Errorf("range %d..%d splits a character", span.Start, span.End)
	}
	return nil
}

func boundary(source []byte, offset int) bool {
	return offset == len(source) || utf8.RuneStart(source[offset])
}

// opaque is the unsupported-code block of span, holding its bytes exactly.
func opaque(id pipeline.Identifier, source []byte, span pipeline.BlockRange, reason string) *pipeline.UnsupportedCodeBlock {
	block := &pipeline.UnsupportedCodeBlock{
		ID:         id,
		Type:       pipeline.UnsupportedCodeBlockTypeUnsupportedCode,
		SourceText: string(source[span.Start:span.End]),
	}
	if reason != "" {
		block.Reason = &reason
	}
	return block
}

// stageBlock makes the block a stage describes: its configuration with the
// stage's type added and a placeholder id, checked against the block's
// definition in pipeline.schema.json. It answers why, in a sentence, when the
// configuration makes no valid block. The caller sets the real id.
func stageBlock(stage parser.ParserStage) (map[string]any, string) {
	definition, known := blockDefinitions[stage.Type]
	if !known {
		return nil, fmt.Sprintf("%q is not a block type", stage.Type)
	}
	for _, added := range []string{"type", "id"} {
		if _, present := stage.Configuration[added]; present {
			return nil, fmt.Sprintf("its configuration holds %q, which the mapping adds", added)
		}
	}
	// A copy through JSON, so the block shares nothing with the result and
	// keeps every number as the json.Number the parser answered.
	encoded, err := json.Marshal(map[string]any(stage.Configuration))
	if err != nil {
		return nil, fmt.Sprintf("its configuration cannot be encoded: %v", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	block := map[string]any{}
	if err := decoder.Decode(&block); err != nil {
		return nil, fmt.Sprintf("its configuration cannot be decoded: %v", err)
	}
	block["type"] = string(stage.Type)
	block["id"] = "placeholder"

	schemas, err := blockSchemas()
	if err != nil {
		return nil, fmt.Sprintf("the pipeline schema did not compile: %v", err)
	}
	if err := schemas[definition].Validate(block); err != nil {
		var invalid *jsonschema.ValidationError
		if !errors.As(err, &invalid) {
			return nil, fmt.Sprintf("it could not be checked: %v", err)
		}
		return nil, strings.Join(problems(invalid, nil), "; ")
	}
	return block, ""
}

const schemaID = "https://github.com/zssvaidar/kpv/schema/pipeline.schema.json"

// blockSchemas compiles each block definition of the embedded pipeline schema
// once.
var blockSchemas = sync.OnceValues(func() (map[string]*jsonschema.Schema, error) {
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(pipeline.SchemaJSON()))
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(schemaID, document); err != nil {
		return nil, err
	}
	compiled := make(map[string]*jsonschema.Schema, len(blockDefinitions))
	for _, definition := range blockDefinitions {
		schema, err := compiler.Compile(schemaID + "#/$defs/" + definition)
		if err != nil {
			return nil, err
		}
		compiled[definition] = schema
	}
	return compiled, nil
})

var englishPrinter = message.NewPrinter(language.English)

// problems flattens the validator's error tree into sorted, unique
// "<pointer into the block>: <message>" lines, so the same configuration
// always gets the same warning.
func problems(e *jsonschema.ValidationError, out []string) []string {
	_, indirection := e.ErrorKind.(*kind.Reference)
	if !indirection && len(e.Causes) == 0 {
		where := "/"
		if len(e.InstanceLocation) > 0 {
			escaped := make([]string, len(e.InstanceLocation))
			for index, token := range e.InstanceLocation {
				escaped[index] = strings.ReplaceAll(strings.ReplaceAll(token, "~", "~0"), "/", "~1")
			}
			where = "/" + strings.Join(escaped, "/")
		}
		out = append(out, where+": "+e.ErrorKind.LocalizedString(englishPrinter))
	}
	for _, cause := range e.Causes {
		out = problems(cause, out)
	}
	sort.Strings(out)
	unique := out[:0]
	for index, line := range out {
		if index == 0 || line != out[index-1] {
			unique = append(unique, line)
		}
	}
	return unique
}
