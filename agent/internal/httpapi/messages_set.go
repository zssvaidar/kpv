package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"
)

// A pipeline's saved message sets (#28) are kpv-messages.json, which the
// catalog reads and writes as bytes only (catalog.ReadMessages and
// WriteMessages). What the bytes mean is decided here: reading the file
// strictly, the rules schema/messages.schema.json states in words, the
// caps, and replacing, creating, deleting and rendering a set. Nothing here
// touches a file or a request; messages.go serves it.

// The caps the schema's root description gives the agent. The counts are
// also the schema's maxItems; the byte caps are the agent's alone. A value,
// a key and a header value are counted in decoded bytes: for a base64 field
// the bytes it decodes to, otherwise its UTF-8 length. The file itself is
// capped at catalog.MaxFileSize, on read and after every write.
const (
	maxMessageSets      = 50
	maxSetMessages      = 100
	maxMessageHeaders   = 64
	maxValueBytes       = 64 << 10
	maxKeyBytes         = 4 << 10
	maxHeaderNameBytes  = 256
	maxHeaderValueBytes = 4 << 10
)

// messagesRule names what an invalid set breaks, so the answer's sentence
// can name the rule or cap, as the schema's messagesError allows, without a
// byte of what was sent.
type messagesRule string

const (
	// ruleRequest is the request itself: its shape, a field, the name.
	ruleRequest          messagesRule = "request"
	ruleSetCount         messagesRule = "setCount"
	ruleMessageCount     messagesRule = "messageCount"
	ruleHeaderCount      messagesRule = "headerCount"
	ruleValueBytes       messagesRule = "valueBytes"
	ruleKeyBytes         messagesRule = "keyBytes"
	ruleHeaderNameBytes  messagesRule = "headerNameBytes"
	ruleHeaderValueBytes messagesRule = "headerValueBytes"
	ruleJSONValue        messagesRule = "jsonValue"
	ruleBase64           messagesRule = "base64"
	ruleEncodingPairing  messagesRule = "encodingPairing"
	rulePlainText        messagesRule = "plainText"
)

// messagesRequestSentence is the invalid answer for a request the routes
// will not reason about. It is the one sentence every malformed body, query
// and name gets, so two refusals cannot be told apart by what was sent.
const messagesRequestSentence = "name a listed root, its pipeline directory and a set name of 1 to 64 letters, digits, dots, " +
	"underscores and hyphens, and send a write with exactly one of expectedSha256 and expectedAbsent"

// messagesRuleSentences is the fixed sentence for each rule a well-formed
// set can break. None carries anything of the set.
var messagesRuleSentences = map[messagesRule]string{
	ruleSetCount:         "a messages file holds at most 50 sets",
	ruleMessageCount:     "a set holds at most 100 messages",
	ruleHeaderCount:      "a message holds at most 64 headers",
	ruleValueBytes:       "a message value is at most 64 KiB of decoded bytes",
	ruleKeyBytes:         "a message key is at most 4 KiB of decoded bytes",
	ruleHeaderNameBytes:  "a header name is at most 256 bytes",
	ruleHeaderValueBytes: "a header value is at most 4 KiB of decoded bytes",
	ruleJSONValue:        "a json-typed value is the text of one JSON document, or empty",
	ruleBase64:           "a field marked base64 is standard padded base64 that decodes",
	ruleEncodingPairing:  "valueEncoding base64 rides only with valueType text, and no field that is null carries an encoding",
	rulePlainText:        "a field without the base64 marker is UTF-8 text without a NUL byte",
}

// messagesInvalidSentence is the sentence an invalid answer carries for
// rule: the rule's own, or the request sentence.
func messagesInvalidSentence(rule messagesRule) string {
	if sentence, ok := messagesRuleSentences[rule]; ok {
		return sentence
	}
	return messagesRequestSentence
}

// messagesFault is a refusal decided here: a kind the schema names and, for
// invalid, the rule broken. It carries nothing of the file or the request.
type messagesFault struct {
	kind MessagesErrorKind
	rule messagesRule
}

func (f *messagesFault) Error() string {
	return "messages: " + string(f.kind) + " " + string(f.rule)
}

func invalidMessages(rule messagesRule) error {
	return &messagesFault{kind: MessagesErrorKindInvalid, rule: rule}
}

func unreadableMessages() error {
	return &messagesFault{kind: MessagesErrorKindUnreadable}
}

// messageNamePattern is schema/messages.schema.json's $defs/messageName: 1
// to 64 characters, the first a letter or digit and the last not a dot. A
// name is a label, compared exactly, and never sanitized.
var messageNamePattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,62}[A-Za-z0-9_-])?$`)

// validMessageName reports whether name is a messageName.
func validMessageName(name string) bool {
	return messageNamePattern.MatchString(name)
}

// parseMessagesFile reads kpv-messages.json's bytes as a MessagesFile, or
// refuses them unreadable. A file is read only when the generated structs
// hold exactly what it says: the bytes are decoded into MessagesFile (whose
// UnmarshalJSON checks the required fields, the version and the set count),
// marshalled again, and compared with the bytes decoded as plain JSON, so an
// unknown member, a null where the struct leaves a field out, or a key the
// decoder matched ignoring case is a difference. A key given twice at any
// depth, or a lone surrogate escape, which encoding/json reads as U+FFFD
// without saying so, would change in a rewrite and is refused from the
// bytes. Then the rules the schema states in words: names unique, and every
// message as validateStoredMessages has it. A file this refuses is never
// rewritten: every route answers unreadable and leaves it as it is.
func parseMessagesFile(data []byte) (MessagesFile, error) {
	if holdsLoneSurrogateEscape(data) || !isJSONObject(data) {
		return MessagesFile{}, unreadableMessages()
	}
	var file MessagesFile
	if err := decodeExactly(data, &file); err != nil {
		return MessagesFile{}, unreadableMessages()
	}
	if file.Version != 1 || file.Sets == nil || len(file.Sets) > maxMessageSets {
		return MessagesFile{}, unreadableMessages()
	}
	names := make(map[MessageName]bool, len(file.Sets))
	for _, set := range file.Sets {
		if !validMessageName(string(set.Name)) || names[set.Name] || set.Messages == nil {
			return MessagesFile{}, unreadableMessages()
		}
		names[set.Name] = true
		if err := validateStoredMessages(set.Messages); err != nil {
			return MessagesFile{}, unreadableMessages()
		}
	}
	return file, nil
}

// decodeStoredMessages reads a request's messages array the way
// parseMessagesFile reads a file: through the generated StoredMessage and
// compared with the JSON sent, so "timestamp" in a pasted sample, a null
// valueEncoding or a key twice is invalid rather than dropped. A count over
// its cap names the cap; the messages are then held to
// validateStoredMessages.
func decodeStoredMessages(raw []byte) ([]StoredMessage, error) {
	var sent any
	if err := decodeOneValue(raw, &sent); err != nil {
		return nil, invalidMessages(ruleRequest)
	}
	list, isList := sent.([]any)
	if !isList {
		return nil, invalidMessages(ruleRequest)
	}
	if len(list) > maxSetMessages {
		return nil, invalidMessages(ruleMessageCount)
	}
	for _, item := range list {
		if object, isObject := item.(map[string]any); isObject {
			if headers, isList := object["headers"].([]any); isList && len(headers) > maxMessageHeaders {
				return nil, invalidMessages(ruleHeaderCount)
			}
		}
	}
	wrapped := append(append([]byte(`{"messages":`), raw...), '}')
	if holdsLoneSurrogateEscape(raw) || !isJSONObject(wrapped) {
		return nil, invalidMessages(ruleRequest)
	}
	messages := []StoredMessage{}
	if err := decodeExactly(raw, &messages); err != nil {
		return nil, invalidMessages(ruleRequest)
	}
	if err := validateStoredMessages(messages); err != nil {
		return nil, err
	}
	return messages, nil
}

// decodeExactly decodes data into into and fails unless marshalling into
// again gives the same JSON value data holds, compared as plain values with
// numbers kept as they were written.
func decodeExactly(data []byte, into any) error {
	var sent any
	if err := decodeOneValue(data, &sent); err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		return err
	}
	again, err := json.Marshal(into)
	if err != nil {
		return err
	}
	var read any
	if err := decodeOneValue(again, &read); err != nil {
		return err
	}
	if !reflect.DeepEqual(sent, read) {
		return errors.New("the value does not survive the generated structs")
	}
	return nil
}

// decodeOneValue decodes exactly one JSON value, numbers as json.Number,
// with nothing after it.
func decodeOneValue(data []byte, into *any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}

// validateStoredMessages holds messages to the rules the schema states in
// words and to the caps: at most maxSetMessages messages of at most
// maxMessageHeaders headers; a valueType the schema names; valueEncoding
// base64 only with valueType text; no encoding on a null; a base64 field
// that decodes strictly, a plain one that is UTF-8 without a NUL; a
// json-typed value that is one JSON document, or empty (an empty payload is
// permitted whatever its type); and each byte cap. The first rule broken is
// the answer. A text value is never looked at beyond that.
func validateStoredMessages(messages []StoredMessage) error {
	if messages == nil {
		return invalidMessages(ruleRequest)
	}
	if len(messages) > maxSetMessages {
		return invalidMessages(ruleMessageCount)
	}
	for _, message := range messages {
		if err := validateStoredMessage(message); err != nil {
			return err
		}
	}
	return nil
}

func validateStoredMessage(message StoredMessage) error {
	switch {
	case message.Headers == nil:
		return invalidMessages(ruleRequest)
	case len(message.Headers) > maxMessageHeaders:
		return invalidMessages(ruleHeaderCount)
	case message.ValueType != StoredValueTypeJson && message.ValueType != StoredValueTypeText:
		return invalidMessages(ruleRequest)
	case message.ValueEncoding != nil && message.ValueType != StoredValueTypeText:
		return invalidMessages(ruleEncodingPairing)
	}
	value := message.Value
	if err := checkStoredField(&value, message.ValueEncoding, maxValueBytes, ruleValueBytes); err != nil {
		return err
	}
	if message.ValueType == StoredValueTypeJson && value != "" && !json.Valid([]byte(value)) {
		return invalidMessages(ruleJSONValue)
	}
	if err := checkStoredField(message.Key, message.KeyEncoding, maxKeyBytes, ruleKeyBytes); err != nil {
		return err
	}
	for _, header := range message.Headers {
		switch {
		case header.Name == "":
			return invalidMessages(ruleRequest)
		case len(header.Name) > maxHeaderNameBytes:
			return invalidMessages(ruleHeaderNameBytes)
		}
		if err := checkStoredField(header.Value, header.ValueEncoding, maxHeaderValueBytes, ruleHeaderValueBytes); err != nil {
			return err
		}
	}
	return nil
}

// checkStoredField holds one byte field (a value, a key or a header value)
// to its encoding and its cap in decoded bytes. A null field has no bytes
// and may carry no encoding.
func checkStoredField(field *string, encoding *StoredEncoding, limit int, capRule messagesRule) error {
	if encoding != nil {
		if field == nil {
			return invalidMessages(ruleEncodingPairing)
		}
		if *encoding != StoredEncodingBase64 {
			return invalidMessages(ruleRequest)
		}
		// The decoder skips \r and \n even when strict, so they are refused
		// here: the base64 form is one unbroken line.
		if strings.ContainsAny(*field, "\r\n") {
			return invalidMessages(ruleBase64)
		}
		decoded, err := base64.StdEncoding.Strict().DecodeString(*field)
		if err != nil {
			return invalidMessages(ruleBase64)
		}
		if len(decoded) > limit {
			return invalidMessages(capRule)
		}
		return nil
	}
	if field == nil {
		return nil
	}
	if !utf8.ValidString(*field) || strings.IndexByte(*field, 0) >= 0 {
		return invalidMessages(rulePlainText)
	}
	if len(*field) > limit {
		return invalidMessages(capRule)
	}
	return nil
}

// putMessageSet answers file with set saved: a set of the same name
// (compared exactly) is replaced in its place, otherwise set is added at the
// end, which a file already holding maxMessageSets refuses. file is not
// changed.
func putMessageSet(file MessagesFile, set StoredMessageSet) (MessagesFile, error) {
	if !validMessageName(string(set.Name)) {
		return MessagesFile{}, invalidMessages(ruleRequest)
	}
	if err := validateStoredMessages(set.Messages); err != nil {
		return MessagesFile{}, err
	}
	sets := make([]StoredMessageSet, 0, len(file.Sets)+1)
	replaced := false
	for _, existing := range file.Sets {
		if existing.Name == set.Name {
			existing = set
			replaced = true
		}
		sets = append(sets, existing)
	}
	if !replaced {
		if len(file.Sets) >= maxMessageSets {
			return MessagesFile{}, invalidMessages(ruleSetCount)
		}
		sets = append(sets, set)
	}
	return MessagesFile{Version: 1, Sets: sets}, nil
}

// deleteMessageSet answers file without the set named name (compared
// exactly) and whether there was one. Deleting the last set leaves no sets,
// never no file. file is not changed.
func deleteMessageSet(file MessagesFile, name MessageName) (MessagesFile, bool) {
	sets := make([]StoredMessageSet, 0, len(file.Sets))
	found := false
	for _, existing := range file.Sets {
		if existing.Name == name {
			found = true
			continue
		}
		sets = append(sets, existing)
	}
	return MessagesFile{Version: 1, Sets: sets}, found
}

// The file as it is written: the schema's order (version, then the sets; a
// set's name before its messages; a message's key, value, type and
// headers), which the generated structs, ordered by field name, do not keep.
type (
	renderedMessagesFile struct {
		Version int                  `json:"version"`
		Sets    []renderedMessageSet `json:"sets"`
	}
	renderedMessageSet struct {
		Name     MessageName       `json:"name"`
		Messages []renderedMessage `json:"messages"`
	}
	renderedMessage struct {
		Key           *string          `json:"key"`
		KeyEncoding   *StoredEncoding  `json:"keyEncoding,omitempty"`
		Value         string           `json:"value"`
		ValueEncoding *StoredEncoding  `json:"valueEncoding,omitempty"`
		ValueType     StoredValueType  `json:"valueType"`
		Headers       []renderedHeader `json:"headers"`
	}
	renderedHeader struct {
		Name          string          `json:"name"`
		Value         *string         `json:"value"`
		ValueEncoding *StoredEncoding `json:"valueEncoding,omitempty"`
	}
)

// renderMessagesFile is the bytes kpv-messages.json is written as: JSON
// indented by two spaces with a newline at the end, sets in their order,
// every list present even when empty, and nothing HTML-escaped, so a value
// reads in the file as it was saved. The same file renders to the same
// bytes every time.
func renderMessagesFile(file MessagesFile) ([]byte, error) {
	out := renderedMessagesFile{Version: 1, Sets: make([]renderedMessageSet, 0, len(file.Sets))}
	for _, set := range file.Sets {
		rendered := renderedMessageSet{Name: set.Name, Messages: make([]renderedMessage, 0, len(set.Messages))}
		for _, message := range set.Messages {
			headers := make([]renderedHeader, 0, len(message.Headers))
			for _, header := range message.Headers {
				headers = append(headers, renderedHeader{Name: header.Name, Value: header.Value, ValueEncoding: header.ValueEncoding})
			}
			rendered.Messages = append(rendered.Messages, renderedMessage{
				Key: message.Key, KeyEncoding: message.KeyEncoding, Value: message.Value,
				ValueEncoding: message.ValueEncoding, ValueType: message.ValueType, Headers: headers,
			})
		}
		out.Sets = append(out.Sets, rendered)
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(out); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// summariesOf is the list's view of file: each set's name and count, in
// file order, and an empty list for no sets.
func summariesOf(file MessagesFile) []MessagesSetSummary {
	summaries := make([]MessagesSetSummary, 0, len(file.Sets))
	for _, set := range file.Sets {
		summaries = append(summaries, MessagesSetSummary{Name: set.Name, Count: len(set.Messages)})
	}
	return summaries
}
