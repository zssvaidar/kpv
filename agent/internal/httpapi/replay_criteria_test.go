// Feature tests for #29 slice 1's acceptance criteria, over the real
// route (POST /api/pipelines/replay), a real catalog and the real replay
// service, with fixture pipelines on disk. Each test is named for the
// criterion it covers. The fixtures are #89's runtime cases
// (internal/runtimecontract/testdata/cases.json) and #90's evaluate cases
// (internal/expression/testdata/cases.json), read through casetest exactly
// as the Python, TypeScript and Go runtime tests read them, so replay is
// judged against the same expectations as the generated runtimes.
//
// Which test covers which criterion, here and in replay_test.go:
//
//   - successful chain over two or more inputs:
//     TestReplayCapturesEveryStageOfASuccessfulChain,
//     TestReplayCriterionBuiltInStepsAgreeWithTheRuntimeContractCases,
//     TestReplayCriterionExpressionsAgreeWithTheEvaluateCases
//   - filtered at a named stage, next message unaffected:
//     TestReplayRecordsAFilteredMessageAtItsNamedStageAndLeavesTheNextAlone
//   - validation actions drop, fail, deadLetter and deadLetterSuppressed:
//     TestReplayRecordsTheConfiguredValidationAction, and the #89
//     validate-dead-letter case in the runtime contract test
//   - a throwing built-in stage is attributed, the rest notRun, later
//     messages replayed: TestReplayAttributesAFailingStageAndMarksTheRestNotRun,
//     TestReplayCriterionAThrowingStageMidChainIsAttributedAndLaterMessagesReplay
//   - a never-returning stage is bounded by its timeoutMs:
//     TestReplayCriterionANeverReturningStageIsBoundedByItsOwnTimeoutMs,
//     TestReplayBoundsANeverReturningStageAndMarksTheRestNotRun,
//     TestReplayBoundsAStageWhoseExecutorIgnoresItsContext, and with real
//     interpreters in replay_code_test.go
//   - empty input gives messages [] and divergences []:
//     TestReplayAnswersAnEmptyResultForNoMessages
//   - over-cap input is invalid: TestReplayRefusesABodyBeyondItsBounds
//   - the deadline answers 200 with unstarted messages marked timeout:
//     TestReplayMarksTheMessagesItsDeadlineNeverStarted
//   - semaphore, two at once then busy:
//     TestReplayRunsTwoAtOnceByDefaultAndAnswersBusyBeyond,
//     TestReplayAnswersBusyBeyondItsOwnSemaphore
//   - setName runs the pipeline's saved set (#28), in replay_set_test.go:
//     TestReplayRunsASavedSetAsItsMessagesInline,
//     TestReplayDeliversASavedTextThatLooksLikeJSONAsText,
//     TestReplayOfAnEmptySavedSetIsAnEmptyResult,
//     TestReplayRunsASavedSetAtTheMessageCap,
//     TestReplayRefusesASavedSetItCannotRead,
//     TestReplayOfAnUnknownSetNameIsNotFound,
//     TestReplaySetNameRuleIsTheMessageNameRule,
//     TestReplayOfASavedSetLogsKindsAndNoContent, and the setName rows of
//     TestReplayRejectionMatrix
//   - without RunCode, Go, Python and TypeScript custom code is
//     notRun/customCodeNotRun and named:
//     TestReplayDoesNotRunCustomCodeAndNamesTheStep
//   - with RunCode, Python and TypeScript custom code gives what the
//     deployed runtime gives:
//     TestReplayCriterionCustomCodeAgreesWithTheRuntimeContractCases, and
//     replay_code_test.go
//   - built-in stages replay identically in all three languages:
//     TestReplayCriterionBuiltInStepsAgreeWithTheRuntimeContractCases
//   - nothing produced, no Kafka client: internal/replay/source_test.go
//     (no franz-go, Kafka or sarama name reachable), TestReplayWritesNothingAndProducesNothing,
//     and destinationSuppressed on every non-empty result in the runtime
//     contract test
//   - the group's offsets and the topics unchanged on a real broker, with
//     custom code run, in replay_live_test.go (gated on KPV_TEST_DOCKER and
//     KPV_TEST_KAFKA): TestLiveReplayLeavesThePipelinesGroupAndTopicsAlone

package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/codegen/casetest"
	"github.com/zssvaidar/kpv/agent/internal/replay"
)

// replayLanguages are the three languages a pipeline can be generated in.
var replayLanguages = []string{"python", "typescript", "go"}

// loadReplayCases reads #89's and #90's case files for one language, as
// the runtime tests do. Load rather than New: replay runs only the cases
// that apply to it, and says below which and why.
func loadReplayCases(t *testing.T, language string) *casetest.Suite {
	t.Helper()
	runtimeCases, err := os.ReadFile("../runtimecontract/testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	expressionCases, err := os.ReadFile("../expression/testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	suite, err := casetest.Load(language, runtimeCases, expressionCases)
	if err != nil {
		t.Fatal(err)
	}
	return suite
}

// replayableCase reports whether a #89 case is one a replay answers the
// same question for, and why not when it is not. Replay starts at the
// first processing step and ends at the last, so the cases about the
// environment, the client, commits, the produce and exit codes are the
// deployed runtime's alone; a case with a custom-code step is replayed only
// with RunCode, in its own test below; and a tombstone (no value) is not a
// message the replay request can spell.
func replayableCase(c casetest.Case) (bool, string) {
	var document struct {
		ProcessingSteps []struct {
			Type string `json:"type"`
		} `json:"processingSteps"`
	}
	if err := json.Unmarshal(c.Pipeline, &document); err != nil {
		return false, "the pipeline does not decode"
	}
	if len(document.ProcessingSteps) == 0 {
		return false, "no processing step: the case is about the source, the destination or the environment"
	}
	for _, step := range document.ProcessingSteps {
		if step.Type == "customCode" {
			return false, "custom code runs only with RunCode, in Python and TypeScript, and has its own test"
		}
	}
	if c.Expect.ExitCode != 0 {
		return false, "the deployed runtime stops on it; replay records the stage and goes on"
	}
	for _, input := range c.Input {
		if input.ProduceRefused {
			return false, "a refused produce is the broker's, and replay produces nothing"
		}
		if input.Value == nil {
			return false, "a tombstone has no value for the request to carry"
		}
	}
	return true, ""
}

// replayField spells one #89 encoded value as the request does: text when
// its bytes are UTF-8 with no NUL, else base64.
func replayField(t *testing.T, value *casetest.Bytes) (any, string) {
	t.Helper()
	if value == nil {
		return nil, ""
	}
	raw, err := value.Raw()
	if err != nil {
		t.Fatal(err)
	}
	if utf8.Valid(raw) && !strings.ContainsRune(string(raw), 0) {
		return string(raw), ""
	}
	return base64.StdEncoding.EncodeToString(raw), "base64"
}

// replayMessageOf is one #89 input record as a replay request message.
func replayMessageOf(t *testing.T, input casetest.Input) map[string]any {
	t.Helper()
	message := map[string]any{
		"partition": input.Partition,
		"offset":    input.Offset,
		"timestamp": time.UnixMilli(input.Timestamp).UTC().Format("2006-01-02T15:04:05.000Z"),
	}
	key, keyEncoding := replayField(t, input.Key)
	message["key"] = key
	if keyEncoding != "" {
		message["keyEncoding"] = keyEncoding
	}
	value, valueEncoding := replayField(t, input.Value)
	message["value"] = value
	if valueEncoding != "" {
		message["valueEncoding"] = valueEncoding
	}
	headers := []any{}
	for _, header := range input.Headers {
		spelled, encoding := replayField(t, header.Value)
		entry := map[string]any{"name": header.Name, "value": spelled}
		if encoding != "" {
			entry["valueEncoding"] = encoding
		}
		headers = append(headers, entry)
	}
	message["headers"] = headers
	return message
}

// sameJSON reports whether a captured json payload is the JSON an
// expected record's bytes spell, member order and number spelling aside.
func sameJSON(t *testing.T, captured any, want []byte) bool {
	t.Helper()
	var expected any
	if err := json.Unmarshal(want, &expected); err != nil {
		t.Fatalf("an expected value is not JSON: %v", err)
	}
	encoded, err := json.Marshal(captured)
	if err != nil {
		t.Fatal(err)
	}
	var got any
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(got, expected)
}

// samePayload reports whether a captured payload is an expected record's
// value: its text for a text pipeline, its JSON for a json one.
func samePayload(t *testing.T, captured *ReplayPayload, want *casetest.Bytes) bool {
	t.Helper()
	if captured == nil || want == nil {
		return captured == nil && want == nil
	}
	raw, err := want.Raw()
	if err != nil {
		t.Fatal(err)
	}
	if captured.Format == ReplayPayloadFormatText {
		return captured.Text != nil && *captured.Text == string(raw)
	}
	return sameJSON(t, captured.Json, raw)
}

// TestReplayCriterionBuiltInStepsAgreeWithTheRuntimeContractCases replays
// every #89 runtime case whose question a replay answers (replayableCase)
// through the route, in each of the three languages, and judges it
// against the case's own expectation: the messages that reach the end are
// exactly the case's destination records, in order and value for value;
// a dead-lettered message is recorded at its validate stage with the
// payload the case's dead letter carries, and deadLetterSuppressed says
// it was never published; every other message is filtered, never an
// error. The answers for the three languages must then be byte for byte
// the same: the built-in steps replay identically whatever the language.
func TestReplayCriterionBuiltInStepsAgreeWithTheRuntimeContractCases(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	answers := map[string]map[string]string{}
	ran := 0
	for _, language := range replayLanguages {
		suite := loadReplayCases(t, language)
		for _, c := range suite.Cases {
			if ok, _ := replayableCase(c); !ok {
				continue
			}
			directory := c.Name + "-" + language
			tree.writePipeline(t, directory, string(c.Pipeline))
			messages := make([]any, 0, len(c.Input))
			for _, input := range c.Input {
				messages = append(messages, replayMessageOf(t, input))
			}
			if len(messages) < 1 {
				t.Fatalf("case %s has no input", c.Name)
			}
			body := map[string]any{"root": tree.root, "directory": directory, "messages": messages}
			answer := tree.post(t, body)
			if answer.Status != 200 {
				t.Errorf("%s/%s: replay answered %d: %s", language, c.Name, answer.Status, answer.Body)
				continue
			}
			ran++
			if answers[c.Name] == nil {
				answers[c.Name] = map[string]string{}
			}
			answers[c.Name][language] = answer.Body
			var result ReplayResult
			if err := json.Unmarshal([]byte(answer.Body), &result); err != nil {
				t.Fatal(err)
			}
			judgeReplayAgainstCase(t, language, c, result)
		}
	}
	if ran == 0 {
		t.Fatal("no #89 case was replayable, so nothing was judged")
	}
	for name, byLanguage := range answers {
		python := byLanguage["python"]
		for _, language := range replayLanguages[1:] {
			if byLanguage[language] != python {
				t.Errorf("case %s replays differently in %s than in python:\n%s\n%s", name, language, byLanguage[language], python)
			}
		}
	}
	// The selection is what this test claims to run: cases of each
	// built-in step type, several over two or more inputs.
	for _, want := range []string{"filter-keep-on-match", "filter-drop-on-match", "filter-only-true-matches", "transform-merges", "transform-nested-target", "validate-field-types", "validate-dead-letter"} {
		if _, judged := answers[want]; !judged {
			t.Errorf("the #89 case %s was not replayed", want)
		}
	}
}

// hasCustomCodeStep reports whether a #89 case has a custom-code step.
func hasCustomCodeStep(t *testing.T, c casetest.Case) bool {
	t.Helper()
	var document struct {
		ProcessingSteps []struct {
			Type string `json:"type"`
		} `json:"processingSteps"`
	}
	if err := json.Unmarshal(c.Pipeline, &document); err != nil {
		t.Fatalf("case %s: %v", c.Name, err)
	}
	for _, step := range document.ProcessingSteps {
		if step.Type == "customCode" {
			return true
		}
	}
	return false
}

// TestReplayCriterionCustomCodeAgreesWithTheRuntimeContractCases replays
// #89's custom-code cases that run to exit code 0 with RunCode on, over the
// case's own Python and TypeScript files, and judges the values as the
// built-in cases are judged. What a case expects of the record's key, headers
// or timestamp is not judged: a replay's answer shows the payload only, which
// its customCodeExecution divergence says. The cases the deployed runtime
// stops on have their stages in replay_code_test.go.
func TestReplayCriterionCustomCodeAgreesWithTheRuntimeContractCases(t *testing.T) {
	t.Parallel()
	for _, language := range codeLanguages {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			language.need(t)
			tree := newReplayTree(t, replay.Options{RunCode: true})
			ran := map[string]bool{}
			for _, c := range loadReplayCases(t, language.name).Cases {
				if !hasCustomCodeStep(t, c) || c.Expect.ExitCode != 0 {
					continue
				}
				tree.writePipeline(t, c.Name, string(c.Pipeline))
				for path, content := range c.Files {
					writeReplayFile(t, filepath.Join(tree.root, c.Name, filepath.FromSlash(path)), content)
				}
				messages := make([]any, 0, len(c.Input))
				for _, input := range c.Input {
					messages = append(messages, replayMessageOf(t, input))
				}
				result := tree.replayOf(t, map[string]any{"root": tree.root, "directory": c.Name, "messages": messages})
				judgeReplayAgainstCase(t, language.name, c, result)
				if _, executed := stepIDsOf(result, ReplayDivergenceKindCustomCodeExecution); !executed {
					t.Errorf("%s: no customCodeExecution divergence: %v", c.Name, divergenceKinds(result))
				}
				ran[c.Name] = true
			}
			for _, want := range []string{
				"custom-code-changes-the-message", "custom-code-returns-nothing", "custom-code-entrypoint-not-symbol",
				"custom-code-key-survives-preserve-key-false", "custom-code-replaces-headers-and-timestamp",
			} {
				if !ran[want] {
					t.Errorf("the #89 case %s was not replayed", want)
				}
			}
		})
	}
}

func judgeReplayAgainstCase(t *testing.T, language string, c casetest.Case, result ReplayResult) {
	t.Helper()
	label := language + "/" + c.Name
	if len(result.Messages) != len(c.Input) {
		t.Errorf("%s: %d entries for %d inputs", label, len(result.Messages), len(c.Input))
		return
	}
	destination, deadLetters := 0, 0
	for index, message := range result.Messages {
		if message.Index != index {
			t.Errorf("%s: entry %d carries index %d", label, index, message.Index)
		}
		switch message.Outcome {
		case ReplayOutcomeOk:
			if destination >= len(c.Expect.Destination) {
				t.Errorf("%s: message %d reached the end, the case produces only %d records", label, index, len(c.Expect.Destination))
				continue
			}
			if want := c.Expect.Destination[destination].Value; !samePayload(t, message.Output, want) {
				t.Errorf("%s: message %d's output is %s, the case produces %s", label, index, jsonOf(t, message.Output), describeBytes(want))
			}
			destination++
		case ReplayOutcomeFiltered:
			last := message.Stages[len(message.Stages)-1]
			if last.ValidationAction != nil && *last.ValidationAction == ReplayValidationActionDeadLetter {
				if deadLetters >= len(c.Expect.DeadLetters) {
					t.Errorf("%s: message %d was dead-lettered, the case dead-letters only %d", label, index, len(c.Expect.DeadLetters))
					continue
				}
				if want := c.Expect.DeadLetters[deadLetters].Value; !samePayload(t, last.Input, want) {
					t.Errorf("%s: dead-lettered message %d entered its stage as %s, the dead letter carries %s", label, index, jsonOf(t, last.Input), describeBytes(want))
				}
				deadLetters++
			}
		default:
			t.Errorf("%s: message %d is %s (%v); the case runs to exit 0", label, index, message.Outcome, stageSummaries(message))
		}
	}
	if destination != len(c.Expect.Destination) {
		t.Errorf("%s: %d messages reached the end, the case produces %d records", label, destination, len(c.Expect.Destination))
	}
	if deadLetters != len(c.Expect.DeadLetters) {
		t.Errorf("%s: %d messages were dead-lettered, the case dead-letters %d", label, deadLetters, len(c.Expect.DeadLetters))
	}
	kinds := divergenceKinds(result)
	if has := containsString(kinds, "deadLetterSuppressed"); has != (deadLetters > 0) {
		t.Errorf("%s: deadLetterSuppressed present %v with %d dead letters: %v", label, has, deadLetters, kinds)
	}
	// Nothing is produced anywhere, and every non-empty answer says so.
	if !containsString(kinds, "destinationSuppressed") {
		t.Errorf("%s: a non-empty result does not carry destinationSuppressed: %v", label, kinds)
	}
}

func describeBytes(value *casetest.Bytes) string {
	if value == nil {
		return "(none)"
	}
	raw, err := value.Raw()
	if err != nil {
		return "(undecodable)"
	}
	return string(raw)
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

// TestReplayCriterionExpressionsAgreeWithTheEvaluateCases replays every
// #90 evaluate case as a one-mapping transform (result = the case's
// expression, unmapped fields dropped) through the route, in a pipeline
// whose source has the case's message format, and judges the captured
// value with casetest's own JudgeEvaluation, numbers as doubles; an error
// case must be the transform stage's error with kind expression, the one
// kind #89 gives every evaluation failure. A text case's transform still
// writes a JSON object, which the replay captures as json.
func TestReplayCriterionExpressionsAgreeWithTheEvaluateCases(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	suite := loadReplayCases(t, "python")
	ran := 0
	for index, evaluation := range suite.Evaluations {
		directory := fmt.Sprintf("evaluate-%03d", index)
		document, err := json.Marshal(map[string]any{
			"id": "orders", "language": "python",
			"source":               map[string]any{"id": "in", "type": "kafkaSource", "topic": "orders", "messageFormat": evaluation.MessageFormat},
			"destination":          map[string]any{"id": "out", "type": "kafkaDestination", "topic": "orders-out"},
			"runtimeConfiguration": map[string]any{"networkMode": "docker"},
			"processingSteps": []any{map[string]any{
				"id": "eval", "type": "transform",
				"configuration": map[string]any{
					"mappings":           []any{map[string]any{"targetField": "result", "expression": evaluation.Expression}},
					"dropUnmappedFields": true,
				},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		tree.writePipeline(t, directory, string(document))
		result := tree.replayOf(t, map[string]any{
			"root": tree.root, "directory": directory,
			"messages": []any{jsonMessage(string(evaluation.Payload), 0)},
		})
		ran++
		message := result.Messages[0]
		if _, wantsError := evaluation.Expect["error"]; wantsError {
			if got := stageSummaries(message); !equalStrings(got, []string{"eval:error/expression"}) || message.Outcome != ReplayOutcomeError {
				t.Errorf("evaluate case %s (%s): took %v (%s), want the stage's expression error", evaluation.Name, evaluation.Expression, got, message.Outcome)
			}
			continue
		}
		if message.Outcome != ReplayOutcomeOk || message.Output == nil {
			t.Errorf("evaluate case %s (%s): %s %v, want a value", evaluation.Name, evaluation.Expression, message.Outcome, stageSummaries(message))
			continue
		}
		object, isObject := message.Output.Json.(map[string]any)
		if !isObject {
			t.Errorf("evaluate case %s: the output %s is not the transform's object", evaluation.Name, jsonOf(t, message.Output))
			continue
		}
		outcome, err := json.Marshal(map[string]any{"value": object["result"]})
		if err != nil {
			t.Fatal(err)
		}
		if err := suite.JudgeEvaluation(evaluation, outcome); err != nil {
			t.Error(err)
		}
	}
	if ran != len(suite.Evaluations) || ran < 100 {
		t.Errorf("%d evaluate cases ran of the file's %d, text cases included; every one is replayed", ran, len(suite.Evaluations))
	}
}

// TestReplayCriterionAThrowingStageMidChainIsAttributedAndLaterMessagesReplay
// throws in the middle of the chain: the transform divides by a quantity
// of zero, which is #90's notFinite and #89's step failure with kind
// expression. The filter before it is ok with its output captured, the
// error is attributed to the transform by stepId, the validate step after
// it is notRun with reason upstreamError, and the messages before and
// after the throwing one replay to the end.
func TestReplayCriterionAThrowingStageMidChainIsAttributedAndLaterMessagesReplay(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", `id: orders
language: go
source:
  id: source
  type: kafkaSource
  topic: orders.in
destination:
  id: destination
  type: kafkaDestination
  topic: orders.out
runtimeConfiguration:
  networkMode: docker
processingSteps:
  - id: paid-only
    type: filter
    configuration:
      expression: status == 'paid'
  - id: unit-price
    type: transform
    configuration:
      mappings:
        - targetField: unit
          expression: price / quantity
  - id: check
    type: validate
    configuration:
      rules:
        - field: unit
          fieldType: number
      onInvalid: fail
`)
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{
			jsonMessage(`{"status":"paid","price":6,"quantity":2}`, 0),
			jsonMessage(`{"status":"paid","price":6,"quantity":0}`, 1),
			jsonMessage(`{"status":"paid","price":9,"quantity":3}`, 2),
		},
	})
	if len(result.Messages) != 3 {
		t.Fatalf("got %d entries, want 3", len(result.Messages))
	}
	thrown := result.Messages[1]
	want := []string{"paid-only:ok", "unit-price:error/expression", "check:notRun/upstreamError"}
	if got := stageSummaries(thrown); !equalStrings(got, want) {
		t.Errorf("the throwing message took %v, want %v", got, want)
	}
	if thrown.Outcome != ReplayOutcomeError || thrown.Output != nil {
		t.Errorf("the throwing message is %s with output %s, want error with none", thrown.Outcome, jsonOf(t, thrown.Output))
	}
	if got := jsonOf(t, thrown.Stages[0].Output); got != `{"price":6,"quantity":0,"status":"paid"}` {
		t.Errorf("the stage before the throw captured %s", got)
	}
	if got := jsonOf(t, thrown.Stages[1].Input); got != `{"price":6,"quantity":0,"status":"paid"}` {
		t.Errorf("the throwing stage's input is %s", got)
	}
	if thrown.Stages[1].Output != nil || thrown.Stages[2].Input != nil {
		t.Error("a stage at or after the throw carries a payload it never had")
	}
	for _, index := range []int{0, 2} {
		message := result.Messages[index]
		if message.Outcome != ReplayOutcomeOk {
			t.Errorf("message %d beside the throw is %s: %v", index, message.Outcome, stageSummaries(message))
		}
	}
	if got := jsonOf(t, result.Messages[2].Output); got != `{"price":9,"quantity":3,"status":"paid","unit":3}` {
		t.Errorf("the message after the throw produced %s", got)
	}
}

// TestReplayCriterionANeverReturningStageIsBoundedByItsOwnTimeoutMs
// bounds a stage that never returns by the step's own timeoutMs. A
// built-in step cannot hang — filter, transform and validate are finite
// evaluations in the agent — so the never-returning stage is reached
// through the interpreter's injected seam: Options.Executor, here one that
// blocks until its context ends. That seam is the one part not exercised as
// shipped; the route, the catalog and the interpreter's bound are the real
// ones, and replay_code_test.go has the same with real code. The default per-stage bound is left at its 10 s, so
// a timeout within the test's limit is the step's own 80 ms timeoutMs,
// not the default, and the next message proceeds.
func TestReplayCriterionANeverReturningStageIsBoundedByItsOwnTimeoutMs(t *testing.T) {
	t.Parallel()
	if replay.DefaultStageTimeout < time.Second {
		t.Fatalf("the default stage bound is %s; this test needs it well above the step's own", replay.DefaultStageTimeout)
	}
	tree := newReplayTree(t, replay.Options{Executor: &slowExecutor{}})
	tree.writePipeline(t, "orders", strings.Replace(customCodeYAML("python", "py"),
		"      entrypoint: Enrich\n", "      entrypoint: Enrich\n      timeoutMs: 80\n", 1))
	started := time.Now()
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"keep":true}`, 0), jsonMessage(`{"keep":false}`, 1)},
	})
	if elapsed := time.Since(started); elapsed >= replay.DefaultStageTimeout {
		t.Errorf("the replay took %s: the step's timeoutMs did not bound it", elapsed)
	}
	want := []string{"shape:ok", "enrich:timeout", "after:notRun/upstreamTimeout"}
	if got := stageSummaries(result.Messages[0]); !equalStrings(got, want) {
		t.Errorf("the never-returning stage took %v, want %v", got, want)
	}
	if result.Messages[0].Outcome != ReplayOutcomeTimeout {
		t.Errorf("the message is %s, want timeout", result.Messages[0].Outcome)
	}
	if next := result.Messages[1]; next.Outcome != ReplayOutcomeFiltered {
		t.Errorf("the message after the timeout is %s, want filtered: %v", next.Outcome, stageSummaries(next))
	}
}
