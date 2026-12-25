package replay

// The interpreter over a pipeline's built-in steps. The semantics are
// #89's, reimplemented here once from the contract text and judged
// against the same cases the generated runtimes run (contract_test.go,
// expression_test.go); where the Python runtime's rendering settles a
// question the contract leaves open — a transform whose payload is not a
// JSON object, a nested target whose member is not an object — the
// comment at that line says so and follows it.

import (
	"context"
	"encoding/json"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/expression"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// compiledMapping is one transform mapping: where it writes and what it
// evaluates.
type compiledMapping struct {
	target []string
	node   expression.Node
}

// compiledRule is one validation rule: the field it resolves, whether it
// must be present, and the JSON type it must have when it matters.
type compiledRule struct {
	field     []string
	required  bool
	fieldType string
}

// compiledStep is one processing step with its expressions and field
// paths already parsed. parseFailed is a step holding an expression or a
// field path that does not parse at all: every message fails at that
// stage with FailureExpression rather than the step quietly doing
// nothing. Generation refuses such a pipeline before a deploy, so this
// is the local answer to a pipeline that was never generated.
type compiledStep struct {
	id          string
	typ         StepType
	parseFailed bool

	filter       expression.Node
	keepOnMatch  bool
	mappings     []compiledMapping
	dropUnmapped bool
	rules        []compiledRule
	onInvalid    ValidationAction

	entrypoint string
	path       string
	timeoutMs  int
}

// expressionBearing reports whether this step's behaviour comes from an
// expression or a field path, which is what the expressionEvaluation
// divergence is about. A transform with no mappings has nothing to
// evaluate, so it bears none; one whose mapping did not parse still
// counts, as the evaluator's parser judged it.
func (c compiledStep) expressionBearing() bool {
	if c.typ == StepTransform {
		return len(c.mappings) > 0 || c.parseFailed
	}
	return c.typ == StepFilter || c.typ == StepValidate
}

// plan is one pipeline ready to replay: its payload format, its language
// and its steps in order, and what custom code is told beside them: where
// the pipeline is, its source topic and whether its destination is text.
type plan struct {
	format     Format
	language   string
	steps      []compiledStep
	location   catalog.Location
	directory  string
	topic      string
	textOutput bool
}

// compile parses every expression and field path of the pipeline's
// processing steps once, before any message runs. Nothing here can fail:
// a text that does not parse makes its step parseFailed, which every
// message then reports at that stage.
func compile(model *pipeline.Pipeline, steps []pipeline.Step) *plan {
	built := &plan{format: FormatJSON, language: string(model.Language), steps: make([]compiledStep, 0, len(steps))}
	if model.Source.MessageFormat != nil && *model.Source.MessageFormat == pipeline.MessageFormatText {
		built.format = FormatText
	}
	built.topic = string(model.Source.Topic)
	built.textOutput = model.Destination.MessageFormat == pipeline.MessageFormatText
	for _, step := range steps {
		built.steps = append(built.steps, compileStep(step))
	}
	return built
}

func compileStep(step pipeline.Step) compiledStep {
	compiled := compiledStep{id: string(step.StepID()), typ: StepType(step.StepType())}
	switch typed := step.(type) {
	case *pipeline.FilterStep:
		node, err := expression.ParseExpression(string(typed.Configuration.Expression))
		if err != nil {
			compiled.parseFailed = true
			return compiled
		}
		compiled.filter = node
		compiled.keepOnMatch = typed.Configuration.KeepOnMatch
	case *pipeline.TransformStep:
		for _, mapping := range typed.Configuration.Mappings {
			node, err := expression.ParseExpression(string(mapping.Expression))
			if err != nil {
				compiled.parseFailed = true
				return compiled
			}
			target, err := expression.ParseFieldPath(string(mapping.TargetField))
			if err != nil {
				compiled.parseFailed = true
				return compiled
			}
			compiled.mappings = append(compiled.mappings, compiledMapping{target: target.Segments, node: node})
		}
		compiled.dropUnmapped = typed.Configuration.DropUnmappedFields
	case *pipeline.ValidateStep:
		for _, rule := range typed.Configuration.Rules {
			field, err := expression.ParseFieldPath(string(rule.Field))
			if err != nil {
				compiled.parseFailed = true
				return compiled
			}
			built := compiledRule{field: field.Segments, required: rule.Required}
			if rule.FieldType != nil {
				built.fieldType = string(*rule.FieldType)
			}
			compiled.rules = append(compiled.rules, built)
		}
		compiled.onInvalid = ValidationAction(typed.Configuration.OnInvalid)
	case *pipeline.CustomCodeStep:
		compiled.entrypoint = typed.Configuration.Entrypoint
		if typed.Configuration.TimeoutMs != nil {
			compiled.timeoutMs = *typed.Configuration.TimeoutMs
		}
		if typed.CustomCode != nil {
			compiled.path = typed.CustomCode.Path
		}
	}
	return compiled
}

// notStarted is the entry for a message the replay's deadline expired
// before: every stage is notRun with reason deadline, and the outcome is
// timeout. Nothing about the message was learned, and saying so is the
// point — it is never left out of the answer.
func (p *plan) notStarted(index int) MessageResult {
	stages := make([]Stage, 0, len(p.steps))
	for _, step := range p.steps {
		stages = append(stages, Stage{
			StepID: step.id, StepType: step.typ,
			Status: StatusNotRun, NotRunReason: ReasonDeadline,
		})
	}
	return MessageResult{Index: index, Stages: stages, Outcome: OutcomeTimeout}
}

// record is the message beside its payload as it goes from step to step. A
// custom-code step's answer replaces both parts for later custom-code
// steps; a built-in step reads and changes neither.
type record struct {
	message     Message
	timestampMs int64
}

// replayMessage runs one message through every step and captures what
// each did. The next message is unaffected by this one, whatever
// happened: nothing here is shared between messages but the plan, which
// is read-only.
func (s *Store) replayMessage(ctx context.Context, p *plan, index int, input decodedMessage) MessageResult {
	payload, ok := p.payloadOf(input.payload)
	if !ok {
		// The message's own bytes are not the format the source block
		// declares. The deployed runtime attributes that to the source
		// block, which a replay does not model as a stage, so it is
		// reported at the first processing step with no input: that step
		// never received one.
		return p.failedBeforeAnyStep(index)
	}
	stages := make([]Stage, 0, len(p.steps))
	current := payload
	travelling := record{message: input.message, timestampMs: input.timestampMs}
	for position, step := range p.steps {
		stage, next, after := s.runStep(ctx, p, step, &travelling, current)
		stages = append(stages, stage)
		if after.stop {
			if after.reason != "" {
				stages = append(stages, p.skipped(position+1, after.reason)...)
			}
			return MessageResult{Index: index, Stages: stages, Outcome: outcomeOf(stage.Status)}
		}
		current = next
	}
	output := clonePayload(current)
	return MessageResult{Index: index, Stages: stages, Outcome: OutcomeOK, Output: &output}
}

// payloadOf makes the payload the first step sees out of the message's
// exact bytes: parsed JSON for a json pipeline, a string for a text one.
// A json payload that does not parse, and a text payload whose bytes are
// not UTF-8 (which is #107's in the deployed runtime), answer false — a
// payload no step can take, reported as invalidPayload rather than
// guessed at.
func (p *plan) payloadOf(raw []byte) (Payload, bool) {
	if p.format == FormatText {
		if !utf8.Valid(raw) {
			return Payload{}, false
		}
		return Payload{Format: FormatText, Text: string(raw)}, true
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return Payload{}, false
	}
	return Payload{Format: FormatJSON, JSON: value}, true
}

// failedBeforeAnyStep is the entry for a message whose payload is not the
// declared format: the first step is the error, every later one notRun.
// A pipeline with no processing steps has no stage to attribute it to,
// and says so by answering an error outcome with no stages. The
// attribution is to the first step whatever its type. For a custom-code
// step it means the executor was not called, and divergencesFor names it
// customCodeNotRun.
func (p *plan) failedBeforeAnyStep(index int) MessageResult {
	if len(p.steps) == 0 {
		return MessageResult{Index: index, Stages: []Stage{}, Outcome: OutcomeError}
	}
	stages := []Stage{{
		StepID: p.steps[0].id, StepType: p.steps[0].typ,
		Status: StatusError, ErrorKind: FailureInvalidPayload,
	}}
	return MessageResult{
		Index:   index,
		Stages:  append(stages, p.skipped(1, ReasonUpstreamError)...),
		Outcome: OutcomeError,
	}
}

// skipped lists the steps from position on as notRun with one reason.
func (p *plan) skipped(position int, reason NotRunReason) []Stage {
	if position >= len(p.steps) {
		return nil
	}
	stages := make([]Stage, 0, len(p.steps)-position)
	for _, step := range p.steps[position:] {
		stages = append(stages, Stage{
			StepID: step.id, StepType: step.typ,
			Status: StatusNotRun, NotRunReason: reason,
		})
	}
	return stages
}

// afterStep is what the message does once a step has run. stop false is
// the message continuing. stop true with an empty reason ends it with the
// later stages omitted — it never reached them, which is what a filter
// drop, a custom-code drop and a validate step's drop or deadLetter
// action are. stop true with a reason ends it with every later stage
// listed as notRun carrying that reason.
type afterStep struct {
	stop   bool
	reason NotRunReason
}

var (
	carryOn      = afterStep{}
	endHere      = afterStep{stop: true}
	endErrored   = afterStep{stop: true, reason: ReasonUpstreamError}
	endTimedOut  = afterStep{stop: true, reason: ReasonUpstreamTimeout}
	endNotRun    = afterStep{stop: true, reason: ReasonCustomCodeNotRun}
	endToolchain = afterStep{stop: true, reason: ReasonToolchainMissing}
)

// outcomeOf is the message's outcome for the stage that stopped it.
func outcomeOf(status StageStatus) Outcome {
	switch status {
	case StatusFiltered:
		return OutcomeFiltered
	case StatusTimeout:
		return OutcomeTimeout
	case StatusNotRun:
		return OutcomeNotRun
	case StatusOK:
		// An ok stage that stops the message is a validate step whose
		// drop or deadLetter action fired: the step ran and did what it
		// is configured to do, and the message goes no further.
		return OutcomeFiltered
	}
	return OutcomeError
}

// runStep runs one step against one payload. It answers the stage to
// record, the payload the next step sees, and what the message does next.
func (s *Store) runStep(ctx context.Context, p *plan, step compiledStep, travelling *record, current Payload) (Stage, Payload, afterStep) {
	input := clonePayload(current)
	stage := Stage{StepID: step.id, StepType: step.typ, Input: &input}
	if step.parseFailed {
		stage.Status = StatusError
		stage.ErrorKind = FailureExpression
		return stage, current, endErrored
	}
	switch step.typ {
	case StepFilter:
		return runFilter(step, stage, current)
	case StepTransform:
		return runTransform(step, stage, current)
	case StepValidate:
		return runValidate(step, stage, current)
	case StepCustomCode:
		return s.runCustomCode(ctx, p, step, stage, travelling, current)
	}
	// A step type no branch covers cannot reach here: internal/pipeline's
	// TypedSteps refuses one before the pipeline is opened. It is still
	// not run rather than silently passed through.
	stage.Status = StatusNotRun
	stage.NotRunReason = ReasonCustomCodeNotRun
	return stage, current, endNotRun
}

// runFilter evaluates the filter's expression against the payload: only a
// result of exactly true is a match, keepOnMatch true keeps a match and
// drops the rest, false the other way round (#89). A dropped message is
// filtered at this named stage and reaches no later one.
func runFilter(step compiledStep, stage Stage, current Payload) (Stage, Payload, afterStep) {
	value, err := expression.Evaluate(step.filter, payloadValue(current))
	if err != nil {
		stage.Status = StatusError
		stage.ErrorKind = FailureExpression
		return stage, current, endErrored
	}
	matched, isBool := value.(bool)
	if (isBool && matched) != step.keepOnMatch {
		stage.Status = StatusFiltered
		return stage, current, endHere
	}
	stage.Status = StatusOK
	output := clonePayload(current)
	stage.Output = &output
	return stage, current, carryOn
}

// runTransform evaluates every mapping against the payload as it entered
// the step, then writes them in order, a later one to the same field
// winning (#89). dropUnmappedFields false writes into a copy of the
// payload, true into an empty object; a payload that is not a JSON object
// is written into an empty object either way, which is what the Python
// runtime does (templates/runtime.py.tmpl, class Transform) where the
// contract leaves it to #107. The result is a JSON object whatever the
// pipeline's format, so it is carried as json: in a text pipeline the
// next step sees that object, as the Python runtime's next step does
// (message.value is the dict), and the stage captures it rather than an
// empty text.
func runTransform(step compiledStep, stage Stage, current Payload) (Stage, Payload, afterStep) {
	incoming := payloadValue(current)
	values := make([]any, 0, len(step.mappings))
	for _, mapping := range step.mappings {
		value, err := expression.Evaluate(mapping.node, incoming)
		if err != nil {
			stage.Status = StatusError
			stage.ErrorKind = FailureExpression
			return stage, current, endErrored
		}
		values = append(values, deepCopy(value))
	}
	result := map[string]any{}
	if object, isObject := incoming.(map[string]any); !step.dropUnmapped && isObject {
		result, _ = deepCopy(object).(map[string]any)
	}
	for index, mapping := range step.mappings {
		node := result
		for _, segment := range mapping.target[:len(mapping.target)-1] {
			child, isChildObject := node[segment].(map[string]any)
			if !isChildObject {
				child = map[string]any{}
				node[segment] = child
			}
			node = child
		}
		node[mapping.target[len(mapping.target)-1]] = values[index]
	}
	next := Payload{Format: FormatJSON, JSON: result}
	stage.Status = StatusOK
	output := clonePayload(next)
	stage.Output = &output
	return stage, next, carryOn
}

// runValidate checks the rules in order; the first that fails makes the
// message invalid, and the configured action is recorded whatever it is
// (#89). A deadLetter is recorded and nothing is published, which the
// deadLetterSuppressed divergence states; a fail is this stage's error.
func runValidate(step compiledStep, stage Stage, current Payload) (Stage, Payload, afterStep) {
	if !invalidByRules(step.rules, payloadValue(current)) {
		stage.Status = StatusOK
		output := clonePayload(current)
		stage.Output = &output
		return stage, current, carryOn
	}
	stage.ValidationAction = step.onInvalid
	if step.onInvalid == ActionFail {
		stage.Status = StatusError
		stage.ErrorKind = FailureValidationFailed
		return stage, current, endErrored
	}
	stage.Status = StatusOK
	return stage, current, endHere
}

// invalidByRules reports whether any rule fails, in rule order. A field
// is present when its path resolves to a member, whatever the member
// holds; required (true when left out) fails an absent field, and an
// absent field that is not required passes. fieldType fails a present
// field whose JSON type differs, and null, being present with no type,
// satisfies required and fails any fieldType (#89).
func invalidByRules(rules []compiledRule, payload any) bool {
	for _, rule := range rules {
		value, present := expression.Resolve(expression.Path{Segments: rule.field}, payload)
		if !present {
			if rule.required {
				return true
			}
			continue
		}
		if rule.fieldType != "" && !hasFieldType(value, rule.fieldType) {
			return true
		}
	}
	return false
}

// hasFieldType is the JSON type check: an integer is a number, a boolean
// is not a number, and null has no type at all, so it fails every one.
func hasFieldType(value any, fieldType string) bool {
	switch fieldType {
	case "string":
		_, is := value.(string)
		return is
	case "number":
		_, is := value.(float64)
		return is
	case "boolean":
		_, is := value.(bool)
		return is
	case "object":
		_, is := value.(map[string]any)
		return is
	case "array":
		_, is := value.([]any)
		return is
	}
	return false
}

// failureTimeout is an executor reporting that the code itself was still
// running at the step's timeoutMs. The stage's status is then timeout, as
// when the bound here expires, so it never reaches an answer as an
// errorKind.
const failureTimeout StageFailure = "timeout"

// runCustomCode runs a custom-code step through the wired Executor, or
// reports that it was not run. Go custom code is compiled into the
// deployed binary and is never executed locally, whatever is wired; with
// no executor wired — RunCode off — no custom code of any language runs.
// Either way the step is notRun with reason customCodeNotRun and the
// customCodeNotRun divergence names it: a recorded gap, never a silent
// skip and never a false pass. An interpreter that is not there is the same
// gap with reason toolchainMissing.
func (s *Store) runCustomCode(ctx context.Context, p *plan, step compiledStep, stage Stage, travelling *record, current Payload) (Stage, Payload, afterStep) {
	if s.executor == nil || p.language == string(pipeline.LanguageGo) {
		stage.Status = StatusNotRun
		stage.NotRunReason = ReasonCustomCodeNotRun
		return stage, current, endNotRun
	}
	bound := time.Duration(step.timeoutMs) * time.Millisecond
	if bound <= 0 {
		bound = s.options.StageTimeout
	}
	stepCtx, cancel := context.WithTimeout(ctx, bound+s.options.StartupAllowance)
	defer cancel()
	ran, finished := s.execute(stepCtx, Invocation{
		StepID: step.id, Language: p.language, Entrypoint: step.entrypoint, Path: step.path,
		Location: p.location, Directory: p.directory, TimeoutMs: step.timeoutMs,
		Topic: p.topic, TextInput: p.format == FormatText, TextOutput: p.textOutput,
		Message: travelling.message, TimestampMs: travelling.timestampMs, Payload: clonePayload(current),
	})
	answer, err := ran.answer, ran.err
	switch {
	case !finished, err != nil && (stepCtx.Err() != nil || executorFailure(err) == failureTimeout):
		stage.Status = StatusTimeout
		return stage, current, endTimedOut
	case errors.Is(err, ErrToolchainMissing):
		stage.Status = StatusNotRun
		stage.NotRunReason = ReasonToolchainMissing
		return stage, current, endToolchain
	case err != nil:
		stage.Status = StatusError
		stage.ErrorKind = executorFailure(err)
		return stage, current, endErrored
	case answer.Dropped:
		stage.Status = StatusFiltered
		return stage, current, endHere
	}
	travelling.message, travelling.timestampMs = answer.Message, answer.TimestampMs
	stage.Status = StatusOK
	captured := clonePayload(answer.Payload)
	stage.Output = &captured
	return stage, answer.Payload, carryOn
}

// executed is what one executor call answered.
type executed struct {
	answer Answer
	err    error
}

// execute calls the executor and waits for it at most until ctx ends, so
// the stage's bound and the replay's deadline hold even against an
// executor that never returns and never looks at its context: the bound
// is a safety property, not a courtesy the executor extends. finished
// false is the bound having expired first; the call is then abandoned,
// its goroutine left to finish into a buffered channel nobody reads, and
// the stage is a timeout like any other.
func (s *Store) execute(ctx context.Context, invocation Invocation) (executed, bool) {
	done := make(chan executed, 1)
	go func() {
		answer, err := s.executor.Execute(ctx, invocation)
		done <- executed{answer: answer, err: err}
	}()
	select {
	case ran := <-done:
		return ran, true
	case <-ctx.Done():
		return executed{}, false
	}
}

// executorFailure reads how an executor says a step failed; anything it
// does not name is taken as raised, the contract's word for user code
// that failed in a way the runtime did not interpret.
func executorFailure(err error) StageFailure {
	var named *StageError
	if errors.As(err, &named) && named.Kind != "" {
		return named.Kind
	}
	return FailureRaised
}

// payloadValue is the payload in the terms expression.Evaluate takes: a
// text payload is a string, a json payload its parsed value.
func payloadValue(payload Payload) any {
	if payload.Format == FormatText {
		return payload.Text
	}
	return payload.JSON
}

// clonePayload is a payload a later step cannot change: the captures a
// stage records are snapshots, not views into the message being rewritten.
func clonePayload(payload Payload) Payload {
	return Payload{Format: payload.Format, JSON: deepCopy(payload.JSON), Text: payload.Text}
}

// deepCopy copies a JSON value so that writing into a transform's result
// cannot change what an earlier stage captured, or what a mapping read.
// The Python runtime deep-copies each evaluated value for the same
// reason (templates/runtime.py.tmpl, class Transform).
func deepCopy(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for name, member := range typed {
			out[name] = deepCopy(member)
		}
		return out
	case []any:
		out := make([]any, 0, len(typed))
		for _, member := range typed {
			out = append(out, deepCopy(member))
		}
		return out
	}
	return value
}

// divergencesFor builds the answer's divergence list from the paths that
// actually applied: the plan says which steps exist, the results say
// which of them ran, and the inputs say what was carried through. The
// list is in DivergenceKinds order, and every kind it can hold is in that
// list.
//
// Each stage is classified by its own evidence, first match wins: an
// invalidPayload stage ran nothing, so it names a custom-code step not
// run and counts for nothing else; a custom-code step notRun with
// customCodeNotRun or toolchainMissing is not run; any other notRun stage
// counts for nothing; a custom-code stage left is one the executor was
// called on, so it is executed, and the code was given the message unless
// the file did not load or has no such function; and an expression-bearing
// step left evaluated an expression.
func divergencesFor(p *plan, inputs []decodedMessage, results []MessageResult) []Divergence {
	if len(results) == 0 {
		return []Divergence{}
	}
	ranExpression := false
	notRun := map[string]bool{}
	executed := map[string]bool{}
	deadLettered := false
	metadataMissing := false
	byID := map[string]compiledStep{}
	for _, step := range p.steps {
		byID[step.id] = step
	}
	for _, result := range results {
		for _, stage := range result.Stages {
			step := byID[stage.StepID]
			switch {
			case stage.ErrorKind == FailureInvalidPayload:
				// The payload was not the declared format, so no step
				// saw it and no expression was evaluated against it. A
				// custom-code step carrying this stage was never handed
				// to the executor: it is named not run, never executed.
				if step.typ == StepCustomCode {
					notRun[stage.StepID] = true
				}
			case stage.Status == StatusNotRun && step.typ == StepCustomCode &&
				(stage.NotRunReason == ReasonCustomCodeNotRun || stage.NotRunReason == ReasonToolchainMissing):
				notRun[stage.StepID] = true
			case stage.Status == StatusNotRun:
			case step.typ == StepCustomCode:
				executed[stage.StepID] = true
				if stage.ErrorKind != FailureCustomCodeMissing && stage.ErrorKind != FailureEntrypointMissing &&
					inputs[result.Index].message.Timestamp == "" {
					metadataMissing = true
				}
			case step.expressionBearing():
				ranExpression = true
			}
			if stage.ValidationAction == ActionDeadLetter {
				deadLettered = true
			}
		}
	}
	timestamped := false
	for _, input := range inputs {
		if input.message.Timestamp != "" {
			timestamped = true
			break
		}
	}
	out := []Divergence{}
	add := func(kind DivergenceKind, stepIDs []string) {
		out = append(out, Divergence{Kind: kind, Message: divergenceSentences[kind], StepIDs: stepIDs})
	}
	if ranExpression {
		add(DivergenceExpressionEvaluation, nil)
	}
	if ids := p.order(executed); len(ids) > 0 {
		add(DivergenceCustomCodeExecution, ids)
	}
	if ids := p.order(notRun); len(ids) > 0 {
		add(DivergenceCustomCodeNotRun, ids)
	}
	if deadLettered {
		add(DivergenceDeadLetterSuppressed, nil)
	}
	add(DivergenceDestinationSuppressed, nil)
	if timestamped {
		add(DivergenceTimestamps, nil)
	}
	if metadataMissing {
		add(DivergenceRecordMetadataMissing, nil)
	}
	return out
}

// order lists the named step ids in pipeline order, so a divergence's
// stepIds never depend on map iteration.
func (p *plan) order(named map[string]bool) []string {
	ids := make([]string, 0, len(named))
	for _, step := range p.steps {
		if named[step.id] {
			ids = append(ids, step.id)
		}
	}
	return ids
}
