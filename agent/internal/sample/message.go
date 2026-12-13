package sample

import (
	"bytes"
	"encoding/base64"
	"time"
	"unicode/utf8"
)

// Record is one broker record as the sampler's client hands it up, mirroring
// the Kafka fields a sampled message answers. A nil Key or header Value is an
// absent one; a non-nil empty slice is an empty one, and the mapping keeps
// the two apart. A record's Value is never absent in Kafka: a record with no
// payload carries an empty value here, which is how the schema's sampled
// message spells it too (a payload is never null).
type Record struct {
	Key       []byte
	Value     []byte
	Headers   []Header
	Timestamp time.Time
	Partition int32
	Offset    int64
}

// Header is one record header, in the record's order.
type Header struct {
	Name  string
	Value []byte
}

// Message is one sampled message in the shape schema/connection.schema.json's
// sampledMessage answers, before httpapi spells it through the generated
// types. An encoding field is "" for text and "base64" for base64; a nil Text
// pointer is a null key or header value.
type Message struct {
	Key           *string
	KeyEncoding   string
	Value         string
	ValueEncoding string
	Headers       []MessageHeader
	Timestamp     string
	Partition     int32
	Offset        int64
	Truncated     bool
	ValueBytes    int
}

// MessageHeader is one sampled header.
type MessageHeader struct {
	Name          string
	Value         *string
	ValueEncoding string
}

// Outcome says how a sample's wait ended: count is the requested (or
// defaulted) number reached, idle is the idle window elapsing, and timeout
// is the overall deadline elapsing with whatever was collected.
type Outcome string

// The outcomes, which are schema/connection.schema.json's sampleOutcome.
const (
	OutcomeCount   Outcome = "count"
	OutcomeIdle    Outcome = "idle"
	OutcomeTimeout Outcome = "timeout"
)

// Result is a sample that ran: its messages and how the wait ended. Messages
// is never nil.
type Result struct {
	Messages []Message
	Outcome  Outcome
}

// MapRecord turns one record into its sampled message under a per-payload
// cap. It is pure, which is what lets the encoding, truncation and
// null-versus-empty rules be held broker-free, as the data contract #30 and
// #31 will consume.
func MapRecord(record Record, payloadCap int) Message {
	value := record.Value
	truncated := false
	if payloadCap > 0 && len(value) > payloadCap {
		truncated = true
		value = value[:payloadCap]
	}
	text, encoding := encodeField(value)
	message := Message{
		Value:         text,
		ValueEncoding: encoding,
		Headers:       make([]MessageHeader, 0, len(record.Headers)),
		Timestamp:     formatTimestamp(record.Timestamp),
		Partition:     record.Partition,
		Offset:        record.Offset,
		Truncated:     truncated,
		ValueBytes:    len(record.Value),
	}
	if record.Key != nil {
		keyText, keyEncoding := encodeField(record.Key)
		message.Key = &keyText
		message.KeyEncoding = keyEncoding
	}
	for _, header := range record.Headers {
		mapped := MessageHeader{Name: header.Name}
		if header.Value != nil {
			valueText, valueEncoding := encodeField(header.Value)
			mapped.Value = &valueText
			mapped.ValueEncoding = valueEncoding
		}
		message.Headers = append(message.Headers, mapped)
	}
	return message
}

// encodeField spells bytes as plain text when they are valid UTF-8 with no
// NUL, and as standard base64 otherwise. Either way the bytes round-trip
// exactly: nothing is ever decoded lossily, and a text field never holds
// bytes that are not valid UTF-8 without a NUL.
func encodeField(data []byte) (string, string) {
	if utf8.Valid(data) && !bytes.Contains(data, nulByte) {
		return string(data), ""
	}
	return base64.StdEncoding.EncodeToString(data), "base64"
}

var nulByte = []byte{0}

// formatTimestamp is RFC 3339 in UTC with millisecond precision, the
// schema's timestamp spelling.
func formatTimestamp(at time.Time) string {
	return at.UTC().Format("2006-01-02T15:04:05.000") + "Z"
}
