// Package casetest turns #89's runtime cases and #90's evaluate cases into
// what a runtime test for one language runs, and judges what that runtime
// reports back. It is the one place the case files are read for a runtime,
// shared by the Python (#17), TypeScript (#18) and Go (#19) generators' tests.
//
// It is pure: it is handed the files' bytes and reads nothing itself, and
// only _test.go files import it (source_test.go). How a runtime hands it
// input and reports back, the driver protocol, is in CLAUDE.md.
package casetest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/zssvaidar/kpv/agent/internal/expression"
)

// Bytes is #89's encoding of a key, a value or a header value: exactly one of
// {"text": ...} (UTF-8), {"base64": ...} or, for a value in a json pipeline,
// {"json": ...}. A nil *Bytes is no key, no value or no header value.
type Bytes struct {
	Text   *string         `json:"text,omitempty"`
	Base64 *string         `json:"base64,omitempty"`
	JSON   json.RawMessage `json:"json,omitempty"`
}

// Raw is the bytes b stands for: text as UTF-8, base64 decoded, json
// serialized compactly.
func (b *Bytes) Raw() ([]byte, error) {
	switch {
	case b == nil:
		return nil, nil
	case b.Text != nil:
		return []byte(*b.Text), nil
	case b.Base64 != nil:
		return base64.StdEncoding.DecodeString(*b.Base64)
	case b.JSON != nil:
		var compact bytes.Buffer
		if err := json.Compact(&compact, b.JSON); err != nil {
			return nil, err
		}
		return compact.Bytes(), nil
	}
	return nil, fmt.Errorf("an encoded value with none of text, base64 and json")
}

// Header is one record header, in order; Value nil is a header with no value.
type Header struct {
	Name  string `json:"name"`
	Value *Bytes `json:"value"`
}

// Input is one record the fake consumer delivers, in order. ProduceRefused
// says the broker refuses the produce of its output (its destination record
// or its dead letter).
type Input struct {
	Partition      int32    `json:"partition"`
	Offset         int64    `json:"offset"`
	Timestamp      int64    `json:"timestamp"`
	Key            *Bytes   `json:"key"`
	Value          *Bytes   `json:"value"`
	Headers        []Header `json:"headers"`
	ProduceRefused bool     `json:"produceRefused,omitempty"`
}

// Record is an expected destination record or dead letter. Topic is set only
// on a dead letter.
type Record struct {
	Topic     string   `json:"topic,omitempty"`
	Key       *Bytes   `json:"key"`
	Value     *Bytes   `json:"value"`
	Headers   []Header `json:"headers"`
	Timestamp int64    `json:"timestamp"`
}

// Commit is the offset committed for a partition when the run ends.
type Commit struct {
	Partition int32 `json:"partition"`
	Offset    int64 `json:"offset"`
}

// Expectation is a runtime case's expect.
type Expectation struct {
	Destination []Record         `json:"destination"`
	DeadLetters []Record         `json:"deadLetters"`
	Commits     []Commit         `json:"commits"`
	ExitCode    int              `json:"exitCode"`
	Logs        []map[string]any `json:"logs"`
}

// Case is one #89 runtime case as the runtime for a language runs it.
type Case struct {
	Name string
	// Pipeline is the case's pipeline document, as JSON, adapted to the
	// language (CLAUDE.md, "Adaptation"); pipeline.Parse takes it.
	Pipeline []byte
	// Environment is the whole KPV_ environment of the run: the case's, or
	// the file's defaultEnvironment when the case gives none.
	Environment map[string]string
	// Files are the user's files for this language, paths relative to the
	// pipeline directory, to be written before generating.
	Files map[string]string
	// Input is the records the fake consumer delivers, in order.
	Input []Input
	// DestinationTopic is the pipeline's destination topic: a produce to it
	// is a destination record, a produce to any other topic a dead letter.
	DestinationTopic string
	// Expect is what the run must report.
	Expect Expectation
}

// Refusal is one #89 generation refusal for a language: generating Pipeline
// must fail with an error naming StepID, and write nothing.
type Refusal struct {
	Name     string
	Pipeline []byte
	StepID   string
}

// Evaluation is one #90 evaluate case: Tree, rendered by the language's
// generator, evaluated against Payload must give the expected value or
// error kind.
type Evaluation struct {
	Name       string
	Expression string
	// Tree is expression.ParseExpression(Expression).
	Tree expression.Node
	// MessageFormat is json or text: a json Payload is parsed before the
	// expression reads it, a text one is the string.
	MessageFormat string
	// Payload is the message value's bytes.
	Payload []byte
	// Expect is {"value": v} or {"error": kind}.
	Expect map[string]json.RawMessage
}

// T is the part of *testing.T a Suite reports to.
type T interface {
	Helper()
	Errorf(format string, args ...any)
	Cleanup(func())
}

// Suite is every case, refusal and evaluate case of one language. Each must
// be judged before the test that made the Suite ends, or that test fails.
type Suite struct {
	Language    string
	Cases       []Case
	Refusals    []Refusal
	Evaluations []Evaluation

	mu  sync.Mutex
	ran map[string]bool
}

// Extensions is each language's source file extension, the one a
// customCode.path ending in .py is changed to.
var Extensions = map[string]string{"python": ".py", "typescript": ".ts", "go": ".go"}

// New reads both case files for language and registers, on t, the check that
// fails t for every case not judged by the time t ends (Judge,
// JudgeRefusal, JudgeEvaluation).
func New(t T, language string, runtimeCases, expressionCases []byte) (*Suite, error) {
	t.Helper()
	suite, err := Load(language, runtimeCases, expressionCases)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() {
		t.Helper()
		for _, name := range suite.NotRun() {
			t.Errorf("casetest: %s case %s was not run", language, name)
		}
	})
	return suite, nil
}

// Load reads both case files for language, without registering the not-run
// check; New is what a runtime test calls.
func Load(language string, runtimeCases, expressionCases []byte) (*Suite, error) {
	if Extensions[language] == "" {
		return nil, fmt.Errorf("casetest: unknown language %q", language)
	}
	suite := &Suite{Language: language, ran: map[string]bool{}}
	var file runtimeFile
	if err := strictDecode(runtimeCases, &file); err != nil {
		return nil, fmt.Errorf("casetest: the runtime cases: %w", err)
	}
	for _, c := range file.Cases {
		if !appliesTo(c.Languages, language) {
			continue
		}
		document, err := adapt(c.Pipeline, language, true)
		if err != nil {
			return nil, fmt.Errorf("casetest: %s: %w", c.Name, err)
		}
		environment := c.Environment
		if environment == nil {
			environment = file.DefaultEnvironment
		}
		destination, _ := c.Pipeline["destination"].(map[string]any)
		topic, _ := destination["topic"].(string)
		suite.Cases = append(suite.Cases, Case{
			Name:             c.Name,
			Pipeline:         document,
			Environment:      copyMap(environment),
			Files:            copyMap(c.Files[language]),
			Input:            c.Input,
			DestinationTopic: topic,
			Expect:           c.Expect,
		})
	}
	for _, r := range file.GenerationRefusals {
		if !appliesTo(r.Languages, language) {
			continue
		}
		// A refusal with languages is written for its language and used as
		// written; one without is adapted like a case.
		document, err := adapt(r.Pipeline, language, len(r.Languages) == 0)
		if err != nil {
			return nil, fmt.Errorf("casetest: %s: %w", r.Name, err)
		}
		suite.Refusals = append(suite.Refusals, Refusal{Name: r.Name, Pipeline: document, StepID: r.StepID})
	}
	var expressions expressionFile
	if err := json.Unmarshal(expressionCases, &expressions); err != nil {
		return nil, fmt.Errorf("casetest: the expression cases: %w", err)
	}
	for _, e := range expressions.Evaluate {
		tree, err := expression.ParseExpression(e.Expression)
		if err != nil {
			return nil, fmt.Errorf("casetest: evaluate case %s does not parse: %w", e.Name, err)
		}
		payload, err := e.Value.Raw()
		if err != nil {
			return nil, fmt.Errorf("casetest: evaluate case %s: %w", e.Name, err)
		}
		suite.Evaluations = append(suite.Evaluations, Evaluation{
			Name: e.Name, Expression: e.Expression, Tree: tree,
			MessageFormat: e.MessageFormat, Payload: payload, Expect: e.Expect,
		})
	}
	names := map[string]bool{}
	for _, name := range suite.all() {
		if names[name] {
			return nil, fmt.Errorf("casetest: two cases are named %s", name)
		}
		names[name] = true
	}
	return suite, nil
}

// NotRun lists, sorted, every case, refusal and evaluate case of the suite
// that no Judge call has reported.
func (s *Suite) NotRun() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, name := range s.all() {
		if !s.ran[name] {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// all is every name in the suite; evaluate cases are prefixed with
// "evaluate/", since #90's names may repeat #89's.
func (s *Suite) all() []string {
	var out []string
	for _, c := range s.Cases {
		out = append(out, c.Name)
	}
	for _, r := range s.Refusals {
		out = append(out, r.Name)
	}
	for _, e := range s.Evaluations {
		out = append(out, "evaluate/"+e.Name)
	}
	return out
}

func (s *Suite) markRun(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ran[name] = true
}

type runtimeCase struct {
	Name        string                       `json:"name"`
	Rule        string                       `json:"rule"`
	Description string                       `json:"description"`
	Languages   []string                     `json:"languages"`
	Pipeline    map[string]any               `json:"pipeline"`
	Environment map[string]string            `json:"environment"`
	Files       map[string]map[string]string `json:"files"`
	Input       []Input                      `json:"input"`
	Expect      Expectation                  `json:"expect"`
}

type refusalCase struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Languages   []string       `json:"languages"`
	Pipeline    map[string]any `json:"pipeline"`
	StepID      string         `json:"stepId"`
}

type runtimeFile struct {
	Description        string            `json:"description"`
	DefaultEnvironment map[string]string `json:"defaultEnvironment"`
	Cases              []runtimeCase     `json:"cases"`
	GenerationRefusals []refusalCase     `json:"generationRefusals"`
	Partitioning       []json.RawMessage `json:"partitioning"`
}

type evaluateCase struct {
	Name          string                     `json:"name"`
	Expression    string                     `json:"expression"`
	MessageFormat string                     `json:"messageFormat"`
	Value         Bytes                      `json:"value"`
	Expect        map[string]json.RawMessage `json:"expect"`
}

type expressionFile struct {
	Evaluate []evaluateCase `json:"evaluate"`
}

// strictDecode refuses a field casetest does not know, so a case file that
// grows a field fails here rather than being half run.
func strictDecode(data []byte, into any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(into)
}

func appliesTo(languages []string, language string) bool {
	return len(languages) == 0 || slices.Contains(languages, language)
}

// adapt is #89's rule: the pipelines are written for Python; another
// language sets language to its own and changes a customCode.path ending in
// .py to its own extension. With substitute false the document is used as
// written.
func adapt(written map[string]any, language string, substitute bool) ([]byte, error) {
	raw, err := json.Marshal(written)
	if err != nil {
		return nil, err
	}
	if !substitute {
		return raw, nil
	}
	var copied map[string]any
	if err := json.Unmarshal(raw, &copied); err != nil {
		return nil, err
	}
	copied["language"] = language
	steps, _ := copied["processingSteps"].([]any)
	for _, step := range steps {
		object, _ := step.(map[string]any)
		ref, _ := object["customCode"].(map[string]any)
		if path, ok := ref["path"].(string); ok && strings.HasSuffix(path, ".py") {
			ref["path"] = strings.TrimSuffix(path, ".py") + Extensions[language]
		}
	}
	return json.Marshal(copied)
}

func copyMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
