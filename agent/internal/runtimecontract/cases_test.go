// The shape of testdata/cases.json, which #17, #18 and #19 run against their
// broker-free cores. This test runs no runtime: it holds that every case is
// well formed and agrees with the prose of CLAUDE.md where the agent side can
// check it, so a runtime that disagrees with a case disagrees with the page.

package runtimecontract_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	rc "github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

type bytesValue struct {
	Text   *string         `json:"text"`
	Base64 *string         `json:"base64"`
	JSON   json.RawMessage `json:"json"`
}

type header struct {
	Name  string      `json:"name"`
	Value *bytesValue `json:"value"`
}

type inputRecord struct {
	Partition      int32       `json:"partition"`
	Offset         int64       `json:"offset"`
	Timestamp      int64       `json:"timestamp"`
	Key            *bytesValue `json:"key"`
	Value          *bytesValue `json:"value"`
	Headers        []header    `json:"headers"`
	ProduceRefused bool        `json:"produceRefused"`
}

type outputRecord struct {
	Topic     string      `json:"topic"`
	Key       *bytesValue `json:"key"`
	Value     *bytesValue `json:"value"`
	Headers   []header    `json:"headers"`
	Timestamp int64       `json:"timestamp"`
}

type commit struct {
	Partition int32 `json:"partition"`
	Offset    int64 `json:"offset"`
}

type expectation struct {
	Destination []outputRecord   `json:"destination"`
	DeadLetters []outputRecord   `json:"deadLetters"`
	Commits     []commit         `json:"commits"`
	ExitCode    int              `json:"exitCode"`
	Logs        []map[string]any `json:"logs"`
}

type runtimeCase struct {
	Name        string                       `json:"name"`
	Rule        string                       `json:"rule"`
	Description string                       `json:"description"`
	Languages   []string                     `json:"languages"`
	Pipeline    map[string]any               `json:"pipeline"`
	Environment map[string]string            `json:"environment"`
	Files       map[string]map[string]string `json:"files"`
	Input       []inputRecord                `json:"input"`
	Expect      expectation                  `json:"expect"`
}

type refusalCase struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Languages   []string       `json:"languages"`
	Pipeline    map[string]any `json:"pipeline"`
	StepID      string         `json:"stepId"`
}

type partitionVector struct {
	Key        bytesValue `json:"key"`
	Partitions int32      `json:"partitions"`
	Partition  int32      `json:"partition"`
}

type caseFile struct {
	Description        string            `json:"description"`
	DefaultEnvironment map[string]string `json:"defaultEnvironment"`
	Cases              []runtimeCase     `json:"cases"`
	GenerationRefusals []refusalCase     `json:"generationRefusals"`
	Partitioning       []partitionVector `json:"partitioning"`
}

var languages = []string{"python", "typescript", "go"}

var extension = map[string]string{"python": ".py", "typescript": ".ts", "go": ".go"}

func loadCases(t *testing.T) caseFile {
	t.Helper()
	raw, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var file caseFile
	if err := decoder.Decode(&file); err != nil {
		t.Fatalf("testdata/cases.json does not decode strictly: %v", err)
	}
	if len(file.Cases) == 0 || len(file.GenerationRefusals) == 0 || len(file.Partitioning) == 0 {
		t.Fatal("testdata/cases.json is missing cases, refusals or partitioning vectors")
	}
	return file
}

// forLanguage is a case's pipeline as the runtime for language runs it: the
// cases are written for Python, and every other runtime sets language to its
// own and changes a customCode.path ending in .py to its own extension.
func forLanguage(t *testing.T, written map[string]any, language string) map[string]any {
	t.Helper()
	raw, err := json.Marshal(written)
	if err != nil {
		t.Fatal(err)
	}
	var copied map[string]any
	if err := json.Unmarshal(raw, &copied); err != nil {
		t.Fatal(err)
	}
	copied["language"] = language
	steps, _ := copied["processingSteps"].([]any)
	for _, step := range steps {
		ref, _ := step.(map[string]any)["customCode"].(map[string]any)
		if path, ok := ref["path"].(string); ok && strings.HasSuffix(path, ".py") {
			ref["path"] = strings.TrimSuffix(path, ".py") + extension[language]
		}
	}
	return copied
}

func parsePipeline(t *testing.T, name string, document map[string]any) (*pipeline.Pipeline, []pipeline.Step) {
	t.Helper()
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	parsed, steps, err := pipeline.Parse(raw)
	if err != nil {
		t.Fatalf("%s: the pipeline is not valid by pipeline.schema.json: %v", name, err)
	}
	return parsed, steps
}

func runsIn(listed []string) []string {
	if len(listed) == 0 {
		return languages
	}
	return listed
}

func TestEveryCasePipelineIsValidInEveryLanguageThatRunsIt(t *testing.T) {
	t.Parallel()
	file := loadCases(t)
	names := map[string]bool{}
	for _, c := range file.Cases {
		if c.Name == "" || c.Rule == "" || c.Description == "" {
			t.Errorf("case %q needs a name, a rule and a description", c.Name)
		}
		if names[c.Name] {
			t.Errorf("two cases are named %s", c.Name)
		}
		names[c.Name] = true
		if c.Pipeline["language"] != "python" {
			t.Errorf("%s: case pipelines are written for python and substituted, not %v", c.Name, c.Pipeline["language"])
		}
		for _, language := range runsIn(c.Languages) {
			if extension[language] == "" {
				t.Errorf("%s: unknown language %s", c.Name, language)
				continue
			}
			parsePipeline(t, c.Name+" ("+language+")", forLanguage(t, c.Pipeline, language))
		}
	}
	for _, r := range file.GenerationRefusals {
		if names[r.Name] {
			t.Errorf("a case and a refusal are both named %s", r.Name)
		}
		names[r.Name] = true
		for _, language := range runsIn(r.Languages) {
			document := r.Pipeline
			if len(r.Languages) == 0 {
				document = forLanguage(t, r.Pipeline, language)
			} else if document["language"] != language {
				t.Errorf("%s runs only in %s but is written for %v", r.Name, language, document["language"])
			}
			_, steps := parsePipeline(t, r.Name+" ("+language+")", document)
			found := false
			for _, step := range steps {
				found = found || string(step.StepID()) == r.StepID
			}
			if !found {
				t.Errorf("%s names step %s, which its pipeline does not have", r.Name, r.StepID)
			}
		}
	}
}

// What a runtime may write, by event: its level and every field it carries
// besides time. Exact, so a value, a key or a credential cannot ride along in
// a field nobody expected.
var eventFields = map[string]struct {
	level  []string
	fields []string
}{
	"startup": {[]string{"info"}, []string{"pipelineId", "language", "sourceBlockId", "sourceTopic",
		"destinationBlockId", "destinationTopic", "consumerGroup", "autoOffsetReset", "acks", "logLevel"}},
	"configurationError": {[]string{"error"}, []string{"pipelineId", "failure", "variable|blockId"}},
	"stepFailure":        {[]string{"error"}, []string{"pipelineId", "blockId", "failure", "topic", "partition", "offset"}},
	"kafkaFailure":       {[]string{"error"}, []string{"pipelineId", "blockId", "failure", "topic?", "partition?", "offset?"}},
	"deadLettered":       {[]string{"warn"}, []string{"pipelineId", "blockId", "topic", "partition", "offset", "deadLetterTopic"}},
	"dropped":            {[]string{"debug"}, []string{"pipelineId", "blockId", "topic", "partition", "offset"}},
	"produced":           {[]string{"debug"}, []string{"pipelineId", "topic", "partition", "offset"}},
	"stopping":           {[]string{"info"}, []string{"pipelineId", "signal"}},
	"stopped":            {[]string{"info"}, []string{"pipelineId", "exitCode"}},
}

var failureKinds = map[string][]string{
	"configurationError": {"missing", "empty", "invalid", "notAllowed", "customCodeMissing", "entrypointMissing"},
	"stepFailure":        {"raised", "timeout", "invalidResult", "validationFailed", "invalidPayload", "expression"},
	"kafkaFailure":       {"connectFailed", "consumeFailed", "produceRefused", "commitFailed"},
}

func checkLine(line map[string]any) error {
	event, _ := line["event"].(string)
	spec, ok := eventFields[event]
	if !ok {
		return fmt.Errorf("unknown event %q", event)
	}
	if level, _ := line["level"].(string); !slices.Contains(spec.level, level) {
		return fmt.Errorf("%s at level %q", event, line["level"])
	}
	allowed := map[string]bool{"level": true, "event": true}
	for _, field := range spec.fields {
		optional := strings.HasSuffix(field, "?")
		field = strings.TrimSuffix(field, "?")
		alternatives := strings.Split(field, "|")
		present := 0
		for _, name := range alternatives {
			allowed[name] = true
			if _, ok := line[name]; ok {
				present++
			}
		}
		if present > 1 || (present == 0 && !optional) {
			return fmt.Errorf("%s needs exactly one of %s", event, field)
		}
	}
	for name := range line {
		if !allowed[name] {
			return fmt.Errorf("%s carries %s, which the page does not name for it", event, name)
		}
	}
	if kinds, ok := failureKinds[event]; ok && !slices.Contains(kinds, line["failure"].(string)) {
		return fmt.Errorf("%s with failure %q, which the page does not name", event, line["failure"])
	}
	return nil
}

func TestEveryExpectedLogLineIsOneThePageNames(t *testing.T) {
	t.Parallel()
	file := loadCases(t)
	exits := []int{rc.ExitStopped, rc.ExitConfiguration, rc.ExitStepFailure, rc.ExitKafkaFailure}
	for _, c := range file.Cases {
		if !slices.Contains(exits, c.Expect.ExitCode) {
			t.Errorf("%s: exit code %d is not in the table", c.Name, c.Expect.ExitCode)
		}
		logs := c.Expect.Logs
		if len(logs) < 2 {
			t.Errorf("%s: a run writes at least its startup and stopped lines", c.Name)
			continue
		}
		parsed, _ := parsePipeline(t, c.Name, c.Pipeline)
		for i, line := range logs {
			// The runner adds the startup line's language: the case is run
			// in all three.
			if line["event"] == "startup" {
				line = mapWith(line, "language", "python")
			}
			if err := checkLine(line); err != nil {
				t.Errorf("%s: log line %d: %v", c.Name, i, err)
			}
			if line["pipelineId"] != string(parsed.ID) {
				t.Errorf("%s: log line %d names pipeline %v", c.Name, i, line["pipelineId"])
			}
		}
		if got := startupOf(parsed); !reflect.DeepEqual(mapWith(logs[0], "language", "python"), mapWith(got, "language", "python")) {
			t.Errorf("%s: the first line is\n%v\nwant the startup line\n%v", c.Name, logs[0], got)
		}
		last := logs[len(logs)-1]
		if last["event"] != "stopped" || last["exitCode"] != float64(c.Expect.ExitCode) {
			t.Errorf("%s: the last line is %v, want stopped with exit code %d", c.Name, last, c.Expect.ExitCode)
		}
		failures := 0
		for _, line := range logs[1 : len(logs)-1] {
			switch line["event"] {
			case "configurationError", "stepFailure", "kafkaFailure":
				failures++
			}
		}
		if (c.Expect.ExitCode != rc.ExitStopped) != (failures == 1) || failures > 1 {
			t.Errorf("%s: exit code %d with %d failure lines; a failed run writes exactly one", c.Name, c.Expect.ExitCode, failures)
		}
		if c.Expect.ExitCode == rc.ExitStopped && logs[len(logs)-2]["event"] != "stopping" {
			t.Errorf("%s: a clean stop writes stopping before stopped", c.Name)
		}
	}
}

func mapWith(m map[string]any, key string, value any) map[string]any {
	out := map[string]any{key: value}
	for k, v := range m {
		if k != key {
			out[k] = v
		}
	}
	return out
}

// startupOf is the startup line the page describes, defaults applied from the
// schema.
func startupOf(p *pipeline.Pipeline) map[string]any {
	group := rc.DefaultConsumerGroup(string(p.ID))
	if p.Source.ConsumerGroupID != nil {
		group = *p.Source.ConsumerGroupID
	}
	return map[string]any{
		"level": "info", "event": "startup", "pipelineId": string(p.ID), "language": string(p.Language),
		"sourceBlockId": string(p.Source.ID), "sourceTopic": string(p.Source.Topic),
		"destinationBlockId": string(p.Destination.ID), "destinationTopic": string(p.Destination.Topic),
		"consumerGroup": group, "autoOffsetReset": string(p.Source.AutoOffsetReset),
		"acks": string(p.Destination.Acks), "logLevel": string(p.RuntimeConfiguration.LogLevel),
	}
}

func checkBytes(where string, value *bytesValue, jsonAllowed bool) error {
	if value == nil {
		return nil
	}
	set := 0
	if value.Text != nil {
		set++
	}
	if value.Base64 != nil {
		set++
		if _, err := base64.StdEncoding.Strict().DecodeString(*value.Base64); err != nil {
			return fmt.Errorf("%s: base64 that does not decode", where)
		}
	}
	if value.JSON != nil {
		set++
		if !jsonAllowed {
			return fmt.Errorf("%s: json is only for a value in a json pipeline", where)
		}
	}
	if set != 1 {
		return fmt.Errorf("%s: want exactly one of text, base64 and json", where)
	}
	return nil
}

func checkRecord(where string, key, value *bytesValue, headers []header, jsonValue bool) error {
	if err := checkBytes(where+" key", key, false); err != nil {
		return err
	}
	if err := checkBytes(where+" value", value, jsonValue); err != nil {
		return err
	}
	for i, h := range headers {
		if h.Name == "" {
			return fmt.Errorf("%s header %d has no name", where, i)
		}
		if err := checkBytes(fmt.Sprintf("%s header %d", where, i), h.Value, false); err != nil {
			return err
		}
	}
	return nil
}

func TestEveryRecordAndCommitIsWellFormed(t *testing.T) {
	t.Parallel()
	file := loadCases(t)
	for _, c := range file.Cases {
		parsed, steps := parsePipeline(t, c.Name, c.Pipeline)
		jsonIn := parsed.Source.MessageFormat == nil || *parsed.Source.MessageFormat == pipeline.MessageFormatJson
		jsonOut := parsed.Destination.MessageFormat == pipeline.MessageFormatJson
		last := map[int32]int64{}
		for i, r := range c.Input {
			if err := checkRecord(fmt.Sprintf("%s input %d", c.Name, i), r.Key, r.Value, r.Headers, jsonIn); err != nil {
				t.Error(err)
			}
			if previous, ok := last[r.Partition]; ok && r.Offset <= previous {
				t.Errorf("%s input %d: offsets of a partition only grow", c.Name, i)
			}
			last[r.Partition] = r.Offset
		}
		for i, r := range c.Expect.Destination {
			if r.Topic != "" {
				t.Errorf("%s destination %d: the topic is the destination block's and is not repeated", c.Name, i)
			}
			if err := checkRecord(fmt.Sprintf("%s destination %d", c.Name, i), r.Key, r.Value, r.Headers, jsonOut); err != nil {
				t.Error(err)
			}
		}
		deadLetterTopics := map[string]string{}
		for _, step := range steps {
			if v, ok := step.(*pipeline.ValidateStep); ok && v.Configuration.DeadLetterTopic != nil {
				deadLetterTopics[string(*v.Configuration.DeadLetterTopic)] = string(v.ID)
			}
		}
		for i, r := range c.Expect.DeadLetters {
			where := fmt.Sprintf("%s dead letter %d", c.Name, i)
			if err := checkRecord(where, r.Key, r.Value, r.Headers, jsonOut); err != nil {
				t.Error(err)
			}
			step, ok := deadLetterTopics[r.Topic]
			if !ok {
				t.Errorf("%s goes to %s, which no validate step names", where, r.Topic)
				continue
			}
			n := len(r.Headers)
			if n < 2 || r.Headers[n-2].Name != rc.DeadLetterStepHeader || r.Headers[n-1].Name != rc.DeadLetterFieldHeader ||
				r.Headers[n-2].Value.Text == nil || *r.Headers[n-2].Value.Text != step {
				t.Errorf("%s does not end with the %s header naming %s and the %s header", where, rc.DeadLetterStepHeader, step, rc.DeadLetterFieldHeader)
			}
		}
		for i, cm := range c.Expect.Commits {
			if i > 0 && cm.Partition <= c.Expect.Commits[i-1].Partition {
				t.Errorf("%s: commits are one per partition, in partition order", c.Name)
			}
			if previous, ok := last[cm.Partition]; !ok || cm.Offset > previous+1 || cm.Offset < 1 {
				t.Errorf("%s: commit %v is not the offset after a record of its partition", c.Name, cm)
			}
		}
		if c.Expect.ExitCode == rc.ExitStopped {
			// A clean stop after the last record has made every record final.
			var want []commit
			for partition, offset := range last {
				want = append(want, commit{partition, offset + 1})
			}
			sort.Slice(want, func(i, j int) bool { return want[i].Partition < want[j].Partition })
			if !reflect.DeepEqual(want, c.Expect.Commits) {
				t.Errorf("%s: a clean stop commits %v, want %v", c.Name, c.Expect.Commits, want)
			}
		}
	}
}

// The user's files each runtime needs, by the language's own paths. Go files
// come with the user-owned go.mod the page fixes, for the agent's Go version.
func TestEveryCustomCodeCaseHasItsFilesInEveryLanguage(t *testing.T) {
	t.Parallel()
	file := loadCases(t)
	goVersion := regexp.MustCompile(`(?m)^go (\S+)$`).FindStringSubmatch(mustRead(t, "../../go.mod"))[1]
	wantGoMod := "module kpv.local/user\n\ngo " + goVersion + "\n"
	for _, c := range file.Cases {
		for _, language := range runsIn(c.Languages) {
			_, steps := parsePipeline(t, c.Name, forLanguage(t, c.Pipeline, language))
			files := c.Files[language]
			needsFiles := false
			for _, step := range steps {
				custom, ok := step.(*pipeline.CustomCodeStep)
				if !ok {
					continue
				}
				needsFiles = true
				if files == nil {
					t.Errorf("%s: no %s files", c.Name, language)
					continue
				}
				_, present := files[custom.CustomCode.Path]
				missingCase := c.Expect.Logs[1]["failure"] == "customCodeMissing"
				if present == missingCase {
					t.Errorf("%s (%s): file %s present=%v", c.Name, language, custom.CustomCode.Path, present)
				}
				if language == "go" && !regexp.MustCompile(`^[A-Z]`).MatchString(custom.Configuration.Entrypoint) {
					t.Errorf("%s: a Go entrypoint starts with an upper-case letter", c.Name)
				}
			}
			if !needsFiles && c.Files == nil {
				continue
			}
			if language == "go" && len(files) > 0 && files["go.mod"] != wantGoMod {
				t.Errorf("%s: the Go files' go.mod is %q, want %q", c.Name, files["go.mod"], wantGoMod)
			}
		}
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Every variable a case sets is in the table, and what the page says about a
// variable's value gives the configurationError the case expects, or none.
func TestTheConfigurationCasesFollowTheVariableRules(t *testing.T) {
	t.Parallel()
	file := loadCases(t)
	table := map[string]bool{}
	for _, side := range []rc.Side{rc.Source, rc.Destination} {
		for _, name := range rc.Names(side) {
			table[name] = true
		}
	}
	for name := range file.DefaultEnvironment {
		if !table[name] {
			t.Errorf("the default environment sets %s, which is not in the table", name)
		}
	}
	if checkEnvironment(file.DefaultEnvironment) != nil {
		t.Error("the default environment is not valid")
	}
	exercised := map[string]bool{}
	for _, c := range file.Cases {
		env := c.Environment
		if env == nil {
			env = file.DefaultEnvironment
		}
		for name := range env {
			if !table[name] {
				t.Errorf("%s sets %s, which is not in the table", c.Name, name)
			}
		}
		var want *variableProblem
		if len(c.Expect.Logs) > 1 && c.Expect.Logs[1]["event"] == "configurationError" {
			if variable, ok := c.Expect.Logs[1]["variable"].(string); ok {
				want = &variableProblem{variable, c.Expect.Logs[1]["failure"].(string)}
				exercised[want.failure] = true
			} else {
				// A custom-code configuration error comes before any
				// variable is read.
				continue
			}
		}
		got := checkEnvironment(env)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: the variable rules give %v, the case expects %v", c.Name, got, want)
		}
	}
	for _, failure := range []string{"missing", "empty", "invalid", "notAllowed"} {
		if !exercised[failure] {
			t.Errorf("no case expects a %s variable", failure)
		}
	}
}

type variableProblem struct {
	variable string
	failure  string
}

func (p *variableProblem) String() string { return p.variable + " " + p.failure }

var (
	bootstrapServer = regexp.MustCompile(`^(?:\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)*):(?:[1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])$`)
	paddedBase64    = regexp.MustCompile(`^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$`)
	certificatePEM  = regexp.MustCompile(`-----BEGIN CERTIFICATE-----[\s\S]*?-----END CERTIFICATE-----`)
	privateKeyPEM   = regexp.MustCompile(`-----BEGIN (PRIVATE KEY|RSA PRIVATE KEY|EC PRIVATE KEY)-----[\s\S]*?-----END (PRIVATE KEY|RSA PRIVATE KEY|EC PRIVATE KEY)-----`)
)

// checkEnvironment is the page's variable rules, as a test-only reference: the
// first problem in table order, source side first, or nil.
func checkEnvironment(env map[string]string) *variableProblem {
	for _, side := range []rc.Side{rc.Source, rc.Destination} {
		if p := checkSide(env, rc.Names(side)); p != nil {
			return p
		}
	}
	return nil
}

func checkSide(env map[string]string, names []string) *variableProblem {
	bootstrap, protocol, mechanism, username, password, ca, cert, key := names[0], names[1], names[2], names[3], names[4], names[5], names[6], names[7]
	value, ok := env[bootstrap]
	if !ok {
		return &variableProblem{bootstrap, "missing"}
	}
	if value == "" {
		return &variableProblem{bootstrap, "empty"}
	}
	entries := strings.Split(value, ",")
	seen := map[string]bool{}
	if len(entries) > 64 {
		return &variableProblem{bootstrap, "invalid"}
	}
	for _, entry := range entries {
		if len(entry) > 261 || !bootstrapServer.MatchString(entry) || seen[strings.ToLower(entry)] {
			return &variableProblem{bootstrap, "invalid"}
		}
		seen[strings.ToLower(entry)] = true
	}
	proto := "PLAINTEXT"
	if value, ok := env[protocol]; ok {
		if value == "" {
			return &variableProblem{protocol, "empty"}
		}
		if !slices.Contains([]string{"PLAINTEXT", "SSL", "SASL_PLAINTEXT", "SASL_SSL"}, value) {
			return &variableProblem{protocol, "invalid"}
		}
		proto = value
	}
	sasl := strings.HasPrefix(proto, "SASL_")
	tls := proto == "SSL" || proto == "SASL_SSL"
	check := func(name string, allowed, required bool, valid func(string) bool) *variableProblem {
		value, ok := env[name]
		switch {
		case !ok && required:
			return &variableProblem{name, "missing"}
		case !ok:
			return nil
		case value == "":
			return &variableProblem{name, "empty"}
		case !allowed:
			return &variableProblem{name, "notAllowed"}
		case !valid(value):
			return &variableProblem{name, "invalid"}
		}
		return nil
	}
	length := func(s string) bool { n := len([]rune(s)); return n >= 1 && n <= 1024 }
	pem := func(pattern *regexp.Regexp) func(string) bool {
		return func(s string) bool {
			if !paddedBase64.MatchString(s) {
				return false
			}
			decoded, err := base64.StdEncoding.DecodeString(s)
			return err == nil && len(decoded) <= 65536 && pattern.Match(decoded)
		}
	}
	_, hasCert := env[cert]
	_, hasKey := env[key]
	for _, p := range []*variableProblem{
		check(mechanism, sasl, sasl, func(s string) bool {
			return slices.Contains([]string{"PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512"}, s)
		}),
		check(username, sasl, sasl, length),
		check(password, sasl, sasl, length),
		check(ca, tls, false, pem(certificatePEM)),
		check(cert, tls, tls && hasKey, pem(certificatePEM)),
		check(key, tls, tls && hasCert, pem(privateKeyPEM)),
	} {
		if p != nil {
			return p
		}
	}
	return nil
}

// murmur2 is Kafka's Java client hash (Utils.murmur2), as a test-only
// reference for the partitioning vectors.
func murmur2(data []byte) int32 {
	const seed uint32 = 0x9747b28c
	const m uint32 = 0x5bd1e995
	n := len(data)
	h := seed ^ uint32(n)
	for i := 0; i+4 <= n; i += 4 {
		k := uint32(data[i]) | uint32(data[i+1])<<8 | uint32(data[i+2])<<16 | uint32(data[i+3])<<24
		k *= m
		k ^= k >> 24
		k *= m
		h *= m
		h ^= k
	}
	tail := n &^ 3
	switch n % 4 {
	case 3:
		h ^= uint32(data[tail+2]) << 16
		fallthrough
	case 2:
		h ^= uint32(data[tail+1]) << 8
		fallthrough
	case 1:
		h ^= uint32(data[tail])
		h *= m
	}
	h ^= h >> 13
	h *= m
	h ^= h >> 15
	return int32(h)
}

func TestThePartitioningVectorsAreKafkasJavaClient(t *testing.T) {
	t.Parallel()
	// The values Kafka's own UtilsTest.testMurmur2 holds.
	for key, want := range map[string]int32{
		"21": -973932308, "foobar": -790332482, "a-little-bit-long-string": -985981536,
		"a-little-bit-longer-string": -1486304829, "lkjh234lh9fiuh90y23oiuhsafujhadof229phr9h19h89h8": -58897971,
		"abc": 479470107,
	} {
		if got := murmur2([]byte(key)); got != want {
			t.Errorf("murmur2(%q) = %d, want %d", key, got, want)
		}
	}
	for _, v := range loadCases(t).Partitioning {
		var key []byte
		switch {
		case v.Key.Text != nil:
			key = []byte(*v.Key.Text)
		case v.Key.Base64 != nil:
			key, _ = base64.StdEncoding.DecodeString(*v.Key.Base64)
		default:
			t.Errorf("a partitioning key is text or base64: %+v", v.Key)
			continue
		}
		if len(key) == 0 || v.Partitions < 1 {
			t.Errorf("vector %+v: a key of at least one byte and at least one partition", v)
			continue
		}
		if got := int32(uint32(murmur2(key))&0x7fffffff) % v.Partitions; got != v.Partition {
			t.Errorf("key %q on %d partitions lands on %d, the vector says %d", key, v.Partitions, got, v.Partition)
		}
	}
}

// Every case and refusal name the page cites exists, so the page cannot point
// at a case that was renamed or removed.
func TestThePageCitesOnlyCasesThatExist(t *testing.T) {
	t.Parallel()
	file := loadCases(t)
	names := map[string]bool{}
	for _, c := range file.Cases {
		names[c.Name] = true
	}
	for _, r := range file.GenerationRefusals {
		names[r.Name] = true
	}
	page := mustRead(t, "CLAUDE.md")
	cited := 0
	for _, part := range strings.Split(page, "Cases: ")[1:] {
		// A citation runs to the end of its paragraph or list item.
		list := part
		for _, end := range []string{"\n\n", "\n- ", "\n  - ", "\n#"} {
			if i := strings.Index(list, end); i >= 0 {
				list = list[:i]
			}
		}
		for _, match := range regexp.MustCompile("`([a-z0-9-]+)`").FindAllStringSubmatch(list, -1) {
			cited++
			if !names[match[1]] {
				t.Errorf("CLAUDE.md cites case %s, which testdata/cases.json does not have", match[1])
			}
		}
	}
	if cited == 0 {
		t.Error("CLAUDE.md cites no case")
	}
	for _, side := range []rc.Side{rc.Source, rc.Destination} {
		for _, name := range rc.Names(side) {
			if !strings.Contains(page, strings.Replace(name, string(side), "<SIDE>", 1)) {
				t.Errorf("CLAUDE.md does not describe %s", name)
			}
		}
	}
	for event := range eventFields {
		if !strings.Contains(page, "`"+event+"`") {
			t.Errorf("CLAUDE.md does not describe the %s event", event)
		}
	}
	for _, kinds := range failureKinds {
		for _, kind := range kinds {
			if !strings.Contains(page, "`"+kind+"`") {
				t.Errorf("CLAUDE.md does not describe the %s failure", kind)
			}
		}
	}
}
