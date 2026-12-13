package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/sample"
)

// The sample endpoint (#26): POST /api/connections/sample beside the
// connection endpoints, inside the same wrap, for the reason
// directoriesPattern gives. The body is {name, topic, count?} read token by
// token like the connection bodies; the sampler behind it
// (*sample.Sampler in Options.Sampler) reads the stored connection in
// process, so this package never holds a credential and never calls the
// store's in-process read. A sample that ran answers 200 with its outcome;
// a sample that could not be taken answers a SampleError whose kind and
// fixed sentence come from the table below, and nothing from the underlying
// failure.
const connectionsSamplePattern = "POST /api/connections/sample"

// maxSampleRequestBytes caps a sample body: a name of at most 64 characters,
// a topic of at most 249, a count, and JSON's punctuation fit in 8192 bytes
// with room to spare.
const maxSampleRequestBytes = 8192

type sampleFailure struct {
	status  int
	message string
}

var sampleFailures = map[SampleErrorKind]sampleFailure{
	SampleErrorKindInvalid: {http.StatusBadRequest,
		"send one JSON object as application/json, at most 8192 bytes, each field once and spelled exactly, naming a connection and a topic"},
	SampleErrorKindNotFound: {http.StatusNotFound,
		"there is no connection with this name"},
	SampleErrorKindTopicMissing: {http.StatusNotFound,
		"there is no topic with this name on this cluster"},
	SampleErrorKindDns: {http.StatusBadGateway,
		"a broker address could not be resolved"},
	SampleErrorKindTls: {http.StatusBadGateway,
		"the TLS connection could not be made"},
	SampleErrorKindAuth: {http.StatusBadGateway,
		"the broker refused the credentials for this connection"},
	SampleErrorKindAdvertisedListener: {http.StatusBadGateway,
		"the broker sent the client to an address that could not be used"},
	SampleErrorKindTimeout: {http.StatusGatewayTimeout,
		"connecting to the broker did not finish in time"},
	SampleErrorKindBusy: {http.StatusServiceUnavailable,
		"too many samples are already running; try again shortly"},
	SampleErrorKindIo: {http.StatusInternalServerError,
		"the sample could not be taken"},
}

var sampleRequestFields = map[string]bool{"name": true, "topic": true, "count": true}

// connectionsSampleRoute answers POST /api/connections/sample.
func (g *guard) connectionsSampleRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.sampler == nil {
			reject(w)
			return
		}
		request, ok := readSampleRequest(r)
		if !ok {
			writeSampleError(w, &sample.Error{Kind: sample.KindInvalid})
			return
		}
		result, err := g.sampler.Sample(r.Context(), request)
		if err != nil {
			writeSampleError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, sampleResultOf(result))
	}
}

// writeSampleError answers a sample that could not be taken with its kind's
// status and fixed sentence, plus an invalid request's problems. Anything
// that is not a sample.Error is io.
func writeSampleError(w http.ResponseWriter, err error) {
	kind := SampleErrorKind(sample.KindOf(err))
	failure, known := sampleFailures[kind]
	if !known {
		kind = SampleErrorKindIo
		failure = sampleFailures[kind]
	}
	answer := SampleError{Error: kind, Message: failure.message}
	var refused *sample.Error
	if errors.As(err, &refused) && kind == SampleErrorKindInvalid {
		answer.Problems = make([]ConnectionProblem, 0, len(refused.Problems))
		for _, problem := range refused.Problems {
			answer.Problems = append(answer.Problems, ConnectionProblem{Pointer: problem.Pointer, Message: problem.Message})
		}
	}
	writeJSONStatus(w, failure.status, answer)
}

// sampleResultOf turns the sampler's result into the generated answer. The
// sampler's messages already state their encodings and nulls; this only
// spells them through the generated types.
func sampleResultOf(result sample.Result) SampleResult {
	out := SampleResult{
		Outcome:  SampleOutcome(result.Outcome),
		Messages: make([]SampledMessage, 0, len(result.Messages)),
	}
	for _, message := range result.Messages {
		converted := SampledMessage{
			Value:         message.Value,
			ValueEncoding: encodingOf(message.ValueEncoding),
			Headers:       make([]SampledHeader, 0, len(message.Headers)),
			Timestamp:     timestampOf(message.Timestamp),
			Partition:     int(message.Partition),
			Offset:        int(message.Offset),
			Truncated:     message.Truncated,
			ValueBytes:    message.ValueBytes,
		}
		if message.Key != nil {
			converted.Key = SampledMessageKey(message.Key)
			converted.KeyEncoding = encodingOf(message.KeyEncoding)
		}
		for _, header := range message.Headers {
			mapped := SampledHeader{Name: header.Name, ValueEncoding: encodingOf(header.ValueEncoding)}
			if header.Value != nil {
				mapped.Value = SampledHeaderValue(header.Value)
			}
			converted.Headers = append(converted.Headers, mapped)
		}
		out.Messages = append(out.Messages, converted)
	}
	return out
}

func encodingOf(encoding string) *SampledEncoding {
	if encoding != "base64" {
		return nil
	}
	marker := SampledEncodingBase64
	return &marker
}

func timestampOf(text string) time.Time {
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}
	}
	return parsed
}

// readSampleRequest reads a sample body, or false for anything that is not
// one JSON object of the allowed fields: a Content-Type other than
// application/json (with at most a UTF-8 charset), a body over the cap or
// not UTF-8, a field not allowed, spelled in another case or given twice, a
// name or topic that is not a string, a count that is not an integer, or
// anything after the object. Whether the values are valid — the topic's
// spelling, the count's bounds — is the sampler's to say, with problems.
func readSampleRequest(r *http.Request) (sample.Request, bool) {
	var request sample.Request
	if !isJSONContentType(r.Header.Values("Content-Type")) {
		return request, false
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxSampleRequestBytes+1))
	if err != nil || len(body) > maxSampleRequestBytes || !utf8.Valid(body) {
		return request, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') {
		return request, false
	}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		key, isString := token.(string)
		if err != nil || !isString || !sampleRequestFields[key] || seen[key] {
			return request, false
		}
		seen[key] = true
		switch key {
		case "name", "topic":
			value, err := decoder.Token()
			text, isText := value.(string)
			if err != nil || !isText {
				return request, false
			}
			if key == "name" {
				request.Name = text
			} else {
				request.Topic = text
			}
		case "count":
			value, err := decoder.Token()
			number, isNumber := value.(json.Number)
			if err != nil || !isNumber {
				return request, false
			}
			parsed, err := strconv.ParseInt(number.String(), 10, 64)
			if err != nil {
				return request, false
			}
			count := int(parsed)
			request.Count = &count
		}
	}
	if closing, err := decoder.Token(); err != nil || closing != json.Delim('}') {
		return request, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return request, false
	}
	if !seen["name"] || !seen["topic"] {
		return request, false
	}
	return request, true
}
