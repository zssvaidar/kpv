package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/replay"
)

// The replay endpoint (#29): POST /api/pipelines/replay runs the
// messages the body carries through the addressed pipeline's processing
// steps in the agent and answers what every stage did, together with the
// divergences the local run has from the deployed runtime. Registered by
// newHandler beside the other pipeline endpoints, inside the same wrap,
// for the reason directoriesPattern gives, and goes through the
// *replay.Store in Options.Replay; this package imports only that
// service, never internal/pipeline or internal/expression, whose model
// and evaluator it never touches. Every shape it takes and answers is
// generated from schema/replay.schema.json.
//
// POST changes no state here — nothing is produced, written or joined —
// but it is still a POST, so #58's relaxation does not reach it, as for
// rootsAuthorizePattern.
const replayPattern = "POST /api/pipelines/replay"

// maxReplayRequestBytes caps a replay body: a root path, a directory
// name and the messages. It is the message cap times the per-message
// cap, plus 65536 bytes for the location and JSON's own punctuation —
// at most replay.MaxMessages messages of at most replay.MaxMessageBytes
// each is what the service's bounds allow, so a body over this cannot
// hold a request the service would accept and is invalid without being
// read further.
const maxReplayRequestBytes = replay.MaxMessages*replay.MaxMessageBytes + 65536

// replayFailure is the whole of a failed replay request's answer: a
// status, a kind and a fixed sentence.
type replayFailure struct {
	status  int
	message string
}

// replayFailures is what each kind answers. Nothing from an underlying
// error is passed on, and no path but the root and directory the request
// named. A replay that ran is never answered from this table: its result
// is the answer, at 200, whatever its messages say.
var replayFailures = map[ReplayErrorKind]replayFailure{
	ReplayErrorKindInvalid: {http.StatusBadRequest, fmt.Sprintf(
		"name a listed root and its pipeline directory, and send at most %d messages, each spelled as a sampled message with a payload of at most %d bytes",
		replay.MaxMessages, replay.MaxPayloadBytes)},
	ReplayErrorKindNotAuthorized: {http.StatusForbidden,
		"this is not an authorized project directory"},
	ReplayErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable"},
	ReplayErrorKindNotFound: {http.StatusNotFound,
		"there is no pipeline in this directory"},
	ReplayErrorKindUnreadable: {http.StatusUnprocessableEntity,
		"this pipeline.yaml could not be read"},
	ReplayErrorKindBusy: {http.StatusConflict,
		"too many replays are already running; try again shortly"},
	ReplayErrorKindIo: {http.StatusInternalServerError,
		"the messages could not be replayed"},
}

// replayRoute answers POST /api/pipelines/replay.
func (g *guard) replayRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.replay == nil {
			reject(w)
			return
		}
		request, ok := readReplayRequest(w, r)
		if !ok {
			writeReplayError(w, &replay.Error{Kind: replay.KindInvalid})
			return
		}
		result, err := g.replay.Replay(r.Context(), request)
		if err != nil {
			g.logger.Debug("a replay did not run", "kind", string(replay.KindOf(err)))
			writeReplayError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, replayResultOf(result))
	}
}

// replayFields are the replay request's fields, each given at most once
// and spelled exactly so. root and messages are required; directory is
// left out for a root that is itself the pipeline.
var replayFields = []string{"root", "directory", "messages"}

// replayMessageFields are one message's fields, each given at most once
// and spelled exactly so. They are #26's sampled message: key, value,
// headers, timestamp, partition and offset are required, the encodings
// ride with the fields they spell, and truncated and valueBytes are the
// sampler's honesty fields, accepted so a sampled message is replayable
// as it stands.
var replayMessageFields = map[string]bool{
	"key": true, "keyEncoding": true, "value": true, "valueEncoding": true,
	"headers": true, "timestamp": true, "partition": true, "offset": true,
	"truncated": true, "valueBytes": true,
}

// replayHeaderFields are one header's fields, each given at most once.
var replayHeaderFields = map[string]bool{"name": true, "value": true, "valueEncoding": true}

// readReplayRequest reads a ReplayRequest body, or false for anything
// that is not exactly one: a Content-Type other than application/json, a
// body over maxReplayRequestBytes or not UTF-8, a lone surrogate escape
// anywhere, anything but one JSON object, a key that is not one of
// replayFields exactly (a key that matches one only ignoring case is
// refused), a key given twice, root missing or empty or not a string, a
// directory given empty or not a string, messages missing or not an
// array of message objects, or a message over replay.MaxMessageBytes of
// JSON. Those are shape failures, for a request that never ran; what the
// messages then do against the pipeline is the replay's to report, and
// the payload cap is the service's own bound.
func readReplayRequest(w http.ResponseWriter, r *http.Request) (replay.Request, bool) {
	body, ok := readJSONBody(w, r, maxReplayRequestBytes)
	// A lone surrogate escape anywhere is invalid, refused from the
	// bytes here as the deploy and create routes refuse it: encoding/json
	// has already replaced one with U+FFFD by the time a decoded string
	// could be checked, and U+FFFD is a byte a payload may legitimately
	// hold.
	if !ok || holdsLoneSurrogateEscape(body) {
		return replay.Request{}, false
	}
	known := map[string]bool{}
	for _, field := range replayFields {
		known[field] = true
	}
	fields, ok := readObjectFields(body, known)
	if !ok {
		return replay.Request{}, false
	}
	byName := fieldsByName(fields)
	rootRaw, hasRoot := byName["root"]
	messagesRaw, hasMessages := byName["messages"]
	if !hasRoot || !hasMessages {
		return replay.Request{}, false
	}
	root, isString := stringValue(rootRaw)
	if !isString || root == "" {
		return replay.Request{}, false
	}
	location := catalog.Location{Root: root}
	if directoryRaw, hasDirectory := byName["directory"]; hasDirectory {
		directory, isString := stringValue(directoryRaw)
		if !isString || directory == "" {
			return replay.Request{}, false
		}
		location.Directory = directory
	}
	messages, ok := readReplayMessages(messagesRaw)
	if !ok {
		return replay.Request{}, false
	}
	return replay.Request{Location: location, Messages: messages}, true
}

// readReplayMessages reads the messages value as an array of message
// objects, each read token by token like the top-level object and each
// bounded by replay.MaxMessageBytes of JSON before anything in it is
// decoded.
func readReplayMessages(raw json.RawMessage) ([]replay.Message, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('[') {
		return nil, false
	}
	messages := []replay.Message{}
	for decoder.More() {
		var element json.RawMessage
		if err := decoder.Decode(&element); err != nil || len(element) > replay.MaxMessageBytes {
			return nil, false
		}
		message, ok := readReplayMessage(element)
		if !ok {
			return nil, false
		}
		messages = append(messages, message)
	}
	if closing, err := decoder.Token(); err != nil || closing != json.Delim(']') {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return messages, true
}

// readReplayMessage reads one message object: every required field
// present and of its own type, the two encodings only the one value the
// schema allows, and no key outside replayMessageFields.
func readReplayMessage(raw json.RawMessage) (replay.Message, bool) {
	fields, ok := readObjectFields(raw, replayMessageFields)
	if !ok {
		return replay.Message{}, false
	}
	byName := fieldsByName(fields)
	for _, required := range []string{"key", "value", "headers", "timestamp", "partition", "offset"} {
		if _, present := byName[required]; !present {
			return replay.Message{}, false
		}
	}
	message := replay.Message{}
	key, ok := nullableStringValue(byName["key"])
	if !ok {
		return replay.Message{}, false
	}
	message.Key = key
	if message.KeyEncoding, ok = replayEncodingValue(byName, "keyEncoding"); !ok {
		return replay.Message{}, false
	}
	if message.Value, ok = stringValue(byName["value"]); !ok {
		return replay.Message{}, false
	}
	if message.ValueEncoding, ok = replayEncodingValue(byName, "valueEncoding"); !ok {
		return replay.Message{}, false
	}
	if message.Timestamp, ok = stringValue(byName["timestamp"]); !ok || message.Timestamp == "" {
		return replay.Message{}, false
	}
	if message.Partition, ok = nonNegativeIntValue(byName["partition"]); !ok {
		return replay.Message{}, false
	}
	if message.Offset, ok = nonNegativeIntValue(byName["offset"]); !ok {
		return replay.Message{}, false
	}
	if message.Headers, ok = readReplayHeaders(byName["headers"]); !ok {
		return replay.Message{}, false
	}
	// truncated and valueBytes are accepted and not acted on, but they
	// are still held to their types so a body that misspells one is
	// invalid rather than quietly ignored.
	if truncated, present := byName["truncated"]; present {
		if _, ok := boolValue(truncated); !ok {
			return replay.Message{}, false
		}
	}
	if valueBytes, present := byName["valueBytes"]; present {
		if _, ok := nonNegativeIntValue(valueBytes); !ok {
			return replay.Message{}, false
		}
	}
	return message, true
}

// readReplayHeaders reads a message's headers, in order, repeated names
// included.
func readReplayHeaders(raw json.RawMessage) ([]replay.Header, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('[') {
		return nil, false
	}
	headers := []replay.Header{}
	for decoder.More() {
		var element json.RawMessage
		if err := decoder.Decode(&element); err != nil {
			return nil, false
		}
		fields, ok := readObjectFields(element, replayHeaderFields)
		if !ok {
			return nil, false
		}
		byName := fieldsByName(fields)
		nameRaw, hasName := byName["name"]
		valueRaw, hasValue := byName["value"]
		if !hasName || !hasValue {
			return nil, false
		}
		name, isString := stringValue(nameRaw)
		if !isString || name == "" {
			return nil, false
		}
		value, ok := nullableStringValue(valueRaw)
		if !ok {
			return nil, false
		}
		encoding, ok := replayEncodingValue(byName, "valueEncoding")
		if !ok {
			return nil, false
		}
		headers = append(headers, replay.Header{Name: name, Value: value, ValueEncoding: encoding})
	}
	if closing, err := decoder.Token(); err != nil || closing != json.Delim(']') {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return headers, true
}

// replayEncodingValue reads an encoding marker: absent is plain text and
// the only value the schema allows is base64, so anything else is a body
// this route refuses rather than a field the service has to interpret.
func replayEncodingValue(byName map[string]json.RawMessage, field string) (string, bool) {
	raw, present := byName[field]
	if !present {
		return "", true
	}
	text, isString := stringValue(raw)
	if !isString || text != string(ReplayEncodingBase64) {
		return "", false
	}
	return text, true
}

// nullableStringValue reads a field that is a string or null: a null is a
// nil pointer, which is an absent key or header value, and the empty
// string is one of no bytes.
func nullableStringValue(raw json.RawMessage) (*string, bool) {
	value, err := json.NewDecoder(bytes.NewReader(raw)).Token()
	if err != nil {
		return nil, false
	}
	if value == nil {
		return nil, true
	}
	text, isString := value.(string)
	if !isString {
		return nil, false
	}
	return &text, true
}

// nonNegativeIntValue reads a field that is a non-negative integer, as
// the schema states partition, offset and valueBytes are.
func nonNegativeIntValue(raw json.RawMessage) (int, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	value, err := decoder.Token()
	if err != nil {
		return 0, false
	}
	number, isNumber := value.(json.Number)
	if !isNumber {
		return 0, false
	}
	parsed, err := number.Int64()
	if err != nil || parsed < 0 || parsed > int64(^uint(0)>>1) {
		return 0, false
	}
	return int(parsed), true
}

// boolValue reads a field that is a boolean.
func boolValue(raw json.RawMessage) (bool, bool) {
	value, err := json.NewDecoder(bytes.NewReader(raw)).Token()
	if err != nil {
		return false, false
	}
	flag, isBool := value.(bool)
	return flag, isBool
}

// writeReplayError answers a replay that never ran from the
// *replay.Error err is: its kind's status and sentence, and the root's
// reason for rootUnavailable.
func writeReplayError(w http.ResponseWriter, err error) {
	var fault *replay.Error
	if !errors.As(err, &fault) {
		fault = &replay.Error{Kind: replay.KindIO}
	}
	kind := ReplayErrorKind(fault.Kind)
	failure, known := replayFailures[kind]
	if !known {
		kind = ReplayErrorKindIo
		failure = replayFailures[kind]
	}
	answer := ReplayError{Error: kind, Message: failure.message}
	if kind == ReplayErrorKindRootUnavailable {
		reason := ReplayRootReason(rootReasonOf(string(fault.Reason)))
		answer.Reason = &reason
	}
	writeJSONStatus(w, failure.status, answer)
}

// replayResultOf turns the service's result into the generated answer.
// Neither list is ever nil, so both marshal as arrays; a payload, an
// error kind, a reason or an action the service did not set is absent.
func replayResultOf(result *replay.Result) ReplayResult {
	out := ReplayResult{
		Messages:    make([]ReplayMessageResult, 0, len(result.Messages)),
		Divergences: make([]ReplayDivergence, 0, len(result.Divergences)),
	}
	for _, message := range result.Messages {
		converted := ReplayMessageResult{
			Index:   message.Index,
			Outcome: ReplayOutcome(message.Outcome),
			Stages:  make([]ReplayStage, 0, len(message.Stages)),
			Output:  replayPayloadOf(message.Output),
		}
		for _, stage := range message.Stages {
			converted.Stages = append(converted.Stages, replayStageOf(stage))
		}
		out.Messages = append(out.Messages, converted)
	}
	for _, divergence := range result.Divergences {
		out.Divergences = append(out.Divergences, ReplayDivergence{
			Kind:    ReplayDivergenceKind(divergence.Kind),
			Message: divergence.Message,
			StepIds: divergence.StepIDs,
		})
	}
	return out
}

func replayStageOf(stage replay.Stage) ReplayStage {
	converted := ReplayStage{
		StepID:   stage.StepID,
		StepType: ReplayStepType(stage.StepType),
		Status:   ReplayStageStatus(stage.Status),
		Input:    replayPayloadOf(stage.Input),
		Output:   replayPayloadOf(stage.Output),
	}
	if stage.ErrorKind != "" {
		kind := ReplayStageFailure(stage.ErrorKind)
		converted.ErrorKind = &kind
	}
	if stage.NotRunReason != "" {
		reason := ReplayNotRunReason(stage.NotRunReason)
		converted.NotRunReason = &reason
	}
	if stage.ValidationAction != "" {
		action := ReplayValidationAction(stage.ValidationAction)
		converted.ValidationAction = &action
	}
	return converted
}

// replayPayloadOf spells one captured payload. A json payload whose
// value is JSON's null carries no json member, which the schema states
// means exactly that: the two cannot be told apart on the wire.
func replayPayloadOf(payload *replay.Payload) *ReplayPayload {
	if payload == nil {
		return nil
	}
	if payload.Format == replay.FormatText {
		text := payload.Text
		return &ReplayPayload{Format: ReplayPayloadFormatText, Text: &text}
	}
	return &ReplayPayload{Format: ReplayPayloadFormatJson, Json: payload.JSON}
}
