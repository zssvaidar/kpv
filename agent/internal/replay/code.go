package replay

// Running a custom-code step's own Python or TypeScript file (#29). One
// short-lived interpreter runs per message: code.py or code.mjs, embedded
// here, is written to its stdin with the step's request, loads the user's
// file from the pipeline directory, calls the entrypoint as the deployed
// runtime does and writes back one answer. The child gets PATH and nothing
// else from the agent's environment (internal/process), so no KPV_
// variable and no credential reaches the user's code.

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/process"
)

//go:embed code.py
var pythonScript []byte

//go:embed code.mjs
var nodeScript []byte

// codeExecutor is the Executor RunCode wires.
type codeExecutor struct {
	catalog *catalog.Catalog
	logger  *slog.Logger
}

// codeRequest is what the script is told: the step, and the message with
// its key and header values in base64 and null for an absent one. value is
// the JSON value, or the string of a text payload.
type codeRequest struct {
	Nonce      string       `json:"nonce"`
	Directory  string       `json:"directory"`
	Path       string       `json:"path"`
	Entrypoint string       `json:"entrypoint"`
	TimeoutMs  int          `json:"timeoutMs"`
	TextOutput bool         `json:"textOutput"`
	Topic      string       `json:"topic"`
	Partition  int          `json:"partition"`
	Offset     int          `json:"offset"`
	Timestamp  int64        `json:"timestamp"`
	Key        *string      `json:"key"`
	Headers    [][2]*string `json:"headers"`
	Value      any          `json:"value"`
}

// codeFrame is the script's answer after the nonce. Key, Headers, Timestamp
// and Value come with outcome ok only. Timestamp is kept as it was written,
// because Python's integers and JavaScript's numbers both go past int64.
type codeFrame struct {
	Outcome   string          `json:"outcome"`
	Key       *string         `json:"key"`
	Headers   [][2]*string    `json:"headers"`
	Timestamp json.Number     `json:"timestamp"`
	Value     json.RawMessage `json:"value"`
}

// The outcomes a script reports. Every one but ok and dropped is the
// StageFailure of the same name.
const (
	outcomeOK      = "ok"
	outcomeDropped = "dropped"
)

var frameFailures = map[string]StageFailure{
	"raised":            FailureRaised,
	"timeout":           failureTimeout,
	"invalidResult":     FailureInvalidResult,
	"customCodeMissing": FailureCustomCodeMissing,
	"entrypointMissing": FailureEntrypointMissing,
}

// Execute runs the step's file for one message. What went wrong is logged
// by its kind and the step id alone: never a value, a path, or anything the
// user's code wrote.
func (e *codeExecutor) Execute(ctx context.Context, invocation Invocation) (Answer, error) {
	answer, kind, err := e.run(ctx, invocation)
	if err != nil {
		e.logger.Debug("custom code gave no message", "kind", kind, "stepId", invocation.StepID)
	}
	return answer, err
}

func (e *codeExecutor) run(ctx context.Context, invocation Invocation) (Answer, string, error) {
	name, script, extension := process.PythonCode, pythonScript, ".py"
	if invocation.Language == string(pipeline.LanguageTypescript) {
		name, script, extension = process.NodeCode, nodeScript, ".ts"
	}
	if !e.sourceIsThere(invocation, extension) {
		return failedAs(FailureCustomCodeMissing)
	}
	nonce := newNonce()
	stdin, err := codeStdin(script, nonce, invocation)
	if err != nil {
		return failedAs(FailureRaised)
	}
	program, _ := process.Lookup(name)
	output, err := process.Run(ctx, program, stdin)
	if err != nil {
		return Answer{}, string(process.KindOf(err)), processFailure(ctx, err)
	}
	frame, found := readFrame(output.Stdout, nonce)
	if !found {
		// The process ended cleanly and said nothing: the user's code
		// ended it.
		return failedAs(FailureRaised)
	}
	if failure, failed := frameFailures[frame.Outcome]; failed {
		return failedAs(failure)
	}
	if frame.Outcome == outcomeDropped {
		return Answer{Dropped: true}, "", nil
	}
	answer, ok := answerOf(frame, invocation)
	if !ok {
		return failedAs(FailureInvalidResult)
	}
	return answer, "", nil
}

func failedAs(kind StageFailure) (Answer, string, error) {
	return Answer{}, string(kind), &StageError{Kind: kind}
}

// sourceIsThere reports whether the step's file is one the deployed runtime
// could load: inside the pipeline directory with no link on the way, not
// under generated/, and with the language's own extension. Anything else is
// refused here, before an interpreter is started.
func (e *codeExecutor) sourceIsThere(invocation Invocation, extension string) bool {
	if !strings.HasSuffix(invocation.Path, extension) {
		return false
	}
	source, err := e.catalog.ReadSource(invocation.Location, invocation.Path)
	return err == nil && !source.Generated
}

// newNonce marks one run's answer in its stdout: 32 hex characters.
func newNonce() string {
	raw := make([]byte, 16)
	// crypto/rand.Read never answers an error: it ends the program instead.
	_, _ = rand.Read(raw)
	return hex.EncodeToString(raw)
}

// codeStdin is the script, a newline, and the one line that calls it with
// the request, framed as internal/parser frames a sidecar's.
func codeStdin(script []byte, nonce string, invocation Invocation) ([]byte, error) {
	key, headers, ok := encodedFields(invocation.Message)
	if !ok {
		return nil, &Error{Kind: KindInvalid}
	}
	request, err := json.Marshal(codeRequest{
		Nonce: nonce, Directory: invocation.Directory, Path: invocation.Path,
		Entrypoint: invocation.Entrypoint, TimeoutMs: invocation.TimeoutMs, TextOutput: invocation.TextOutput,
		Topic: invocation.Topic, Partition: invocation.Message.Partition, Offset: invocation.Message.Offset,
		Timestamp: invocation.TimestampMs, Key: key, Headers: headers, Value: payloadValue(invocation.Payload),
	})
	if err != nil {
		return nil, err
	}
	var stdin bytes.Buffer
	stdin.Write(script)
	stdin.WriteString("\nkpv_call(\"")
	stdin.WriteString(base64.StdEncoding.EncodeToString(request))
	stdin.WriteString("\")\n")
	return stdin.Bytes(), nil
}

// encodedFields is a message's key and headers with every value in base64.
// decodeMessages has decoded them all once already.
func encodedFields(message Message) (*string, [][2]*string, bool) {
	key, ok := base64Of(message.Key, message.KeyEncoding)
	if !ok {
		return nil, nil, false
	}
	headers := make([][2]*string, 0, len(message.Headers))
	for _, header := range message.Headers {
		value, ok := base64Of(header.Value, header.ValueEncoding)
		if !ok {
			return nil, nil, false
		}
		headers = append(headers, [2]*string{&header.Name, value})
	}
	return key, headers, true
}

// processFailure maps a run that gave no output onto how the step failed. A
// child that exited non-zero or was killed by a signal was ended by the
// user's code, because the scripts themselves always exit 0.
func processFailure(ctx context.Context, err error) error {
	switch process.KindOf(err) {
	case process.KindNotFound, process.KindUnsupported, process.KindStartFailed:
		return ErrToolchainMissing
	case process.KindOutputTooLarge:
		return &StageError{Kind: FailureInvalidResult}
	case process.KindTimedOut, process.KindCanceled:
		if ended := ctx.Err(); ended != nil {
			return ended
		}
		// The program's own backstop, which the bounds here end before.
		return &StageError{Kind: failureTimeout}
	}
	return &StageError{Kind: FailureRaised}
}

// readFrame reads the answer after the last nonce in stdout, or false when
// there is none this package wrote the script to write: no nonce, no whole
// JSON object, a member or an outcome it does not know, or an ok without
// the message. What the user's code got onto stdout before the nonce, or a
// process it left behind wrote after the object, is not part of the answer.
func readFrame(stdout []byte, nonce string) (codeFrame, bool) {
	at := bytes.LastIndex(stdout, []byte(nonce))
	if at < 0 {
		return codeFrame{}, false
	}
	decoder := json.NewDecoder(bytes.NewReader(stdout[at+len(nonce):]))
	decoder.DisallowUnknownFields()
	var frame codeFrame
	if err := decoder.Decode(&frame); err != nil {
		return codeFrame{}, false
	}
	switch _, failed := frameFailures[frame.Outcome]; {
	case failed, frame.Outcome == outcomeDropped:
		return frame, true
	case frame.Outcome != outcomeOK, frame.Headers == nil, frame.Timestamp == "", frame.Value == nil:
		return codeFrame{}, false
	}
	return frame, true
}

// answerOf is an ok frame as the next step sees it, or false for a value or
// a timestamp a message cannot carry here. A string in a pipeline whose
// source is text is a text payload, and anything else is json. A key,
// header or timestamp the code left alone keeps the request's own spelling,
// and a changed one is spelled anew, its bytes in base64.
func answerOf(frame codeFrame, invocation Invocation) (Answer, bool) {
	timestamp, err := frame.Timestamp.Int64()
	if err != nil {
		return Answer{}, false
	}
	var value any
	if err := json.Unmarshal(frame.Value, &value); err != nil {
		return Answer{}, false
	}
	answer := Answer{
		Payload: Payload{Format: FormatJSON, JSON: value}, Message: invocation.Message, TimestampMs: timestamp,
	}
	if text, isText := value.(string); isText && invocation.TextInput {
		answer.Payload = Payload{Format: FormatText, Text: text}
	}
	key, headers, ok := encodedFields(invocation.Message)
	if !ok {
		return Answer{}, false
	}
	if !sameField(key, frame.Key) {
		answer.Message.Key, answer.Message.KeyEncoding = respelled(frame.Key)
	}
	answer.Message.Headers = make([]Header, 0, len(frame.Headers))
	kept := map[string]Header{}
	for index, header := range headers {
		kept[headerIdentity(header)] = invocation.Message.Headers[index]
	}
	for _, header := range frame.Headers {
		if header[0] == nil {
			return Answer{}, false
		}
		spelled, unchanged := kept[headerIdentity(header)]
		if !unchanged {
			spelled = Header{Name: *header[0]}
			spelled.Value, spelled.ValueEncoding = respelled(header[1])
		}
		answer.Message.Headers = append(answer.Message.Headers, spelled)
	}
	if timestamp != invocation.TimestampMs {
		answer.Message.Timestamp = time.UnixMilli(timestamp).UTC().Format("2006-01-02T15:04:05.000Z07:00")
	}
	return answer, true
}

func sameField(left, right *string) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

// respelled is a changed field as a message carries it: its base64, or no
// value and no encoding.
func respelled(encoded *string) (*string, string) {
	if encoded == nil {
		return nil, ""
	}
	return encoded, "base64"
}

// headerIdentity is a header's base64 value, or a mark no base64 holds for
// an absent one, and then its name.
func headerIdentity(header [2]*string) string {
	value := "-"
	if header[1] != nil {
		value = *header[1]
	}
	return value + "\x00" + *header[0]
}
