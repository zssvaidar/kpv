package mapping_test

// The mapping is fed through parser.InProcess with fixed results, so every
// result it sees went through the harness's validation exactly as a real
// parser's would. No real parser is needed.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/zssvaidar/kpv/agent/internal/mapping"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// span is the range of the only occurrence of part in source, as contract
// JSON.
func span(t *testing.T, source, part string) string {
	t.Helper()
	if strings.Count(source, part) != 1 {
		t.Fatalf("%q occurs %d times in the source, want once", part, strings.Count(source, part))
	}
	start := strings.Index(source, part)
	return fmt.Sprintf(`{"start":%d,"end":%d}`, start, start+len(part))
}

// parse runs output through parser.InProcess for source, as a real parser's
// answer would be.
func parse(t *testing.T, source, output string) *parser.Result {
	t.Helper()
	fixed := parser.InProcess(func(context.Context, []byte) ([]byte, error) {
		return []byte(output), nil
	}, parser.Options{})
	result, err := fixed.Parse(context.Background(), []byte(source))
	if err != nil {
		t.Fatalf("the harness refused the fixed result: %v", err)
	}
	return result
}

func mapped(t *testing.T, source, output string, lang pipeline.Language) *pipeline.MappedPipeline {
	t.Helper()
	result := parse(t, source, output)
	got, err := mapping.Map(result, []byte(source), lang)
	if err != nil {
		t.Fatalf("Map: %v", err)
	}
	again, err := mapping.Map(parse(t, source, output), []byte(source), lang)
	if err != nil {
		t.Fatalf("Map again: %v", err)
	}
	if encode(t, got) != encode(t, again) {
		t.Fatalf("the same input mapped twice differently:\n%s\n%s", encode(t, got), encode(t, again))
	}
	holdsTheSchema(t, got)
	holdsTheRules(t, got, []byte(source))
	return got
}

func encode(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(encoded)
}

func mappedSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(pipeline.SchemaJSON()))
	if err != nil {
		t.Fatalf("decode the pipeline schema: %v", err)
	}
	const id = "https://github.com/zssvaidar/kpv/schema/pipeline.schema.json"
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(id, document); err != nil {
		t.Fatalf("add the pipeline schema: %v", err)
	}
	schema, err := compiler.Compile(id + "#/$defs/mappedPipeline")
	if err != nil {
		t.Fatalf("compile $defs/mappedPipeline: %v", err)
	}
	return schema
}

func holdsTheSchema(t *testing.T, got *pipeline.MappedPipeline) {
	t.Helper()
	document, err := jsonschema.UnmarshalJSON(strings.NewReader(encode(t, got)))
	if err != nil {
		t.Fatalf("decode the mapped pipeline: %v", err)
	}
	if err := mappedSchema(t).Validate(document); err != nil {
		t.Fatalf("the mapped pipeline fails $defs/mappedPipeline: %v\n%s", err, encode(t, got))
	}
}

var identifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,62}$`)

// blockView is a block as its JSON says it, whatever Go type holds it.
type blockView struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	SourceText string `json:"sourceText"`
}

func view(t *testing.T, block pipeline.MappedBlock) blockView {
	t.Helper()
	var seen blockView
	if err := json.Unmarshal([]byte(encode(t, block.Block)), &seen); err != nil {
		t.Fatalf("decode a block: %v", err)
	}
	return seen
}

// holdsTheRules checks what the schema cannot: unique identifier ids, source
// order without overlap, opaque text equal to the source bytes of its range,
// and the ranges joined with the bytes between them giving back the source.
func holdsTheRules(t *testing.T, got *pipeline.MappedPipeline, source []byte) {
	t.Helper()
	ids := map[string]bool{}
	var rebuilt []byte
	at := 0
	for index, block := range got.Blocks {
		seen := view(t, block)
		if !identifier.MatchString(seen.ID) {
			t.Errorf("block %d id %q is not an identifier", index, seen.ID)
		}
		if ids[seen.ID] {
			t.Errorf("block %d id %q is not unique", index, seen.ID)
		}
		ids[seen.ID] = true
		if block.Range.Start < at || block.Range.End <= block.Range.Start || block.Range.End > len(source) {
			t.Fatalf("block %d range %d..%d is out of order or outside the source", index, block.Range.Start, block.Range.End)
		}
		if seen.Type == mapping.UnsupportedCode && seen.SourceText != string(source[block.Range.Start:block.Range.End]) {
			t.Errorf("opaque block %d text %q, want the source bytes of its range %q",
				index, seen.SourceText, source[block.Range.Start:block.Range.End])
		}
		rebuilt = append(rebuilt, source[at:block.Range.Start]...)
		rebuilt = append(rebuilt, source[block.Range.Start:block.Range.End]...)
		at = block.Range.End
	}
	rebuilt = append(rebuilt, source[at:]...)
	if !bytes.Equal(rebuilt, source) {
		t.Errorf("the ranges and the bytes between them give back %q, want %q", rebuilt, source)
	}
}

func types(t *testing.T, got *pipeline.MappedPipeline) []string {
	t.Helper()
	out := make([]string, 0, len(got.Blocks))
	for _, block := range got.Blocks {
		seen := view(t, block)
		out = append(out, seen.Type+" "+seen.ID)
	}
	return out
}

const fullSource = "src = kafka_source(\"orders\")\nkeep = filter(\"paid\")\nrun = custom(\"handle\")\nsink = kafka_destination(\"billing\")\n"

func TestAFullyRecognizedFileMapsEveryStageOntoItsBlock(t *testing.T) {
	t.Parallel()
	output := `{"contract":1,"status":"parsed","stages":[
{"type":"kafkaDestination","range":` + span(t, fullSource, `sink = kafka_destination("billing")`) + `,"configuration":{"topic":"billing","connection":"local","acks":"1"}},
{"type":"kafkaSource","range":` + span(t, fullSource, `src = kafka_source("orders")`) + `,"configuration":{"topic":"orders","autoOffsetReset":"earliest"}},
{"type":"filter","range":` + span(t, fullSource, `keep = filter("paid")`) + `,"configuration":{"configuration":{"expression":"status == 'paid'"}}},
{"type":"customCode","range":` + span(t, fullSource, `run = custom("handle")`) + `,"configuration":{"configuration":{"entrypoint":"handle","timeoutMs":250},"customCode":{"path":"src/handle.py"}}}
],"unrecognized":[],"warnings":[]}`
	got := mapped(t, fullSource, output, pipeline.LanguagePython)

	want := []string{"kafkaSource kafkaSource-1", "filter filter-1", "customCode customCode-1", "kafkaDestination kafkaDestination-1"}
	if gotTypes := types(t, got); !reflect.DeepEqual(gotTypes, want) {
		t.Fatalf("blocks %v, want %v", gotTypes, want)
	}
	if got.Language != pipeline.LanguagePython || len(got.Warnings) != 0 {
		t.Errorf("language %q and warnings %v, want python and none", got.Language, got.Warnings)
	}
	// The configuration is the block's own properties; the mapping adds only
	// type and id, and keeps numbers as the parser wrote them.
	wantJSON := `{"configuration":{"entrypoint":"handle","timeoutMs":250},"customCode":{"path":"src/handle.py"},"id":"customCode-1","type":"customCode"}`
	if encoded := encode(t, got.Blocks[2].Block); encoded != wantJSON {
		t.Errorf("custom-code block %s, want %s", encoded, wantJSON)
	}
	wantSource := `{"autoOffsetReset":"earliest","id":"kafkaSource-1","topic":"orders","type":"kafkaSource"}`
	if encoded := encode(t, got.Blocks[0].Block); encoded != wantSource {
		t.Errorf("source block %s, want %s", encoded, wantSource)
	}
	if got.Blocks[3].Range != (pipeline.BlockRange{Start: 74, End: 109}) {
		t.Errorf("destination range %+v, want 74..109", got.Blocks[3].Range)
	}
}

const partialSource = "import os\r\nsrc = kafka_source(\"commandes\")  # é\nweird = do_magic(é)\t\nkeep = filter()\nshape = transform(\"x\")\nnamed = filter(\"a\")\nsink = kafka_destination(\"out\")"

func TestAPartiallyRecognizedFileKeepsOpaqueAndRecognizedBlocksInSourceOrder(t *testing.T) {
	t.Parallel()
	output := `{"contract":1,"status":"parsed","stages":[
{"type":"kafkaSource","range":` + span(t, partialSource, `src = kafka_source("commandes")  # é`) + `,"configuration":{"topic":"commandes"}},
{"type":"filter","range":` + span(t, partialSource, `keep = filter()`) + `,"configuration":{"configuration":{}}},
{"type":"transform","range":` + span(t, partialSource, `shape = transform("x")`) + `,"configuration":{"configuration":{"mappings":[{"targetField":"x","expression":"y"}]}}},
{"type":"filter","range":` + span(t, partialSource, `named = filter("a")`) + `,"configuration":{"id":"mine","configuration":{"expression":"a"}}},
{"type":"kafkaDestination","range":` + span(t, partialSource, `sink = kafka_destination("out")`) + `,"configuration":{"topic":"out"}}
],"unrecognized":[
{"range":` + span(t, partialSource, "weird = do_magic(é)\t\n") + `,"reason":"an unknown call"},
{"range":` + span(t, partialSource, "import os\r\n") + `}
],"warnings":[
{"message":"second","range":` + span(t, partialSource, "import os") + `},
{"message":"first, but written second"}
]}`
	got := mapped(t, partialSource, output, pipeline.LanguageGo)

	want := []string{
		"unsupportedCode unsupportedCode-1",
		"kafkaSource kafkaSource-1",
		"unsupportedCode unsupportedCode-2",
		"unsupportedCode unsupportedCode-3",
		"transform transform-1",
		"unsupportedCode unsupportedCode-4",
		"kafkaDestination kafkaDestination-1",
	}
	if gotTypes := types(t, got); !reflect.DeepEqual(gotTypes, want) {
		t.Fatalf("blocks %v, want %v", gotTypes, want)
	}

	// Each region's text is kept exactly, CRLF, tab and é included.
	opaque, ok := got.Blocks[2].Block.(*pipeline.UnsupportedCodeBlock)
	if !ok || opaque.SourceText != "weird = do_magic(é)\t\n" || opaque.Reason == nil || *opaque.Reason != "an unknown call" {
		t.Errorf("the unrecognized region became %s", encode(t, got.Blocks[2].Block))
	}
	if first := view(t, got.Blocks[0]); first.SourceText != "import os\r\n" {
		t.Errorf("the first region's text %q, want %q", first.SourceText, "import os\r\n")
	}

	// The parser's warnings come first, unchanged and in order, then one for
	// each stage that made no block, naming the block it became.
	if len(got.Warnings) != 4 {
		t.Fatalf("warnings %s, want 4", encode(t, got.Warnings))
	}
	if got.Warnings[0].Message != "second" || got.Warnings[0].Range == nil || *got.Warnings[0].Range != (pipeline.BlockRange{Start: 0, End: 9}) ||
		got.Warnings[0].BlockID != nil {
		t.Errorf("first warning %s, want the parser's first unchanged", encode(t, got.Warnings[0]))
	}
	if got.Warnings[1].Message != "first, but written second" || got.Warnings[1].Range != nil {
		t.Errorf("second warning %s, want the parser's second unchanged", encode(t, got.Warnings[1]))
	}
	for index, wantBlock := range map[int]int{2: 3, 3: 5} {
		warning := got.Warnings[index]
		if warning.BlockID == nil || string(*warning.BlockID) != view(t, got.Blocks[wantBlock]).ID ||
			warning.Range == nil || *warning.Range != got.Blocks[wantBlock].Range {
			t.Errorf("warning %d %s, want it to name block %d", index, encode(t, warning), wantBlock)
		}
		if !strings.Contains(warning.Message, "filter") {
			t.Errorf("warning %d %q does not say which stage", index, warning.Message)
		}
	}
	if !strings.Contains(got.Warnings[2].Message, "expression") {
		t.Errorf("the missing expression is not said: %q", got.Warnings[2].Message)
	}
	if !strings.Contains(got.Warnings[3].Message, `"id"`) {
		t.Errorf("a configuration holding id is not said: %q", got.Warnings[3].Message)
	}
}

const opaqueSource = "#!/usr/bin/env python3\n# nothing kpv knows\nprint(\"héllo\")\n"

func TestAnEntirelyOpaqueFileStillMapsWithoutASourceOrDestination(t *testing.T) {
	t.Parallel()
	output := `{"contract":1,"status":"parsed","stages":[],"unrecognized":[
{"range":{"start":0,"end":` + fmt.Sprint(len(opaqueSource)) + `},"reason":"no pipeline here"}],"warnings":[]}`
	got := mapped(t, opaqueSource, output, pipeline.LanguageTypescript)
	if gotTypes := types(t, got); !reflect.DeepEqual(gotTypes, []string{"unsupportedCode unsupportedCode-1"}) {
		t.Fatalf("blocks %v, want one opaque block", gotTypes)
	}
	if view(t, got.Blocks[0]).SourceText != opaqueSource {
		t.Errorf("the opaque text is not the whole source")
	}
}

func TestAnUnparseableResultHasNoBlocksAndKeepsItsWarnings(t *testing.T) {
	t.Parallel()
	output := `{"contract":1,"status":"unparseable","stages":[],"unrecognized":[{"range":{"start":0,"end":5}}],
"warnings":[{"message":"syntax error","range":{"start":3,"end":5}},{"message":"giving up"}]}`
	got := mapped(t, opaqueSource, output, pipeline.LanguagePython)
	if len(got.Blocks) != 0 {
		t.Errorf("blocks %s, want none", encode(t, got.Blocks))
	}
	want := `[{"message":"syntax error","range":{"end":5,"start":3}},{"message":"giving up"}]`
	if encoded := encode(t, got.Warnings); encoded != want {
		t.Errorf("warnings %s, want %s", encoded, want)
	}
	if encoded := encode(t, got); !strings.Contains(encoded, `"blocks":[]`) {
		t.Errorf("blocks is not an empty list: %s", encoded)
	}
}

func TestEveryBadConfigurationBecomesAnOpaqueBlockWithAWarning(t *testing.T) {
	t.Parallel()
	const source = "stage()"
	for name, stage := range map[string]string{
		"missing topic":        `{"type":"kafkaSource","configuration":{}}`,
		"unknown property":     `{"type":"kafkaDestination","configuration":{"topic":"t","password":"x"}}`,
		"type in it":           `{"type":"kafkaSource","configuration":{"topic":"t","type":"kafkaSource"}}`,
		"wrong value type":     `{"type":"customCode","configuration":{"configuration":{"entrypoint":"f","timeoutMs":"soon"}}}`,
		"not an expression":    `{"type":"filter","configuration":{"configuration":{"expression":""}}}`,
		"bad custom code path": `{"type":"validate","configuration":{"configuration":{"rules":[{"field":"a"}],"onInvalid":"drop"},"customCode":{"path":"../x"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			withRange := strings.Replace(stage, `"configuration"`, `"range":{"start":0,"end":7},"configuration"`, 1)
			output := `{"contract":1,"status":"parsed","stages":[` + withRange + `],"unrecognized":[],"warnings":[]}`
			got := mapped(t, source, output, pipeline.LanguageGo)
			if gotTypes := types(t, got); !reflect.DeepEqual(gotTypes, []string{"unsupportedCode unsupportedCode-1"}) {
				t.Fatalf("blocks %v, want one opaque block", gotTypes)
			}
			if len(got.Warnings) != 1 || got.Warnings[0].BlockID == nil {
				t.Fatalf("warnings %s, want one naming the block", encode(t, got.Warnings))
			}
		})
	}
}

func TestMapRefusesWhatNoBlockCouldKeep(t *testing.T) {
	t.Parallel()
	source := []byte("ab")
	region := func(start, end int) parser.ParserUnrecognizedRegion {
		return parser.ParserUnrecognizedRegion{Range: parser.ParserRange{Start: start, End: end}}
	}
	valid := &parser.Result{Contract: 1, Status: parser.ParserStatusParsed}
	for name, call := range map[string]func() error{
		"no result": func() error { _, err := mapping.Map(nil, source, pipeline.LanguageGo); return err },
		"unknown language": func() error {
			_, err := mapping.Map(valid, source, "cobol")
			return err
		},
		"outside the source": func() error {
			_, err := mapping.Map(&parser.Result{Status: parser.ParserStatusParsed,
				Unrecognized: []parser.ParserUnrecognizedRegion{region(0, 3)}}, source, pipeline.LanguageGo)
			return err
		},
		"overlapping": func() error {
			_, err := mapping.Map(&parser.Result{Status: parser.ParserStatusParsed,
				Unrecognized: []parser.ParserUnrecognizedRegion{region(0, 2), region(1, 2)}}, source, pipeline.LanguageGo)
			return err
		},
		"splitting a character": func() error {
			_, err := mapping.Map(&parser.Result{Status: parser.ParserStatusParsed,
				Unrecognized: []parser.ParserUnrecognizedRegion{region(0, 1)}}, []byte("é"), pipeline.LanguageGo)
			return err
		},
	} {
		if call() == nil {
			t.Errorf("%s: Map answered no error", name)
		}
	}
	if _, err := mapping.Map(valid, source, pipeline.LanguageGo); err != nil {
		t.Errorf("an empty parsed result: %v", err)
	}
}

// The gap source holds a whole function between two stages that no parser
// range covers, plus code before the first range and after the last.
const gapSource = "import os\nsrc = kafka_source(\"orders\")\n\ndef helper(record):\n    return record[\"é\"]\n\nsink = kafka_destination(\"billing\")\nhelper = None\n"

func TestCodeNoParserRangeCoversBecomesAnOpaqueGapBlock(t *testing.T) {
	t.Parallel()
	// The parser answers the two stages only: it reports the helper, the
	// import and the trailing line in no range at all.
	output := `{"contract":1,"status":"parsed","stages":[
{"type":"kafkaSource","range":` + span(t, gapSource, `src = kafka_source("orders")`) + `,"configuration":{"topic":"orders"}},
{"type":"kafkaDestination","range":` + span(t, gapSource, `sink = kafka_destination("billing")`) + `,"configuration":{"topic":"billing"}}
],"unrecognized":[],"warnings":[]}`
	got := mapped(t, gapSource, output, pipeline.LanguagePython)

	want := []string{
		"unsupportedCode unsupportedCode-1",
		"kafkaSource kafkaSource-1",
		"unsupportedCode unsupportedCode-2",
		"kafkaDestination kafkaDestination-1",
		"unsupportedCode unsupportedCode-3",
	}
	if gotTypes := types(t, got); !reflect.DeepEqual(gotTypes, want) {
		t.Fatalf("blocks %v, want %v", gotTypes, want)
	}

	// Each gap is kept whole and byte for byte: the bytes between the two
	// stage blocks, the bytes before the first and the bytes after the last.
	for index, wantText := range map[int]string{
		0: "import os\n",
		2: "\n\ndef helper(record):\n    return record[\"é\"]\n\n",
		4: "\nhelper = None\n",
	} {
		if seen := view(t, got.Blocks[index]); seen.SourceText != wantText {
			t.Errorf("gap block %d text %q, want %q", index, seen.SourceText, wantText)
		}
	}
	// The gap between the stages is exactly what lies between their ranges.
	if start, end := got.Blocks[1].Range.End, got.Blocks[3].Range.Start; got.Blocks[2].Range != (pipeline.BlockRange{Start: start, End: end}) {
		t.Errorf("the middle gap's range %+v, want %d..%d", got.Blocks[2].Range, start, end)
	}
	// A gap is the mapping's own doing, so it carries no parser reason and
	// adds no warning.
	opaque, ok := got.Blocks[2].Block.(*pipeline.UnsupportedCodeBlock)
	if !ok || opaque.Reason != nil {
		t.Errorf("the middle gap became %s, want an opaque block with no reason", encode(t, got.Blocks[2].Block))
	}
	if len(got.Warnings) != 0 {
		t.Errorf("warnings %s, want none", encode(t, got.Warnings))
	}
}

func TestAGapNextToAnUnrecognizedRegionIsItsOwnBlock(t *testing.T) {
	t.Parallel()
	const source = "a = 1\nweird()\nb = 2\n"
	output := `{"contract":1,"status":"parsed","stages":[],"unrecognized":[
{"range":` + span(t, source, "weird()") + `,"reason":"an unknown call"}],"warnings":[]}`
	got := mapped(t, source, output, pipeline.LanguageTypescript)

	want := []string{"unsupportedCode unsupportedCode-1", "unsupportedCode unsupportedCode-2", "unsupportedCode unsupportedCode-3"}
	if gotTypes := types(t, got); !reflect.DeepEqual(gotTypes, want) {
		t.Fatalf("blocks %v, want %v", gotTypes, want)
	}
	for index, wantText := range []string{"a = 1\n", "weird()", "\nb = 2\n"} {
		if seen := view(t, got.Blocks[index]); seen.SourceText != wantText {
			t.Errorf("block %d text %q, want %q", index, seen.SourceText, wantText)
		}
	}
	// The parser's own reason stays on the parser's region only.
	if middle := got.Blocks[1].Block.(*pipeline.UnsupportedCodeBlock); middle.Reason == nil || *middle.Reason != "an unknown call" {
		t.Errorf("the unrecognized region lost its reason: %s", encode(t, middle))
	}
}

func TestWhitespaceOnlyGapsProduceNoBlock(t *testing.T) {
	t.Parallel()
	// Whitespace before the first range, between the two and after the last,
	// in several shapes: spaces, tabs, CRLF, a form feed and U+00A0, which
	// unicode.IsSpace calls whitespace too.
	const source = " \t\r\n keep = filter(\"paid\")\n\n\f  \tshape = transform(\"x\")\r\n \n"
	output := `{"contract":1,"status":"parsed","stages":[
{"type":"filter","range":` + span(t, source, `keep = filter("paid")`) + `,"configuration":{"configuration":{"expression":"paid"}}},
{"type":"transform","range":` + span(t, source, `shape = transform("x")`) + `,"configuration":{"configuration":{"mappings":[{"targetField":"x","expression":"y"}]}}}
],"unrecognized":[],"warnings":[]}`
	got := mapped(t, source, output, pipeline.LanguageGo)

	want := []string{"filter filter-1", "transform transform-1"}
	if gotTypes := types(t, got); !reflect.DeepEqual(gotTypes, want) {
		t.Fatalf("blocks %v, want only the two stages", gotTypes)
	}
}

func TestASourceOfWhitespaceAloneMapsToNoBlock(t *testing.T) {
	t.Parallel()
	const output = `{"contract":1,"status":"parsed","stages":[],"unrecognized":[],"warnings":[]}`
	for name, source := range map[string]string{"empty": "", "whitespace": "\n\t \r\n"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := mapped(t, source, output, pipeline.LanguagePython); len(got.Blocks) != 0 {
				t.Errorf("blocks %s, want none", encode(t, got.Blocks))
			}
		})
	}
}

// The harness refuses source that is not valid UTF-8 (internal/parser), so
// only a hand-built result reaches Map with such bytes. What the block's
// sourceText then says is #114's rule, not this slice's: the gap test is only
// that scanning the gap for code neither panics nor loses the bytes.
func TestAGapOfInvalidUTF8DoesNotPanic(t *testing.T) {
	t.Parallel()
	source := []byte("a = 1\n\xff\xfe\nb = 2\n")
	result := &parser.Result{Contract: 1, Status: parser.ParserStatusParsed,
		Unrecognized: []parser.ParserUnrecognizedRegion{{Range: parser.ParserRange{Start: 0, End: 6}}}}
	got, err := mapping.Map(result, source, pipeline.LanguagePython)
	if err != nil {
		t.Fatalf("Map: %v", err)
	}
	want := []string{"unsupportedCode unsupportedCode-1", "unsupportedCode unsupportedCode-2"}
	if gotTypes := types(t, got); !reflect.DeepEqual(gotTypes, want) {
		t.Fatalf("blocks %v, want the region and one gap block", gotTypes)
	}
	if got.Blocks[1].Range != (pipeline.BlockRange{Start: 6, End: len(source)}) {
		t.Errorf("the gap's range %+v, want 6..%d", got.Blocks[1].Range, len(source))
	}
	opaque, ok := got.Blocks[1].Block.(*pipeline.UnsupportedCodeBlock)
	if !ok || opaque.SourceText != string(source[6:]) {
		t.Errorf("the gap block %s does not hold the gap's bytes", encode(t, got.Blocks[1].Block))
	}
}
