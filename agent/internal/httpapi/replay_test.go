// The replay endpoint (#29, slice 1): POST /api/pipelines/replay through
// a real server, a real catalog and the real replay service over real
// fixture pipelines on disk. These are the feature tests for the whole
// operation — the interpreter's semantics against #89's and #90's own
// cases are in internal/replay — and the rejection matrix is this
// route's own; the checks every route inherits are in guard_test.go.

package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/replay"
	"github.com/zssvaidar/kpv/agent/internal/sample"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// replayChainYAML is the successful chain: a filter, a transform and a
// validate step, in that order, over a json source.
const replayChainYAML = `id: orders
language: python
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
  - id: enrich
    type: transform
    configuration:
      mappings:
        - targetField: total
          expression: price * quantity
        - targetField: customer.name
          expression: name
  - id: check
    type: validate
    configuration:
      rules:
        - field: total
          fieldType: number
      onInvalid: drop
`

// replayTree is a scratch home with one authorized root, served by a
// server whose replay service is the real one over the real catalog.
type replayTree struct {
	home, root string
	server     *testServer
}

func newReplayTree(t *testing.T, options replay.Options) *replayTree {
	t.Helper()
	return newLoggedReplayTree(t, options, discardLogger())
}

// newLoggedReplayTree is newReplayTree with the replay service logging to
// logger.
func newLoggedReplayTree(t *testing.T, options replay.Options, logger *slog.Logger) *replayTree {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := &replayTree{home: filepath.Join(base, "home")}
	tree.root = filepath.Join(tree.home, "code")
	mustMkdir(t, tree.root)
	guard, err := projectfs.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = guard.Close() })
	browser, err := projectfs.NewBrowser(guard, tree.home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = browser.Close() })
	roots, err := projectfs.OpenRoots(browser, filepath.Join(base, "config", "kpv", "roots.json"), discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := roots.Authorize(tree.root); err != nil {
		t.Fatal(err)
	}
	pipelines, err := catalog.New(roots, guard, discardLogger())
	if err != nil {
		t.Fatal(err)
	}
	replayer, err := replay.New(pipelines, logger, options)
	if err != nil {
		t.Fatal(err)
	}
	tree.server = startServer(t, Options{Browser: browser, Roots: roots, Pipelines: pipelines, Replay: replayer})
	return tree
}

// writePipeline puts a pipeline.yaml in a directory of the root.
func (tree *replayTree) writePipeline(t *testing.T, directory, document string) {
	t.Helper()
	writeReplayFile(t, filepath.Join(tree.root, directory, "pipeline.yaml"), document)
}

// writeReplayFile writes one file, making the directories above it.
func writeReplayFile(t *testing.T, path, content string) {
	t.Helper()
	mustMkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// post sends one replay body and answers what the route answered.
func (tree *replayTree) post(t *testing.T, body any) response {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request := tree.server.allowed("/api/pipelines/replay")
	request.method = http.MethodPost
	request.body = string(encoded)
	request.headers = http.Header{"Content-Type": []string{"application/json"}}
	return tree.server.do(t, request)
}

// replayOf posts a body and decodes a 200 result, failing on anything else.
func (tree *replayTree) replayOf(t *testing.T, body any) ReplayResult {
	t.Helper()
	answer := tree.post(t, body)
	if answer.Status != http.StatusOK {
		t.Fatalf("replay answered %d: %s", answer.Status, answer.Body)
	}
	var result ReplayResult
	if err := json.Unmarshal([]byte(answer.Body), &result); err != nil {
		t.Fatalf("decode the result: %v (%s)", err, answer.Body)
	}
	return result
}

// jsonMessage is one request message carrying a text-spelled json payload.
func jsonMessage(payload string, offset int) map[string]any {
	return map[string]any{
		"key": nil, "value": payload, "headers": []any{},
		"timestamp": "2026-12-17T09:00:00.000Z", "partition": 0, "offset": offset,
	}
}

// divergenceKinds is the kinds a result carries, in its own order.
func divergenceKinds(result ReplayResult) []string {
	kinds := make([]string, 0, len(result.Divergences))
	for _, divergence := range result.Divergences {
		kinds = append(kinds, string(divergence.Kind))
	}
	return kinds
}

// stageSummary is one stage as "stepId:status[/detail]", so a whole
// message's path reads as one line in a failure.
func stageSummary(stage ReplayStage) string {
	out := stage.StepID + ":" + string(stage.Status)
	switch {
	case stage.ErrorKind != nil:
		out += "/" + string(*stage.ErrorKind)
	case stage.NotRunReason != nil:
		out += "/" + string(*stage.NotRunReason)
	}
	if stage.ValidationAction != nil {
		out += "(" + string(*stage.ValidationAction) + ")"
	}
	return out
}

func stageSummaries(message ReplayMessageResult) []string {
	out := make([]string, 0, len(message.Stages))
	for _, stage := range message.Stages {
		out = append(out, stageSummary(stage))
	}
	return out
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

// jsonOf re-spells a captured payload compactly, so a test can compare it
// to the JSON it expects without caring about member order.
func jsonOf(t *testing.T, payload *ReplayPayload) string {
	t.Helper()
	if payload == nil {
		return "(absent)"
	}
	if payload.Format == ReplayPayloadFormatText {
		if payload.Text == nil {
			return "(no text)"
		}
		return "text:" + *payload.Text
	}
	encoded, err := json.Marshal(payload.Json)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

func TestReplayCapturesEveryStageOfASuccessfulChain(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)

	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{
			jsonMessage(`{"status":"paid","price":2,"quantity":3,"name":"ada"}`, 0),
			jsonMessage(`{"status":"paid","price":1.5,"quantity":2,"name":"bo"}`, 1),
		},
	})

	if len(result.Messages) != 2 {
		t.Fatalf("got %d message entries, want 2", len(result.Messages))
	}
	for index, message := range result.Messages {
		if message.Index != index {
			t.Errorf("entry %d carries index %d", index, message.Index)
		}
		if message.Outcome != ReplayOutcomeOk {
			t.Errorf("message %d is %s, want ok: %v", index, message.Outcome, stageSummaries(message))
		}
		want := []string{"paid-only:ok", "enrich:ok", "check:ok"}
		if got := stageSummaries(message); !equalStrings(got, want) {
			t.Errorf("message %d took %v, want %v", index, got, want)
		}
	}
	// Every stage's input is the previous stage's output, and the
	// message's output is the last stage's.
	first := result.Messages[0]
	if got := jsonOf(t, first.Stages[0].Input); got != `{"name":"ada","price":2,"quantity":3,"status":"paid"}` {
		t.Errorf("the filter's input is %s", got)
	}
	if got := jsonOf(t, first.Stages[1].Output); got != `{"customer":{"name":"ada"},"name":"ada","price":2,"quantity":3,"status":"paid","total":6}` {
		t.Errorf("the transform's output is %s", got)
	}
	if got := jsonOf(t, first.Stages[2].Input); got != jsonOf(t, first.Stages[1].Output) {
		t.Errorf("the validate step's input %s is not the transform's output %s", got, jsonOf(t, first.Stages[1].Output))
	}
	if got := jsonOf(t, first.Output); got != jsonOf(t, first.Stages[2].Output) {
		t.Errorf("the message's output %s is not the last stage's %s", got, jsonOf(t, first.Stages[2].Output))
	}
	want := []string{"expressionEvaluation", "destinationSuppressed", "timestamps"}
	if got := divergenceKinds(result); !equalStrings(got, want) {
		t.Errorf("the divergences are %v, want %v", got, want)
	}
	for _, divergence := range result.Divergences {
		if divergence.Message == "" {
			t.Errorf("the %s divergence carries no sentence", divergence.Kind)
		}
	}
}

// TestReplayCapturesATextPipelinesTransformAsTheObjectItWrote replays a
// text pipeline whose transform writes a JSON object. The deployed runtime
// hands the next step that object (templates/runtime.py.tmpl, class
// Transform), so the transform's captured output, every later stage's
// input and output, and the message's output are that object spelled as
// json — never an empty text. The filter before the transform still sees
// the message's own text.
func TestReplayCapturesATextPipelinesTransformAsTheObjectItWrote(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "lines", `id: lines
language: python
source:
  id: source
  type: kafkaSource
  topic: lines.in
  messageFormat: text
destination:
  id: destination
  type: kafkaDestination
  topic: lines.out
runtimeConfiguration:
  networkMode: docker
processingSteps:
  - id: any-line
    type: filter
    configuration:
      expression: 1 + 2 == 3
  - id: wrap
    type: transform
    configuration:
      mappings:
        - targetField: sum
          expression: 1 + 2
        - targetField: meta.line
          expression: status
  - id: three-only
    type: filter
    configuration:
      expression: sum == 3
  - id: check
    type: validate
    configuration:
      rules:
        - field: sum
          fieldType: number
      onInvalid: fail
`)

	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "lines",
		"messages": []any{jsonMessage("plain words", 0)},
	})

	message := result.Messages[0]
	if got := jsonOf(t, message.Stages[1].Output); got != `{"meta":{"line":null},"sum":3}` {
		t.Errorf("the transform's output is %s, want the object it wrote", got)
	}
	if want := []string{"any-line:ok", "wrap:ok", "three-only:ok", "check:ok"}; !equalStrings(stageSummaries(message), want) {
		t.Fatalf("the message took %v, want %v", stageSummaries(message), want)
	}
	const object = `{"meta":{"line":null},"sum":3}`
	captures := map[string]*ReplayPayload{
		"the leading filter's input":  message.Stages[0].Input,
		"the leading filter's output": message.Stages[0].Output,
	}
	for name, captured := range captures {
		if got := jsonOf(t, captured); got != "text:plain words" {
			t.Errorf("%s is %s, want the message's own text", name, got)
		}
	}
	captures = map[string]*ReplayPayload{
		"the next filter's input":  message.Stages[2].Input,
		"the next filter's output": message.Stages[2].Output,
		"the validate's input":     message.Stages[3].Input,
		"the validate's output":    message.Stages[3].Output,
		"the message's output":     message.Output,
	}
	for name, captured := range captures {
		if got := jsonOf(t, captured); got != object {
			t.Errorf("%s is %s, want the transform's object %s", name, got, object)
		}
	}
	if got := jsonOf(t, message.Stages[1].Input); got != "text:plain words" {
		t.Errorf("the transform's input is %s, want the message's own text", got)
	}
}

func TestReplayRecordsAFilteredMessageAtItsNamedStageAndLeavesTheNextAlone(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)

	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{
			jsonMessage(`{"status":"open","price":2,"quantity":3,"name":"ada"}`, 0),
			jsonMessage(`{"status":"paid","price":2,"quantity":3,"name":"bo"}`, 1),
		},
	})

	dropped := result.Messages[0]
	if dropped.Outcome != ReplayOutcomeFiltered {
		t.Errorf("the filtered message is %s", dropped.Outcome)
	}
	if got := stageSummaries(dropped); !equalStrings(got, []string{"paid-only:filtered"}) {
		t.Errorf("the filtered message took %v, want only the filter stage: the later stages are absent because it never reached them", got)
	}
	if dropped.Output != nil {
		t.Errorf("the filtered message carries an output: %s", jsonOf(t, dropped.Output))
	}
	if dropped.Stages[0].Input == nil {
		t.Error("the filter stage records no input, so nothing says what was dropped")
	}
	if kept := result.Messages[1]; kept.Outcome != ReplayOutcomeOk || len(kept.Stages) != 3 {
		t.Errorf("the next message is %s with %d stages, want ok with 3: %v", kept.Outcome, len(kept.Stages), stageSummaries(kept))
	}
}

func TestReplayRecordsTheConfiguredValidationAction(t *testing.T) {
	t.Parallel()
	for _, action := range []struct {
		onInvalid       string
		wantStage       string
		wantOutcome     ReplayOutcome
		wantDivergences []string
	}{
		{"drop", "check:ok(drop)", ReplayOutcomeFiltered,
			[]string{"expressionEvaluation", "destinationSuppressed", "timestamps"}},
		{"deadLetter", "check:ok(deadLetter)", ReplayOutcomeFiltered,
			[]string{"expressionEvaluation", "deadLetterSuppressed", "destinationSuppressed", "timestamps"}},
		{"fail", "check:error/validationFailed(fail)", ReplayOutcomeError,
			[]string{"expressionEvaluation", "destinationSuppressed", "timestamps"}},
	} {
		t.Run(action.onInvalid, func(t *testing.T) {
			t.Parallel()
			tree := newReplayTree(t, replay.Options{})
			document := `id: orders
language: python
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
  - id: check
    type: validate
    configuration:
      rules:
        - field: total
          fieldType: number
      onInvalid: ` + action.onInvalid + `
      deadLetterTopic: orders.dead
`
			tree.writePipeline(t, "orders", document)
			result := tree.replayOf(t, map[string]any{
				"root": tree.root, "directory": "orders",
				"messages": []any{jsonMessage(`{"total":"nine"}`, 0), jsonMessage(`{"total":9}`, 1)},
			})
			invalid := result.Messages[0]
			if got := stageSummaries(invalid); !equalStrings(got, []string{action.wantStage}) {
				t.Errorf("the invalid message took %v, want %v", got, []string{action.wantStage})
			}
			if invalid.Outcome != action.wantOutcome {
				t.Errorf("the invalid message is %s, want %s", invalid.Outcome, action.wantOutcome)
			}
			if invalid.Output != nil {
				t.Errorf("the invalid message carries an output: %s", jsonOf(t, invalid.Output))
			}
			if got := divergenceKinds(result); !equalStrings(got, action.wantDivergences) {
				t.Errorf("the divergences are %v, want %v", got, action.wantDivergences)
			}
			if valid := result.Messages[1]; valid.Outcome != ReplayOutcomeOk {
				t.Errorf("the valid message is %s, want ok", valid.Outcome)
			}
		})
	}
}

func TestReplayAttributesAFailingStageAndMarksTheRestNotRun(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	// A division by zero is #90's notFinite, which #89 makes a step
	// failure with the expression kind at the step that evaluated it.
	tree.writePipeline(t, "orders", `id: orders
language: python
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
  - id: ratio
    type: transform
    configuration:
      mappings:
        - targetField: share
          expression: price / quantity
  - id: check
    type: validate
    configuration:
      rules:
        - field: share
      onInvalid: drop
`)
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"price":1,"quantity":0}`, 0), jsonMessage(`{"price":1,"quantity":2}`, 1)},
	})

	failed := result.Messages[0]
	want := []string{"ratio:error/expression", "check:notRun/upstreamError"}
	if got := stageSummaries(failed); !equalStrings(got, want) {
		t.Errorf("the failing message took %v, want %v", got, want)
	}
	if failed.Outcome != ReplayOutcomeError {
		t.Errorf("the failing message is %s, want error", failed.Outcome)
	}
	if failed.Stages[0].Output != nil {
		t.Error("the failing stage carries an output")
	}
	if next := result.Messages[1]; next.Outcome != ReplayOutcomeOk {
		t.Errorf("the message after a failure is %s, want ok: %v", next.Outcome, stageSummaries(next))
	}
}

func TestReplayReportsAPayloadThatIsNotTheDeclaredFormat(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"status":`, 0)},
	})
	want := []string{"paid-only:error/invalidPayload", "enrich:notRun/upstreamError", "check:notRun/upstreamError"}
	if got := stageSummaries(result.Messages[0]); !equalStrings(got, want) {
		t.Errorf("a payload that does not parse took %v, want %v", got, want)
	}
	if result.Messages[0].Stages[0].Input != nil {
		t.Error("the first stage records an input, but no payload could be made from the message's bytes")
	}
	// No step saw a payload, so no expression was evaluated and that
	// divergence is absent.
	if got := divergenceKinds(result); !equalStrings(got, []string{"destinationSuppressed", "timestamps"}) {
		t.Errorf("the divergences are %v", got)
	}
}

func TestReplayAnswersAnEmptyResultForNoMessages(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders", "messages": []any{},
	})
	if len(result.Messages) != 0 || len(result.Divergences) != 0 {
		t.Errorf("an empty replay answered %d messages and %d divergences, want none of either",
			len(result.Messages), len(result.Divergences))
	}
	// The decided rule for empty input: both lists empty, even
	// destinationSuppressed, because nothing ran to diverge.
	body := tree.post(t, map[string]any{
		"root": tree.root, "directory": "orders", "messages": []any{},
	}).Body
	if !strings.Contains(body, `"messages":[]`) || !strings.Contains(body, `"divergences":[]`) {
		t.Errorf("an empty replay does not spell both lists as empty arrays: %s", body)
	}
}

func TestReplayCarriesAPipelineWithNoStepsStraightThrough(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", `id: orders
language: typescript
source:
  id: source
  type: kafkaSource
  topic: orders.in
  messageFormat: text
destination:
  id: destination
  type: kafkaDestination
  topic: orders.out
runtimeConfiguration:
  networkMode: docker
`)
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage("hello", 0)},
	})
	message := result.Messages[0]
	if message.Outcome != ReplayOutcomeOk || len(message.Stages) != 0 {
		t.Fatalf("a pipeline with no steps answered %s with %d stages", message.Outcome, len(message.Stages))
	}
	if got := jsonOf(t, message.Output); got != "text:hello" {
		t.Errorf("the output is %s, want the text payload unchanged", got)
	}
	// No expression ran, so that divergence is absent; the destination is
	// still suppressed and the timestamp still carried.
	if got := divergenceKinds(result); !equalStrings(got, []string{"destinationSuppressed", "timestamps"}) {
		t.Errorf("the divergences are %v", got)
	}
}

// customCodeYAML is a one-custom-code-step pipeline in the named language.
func customCodeYAML(language, extension string) string {
	return `id: orders
language: ` + language + `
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
  - id: shape
    type: filter
    configuration:
      expression: keep == true
  - id: enrich
    type: customCode
    configuration:
      entrypoint: Enrich
    customCode:
      path: src/enrich.` + extension + `
  - id: after
    type: transform
    configuration:
      mappings:
        - targetField: done
          expression: "true"
`
}

// customCodeFirstYAML is customCodeYAML with the custom-code step first,
// so no built-in step runs before it.
func customCodeFirstYAML(language, extension string) string {
	return `id: orders
language: ` + language + `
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
  - id: enrich
    type: customCode
    configuration:
      entrypoint: Enrich
    customCode:
      path: src/enrich.` + extension + `
  - id: after
    type: transform
    configuration:
      mappings:
        - targetField: done
          expression: "true"
`
}

func TestReplayDoesNotRunCustomCodeAndNamesTheStep(t *testing.T) {
	t.Parallel()
	for _, language := range []struct{ name, extension string }{
		{"python", "py"}, {"typescript", "ts"}, {"go", "go"},
	} {
		t.Run(language.name, func(t *testing.T) {
			t.Parallel()
			// Without RunCode no executor is wired, so no custom code of
			// any language runs.
			tree := newReplayTree(t, replay.Options{})
			tree.writePipeline(t, "orders", customCodeYAML(language.name, language.extension))
			result := tree.replayOf(t, map[string]any{
				"root": tree.root, "directory": "orders",
				"messages": []any{jsonMessage(`{"keep":true}`, 0)},
			})
			message := result.Messages[0]
			want := []string{"shape:ok", "enrich:notRun/customCodeNotRun", "after:notRun/customCodeNotRun"}
			if got := stageSummaries(message); !equalStrings(got, want) {
				t.Errorf("a %s custom-code step took %v, want %v", language.name, got, want)
			}
			if message.Outcome != ReplayOutcomeNotRun {
				t.Errorf("the message is %s, want notRun", message.Outcome)
			}
			named := false
			for _, divergence := range result.Divergences {
				if divergence.Kind != ReplayDivergenceKindCustomCodeNotRun {
					continue
				}
				named = true
				if !equalStrings(divergence.StepIds, []string{"enrich"}) {
					t.Errorf("the customCodeNotRun divergence names %v, want only the custom-code step", divergence.StepIds)
				}
			}
			if !named {
				t.Errorf("no customCodeNotRun divergence: %v", divergenceKinds(result))
			}
			// The built-in stage before it replayed identically in every
			// language: its output is the payload unchanged.
			if got := jsonOf(t, message.Stages[0].Output); got != `{"keep":true}` {
				t.Errorf("the filter stage's output in %s is %s", language.name, got)
			}
		})
	}
}

func TestReplayNamesAFirstCustomCodeStepNotRunWhenThePayloadIsInvalid(t *testing.T) {
	t.Parallel()
	// No executor is wired, as without RunCode. The payload does not
	// parse as JSON, so the first step never sees it and never runs.
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", customCodeFirstYAML("python", "py"))
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"status":`, 0)},
	})
	message := result.Messages[0]
	want := []string{"enrich:error/invalidPayload", "after:notRun/upstreamError"}
	if got := stageSummaries(message); !equalStrings(got, want) {
		t.Errorf("a payload that does not parse took %v, want %v", got, want)
	}
	if message.Outcome != ReplayOutcomeError {
		t.Errorf("the message is %s, want error", message.Outcome)
	}
	kinds := divergenceKinds(result)
	for _, kind := range kinds {
		if kind == string(ReplayDivergenceKindCustomCodeExecution) {
			t.Errorf("a custom-code step that never ran is reported as executed: %v", kinds)
		}
		if kind == string(ReplayDivergenceKindExpressionEvaluation) {
			t.Errorf("no expression was evaluated, yet expressionEvaluation is reported: %v", kinds)
		}
	}
	named := false
	for _, divergence := range result.Divergences {
		if divergence.Kind != ReplayDivergenceKindCustomCodeNotRun {
			continue
		}
		named = true
		if !equalStrings(divergence.StepIds, []string{"enrich"}) {
			t.Errorf("the customCodeNotRun divergence names %v, want [enrich]", divergence.StepIds)
		}
	}
	if !named {
		t.Errorf("no customCodeNotRun divergence: %v", kinds)
	}
}

// countingExecutor is an Executor that counts its calls and answers fail
// as an error when it is set, or the payload it was handed otherwise.
type countingExecutor struct {
	calls atomic.Int32
	fail  bool
}

func (e *countingExecutor) Execute(_ context.Context, invocation replay.Invocation) (replay.Answer, error) {
	e.calls.Add(1)
	if e.fail {
		return replay.Answer{}, errors.New("the executor was called")
	}
	return unchangedAnswer(invocation), nil
}

// unchangedAnswer is a fake executor's answer for code that returned the
// message as it was given.
func unchangedAnswer(invocation replay.Invocation) replay.Answer {
	return replay.Answer{Payload: invocation.Payload, Message: invocation.Message, TimestampMs: invocation.TimestampMs}
}

// stepIDsOf is the stepIds of the result's divergence of kind, and
// whether there is one.
func stepIDsOf(result ReplayResult, kind ReplayDivergenceKind) ([]string, bool) {
	for _, divergence := range result.Divergences {
		if divergence.Kind == kind {
			return divergence.StepIds, true
		}
	}
	return nil, false
}

func TestReplayNeverCallsTheExecutorForAFirstCustomCodeStepWhenThePayloadIsInvalid(t *testing.T) {
	t.Parallel()
	// An executor is wired, so a custom-code step the code ran would show
	// as a call and as customCodeExecution. The payload does not parse,
	// so the executor is never handed it.
	executor := &countingExecutor{fail: true}
	tree := newReplayTree(t, replay.Options{StageTimeout: time.Minute, Executor: executor})
	tree.writePipeline(t, "orders", customCodeFirstYAML("python", "py"))
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"status":`, 0)},
	})
	want := []string{"enrich:error/invalidPayload", "after:notRun/upstreamError"}
	if got := stageSummaries(result.Messages[0]); !equalStrings(got, want) {
		t.Errorf("a payload that does not parse took %v, want %v", got, want)
	}
	if got := divergenceKinds(result); !equalStrings(got, []string{"customCodeNotRun", "destinationSuppressed", "timestamps"}) {
		t.Errorf("the divergences are %v", got)
	}
	if ids, _ := stepIDsOf(result, ReplayDivergenceKindCustomCodeNotRun); !equalStrings(ids, []string{"enrich"}) {
		t.Errorf("the customCodeNotRun divergence names %v, want [enrich]", ids)
	}
	if calls := executor.calls.Load(); calls != 0 {
		t.Errorf("the executor was called %d times, want never", calls)
	}
}

func TestReplayDoesNotNameADownstreamCustomCodeStepWhenThePayloadIsInvalid(t *testing.T) {
	t.Parallel()
	// The built-in step is first, so it carries invalidPayload. A
	// custom-code step only downstream of the error is notRun with
	// upstreamError and is not named, as before: no custom-code
	// divergence at all.
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", customCodeYAML("python", "py"))
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"status":`, 0)},
	})
	want := []string{"shape:error/invalidPayload", "enrich:notRun/upstreamError", "after:notRun/upstreamError"}
	if got := stageSummaries(result.Messages[0]); !equalStrings(got, want) {
		t.Errorf("a payload that does not parse took %v, want %v", got, want)
	}
	if got := divergenceKinds(result); !equalStrings(got, []string{"destinationSuppressed", "timestamps"}) {
		t.Errorf("the divergences are %v", got)
	}
}

func TestReplayNamesAFirstCustomCodeStepTheExecutorRanAsExecuted(t *testing.T) {
	t.Parallel()
	// The same custom-first pipeline with a valid payload: the executor
	// is called, so the step is executed, not not run.
	executor := &countingExecutor{}
	tree := newReplayTree(t, replay.Options{StageTimeout: time.Minute, Executor: executor})
	tree.writePipeline(t, "orders", customCodeFirstYAML("python", "py"))
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"keep":true}`, 0)},
	})
	message := result.Messages[0]
	if len(message.Stages) == 0 || message.Stages[0].StepID != "enrich" || message.Stages[0].Status != ReplayStageStatusOk {
		t.Fatalf("the custom-code step took %v, want enrich:ok first", stageSummaries(message))
	}
	ids, executed := stepIDsOf(result, ReplayDivergenceKindCustomCodeExecution)
	if !executed || !equalStrings(ids, []string{"enrich"}) {
		t.Errorf("customCodeExecution names %v (present %t), want [enrich]: %v", ids, executed, divergenceKinds(result))
	}
	if _, notRun := stepIDsOf(result, ReplayDivergenceKindCustomCodeNotRun); notRun {
		t.Errorf("a custom-code step the executor ran is named not run: %v", divergenceKinds(result))
	}
	if calls := executor.calls.Load(); calls != 1 {
		t.Errorf("the executor was called %d times, want once", calls)
	}
}

// slowExecutor stands in for the subprocess executor: it blocks until the
// step's own bound cancels it, which is a never-returning stage without an
// interpreter. replay_code_test.go has the same with real ones.
type slowExecutor struct {
	entered chan struct{}
	once    sync.Once
}

func (e *slowExecutor) Execute(ctx context.Context, _ replay.Invocation) (replay.Answer, error) {
	e.once.Do(func() {
		if e.entered != nil {
			close(e.entered)
		}
	})
	<-ctx.Done()
	return replay.Answer{}, ctx.Err()
}

func TestReplayBoundsANeverReturningStageAndMarksTheRestNotRun(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{
		StageTimeout: 50 * time.Millisecond,
		Executor:     &slowExecutor{},
	})
	tree.writePipeline(t, "orders", customCodeYAML("python", "py"))
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"keep":true}`, 0), jsonMessage(`{"keep":false}`, 1)},
	})
	want := []string{"shape:ok", "enrich:timeout", "after:notRun/upstreamTimeout"}
	if got := stageSummaries(result.Messages[0]); !equalStrings(got, want) {
		t.Errorf("a never-returning stage took %v, want %v", got, want)
	}
	if result.Messages[0].Outcome != ReplayOutcomeTimeout {
		t.Errorf("the message is %s, want timeout", result.Messages[0].Outcome)
	}
	// The next message still replays: it is filtered at the first step,
	// which is before the stage that hung.
	if next := result.Messages[1]; next.Outcome != ReplayOutcomeFiltered {
		t.Errorf("the message after a timeout is %s, want filtered: %v", next.Outcome, stageSummaries(next))
	}
}

func TestReplayMarksTheMessagesItsDeadlineNeverStarted(t *testing.T) {
	t.Parallel()
	entered := make(chan struct{})
	tree := newReplayTree(t, replay.Options{
		Deadline:     250 * time.Millisecond,
		StageTimeout: time.Minute,
		Executor:     &slowExecutor{entered: entered},
	})
	tree.writePipeline(t, "orders", customCodeYAML("python", "py"))
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"keep":true}`, 0), jsonMessage(`{"keep":true}`, 1)},
	})
	select {
	case <-entered:
	default:
		t.Fatal("the executor was never entered, so the deadline did not stop a running replay")
	}
	if len(result.Messages) != 2 {
		t.Fatalf("got %d entries, want one for every message sent", len(result.Messages))
	}
	// The first message was running when the deadline expired; the second
	// never started, and says so rather than being left out.
	if got := result.Messages[0].Outcome; got != ReplayOutcomeTimeout {
		t.Errorf("the running message is %s, want timeout", got)
	}
	want := []string{"shape:notRun/deadline", "enrich:notRun/deadline", "after:notRun/deadline"}
	if got := stageSummaries(result.Messages[1]); !equalStrings(got, want) {
		t.Errorf("the message the deadline never started took %v, want %v", got, want)
	}
	if got := result.Messages[1].Outcome; got != ReplayOutcomeTimeout {
		t.Errorf("the message the deadline never started is %s, want timeout", got)
	}
}

// blockingExecutor holds every invocation until it is released, so a
// second replay meets the semaphore.
type blockingExecutor struct {
	entered chan struct{}
	release chan struct{}
}

func (e *blockingExecutor) Execute(_ context.Context, invocation replay.Invocation) (replay.Answer, error) {
	e.entered <- struct{}{}
	<-e.release
	return unchangedAnswer(invocation), nil
}

func TestReplayAnswersBusyBeyondItsOwnSemaphore(t *testing.T) {
	t.Parallel()
	executor := &blockingExecutor{entered: make(chan struct{}), release: make(chan struct{})}
	tree := newReplayTree(t, replay.Options{
		MaxConcurrent: 1, StageTimeout: time.Minute, Executor: executor,
	})
	tree.writePipeline(t, "orders", customCodeYAML("python", "py"))
	body := map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"keep":true}`, 0)},
	}
	first := make(chan response, 1)
	go func() { first <- tree.post(t, body) }()
	<-executor.entered

	busy := tree.post(t, body)
	if busy.Status != http.StatusConflict {
		t.Fatalf("a second concurrent replay answered %d: %s", busy.Status, busy.Body)
	}
	var failure ReplayError
	if err := json.Unmarshal([]byte(busy.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != ReplayErrorKindBusy || failure.Message != replayFailures[ReplayErrorKindBusy].message {
		t.Errorf("the busy answer is %s %q", failure.Error, failure.Message)
	}
	close(executor.release)
	if answer := <-first; answer.Status != http.StatusOK {
		t.Errorf("the first replay answered %d: %s", answer.Status, answer.Body)
	}
}

// deafExecutor never returns and never looks at its context, which is
// the worst an executor can do: the stage's bound still holds.
type deafExecutor struct{ release chan struct{} }

func (e *deafExecutor) Execute(_ context.Context, invocation replay.Invocation) (replay.Answer, error) {
	<-e.release
	return unchangedAnswer(invocation), nil
}

func TestReplayBoundsAStageWhoseExecutorIgnoresItsContext(t *testing.T) {
	t.Parallel()
	executor := &deafExecutor{release: make(chan struct{})}
	t.Cleanup(func() { close(executor.release) })
	tree := newReplayTree(t, replay.Options{StageTimeout: 50 * time.Millisecond, Executor: executor})
	tree.writePipeline(t, "orders", customCodeYAML("python", "py"))
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"keep":true}`, 0), jsonMessage(`{"keep":true}`, 1)},
	})
	want := []string{"shape:ok", "enrich:timeout", "after:notRun/upstreamTimeout"}
	for _, message := range result.Messages {
		if got := stageSummaries(message); !equalStrings(got, want) {
			t.Errorf("message %d took %v, want %v", message.Index, got, want)
		}
		if message.Outcome != ReplayOutcomeTimeout {
			t.Errorf("message %d is %s, want timeout", message.Index, message.Outcome)
		}
	}
}

func TestReplayRunsTwoAtOnceByDefaultAndAnswersBusyBeyond(t *testing.T) {
	t.Parallel()
	if replay.DefaultMaxConcurrent != 2 {
		t.Fatalf("the default concurrency is %d, the issue pins 2", replay.DefaultMaxConcurrent)
	}
	executor := &blockingExecutor{entered: make(chan struct{}), release: make(chan struct{})}
	tree := newReplayTree(t, replay.Options{StageTimeout: time.Minute, Executor: executor})
	tree.writePipeline(t, "orders", customCodeYAML("python", "py"))
	body := map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(`{"keep":true}`, 0)},
	}
	running := make(chan response, 2)
	for range 2 {
		go func() { running <- tree.post(t, body) }()
		<-executor.entered
	}
	if third := tree.post(t, body); third.Status != http.StatusConflict || !strings.Contains(third.Body, `"busy"`) {
		t.Errorf("a third concurrent replay answered %d: %s", third.Status, third.Body)
	}
	close(executor.release)
	for range 2 {
		if answer := <-running; answer.Status != http.StatusOK {
			t.Errorf("a running replay answered %d: %s", answer.Status, answer.Body)
		}
	}
}

// The per-message cap is #26's sampled payload cap, so a sampled message
// is never too large to replay; #28's saved value cap is held to both in
// messages_test.go. replay cannot import sample (it holds a
// broker client), so the two numbers are held equal here.
func TestReplayPayloadCapIsTheSampledMessageCap(t *testing.T) {
	t.Parallel()
	if replay.MaxPayloadBytes != sample.DefaultMaxPayloadBytes {
		t.Errorf("replay caps a payload at %d bytes, a sampled message at %d", replay.MaxPayloadBytes, sample.DefaultMaxPayloadBytes)
	}
}

func TestReplayRefusesABodyBeyondItsBounds(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)

	tooMany := make([]any, replay.MaxMessages+1)
	for index := range tooMany {
		tooMany[index] = jsonMessage(`{"status":"paid","price":1,"quantity":1,"name":"x"}`, index)
	}
	oversize := jsonMessage(`"`+strings.Repeat("x", replay.MaxPayloadBytes)+`"`, 0)

	for _, refused := range []struct {
		name string
		body any
	}{
		{"more messages than the cap", map[string]any{"root": tree.root, "directory": "orders", "messages": tooMany}},
		{"a payload over the payload cap", map[string]any{"root": tree.root, "directory": "orders", "messages": []any{oversize}}},
	} {
		t.Run(refused.name, func(t *testing.T) {
			answer := tree.post(t, refused.body)
			if answer.Status != http.StatusBadRequest {
				t.Fatalf("answered %d: %s", answer.Status, answer.Body)
			}
			var failure ReplayError
			if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
				t.Fatal(err)
			}
			if failure.Error != ReplayErrorKindInvalid {
				t.Errorf("the answer is %s, want invalid", failure.Error)
			}
		})
	}
	// Exactly at the message cap still runs.
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders", "messages": tooMany[:replay.MaxMessages],
	})
	if len(result.Messages) != replay.MaxMessages {
		t.Errorf("a replay exactly at the cap answered %d entries", len(result.Messages))
	}
}

func TestReplayAcceptsAPayloadExactlyAtTheCap(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	// A JSON string of exactly MaxPayloadBytes bytes, quotes included.
	atCap := `"` + strings.Repeat("x", replay.MaxPayloadBytes-2) + `"`
	result := tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(atCap, 0)},
	})
	if len(result.Messages) != 1 {
		t.Fatalf("a payload exactly at the cap answered %d entries", len(result.Messages))
	}
	overCap := `"` + strings.Repeat("x", replay.MaxPayloadBytes-1) + `"`
	answer := tree.post(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{jsonMessage(overCap, 0)},
	})
	if answer.Status != http.StatusBadRequest {
		t.Fatalf("a payload one byte over the cap answered %d: %s", answer.Status, answer.Body)
	}
	var failure ReplayError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != ReplayErrorKindInvalid {
		t.Errorf("the answer is %s, want invalid", failure.Error)
	}
}

func TestReplayRejectionMatrix(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	mustMkdir(t, filepath.Join(tree.root, "empty"))
	writeReplayFile(t, filepath.Join(tree.root, "broken", "pipeline.yaml"), "id: [unbalanced\n")

	one := []any{jsonMessage(`{"status":"paid","price":1,"quantity":1,"name":"x"}`, 0)}
	for _, refused := range []struct {
		name   string
		body   any
		status int
		kind   ReplayErrorKind
	}{
		{"no root", map[string]any{"messages": one}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"an empty root", map[string]any{"root": "", "messages": one}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"neither messages nor setName", map[string]any{"root": tree.root, "directory": "orders"}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"messages that are not an array", map[string]any{"root": tree.root, "messages": "one"}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"an empty directory", map[string]any{"root": tree.root, "directory": "", "messages": one}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"an extra field", map[string]any{"root": tree.root, "directory": "orders", "messages": one, "produce": true}, http.StatusBadRequest, ReplayErrorKindInvalid},
		// Exactly one of messages and setName (#28), and a setName is the
		// name of a saved set, never a path. No pipeline here has a
		// messages file.
		{"a setName beside messages", map[string]any{"root": tree.root, "directory": "orders", "messages": one, "setName": "orders"}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"an empty setName", map[string]any{"root": tree.root, "directory": "orders", "setName": ""}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"a path-shaped setName", map[string]any{"root": tree.root, "directory": "orders", "setName": "../x"}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"a null setName", map[string]any{"root": tree.root, "directory": "orders", "setName": nil}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"a numeric setName", map[string]any{"root": tree.root, "directory": "orders", "setName": 1}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"a setName with no messages file", map[string]any{"root": tree.root, "directory": "orders", "setName": "orders"}, http.StatusNotFound, ReplayErrorKindNotFound},
		{"a setName under an unauthorized root", map[string]any{"root": filepath.Join(tree.home, "elsewhere"), "setName": "orders"}, http.StatusForbidden, ReplayErrorKindNotAuthorized},
		{"a message with no value", map[string]any{"root": tree.root, "directory": "orders", "messages": []any{
			map[string]any{"key": nil, "headers": []any{}, "timestamp": "2026-12-17T09:00:00.000Z", "partition": 0, "offset": 0},
		}}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"a message with an unknown encoding", map[string]any{"root": tree.root, "directory": "orders", "messages": []any{
			map[string]any{"key": nil, "value": "e30=", "valueEncoding": "hex", "headers": []any{},
				"timestamp": "2026-12-17T09:00:00.000Z", "partition": 0, "offset": 0},
		}}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"a message with a negative offset", map[string]any{"root": tree.root, "directory": "orders", "messages": []any{
			map[string]any{"key": nil, "value": "{}", "headers": []any{},
				"timestamp": "2026-12-17T09:00:00.000Z", "partition": 0, "offset": -1},
		}}, http.StatusBadRequest, ReplayErrorKindInvalid},
		{"an unauthorized root", map[string]any{"root": filepath.Join(tree.home, "elsewhere"), "messages": one}, http.StatusForbidden, ReplayErrorKindNotAuthorized},
		{"a directory with no pipeline", map[string]any{"root": tree.root, "directory": "empty", "messages": one}, http.StatusNotFound, ReplayErrorKindNotFound},
		{"a pipeline.yaml that does not load", map[string]any{"root": tree.root, "directory": "broken", "messages": one}, http.StatusUnprocessableEntity, ReplayErrorKindUnreadable},
	} {
		t.Run(refused.name, func(t *testing.T) {
			answer := tree.post(t, refused.body)
			if answer.Status != refused.status {
				t.Fatalf("answered %d, want %d: %s", answer.Status, refused.status, answer.Body)
			}
			var failure ReplayError
			if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
				t.Fatal(err)
			}
			if failure.Error != refused.kind {
				t.Errorf("the answer is %s, want %s", failure.Error, refused.kind)
			}
			if failure.Message != replayFailures[refused.kind].message {
				t.Errorf("the %s message is %q, not the table's", failure.Error, failure.Message)
			}
			if strings.Contains(answer.Body, tree.home) {
				t.Errorf("the answer carries a path from the tree: %s", answer.Body)
			}
		})
	}
}

// replayDeadlineRecorder records the write deadlines a handler sets on its
// connection.
type replayDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (r *replayDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	r.deadlines = append(r.deadlines, deadline)
	return nil
}

// The server's own write timeout is shorter than a replay may take, so the
// route moves the connection's deadline past the replay's, or the answer of
// a long replay is lost. A body it refuses keeps the server's.
func TestReplayMayAnswerUpToItsOwnDeadline(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	serve := func(body map[string]any) *replayDeadlineRecorder {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, tree.server.URL()+"/api/pipelines/replay", strings.NewReader(string(encoded)))
		request.Header.Set("Authorization", "Bearer "+tree.server.Token().Secret())
		request.Header.Set("Origin", tree.server.URL())
		request.Header.Set("Content-Type", "application/json")
		recorded := &replayDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
		tree.server.http.Handler.ServeHTTP(recorded, request)
		return recorded
	}

	before := time.Now()
	ran := serve(map[string]any{"root": tree.root, "directory": "orders", "messages": []any{jsonMessage(`{"status":"open"}`, 0)}})
	if ran.Code != http.StatusOK {
		t.Fatalf("the replay answered %d: %s", ran.Code, ran.Body)
	}
	if len(ran.deadlines) != 1 || !ran.deadlines[0].After(before.Add(replay.DefaultDeadline)) {
		t.Errorf("the write deadlines set are %v, want one later than %s after %v", ran.deadlines, replay.DefaultDeadline, before)
	}

	refused := serve(map[string]any{"root": tree.root, "directory": "orders"})
	if refused.Code != http.StatusBadRequest {
		t.Fatalf("a body with no messages answered %d: %s", refused.Code, refused.Body)
	}
	if len(refused.deadlines) != 0 {
		t.Errorf("a refused body set the write deadlines %v, want none", refused.deadlines)
	}
}

func TestReplayWritesNothingAndProducesNothing(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	tree.saveSet(t, "orders", "paid", messagesOf(`{"status":"paid","price":2,"quantity":3,"name":"ada"}`, `{"status":"open"}`))
	before := sourcetest.Snapshot(t, tree.home)
	tree.replayOf(t, map[string]any{
		"root": tree.root, "directory": "orders",
		"messages": []any{
			jsonMessage(`{"status":"paid","price":2,"quantity":3,"name":"ada"}`, 0),
			jsonMessage(`{"status":"open"}`, 1),
		},
	})
	if result := tree.replayOf(t, tree.setBody("orders", "paid")); len(result.Messages) != 2 {
		t.Fatalf("the saved set replayed %d messages, want 2", len(result.Messages))
	}
	after := sourcetest.Snapshot(t, tree.home)
	if len(before) != len(after) {
		t.Fatalf("the tree holds %d files after a replay, it held %d", len(after), len(before))
	}
	for path, content := range before {
		if after[path] != content {
			t.Errorf("%s changed during a replay", path)
		}
	}
}

func TestReplayRouteIsRejectedWithoutAService(t *testing.T) {
	t.Parallel()
	server := startServer(t, Options{})
	request := server.allowed("/api/pipelines/replay")
	request.method = http.MethodPost
	request.body = `{"root":"/x","messages":[]}`
	request.headers = http.Header{"Content-Type": []string{"application/json"}}
	if answer := server.do(t, request); answer.Status != http.StatusNotFound {
		t.Errorf("a server with no replay service answered %d, want the uniform rejection", answer.Status)
	}
}
