// The custom-code checks at the Check surface: each file a customCode step
// names is read through ReadSource and parsed through the parser given for
// the pipeline's language, the real parsers included, and never run.

package predeploy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/tsparser"
)

// needProgram skips the test when program is not on PATH, as the parser
// packages' own tests do.
func needProgram(t *testing.T, program string) {
	t.Helper()
	if _, err := exec.LookPath(program); err != nil {
		t.Skip(program + " is not on PATH, so its parser sidecar cannot be run")
	}
}

// customStep is a customCode step with id naming path.
func customStep(id, path string) string {
	return `{ "id": ` + strconv.Quote(id) + `, "type": "customCode", "configuration": { "entrypoint": "enrich" }, "customCode": { "path": ` + strconv.Quote(path) + ` } }`
}

// pipelineWith is a clean pipeline in language with steps.
func pipelineWith(language string, steps ...string) string {
	return `{
  "id": "orders",
  "language": "` + language + `",
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [` + strings.Join(steps, ",\n") + `],
  "runtimeConfiguration": { "networkMode": "docker" }
}`
}

// sources is a ReadSource over files in memory that counts its calls by
// path. A path in failures answers its error.
type sources struct {
	files    map[string]string
	failures map[string]error
	calls    map[string]int
}

func newSources(files map[string]string) *sources {
	return &sources{files: files, failures: map[string]error{}, calls: map[string]int{}}
}

func (s *sources) read(path string) ([]byte, error) {
	s.calls[path]++
	if err, ok := s.failures[path]; ok {
		return nil, err
	}
	text, ok := s.files[path]
	if !ok {
		return nil, &catalog.Error{Kind: catalog.KindNotFound}
	}
	return []byte(text), nil
}

func (s *sources) total() int {
	out := 0
	for _, n := range s.calls {
		out += n
	}
	return out
}

// realParsers is the three real parsers, as cmd/agent wires them.
func realParsers() map[pipeline.Language]*parser.Parser {
	return map[pipeline.Language]*parser.Parser{
		pipeline.LanguagePython:     pythonparser.New(parser.Options{}),
		pipeline.LanguageTypescript: tsparser.New(parser.Options{}),
		pipeline.LanguageGo:         goparser.New(parser.Options{}),
	}
}

// unparseableAnswer is contract JSON for an unparseable source with one
// warning, as a parser writes it. source must be non-empty and start and
// end with no whitespace.
func unparseableAnswer(source []byte, warning string) []byte {
	out, err := json.Marshal(map[string]any{
		"contract":     1,
		"stages":       []any{},
		"status":       "unparseable",
		"unrecognized": []any{map[string]any{"range": map[string]any{"start": 0, "end": len(source)}}},
		"warnings":     []any{map[string]any{"message": warning}},
	})
	if err != nil {
		panic(err)
	}
	return out
}

// codeFindings runs Check over document with read and parsers, and answers
// only the custom-code findings.
func codeFindings(ctx context.Context, t *testing.T, document string, read func(string) ([]byte, error), parsers map[pipeline.Language]*parser.Parser) []Finding {
	t.Helper()
	var out []Finding
	for _, finding := range Check(ctx, Input{JSON: []byte(document), ReadSource: read, Parsers: parsers}) {
		switch finding.Kind {
		case KindSource, KindSyntax, KindSyntaxUnchecked:
			out = append(out, finding)
		default:
			t.Errorf("unexpected finding %+v", finding)
		}
	}
	return out
}

// oneCodeFinding asserts findings is one finding of kind and level on
// block with message.
func oneCodeFinding(t *testing.T, findings []Finding, level Level, kind Kind, block, message string) {
	t.Helper()
	if len(findings) != 1 {
		t.Fatalf("want one %s %s finding, got %+v", level, kind, findings)
	}
	got := findings[0]
	if got.Level != level || got.Kind != kind || blockName(got) != block || got.Message != message {
		t.Fatalf("got %+v, want %s %s on %q: %q", got, level, kind, block, message)
	}
}

type languageCase struct {
	language string
	program  string
	path     string
}

var languages = []languageCase{
	{"python", "python3", "src/steps.py"},
	{"typescript", "node", "src/steps.ts"},
	{"go", "", "src/steps.go"},
}

func TestValidCustomCodeHasNoFinding(t *testing.T) {
	t.Parallel()
	valid := map[string]string{
		"python":     "def enrich(message):\n    return message\n",
		"typescript": "export function enrich(message: Record<string, unknown>): Record<string, unknown> {\n  const copy: Record<string, unknown> = { ...message };\n  return copy;\n}\n",
		"go":         "package steps\n\nfunc Enrich(message map[string]any) map[string]any {\n\treturn message\n}\n",
	}
	for _, c := range languages {
		t.Run(c.language, func(t *testing.T) {
			t.Parallel()
			if c.program != "" {
				needProgram(t, c.program)
			}
			files := newSources(map[string]string{c.path: valid[c.language]})
			findings := codeFindings(context.Background(), t, pipelineWith(c.language, customStep("enrich", c.path)), files.read, realParsers())
			if len(findings) != 0 {
				t.Fatalf("valid code reported %+v", findings)
			}
			if files.calls[c.path] != 1 {
				t.Errorf("the file was read %d times, want once", files.calls[c.path])
			}
		})
	}
}

func TestASyntaxErrorIsOneSyntaxErrorOnThatStep(t *testing.T) {
	t.Parallel()
	cases := []struct {
		what     string
		language languageCase
		text     string
	}{
		{"python", languages[0], "def enrich(:\n    return message\n"},
		{"typescript", languages[1], "export function enrich( {\n  return message;\n}\n"},
		{"a typescript enum", languages[1], "export enum Color { Red, Green }\n"},
		{"go", languages[2], "package steps\n\nfunc Enrich( {\n}\n"},
	}
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			t.Parallel()
			if c.language.program != "" {
				needProgram(t, c.language.program)
			}
			files := newSources(map[string]string{c.language.path: c.text})
			findings := codeFindings(context.Background(), t,
				pipelineWith(c.language.language, customStep("enrich", c.language.path)), files.read, realParsers())
			oneCodeFinding(t, findings, LevelError, KindSyntax, "enrich", messageSyntax)
		})
	}
}

func TestAReadErrorIsASourceErrorWithItsSentence(t *testing.T) {
	t.Parallel()
	cases := []struct {
		err     error
		message string
	}{
		{&catalog.Error{Kind: catalog.KindNotFound}, messageSourceNotFound},
		{&catalog.Error{Kind: catalog.KindLink}, messageSourceLink},
		{&catalog.Error{Kind: catalog.KindNotRegularFile}, messageSourceNotRegularFile},
		{&catalog.Error{Kind: catalog.KindTooLarge}, messageSourceTooLarge},
		{&catalog.Error{Kind: catalog.KindNotText}, messageSourceNotText},
		{&catalog.Error{Kind: catalog.KindReserved}, messageSourceReserved},
		{&catalog.Error{Kind: catalog.KindIO}, messageSourceUnreadable},
		{errors.New("something else"), messageSourceUnreadable},
	}
	for _, c := range cases {
		t.Run(c.err.Error(), func(t *testing.T) {
			t.Parallel()
			files := newSources(nil)
			files.failures["src/steps.py"] = c.err
			findings := codeFindings(context.Background(), t, pipelineWith("python", customStep("enrich", "src/steps.py")), files.read, nil)
			oneCodeFinding(t, findings, LevelError, KindSource, "enrich", c.message)
		})
	}
}

// Not parallel: PATH is emptied before the sidecar parsers are made, so
// neither finds its program, as on a machine without python3 or node.
func TestAMissingToolchainIsAWarningAndNoError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	parsers := map[pipeline.Language]*parser.Parser{
		pipeline.LanguagePython:     pythonparser.New(parser.Options{}),
		pipeline.LanguageTypescript: tsparser.New(parser.Options{}),
	}
	for _, c := range languages[:2] {
		files := newSources(map[string]string{c.path: "x"})
		findings := codeFindings(context.Background(), t, pipelineWith(c.language, customStep("enrich", c.path)), files.read, parsers)
		oneCodeFinding(t, findings, LevelWarning, KindSyntaxUnchecked, "enrich", messageSyntaxUnchecked)
	}
}

func TestALanguageWithNoParserIsAWarning(t *testing.T) {
	t.Parallel()
	files := newSources(map[string]string{"src/steps.go": "package steps\n"})
	findings := codeFindings(context.Background(), t, pipelineWith("go", customStep("enrich", "src/steps.go")), files.read,
		map[pipeline.Language]*parser.Parser{pipeline.LanguagePython: pythonparser.New(parser.Options{})})
	oneCodeFinding(t, findings, LevelWarning, KindSyntaxUnchecked, "enrich", messageSyntaxUnchecked)
}

func TestAParserThatFailsIsAWarning(t *testing.T) {
	t.Parallel()
	cases := map[string]*parser.Parser{
		"an error": parser.InProcess(func(context.Context, []byte) ([]byte, error) {
			return nil, errors.New("the parser broke")
		}, parser.Options{}),
		"past its time limit": parser.InProcess(func(ctx context.Context, _ []byte) ([]byte, error) {
			<-ctx.Done()
			time.Sleep(10 * time.Millisecond)
			return nil, ctx.Err()
		}, parser.Options{Timeout: 20 * time.Millisecond}),
	}
	for what, failing := range cases {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			files := newSources(map[string]string{"src/steps.go": "package steps"})
			findings := codeFindings(context.Background(), t, pipelineWith("go", customStep("enrich", "src/steps.go")), files.read,
				map[pipeline.Language]*parser.Parser{pipeline.LanguageGo: failing})
			oneCodeFinding(t, findings, LevelWarning, KindSyntaxUnchecked, "enrich", messageSyntaxUnchecked)
		})
	}
}

// Valid code nested too deep for the parser comes back unparseable with the
// parser's own failure sentence: a warning, never a syntax error.
func TestAParserThatGivesUpOnValidCodeIsAWarning(t *testing.T) {
	t.Parallel()
	deep := strings.Repeat("-", 100000) + "1"
	goFailure := parser.InProcess(func(_ context.Context, source []byte) ([]byte, error) {
		return unparseableAnswer(source, "Go could not parse this file (x)."), nil
	}, parser.Options{})
	cases := []struct {
		language languageCase
		parsers  map[pipeline.Language]*parser.Parser
	}{
		{languages[0], realParsers()},
		{languages[1], realParsers()},
		{languages[2], map[pipeline.Language]*parser.Parser{pipeline.LanguageGo: goFailure}},
	}
	for _, c := range cases {
		t.Run(c.language.language, func(t *testing.T) {
			t.Parallel()
			if c.language.program != "" {
				needProgram(t, c.language.program)
			}
			files := newSources(map[string]string{c.language.path: deep})
			findings := codeFindings(context.Background(), t,
				pipelineWith(c.language.language, customStep("enrich", c.language.path)), files.read, c.parsers)
			oneCodeFinding(t, findings, LevelWarning, KindSyntaxUnchecked, "enrich", messageSyntaxUnchecked)
		})
	}
}

func TestOnePathIsReadOnceAndEachStepHasItsFinding(t *testing.T) {
	t.Parallel()
	needProgram(t, "python3")
	files := newSources(map[string]string{"src/steps.py": "def enrich(:\n"})
	findings := codeFindings(context.Background(), t,
		pipelineWith("python", customStep("first", "src/steps.py"), customStep("second", "src/steps.py")), files.read, realParsers())
	if files.calls["src/steps.py"] != 1 {
		t.Errorf("the file was read %d times, want once", files.calls["src/steps.py"])
	}
	if len(findings) != 2 || blockName(findings[0]) != "first" || blockName(findings[1]) != "second" {
		t.Fatalf("want one finding on each step, got %+v", findings)
	}
	for _, finding := range findings {
		if finding.Kind != KindSyntax || finding.Level != LevelError || finding.Message != messageSyntax {
			t.Errorf("got %+v, want the syntax error", finding)
		}
	}
}

func TestACustomCodeReferenceOnAnotherStepTypeIsNotRead(t *testing.T) {
	t.Parallel()
	files := newSources(nil)
	findings := codeFindings(context.Background(), t, pipelineWith("python",
		`{ "id": "only-paid", "type": "filter", "configuration": { "expression": "status == 'paid'" }, "customCode": { "path": "src/filter.py" } }`,
	), files.read, realParsers())
	if len(findings) != 0 || files.total() != 0 {
		t.Fatalf("findings %+v, %d reads", findings, files.total())
	}
}

func TestACanceledCheckReadsNothingAndWarnsOnEachStep(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	files := newSources(map[string]string{"src/a.py": "x = 1\n", "src/b.py": "y = 2\n"})
	findings := codeFindings(ctx, t, pipelineWith("python",
		customStep("first", "src/a.py"), customStep("second", "src/b.py"), customStep("third", "src/a.py"),
	), files.read, realParsers())
	if files.total() != 0 {
		t.Errorf("ReadSource was called %d times", files.total())
	}
	if len(findings) != 3 {
		t.Fatalf("want a warning on each step, got %+v", findings)
	}
	for i, block := range []string{"first", "second", "third"} {
		if findings[i].Kind != KindSyntaxUnchecked || findings[i].Level != LevelWarning || blockName(findings[i]) != block ||
			findings[i].Message != messageSyntaxUnchecked {
			t.Errorf("finding %d is %+v, want the warning on %s", i, findings[i], block)
		}
	}
}

func TestNoReaderChecksNoCustomCode(t *testing.T) {
	t.Parallel()
	findings := Check(context.Background(), Input{
		JSON:    []byte(pipelineWith("python", customStep("enrich", "src/steps.py"))),
		Parsers: realParsers(),
	})
	if len(findings) != 0 {
		t.Fatalf("with no reader: %+v", findings)
	}
}

// Python whose top-level code would create a file is parsed, never run.
func TestCustomCodeIsParsedAndNeverRun(t *testing.T) {
	t.Parallel()
	needProgram(t, "python3")
	made := filepath.Join(t.TempDir(), "made")
	text := "import os\nopen(" + strconv.Quote(made) + ", \"w\").write(\"ran\")\nos.makedirs(" + strconv.Quote(made+"-dir") + ")\n"
	files := newSources(map[string]string{"src/steps.py": text})
	findings := codeFindings(context.Background(), t, pipelineWith("python", customStep("enrich", "src/steps.py")), files.read, realParsers())
	if len(findings) != 0 {
		t.Fatalf("valid code reported %+v", findings)
	}
	for _, path := range []string{made, made + "-dir"} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the code ran: %s exists (%v)", filepath.Base(path), err)
		}
	}
}

// byContent is an in-process parser that answers by the source: "bad..." is
// a syntax error whose warning echoes the source, "crash..." a parser
// failure, anything else parsed.
var byContent = parser.InProcess(func(_ context.Context, source []byte) ([]byte, error) {
	switch {
	case strings.HasPrefix(string(source), "bad"):
		return unparseableAnswer(source, string(source)), nil
	case strings.HasPrefix(string(source), "crash"):
		return nil, errors.New(string(source))
	}
	return []byte(`{"contract":1,"stages":[],"status":"parsed","unrecognized":[],"warnings":[]}`), nil
}, parser.Options{})

// One document holding a finding of every kind it can hold together, in
// the order Check promises, the same on a second call.
func TestEveryKindTogetherInOrder(t *testing.T) {
	t.Parallel()
	document := `{
  "id": "orders",
  "language": "go",
  "unknown": true,
  "source": { "id": "source", "type": "kafkaSource", "topic": "orders.in" },
  "destination": { "id": "destination", "type": "kafkaDestination", "topic": "orders.out" },
  "processingSteps": [
    ` + customStep("missing", "src/missing.go") + `,
    { "id": "check", "type": "validate", "configuration": { "rules": [ { "field": "order.id" } ], "onInvalid": "deadLetter" } },
    ` + customStep("broken", "src/broken.go") + `,
    { "id": "only-paid", "type": "filter", "configuration": { "expression": "status ==" } },
    ` + customStep("crashing", "src/crashing.go") + `,
    ` + customStep("fine", "src/fine.go") + `
  ],
  "runtimeConfiguration": { "networkMode": "docker" }
}`
	files := newSources(map[string]string{
		"src/broken.go": "bad code", "src/crashing.go": "crash now", "src/fine.go": "package steps",
	})
	input := Input{
		JSON: []byte(document),
		ConnectionProblems: []*connectionenv.Error{
			{Kind: connectionenv.KindConnectionNotFound, BlockID: "destination", Connection: "gone"},
			{Kind: connectionenv.KindReservedName, BlockID: "source", Variable: runtimecontract.SourceSASLUsername},
		},
		ReadSource: files.read,
		Parsers:    map[pipeline.Language]*parser.Parser{pipeline.LanguageGo: byContent},
	}
	type want struct {
		level   Level
		kind    Kind
		block   string
		message string
	}
	wanted := []want{
		{LevelError, KindSchema, "", messageAdditional},
		{LevelError, KindRequiredConfig, "check", messageNoDeadLetterTopic},
		{LevelError, KindRequiredConfig, "only-paid", messageBadExpression},
		{LevelError, KindConnection, "destination", messageConnectionNotFound},
		{LevelError, KindConnection, "", messageReservedNamePrefix + runtimecontract.SourceSASLUsername + messageReservedNameSuffix},
		{LevelError, KindSource, "missing", messageSourceNotFound},
		{LevelError, KindSyntax, "broken", messageSyntax},
		{LevelWarning, KindSyntaxUnchecked, "crashing", messageSyntaxUnchecked},
	}
	for call := 1; call <= 2; call++ {
		findings := Check(context.Background(), input)
		if len(findings) != len(wanted) {
			t.Fatalf("call %d: want %d findings, got %+v", call, len(wanted), findings)
		}
		for i, w := range wanted {
			got := findings[i]
			if got.Level != w.level || got.Kind != w.kind || blockName(got) != w.block || got.Message != w.message {
				t.Errorf("call %d, finding %d is %+v, want %+v", call, i, got, w)
			}
		}
	}
}

// The text of a file, its path and a connection's name appear in no
// message, whatever a parser or a reader says about them.
func TestNoMessageQuotesTheFileThePathOrTheConnection(t *testing.T) {
	t.Parallel()
	const (
		textCanary       = "bad TEXT_CANARY_4c1e"
		pathCanary       = "src/PATH_CANARY_77ab.go"
		unreadableCanary = "src/UNREADABLE_CANARY_19fd.go"
		crashCanary      = "crash CRASH_CANARY_e02b"
		connectionCanary = "CONNECTION_CANARY_5d3a"
		reasonCanary     = "REASON_CANARY_a8c0"
	)
	files := newSources(map[string]string{pathCanary: textCanary, "src/crash.go": crashCanary})
	files.failures[unreadableCanary] = errors.New("open " + unreadableCanary + ": " + textCanary)
	document := pipelineWith("go",
		customStep("text", pathCanary), customStep("unreadable", unreadableCanary), customStep("crash", "src/crash.go"),
	)
	findings := Check(context.Background(), Input{
		JSON: []byte(document),
		ConnectionProblems: []*connectionenv.Error{
			{Kind: connectionenv.KindConnectionNotFound, BlockID: "source", Connection: connectionCanary},
			{Kind: connectionenv.KindInvalidValue, BlockID: "source", Connection: connectionCanary, Variable: runtimecontract.SourceSASLPassword, Reason: reasonCanary},
			{Kind: connectionenv.KindReservedName, BlockID: "source", Connection: connectionCanary, Variable: runtimecontract.SourceBootstrapServers},
			{Kind: connectionenv.KindEnvRefused, BlockID: "source", Connection: connectionCanary, Reason: reasonCanary},
		},
		ReadSource: files.read,
		Parsers:    map[pipeline.Language]*parser.Parser{pipeline.LanguageGo: byContent},
	})
	if len(findings) != 7 {
		t.Fatalf("want seven findings, got %+v", findings)
	}
	for _, finding := range findings {
		for _, canary := range []string{"TEXT_CANARY", "PATH_CANARY", "UNREADABLE_CANARY", "CRASH_CANARY", "CONNECTION_CANARY", "REASON_CANARY"} {
			if strings.Contains(finding.Message, canary) || strings.Contains(blockName(finding), canary) {
				t.Errorf("a finding quotes %s: %+v", canary, finding)
			}
		}
	}
}

// The same through the real Python parser: a syntax error in a file holding
// the canary at the place Python reports.
func TestARealSyntaxErrorQuotesNothingOfTheFile(t *testing.T) {
	t.Parallel()
	needProgram(t, "python3")
	files := newSources(map[string]string{"src/PATH_CANARY.py": "def TEXT_CANARY(:\n"})
	findings := codeFindings(context.Background(), t, pipelineWith("python", customStep("enrich", "src/PATH_CANARY.py")), files.read, realParsers())
	oneCodeFinding(t, findings, LevelError, KindSyntax, "enrich", messageSyntax)
}
