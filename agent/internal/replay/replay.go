// Package replay runs messages through a pipeline's processing steps
// locally and captures what each step did (#29), without touching
// production: no producer, no consumer group, no offset, no broker
// contact of any kind. The agent interprets the built-in steps itself
// over internal/expression — the same evaluator #90's cases judge the
// generated renderings against — and says in every answer where that
// local run differs from the deployed runtime (capture.go's
// divergences), so the difference travels in the response instead of
// only in prose.
//
// It is modelled on internal/deploy's Store: it opens the pipeline
// through the catalog and answers an *Error for a replay that never ran,
// a *Result for one that did, whatever its messages say. Unlike deploy
// it touches no generated file, no container and no connection, so it
// shares no single flight with it: its own semaphore bounds how many
// replays run at once and the excess answers busy, which is what keeps a
// long replay from starving a deploy and the other way round.
//
// Custom code is the one asymmetry, and it is stated rather than
// skipped. With Options.RunCode a Python or TypeScript custom-code step
// runs its own file in a short-lived interpreter, one per message
// (code.go), and the customCodeExecution divergence names it. Go custom
// code is compiled into the deployed binary and is never executed here,
// and without RunCode no custom code is: such a step reports notRun with
// reason customCodeNotRun and the customCodeNotRun divergence names it.
//
// What this package may import is in agent/CLAUDE.md (source_test.go). It
// starts processes, through internal/process only and with that package's
// two custom-code programs only, and reaches no file and no network
// itself.
package replay

import (
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
)

// The bounds a replay runs under. Every one is enforced here, whatever
// the request asked for, and each is a builder-pinned constant a test may
// shorten through Options (replay/CLAUDE.md records the values and why).
const (
	// MaxMessages caps how many messages one replay takes. A request
	// above it is refused invalid with the cap in the sentence, never
	// silently clamped — the same rule #26's sampling count follows.
	MaxMessages = 100
	// MaxPayloadBytes caps one message's payload, counted after its
	// encoding is decoded. It is #26's DefaultMaxPayloadBytes, so a
	// sampled message is never too large to replay; #28's saved value
	// cap is held equal by a test in httpapi.
	MaxPayloadBytes = 64 << 10
	// MaxMessageBytes caps one message's JSON in the request body, which
	// internal/httpapi counts before decoding anything. It holds a
	// payload at the cap above in base64 (87384 bytes) with room for the
	// key, the headers and JSON's own punctuation; a text payload whose
	// escaping needs more than this is invalid.
	MaxMessageBytes = 128 << 10
	// DefaultDeadline bounds the whole replay. On expiry the messages
	// collected so far answer as they stand and every message that never
	// started is marked timeout, so a replay of arbitrary user code
	// cannot run unbounded.
	DefaultDeadline = 60 * time.Second
	// DefaultStageTimeout bounds one custom-code invocation that names no
	// timeoutMs of its own. The deployed contract leaves such a step
	// unbounded (#89); a local replay cannot, so this is the bound, and
	// it is a divergence only in that direction.
	DefaultStageTimeout = 10 * time.Second
	// DefaultStartupAllowance is added to every custom-code step's bound
	// when this package runs the code itself: starting an interpreter and
	// loading the user's file and its imports, which the deployed runtime
	// does once before any message, is not counted against the step's
	// timeoutMs.
	DefaultStartupAllowance = 10 * time.Second
	// DefaultMaxConcurrent bounds replays running at once. The memory one
	// replay can hold is bounded by the caps above, so concurrency is the
	// one unbounded axis and it is the one bounded here. Excess answers
	// busy rather than queueing.
	DefaultMaxConcurrent = 2
)

// Options shortens the bounds for a test and says whether custom code
// runs. The zero value is the documented defaults and runs none.
type Options struct {
	MaxMessages     int
	MaxPayloadBytes int
	Deadline        time.Duration
	StageTimeout    time.Duration
	MaxConcurrent   int
	// StartupAllowance is added to a custom-code step's bound. Unset, it is
	// DefaultStartupAllowance when RunCode wires this package's own
	// executor, and nothing otherwise.
	StartupAllowance time.Duration
	// RunCode runs Python and TypeScript custom code: with no Executor, the
	// one in code.go is wired.
	RunCode bool
	// Executor runs a custom-code step's code in place of code.go's, for a
	// test. Nil without RunCode makes every custom-code step notRun with
	// reason customCodeNotRun, whatever the pipeline's language.
	Executor Executor
}

// resolved fills every unset bound from its constant.
func (o Options) resolved() Options {
	out := o
	if out.MaxMessages <= 0 {
		out.MaxMessages = MaxMessages
	}
	if out.MaxPayloadBytes <= 0 {
		out.MaxPayloadBytes = MaxPayloadBytes
	}
	if out.Deadline <= 0 {
		out.Deadline = DefaultDeadline
	}
	if out.StageTimeout <= 0 {
		out.StageTimeout = DefaultStageTimeout
	}
	if out.MaxConcurrent <= 0 {
		out.MaxConcurrent = DefaultMaxConcurrent
	}
	if out.StartupAllowance <= 0 {
		out.StartupAllowance = 0
		if out.RunCode && out.Executor == nil {
			out.StartupAllowance = DefaultStartupAllowance
		}
	}
	return out
}

// Header is one header of a message to replay, in the order it is
// carried. A nil Value is an absent value; the empty string is a value of
// no bytes. Encoding is "" for text and "base64" for base64, as #26's
// sampled header spells it.
type Header struct {
	Name          string
	Value         *string
	ValueEncoding string
}

// Message is one message to replay, in the shape #26's sampled message
// answers, so a message taken from a topic replays unchanged. Nothing in
// it is a broker address or a credential: it is message data only, which
// beside the step's own configuration and the pipeline directory is the
// whole of what a custom-code subprocess is handed. A message from a saved
// set (#28) has an empty Timestamp, and Partition and Offset are then 0 and
// mean nothing.
type Message struct {
	Key           *string
	KeyEncoding   string
	Value         string
	ValueEncoding string
	Headers       []Header
	// Timestamp is the message's own timestamp as the request spelled it,
	// carried through unchanged; the timestamps divergence says so.
	Timestamp string
	Partition int
	Offset    int
}

// Request is one replay: the pipeline to replay through and the messages
// to run, in the order they are to be run.
type Request struct {
	Location catalog.Location
	Messages []Message
}

// Invocation is one custom-code step's call for one message: the step's
// own configuration, where its pipeline is, and the message and payload as
// they entered the step.
type Invocation struct {
	StepID     string
	Language   string
	Entrypoint string
	// Path is the step's customCode.path, relative to the pipeline
	// directory, as pipeline.yaml spells it.
	Path string
	// Location is the pipeline as the request named it, and Directory the
	// real path of its directory.
	Location  catalog.Location
	Directory string
	// TimeoutMs is the step's own timeoutMs, 0 when it names none.
	TimeoutMs int
	// Topic is the source block's topic.
	Topic string
	// TextInput is the source block's messageFormat being text, and
	// TextOutput the destination's, which is what the deployed runtime
	// checks a changed value against.
	TextInput  bool
	TextOutput bool
	// Message is the message as the request carried it, with the changes
	// earlier custom-code steps made to its key, headers and timestamp.
	// TimestampMs is its timestamp in ms since the epoch, 0 for none.
	Message     Message
	TimestampMs int64
	Payload     Payload
}

// Answer is what a custom-code step's code did with one message. Dropped is
// a message it dropped, and the other fields then mean nothing; otherwise
// Payload is the payload for the next step, and Message and TimestampMs
// what a later custom-code step sees.
type Answer struct {
	Payload     Payload
	Message     Message
	TimestampMs int64
	Dropped     bool
}

// Executor runs one custom-code step's code for one message: code.go's in
// the agent, a fake in a test. It answers what the code did, or an error: a
// *StageError names how the step failed, ErrToolchainMissing is a step that
// could not be run on this machine, and anything else is taken as raised.
type Executor interface {
	Execute(ctx context.Context, invocation Invocation) (Answer, error)
}

// ErrToolchainMissing is an Executor's answer when the interpreter a step
// needs is not there or could not be started: none of the user's code ran.
var ErrToolchainMissing = errors.New("replay: the interpreter for this custom code is not available")

// StageError is the failure an Executor reports when it knows how the
// step failed. Anything else an executor returns is taken as
// FailureRaised.
type StageError struct {
	Kind StageFailure
}

func (e *StageError) Error() string { return "replay: stage failed: " + string(e.Kind) }

// Store replays pipelines. It is safe for concurrent use: it holds no
// per-pipeline state at all, keeps nothing between requests, and its only
// shared state is the semaphore below.
type Store struct {
	catalog  *catalog.Catalog
	logger   *slog.Logger
	options  Options
	executor Executor
	sem      chan struct{}
}

// New returns the store over the catalog pipelines are opened through. A
// nil catalog is a startup failure (kind invalid), as deploy.New refuses
// its wiring. A nil logger discards everything.
func New(pipelines *catalog.Catalog, logger *slog.Logger, options Options) (*Store, error) {
	if pipelines == nil {
		return nil, &Error{Kind: KindInvalid}
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	resolved := options.resolved()
	if resolved.RunCode && resolved.Executor == nil {
		resolved.Executor = &codeExecutor{catalog: pipelines, logger: logger}
	}
	return &Store{
		catalog:  pipelines,
		logger:   logger,
		options:  resolved,
		executor: resolved.Executor,
		sem:      make(chan struct{}, resolved.MaxConcurrent),
	}, nil
}

// Bounds are the resolved bounds a Store runs under, for a caller that
// has to name the message cap in a sentence of its own.
func (s *Store) Bounds() Options { return s.options }

// Replay runs every message of the request through the pipeline's
// processing steps and answers what each stage did. A replay that ran
// answers a *Result and no error, whatever its messages say; one that
// could not run answers an *Error. Nothing is produced anywhere, no
// consumer group is named and no file is written: this package reaches
// no broker and no file, and starts a process only for custom code.
func (s *Store) Replay(ctx context.Context, request Request) (*Result, error) {
	if len(request.Messages) > s.options.MaxMessages {
		return nil, s.refuse(&Error{Kind: KindInvalid})
	}
	decoded, err := decodeMessages(request.Messages, s.options.MaxPayloadBytes)
	if err != nil {
		return nil, s.refuse(err)
	}
	select {
	case s.sem <- struct{}{}:
	default:
		return nil, s.refuse(&Error{Kind: KindBusy})
	}
	defer func() { <-s.sem }()

	document, openErr := s.catalog.Open(request.Location)
	if openErr != nil {
		return nil, s.refuse(fromCatalog(openErr))
	}
	plan := compile(document.Pipeline, document.Steps)
	plan.location, plan.directory = request.Location, document.Dir

	// The deadline bounds the whole replay, taken once here so that a
	// message which never started is marked timeout rather than silently
	// left out.
	deadlineCtx, cancel := context.WithTimeout(ctx, s.options.Deadline)
	defer cancel()

	result := &Result{
		Messages:    make([]MessageResult, 0, len(decoded)),
		Divergences: []Divergence{},
	}
	for index, message := range decoded {
		if deadlineCtx.Err() != nil {
			result.Messages = append(result.Messages, plan.notStarted(index))
			continue
		}
		result.Messages = append(result.Messages, s.replayMessage(deadlineCtx, plan, index, message))
	}
	result.Divergences = divergencesFor(plan, decoded, result.Messages)
	return result, nil
}

// refuse logs a replay that never ran by kind and hands the error back.
// No path, no message value and no underlying text is ever logged.
func (s *Store) refuse(err error) error {
	s.logger.Debug("a replay was refused before it ran", "kind", string(KindOf(err)))
	return err
}

// decodedMessage is one request message with its payload decoded to the
// exact bytes the steps see, and its timestamp in ms since the epoch, 0
// when it has none.
type decodedMessage struct {
	message     Message
	payload     []byte
	timestampMs int64
}

// decodeMessages decodes every message's payload from its encoding and
// refuses a payload over the cap. A key, a header value or a timestamp that
// does not decode is refused the same way, before anything runs, so custom
// code is never handed a guess.
func decodeMessages(messages []Message, payloadCap int) ([]decodedMessage, error) {
	out := make([]decodedMessage, 0, len(messages))
	for _, message := range messages {
		payload, ok := decodeField(message.Value, message.ValueEncoding)
		if !ok || len(payload) > payloadCap {
			return nil, &Error{Kind: KindInvalid}
		}
		if _, ok := base64Of(message.Key, message.KeyEncoding); !ok {
			return nil, &Error{Kind: KindInvalid}
		}
		for _, header := range message.Headers {
			if _, ok := base64Of(header.Value, header.ValueEncoding); !ok {
				return nil, &Error{Kind: KindInvalid}
			}
		}
		decoded := decodedMessage{message: message, payload: payload}
		if message.Timestamp != "" {
			at, err := time.Parse(time.RFC3339, message.Timestamp)
			if err != nil {
				return nil, &Error{Kind: KindInvalid}
			}
			decoded.timestampMs = at.UnixMilli()
		}
		out = append(out, decoded)
	}
	return out, nil
}

// base64Of is a key's or a header value's bytes in base64, nil for one that
// is absent, or false for one that does not decode.
func base64Of(value *string, encoding string) (*string, bool) {
	if value == nil {
		return nil, true
	}
	raw, ok := decodeField(*value, encoding)
	if !ok {
		return nil, false
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	return &encoded, true
}

// decodeField spells one field's bytes back out of the request, by the
// same rule #26 writes them: base64 marks standard padded base64 and no
// marker is plain text, which must be valid UTF-8 with no NUL — anything
// else never came from a sampler and is refused rather than guessed at.
func decodeField(text, encoding string) ([]byte, bool) {
	switch encoding {
	case "base64":
		decoded, err := base64.StdEncoding.DecodeString(text)
		if err != nil {
			return nil, false
		}
		return decoded, true
	case "":
		if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return nil, false
		}
		return []byte(text), true
	}
	return nil, false
}
