package casetest

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func realSuite(t *testing.T, language string) *Suite {
	t.Helper()
	suite, err := Load(language,
		readFile(t, "../../runtimecontract/testdata/cases.json"),
		readFile(t, "../../expression/testdata/cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	return suite
}

func caseNamed(t *testing.T, s *Suite, name string) Case {
	t.Helper()
	for _, c := range s.Cases {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no case %s for %s", name, s.Language)
	return Case{}
}

func refusalNamed(s *Suite, name string) (Refusal, bool) {
	for _, r := range s.Refusals {
		if r.Name == name {
			return r, true
		}
	}
	return Refusal{}, false
}

func TestEachLanguageGetsItsCasesAdapted(t *testing.T) {
	t.Parallel()
	for _, language := range []string{"python", "typescript", "go"} {
		suite := realSuite(t, language)
		if len(suite.Cases) == 0 || len(suite.Refusals) == 0 || len(suite.Evaluations) == 0 {
			t.Fatalf("%s: an empty suite", language)
		}
		for _, c := range suite.Cases {
			model, steps, err := pipeline.Parse(c.Pipeline)
			if err != nil {
				t.Fatalf("%s %s: the adapted pipeline does not parse: %v", language, c.Name, err)
			}
			if string(model.Language) != language {
				t.Errorf("%s %s: language %s", language, c.Name, model.Language)
			}
			for _, step := range steps {
				if ref := step.CustomCodeRef(); ref != nil && !strings.HasSuffix(ref.Path, Extensions[language]) {
					t.Errorf("%s %s: customCode.path %s keeps another extension", language, c.Name, ref.Path)
				}
			}
			if c.DestinationTopic != string(model.Destination.Topic) {
				t.Errorf("%s %s: destination topic %q", language, c.Name, c.DestinationTopic)
			}
		}
		_, hasGoRefusal := refusalNamed(suite, "refuse-go-entrypoint-not-exported")
		if hasGoRefusal != (language == "go") {
			t.Errorf("%s: the Go-only refusal present is %v", language, hasGoRefusal)
		}
		missing := false
		for _, c := range suite.Cases {
			missing = missing || c.Name == "custom-code-file-missing"
		}
		if missing == (language == "go") {
			t.Errorf("%s: custom-code-file-missing (python and typescript only) present is %v", language, missing)
		}
	}
}

func TestTheAdaptationRules(t *testing.T) {
	t.Parallel()
	ts := realSuite(t, "typescript")
	changed := caseNamed(t, ts, "custom-code-changes-the-message")
	if !strings.Contains(string(changed.Pipeline), `"path":"src/steps.ts"`) || !strings.Contains(string(changed.Pipeline), `"language":"typescript"`) {
		t.Errorf("not adapted: %s", changed.Pipeline)
	}
	if _, ok := changed.Files["src/steps.ts"]; !ok || changed.Files["package.json"] == "" {
		t.Errorf("the typescript files are not given: %v", changed.Files)
	}
	// The refusal with an extension other than .py keeps it.
	other, _ := refusalNamed(ts, "refuse-extension-other")
	if !strings.Contains(string(other.Pipeline), `"path":"src/steps.js"`) {
		t.Errorf("a non-.py path was changed: %s", other.Pipeline)
	}
	goSuite := realSuite(t, "go")
	written, _ := refusalNamed(goSuite, "refuse-go-entrypoint-not-exported")
	if !strings.Contains(string(written.Pipeline), `"language":"go"`) || written.StepID != "enrich" {
		t.Errorf("a refusal with languages is not used as written: %+v", written)
	}
	py := realSuite(t, "python")
	if got := caseNamed(t, py, "env-bootstrap-only").Environment; got["KPV_SOURCE_BOOTSTRAP_SERVERS"] == "" {
		t.Errorf("an environment given is lost: %v", got)
	}
	if got := caseNamed(t, py, "pass-through-keeps-the-record").Environment; len(got) != 2 {
		t.Errorf("no environment is not the default one: %v", got)
	}
	if got := caseNamed(t, py, "env-nothing-set").Environment; got == nil || len(got) != 0 {
		t.Errorf("an empty environment is not kept empty: %v", got)
	}
	refused := caseNamed(t, py, "produce-refused")
	if !refused.Input[1].ProduceRefused || refused.Input[0].ProduceRefused {
		t.Errorf("produceRefused is lost: %+v", refused.Input)
	}
}

func TestADriverInputCarriesTheRecordsAsBase64(t *testing.T) {
	t.Parallel()
	c := caseNamed(t, realSuite(t, "python"), "pass-through-keeps-the-record")
	raw, err := c.DriverInput()
	if err != nil {
		t.Fatal(err)
	}
	var input DriverInput
	if err := json.Unmarshal(raw, &input); err != nil {
		t.Fatal(err)
	}
	first := input.Records[0]
	if decoded(t, first.Key) != "k-1" || decoded(t, first.Value) != `{"id":1,"name":"café"}` {
		t.Errorf("record 0: %+v", first)
	}
	if decoded(t, first.Headers[2].Value) != "\x00\xff\x10" || first.Headers[3].Value != nil {
		t.Errorf("headers: %+v", first.Headers)
	}
	if input.Records[2].Key != nil || input.Records[1].Partition != 1 || input.Records[1].Offset != 5 {
		t.Errorf("records: %+v", input.Records)
	}
}

func decoded(t *testing.T, s *string) string {
	t.Helper()
	if s == nil {
		t.Fatal("nil")
	}
	raw, err := base64.StdEncoding.DecodeString(*s)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// A synthetic case file, so each rule is tested on its own.
const syntheticCases = `{
  "description": "x",
  "defaultEnvironment": {"KPV_SOURCE_BOOTSTRAP_SERVERS": "b:1"},
  "cases": [{
    "name": "one", "rule": "r", "description": "d",
    "pipeline": {"id": "p", "language": "python",
      "source": {"id": "in", "type": "kafkaSource", "topic": "src"},
      "destination": {"id": "out", "type": "kafkaDestination", "topic": "dst"},
      "runtimeConfiguration": {"networkMode": "docker"}},
    "input": [],
    "expect": {
      "destination": [{"key": {"text": "k"}, "value": {"json": {"n": 9007199254740993, "f": 1.0}},
        "headers": [{"name": "h", "value": {"base64": "AP8="}}, {"name": "e", "value": null}], "timestamp": 5}],
      "deadLetters": [{"topic": "dl", "key": null, "value": {"text": "t"}, "headers": [], "timestamp": 6}],
      "commits": [{"partition": 0, "offset": 1}, {"partition": 1, "offset": 3}],
      "exitCode": 0,
      "logs": [{"level": "info", "event": "startup", "pipelineId": "p"},
               {"level": "info", "event": "stopped", "pipelineId": "p", "exitCode": 0}]
    }
  }],
  "generationRefusals": [{"name": "refuse", "description": "d", "pipeline": {"id": "p", "language": "python",
      "source": {"id": "in", "type": "kafkaSource", "topic": "src"},
      "destination": {"id": "out", "type": "kafkaDestination", "topic": "dst"},
      "runtimeConfiguration": {"networkMode": "docker"}}, "stepId": "s1"}],
  "partitioning": []
}`

const syntheticExpressions = `{"evaluate": [
  {"name": "v", "rule": "r", "expression": "1 + 2", "messageFormat": "json", "value": {"json": {}}, "expect": {"value": 3}},
  {"name": "e", "rule": "r", "expression": "-'a'", "messageFormat": "text", "value": {"text": "x"}, "expect": {"error": "notNumber"}}
]}`

func b64(s string) *string {
	out := base64.StdEncoding.EncodeToString([]byte(s))
	return &out
}

// goodReport is a report and stdout that match the synthetic case.
func goodResult() (DriverReport, []string) {
	report := DriverReport{
		Produced: []DriverRecord{
			{Topic: "dst", Key: b64("k"), Value: b64(`{"f":1,"n":9007199254740992}`), Timestamp: 5,
				Headers: []DriverHeader{{Name: "h", Value: b64("\x00\xff")}, {Name: "e"}}},
			{Topic: "dl", Value: b64("t"), Timestamp: 6, Headers: []DriverHeader{}},
		},
		Commits: []Commit{{Partition: 1, Offset: 3}, {Partition: 0, Offset: 1}},
	}
	stdout := []string{
		`{"time":"2026-01-01T00:00:00.000Z","level":"info","event":"startup","pipelineId":"p","language":"python"}`,
		`{"time":"2026-01-01T00:00:00.001Z","level":"info","event":"stopped","pipelineId":"p","exitCode":0}`,
	}
	return report, stdout
}

func judge(t *testing.T, change func(*DriverReport, *[]string, *int)) error {
	t.Helper()
	suite, err := Load("python", []byte(syntheticCases), []byte(syntheticExpressions))
	if err != nil {
		t.Fatal(err)
	}
	report, stdout := goodResult()
	exit := 0
	if change != nil {
		change(&report, &stdout, &exit)
	}
	raw, _ := json.Marshal(report)
	return suite.Judge(suite.Cases[0], Result{Report: raw, ExitCode: exit, Stdout: []byte(strings.Join(stdout, "\n") + "\n")})
}

func TestTheComparisonRules(t *testing.T) {
	t.Parallel()
	if err := judge(t, nil); err != nil {
		t.Fatalf("a matching result fails: %v", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*DriverReport, *[]string, *int)
		want   string
	}{
		{"exit code", func(_ *DriverReport, _ *[]string, e *int) { *e = 70 }, "exit code 70, want 0"},
		{"json by value", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[0].Value = b64(`{"f":1,"n":2}`) }, "destination record 0 value"},
		{"json not json", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[0].Value = b64(`{"f":1,`) }, "is not JSON"},
		{"text as bytes", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[1].Value = b64("t ") }, "dead letter 0 value"},
		{"base64 as bytes", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[0].Headers[0].Value = b64("\x00") }, "header 0 value"},
		{"null is absent", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[0].Headers[1].Value = b64("") }, "header 1 value present is true"},
		{"no key", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[0].Key = nil }, "key present is false"},
		{"header name", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[0].Headers[1].Name = "E" }, "header 1 name"},
		{"timestamp", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[0].Timestamp = 4 }, "timestamp 4, want 5"},
		{"dead letter topic", func(r *DriverReport, _ *[]string, _ *int) { r.Produced[1].Topic = "dl2" }, "dead letter 0 topic"},
		{"missing record", func(r *DriverReport, _ *[]string, _ *int) { r.Produced = r.Produced[1:] }, "destination record 0 is missing"},
		{"extra record", func(r *DriverReport, _ *[]string, _ *int) { r.Produced = append(r.Produced, r.Produced[0]) }, "destination record 1 is extra"},
		{"commits", func(r *DriverReport, _ *[]string, _ *int) { r.Commits = r.Commits[:1] }, "commits"},
		{"log without time", func(_ *DriverReport, s *[]string, _ *int) {
			(*s)[1] = `{"level":"info","event":"stopped","pipelineId":"p","exitCode":0}`
		}, "log line 1 has time"},
		{"log without language", func(_ *DriverReport, s *[]string, _ *int) {
			(*s)[0] = `{"time":"2026-01-01T00:00:00.000Z","level":"info","event":"startup","pipelineId":"p"}`
		}, "log line 0 is"},
		{"log field differs", func(_ *DriverReport, s *[]string, _ *int) {
			(*s)[1] = `{"time":"2026-01-01T00:00:00.001Z","level":"info","event":"stopped","pipelineId":"p","exitCode":0,"x":1}`
		}, "log line 1 is"},
		{"log not JSON", func(_ *DriverReport, s *[]string, _ *int) { *s = append([]string{"hello"}, *s...) }, "log line 0 is not one JSON object"},
		{"log extra", func(_ *DriverReport, s *[]string, _ *int) { *s = append(*s, (*s)[1]) }, "log line 2 is extra"},
		{"log missing", func(_ *DriverReport, s *[]string, _ *int) { *s = (*s)[:1] }, "log line 1 is missing"},
	} {
		err := judge(t, tc.change)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "case one: ") {
			t.Errorf("%s: got %v, want an error naming the case and %q", tc.name, err, tc.want)
		}
	}
}

func TestRefusalsAndEvaluations(t *testing.T) {
	t.Parallel()
	suite, err := Load("python", []byte(syntheticCases), []byte(syntheticExpressions))
	if err != nil {
		t.Fatal(err)
	}
	r := suite.Refusals[0]
	if suite.JudgeRefusal(r, nil) == nil || suite.JudgeRefusal(r, fmt.Errorf("step s2")) == nil || suite.JudgeRefusal(r, fmt.Errorf("step s1 refused")) != nil {
		t.Error("a refusal is judged wrong")
	}
	value, kind := suite.Evaluations[0], suite.Evaluations[1]
	if kind.Tree == nil || string(kind.Payload) != "x" || string(value.Payload) != "{}" {
		t.Errorf("evaluations: %+v %+v", value, kind)
	}
	for _, tc := range []struct {
		e       Evaluation
		outcome string
		ok      bool
	}{
		{value, `{"value": 3.0}`, true},
		{value, `{"value": 3}`, true},
		{value, `{"value": "3"}`, false},
		{value, `{"error": "notNumber"}`, false},
		{value, `{}`, false},
		{kind, `{"error": "notNumber"}`, true},
		{kind, `{"error": "notBoolean"}`, false},
		{kind, `{"value": null}`, false},
	} {
		if err := suite.JudgeEvaluation(tc.e, []byte(tc.outcome)); (err == nil) != tc.ok {
			t.Errorf("%s %s: %v", tc.e.Name, tc.outcome, err)
		}
	}
}

type recorder struct {
	errors   []string
	cleanups []func()
}

func (r *recorder) Helper() {}
func (r *recorder) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}
func (r *recorder) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }

func TestEveryCaseNotRunFailsTheTest(t *testing.T) {
	t.Parallel()
	rec := &recorder{}
	suite, err := New(rec, "python", []byte(syntheticCases), []byte(syntheticExpressions))
	if err != nil {
		t.Fatal(err)
	}
	_ = suite.JudgeEvaluation(suite.Evaluations[0], []byte(`{"value":3}`))
	// A judged case counts as run even when it fails.
	_ = suite.Judge(suite.Cases[0], Result{ExitCode: 1})
	for _, f := range rec.cleanups {
		f()
	}
	want := []string{"casetest: python case evaluate/e was not run", "casetest: python case refuse was not run"}
	if fmt.Sprint(rec.errors) != fmt.Sprint(want) {
		t.Errorf("errors %q, want %q", rec.errors, want)
	}
	_ = suite.JudgeRefusal(suite.Refusals[0], nil)
	_ = suite.JudgeEvaluation(suite.Evaluations[1], nil)
	if got := suite.NotRun(); len(got) != 0 {
		t.Errorf("still not run: %v", got)
	}
}

func TestAnUnknownFieldOrLanguageIsRefused(t *testing.T) {
	t.Parallel()
	if _, err := Load("java", []byte(syntheticCases), []byte(syntheticExpressions)); err == nil {
		t.Error("an unknown language loads")
	}
	grown := strings.Replace(syntheticCases, `"input": []`, `"input": [], "surprise": 1`, 1)
	if _, err := Load("python", []byte(grown), []byte(syntheticExpressions)); err == nil {
		t.Error("a case with a field casetest does not know loads")
	}
}
