package replay

// The capture model: what one replay answers. Every type here is
// schema/replay.schema.json's, in the agent's own words; httpapi converts
// them into the generated structs and adds no field of its own.

// Format is how a payload is spelled: the source block's message format,
// except that a transform's result is a JSON object and is json even in a
// text pipeline. The values are the schema's ReplayPayload format.
type Format string

const (
	// FormatJSON is a payload parsed as JSON before the first step.
	FormatJSON Format = "json"
	// FormatText is a payload passed to the steps as a string.
	FormatText Format = "text"
)

// Payload is a message payload as one stage saw it. With FormatJSON, JSON
// holds the parsed payload and a nil JSON is JSON's null — the two cannot
// be told apart on the wire, which the schema states. With FormatText,
// Text holds the payload as a string.
type Payload struct {
	Format Format
	JSON   any
	Text   string
}

// StepType is the kind of processing step a stage is, the discriminators
// pipeline.schema.json's processing steps carry.
type StepType string

// The step types, in the schema's order.
const (
	StepFilter     StepType = "filter"
	StepTransform  StepType = "transform"
	StepValidate   StepType = "validate"
	StepCustomCode StepType = "customCode"
)

// StageStatus is what happened at one stage.
type StageStatus string

// The stage statuses.
const (
	// StatusOK is a step that ran and let the message continue. A validate
	// step that dropped or dead-lettered the message is still ok at its own
	// stage: its action is recorded there and the message's outcome is
	// filtered.
	StatusOK StageStatus = "ok"
	// StatusFiltered is a filter step dropping the message. It is terminal:
	// no later stage is reported, because the message never reached one.
	StatusFiltered StageStatus = "filtered"
	// StatusError is a step that failed, which ErrorKind says how.
	StatusError StageStatus = "error"
	// StatusTimeout is a step still running at its bound.
	StatusTimeout StageStatus = "timeout"
	// StatusNotRun is a step that was not executed, which NotRunReason
	// says why.
	StatusNotRun StageStatus = "notRun"
)

// StageFailure is how a stage failed, in the step-failure words of the
// generated runtime contract (#89). It is set exactly when a stage's
// status is StatusError.
type StageFailure string

// The stage failures. FailureExpression, FailureValidationFailed and
// FailureInvalidPayload are the built-in steps'; the other four are custom
// code's, reachable only when custom code is executed.
const (
	// FailureExpression is an expression that could not be evaluated
	// against this payload, or could not be parsed at all.
	FailureExpression StageFailure = "expression"
	// FailureValidationFailed is a validate step with the fail action
	// finding the message invalid.
	FailureValidationFailed StageFailure = "validationFailed"
	// FailureInvalidPayload is a message whose own bytes are not the
	// format the source block declares, so no step could run.
	FailureInvalidPayload StageFailure = "invalidPayload"
	// FailureRaised is custom code raising, throwing, rejecting or
	// returning an error.
	FailureRaised StageFailure = "raised"
	// FailureInvalidResult is custom code returning something that is not
	// a message the next step could take.
	FailureInvalidResult StageFailure = "invalidResult"
	// FailureCustomCodeMissing is a custom-code file that is not there or
	// did not load on this machine, a package it imports being absent
	// included. The deployed runtime stops at startup, before any message.
	FailureCustomCodeMissing StageFailure = "customCodeMissing"
	// FailureEntrypointMissing is a custom-code file that loaded and has no
	// function of the step's entrypoint name. The deployed runtime stops at
	// startup, before any message.
	FailureEntrypointMissing StageFailure = "entrypointMissing"
)

// NotRunReason is why a stage was not executed. It is set exactly when a
// stage's status is StatusNotRun.
type NotRunReason string

// The not-run reasons.
const (
	// ReasonUpstreamError is an earlier stage having failed.
	ReasonUpstreamError NotRunReason = "upstreamError"
	// ReasonUpstreamTimeout is an earlier stage having exceeded its bound.
	ReasonUpstreamTimeout NotRunReason = "upstreamTimeout"
	// ReasonCustomCodeNotRun is a custom-code step this replay does not
	// execute at all.
	ReasonCustomCodeNotRun NotRunReason = "customCodeNotRun"
	// ReasonToolchainMissing is the interpreter a custom-code step needs
	// not being on PATH, or not starting.
	ReasonToolchainMissing NotRunReason = "toolchainMissing"
	// ReasonDeadline is the whole replay's deadline expiring before the
	// stage started.
	ReasonDeadline NotRunReason = "deadline"
)

// ValidationAction is the action a validate step's configuration names for
// an invalid message, recorded when that step found this message invalid.
// The values are pipeline.schema.json's validate step onInvalid.
type ValidationAction string

// The validation actions.
const (
	ActionDrop       ValidationAction = "drop"
	ActionDeadLetter ValidationAction = "deadLetter"
	ActionFail       ValidationAction = "fail"
)

// Outcome is how one message's replay ended.
type Outcome string

// The outcomes.
const (
	// OutcomeOK is a message that reached the end of the pipeline; its
	// Output is the payload the deployed runtime would have produced.
	OutcomeOK Outcome = "ok"
	// OutcomeFiltered is a message dropped by a filter step, or by a
	// validate step's drop or deadLetter action.
	OutcomeFiltered Outcome = "filtered"
	// OutcomeError is a message a stage failed on.
	OutcomeError Outcome = "error"
	// OutcomeTimeout is a stage exceeding its bound, or the whole
	// replay's deadline expiring before this message started.
	OutcomeTimeout Outcome = "timeout"
	// OutcomeNotRun is the first stage that could have decided anything
	// not being executed locally, so nothing about this message was
	// learned.
	OutcomeNotRun Outcome = "notRun"
)

// Stage is one processing step as one message met it. An unset ErrorKind,
// NotRunReason or ValidationAction, and a nil Input or Output, are absent
// in the answer.
type Stage struct {
	StepID           string
	StepType         StepType
	Status           StageStatus
	Input            *Payload
	Output           *Payload
	ErrorKind        StageFailure
	NotRunReason     NotRunReason
	ValidationAction ValidationAction
}

// MessageResult is what one input message did. Output is set exactly when
// Outcome is OutcomeOK.
type MessageResult struct {
	Index   int
	Stages  []Stage
	Outcome Outcome
	Output  *Payload
}

// DivergenceKind is one way a local replay differs from the deployed
// runtime. The list is exhaustive; a new one needs a value here, a value
// in the schema's enum and a fixture.
type DivergenceKind string

// The divergence kinds, in the order a result lists them.
const (
	// DivergenceExpressionEvaluation is the agent's own Go evaluator
	// having judged every expression, rather than a generated runtime's
	// rendering of the same tree.
	DivergenceExpressionEvaluation DivergenceKind = "expressionEvaluation"
	// DivergenceCustomCodeExecution is a custom-code step having run in a
	// short-lived subprocess, one per message, with this machine's
	// interpreter and installed packages rather than the pipeline's image,
	// so module-level state did not survive between messages; a change it
	// made to the key, headers or timestamp reaches later custom-code steps
	// and is not shown in the capture. The subprocess is given none of the
	// pipeline's environment variables.
	DivergenceCustomCodeExecution DivergenceKind = "customCodeExecution"
	// DivergenceCustomCodeNotRun is custom-code steps not executed,
	// including a custom step the message's invalid payload never
	// reached, named in StepIDs.
	DivergenceCustomCodeNotRun DivergenceKind = "customCodeNotRun"
	// DivergenceDeadLetterSuppressed is a validate step's dead-letter
	// action having fired and been recorded, never published.
	DivergenceDeadLetterSuppressed DivergenceKind = "deadLetterSuppressed"
	// DivergenceDestinationSuppressed is the final outputs being
	// captures: nothing was produced to any topic.
	DivergenceDestinationSuppressed DivergenceKind = "destinationSuppressed"
	// DivergenceTimestamps is no broker or publish timestamp having been
	// added to any message, there being none locally. It is present
	// whenever a message carries a timestamp: inline messages always carry
	// one, messages of a saved set never do.
	DivergenceTimestamps DivergenceKind = "timestamps"
	// DivergenceRecordMetadataMissing is a custom-code step having run on
	// a message with no timestamp, partition or offset, as a saved message
	// has, so the code was given 0 for each. It is present exactly when
	// that happened.
	DivergenceRecordMetadataMissing DivergenceKind = "recordMetadataMissing"
)

// DivergenceKinds is every kind in the order a result lists them, so a
// test can hold the schema's enum and this list to the same set.
func DivergenceKinds() []DivergenceKind {
	return []DivergenceKind{
		DivergenceExpressionEvaluation,
		DivergenceCustomCodeExecution,
		DivergenceCustomCodeNotRun,
		DivergenceDeadLetterSuppressed,
		DivergenceDestinationSuppressed,
		DivergenceTimestamps,
		DivergenceRecordMetadataMissing,
	}
}

// divergenceSentences is the one fixed sentence each kind carries. They
// describe the difference and quote no value.
var divergenceSentences = map[DivergenceKind]string{
	DivergenceExpressionEvaluation:  "expressions were evaluated by the agent's own evaluator, not by the generated runtime's rendering of them, so a difference between the two would not show here",
	DivergenceCustomCodeExecution:   "custom code ran in a short-lived subprocess on this machine, one per message, with the interpreter and packages installed here, so module-level state did not survive between messages; a change it made to a key, a header or a timestamp is passed to later custom code and not shown here; it saw none of the pipeline's environment variables",
	DivergenceCustomCodeNotRun:      "custom code was not executed at all, so nothing these steps would have done is reflected here",
	DivergenceDeadLetterSuppressed:  "a dead-letter action was recorded and nothing was published to the dead-letter topic",
	DivergenceDestinationSuppressed: "the outputs are captures: nothing was produced to the destination topic, and no producer exists on this path",
	DivergenceTimestamps:            "no broker or publish timestamp exists locally, so none was added to any message",
	DivergenceRecordMetadataMissing: "a message had no timestamp, partition or offset, so custom code was given 0 for each",
}

// Divergence is one way this run differs from the deployed runtime.
// StepIDs is set exactly with DivergenceCustomCodeNotRun and
// DivergenceCustomCodeExecution.
type Divergence struct {
	Kind    DivergenceKind
	Message string
	StepIDs []string
}

// Result is a replay that ran: one entry per input message, in input
// order, and the divergences this run has. Neither slice is ever nil.
type Result struct {
	Messages    []MessageResult
	Divergences []Divergence
}
