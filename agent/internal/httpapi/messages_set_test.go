// The saved message set logic (#28): reading kpv-messages.json strictly,
// the rules the schema states in words, the caps, and replacing, creating,
// deleting and rendering a set. Everything here is pure: no file, no route.

package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// faultOf is the kind and rule a set operation refused with, failing the
// test when err is not one of this package's message faults.
func faultOf(t *testing.T, err error) (MessagesErrorKind, messagesRule) {
	t.Helper()
	var fault *messagesFault
	if !errors.As(err, &fault) {
		t.Fatalf("want a messages fault, got %v", err)
	}
	return fault.kind, fault.rule
}

func textMessage(key, value string) StoredMessage {
	k := key
	return StoredMessage{Key: &k, Value: value, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}
}

func fileOf(names ...string) MessagesFile {
	file := MessagesFile{Version: 1, Sets: []StoredMessageSet{}}
	for _, name := range names {
		file.Sets = append(file.Sets, StoredMessageSet{Name: MessageName(name), Messages: []StoredMessage{textMessage(name, "v")}})
	}
	return file
}

func setNames(file MessagesFile) []string {
	var names []string
	for _, set := range file.Sets {
		names = append(names, string(set.Name))
	}
	return names
}

// Every valid file fixture reads, renders and reads back as the same value,
// with every key and header value in the same null or empty state.
func TestMessagesSetReadsEveryValidFixtureAndRendersItBack(t *testing.T) {
	t.Parallel()
	fixtures := loadMessagesFixtures(t)
	for _, fixture := range fixtures.Files.Valid {
		t.Run(fixture.Name, func(t *testing.T) {
			file, err := parseMessagesFile(fixture.Body)
			if err != nil {
				t.Fatalf("a valid file is refused (%s): %v", fixture.Why, err)
			}
			var plain MessagesFile
			if err := json.Unmarshal(fixture.Body, &plain); err != nil {
				t.Fatal(err)
			}
			rendered, err := renderMessagesFile(file)
			if err != nil {
				t.Fatal(err)
			}
			again, err := parseMessagesFile(rendered)
			if err != nil {
				t.Fatalf("the rendering does not read back: %v\n%s", err, rendered)
			}
			if !sameMessagesFile(t, file, plain) || !sameMessagesFile(t, file, again) {
				t.Errorf("the file changed in the round trip:\n%s", rendered)
			}
			if !slices.Equal(storedNullStates(&file), storedNullStates(&again)) {
				t.Errorf("a key or header value changed its null or empty state:\n%s", rendered)
			}
		})
	}
}

// sameMessagesFile compares two files as their JSON, which is what a null
// pointer and an empty string differ in.
func sameMessagesFile(t *testing.T, a, b MessagesFile) bool {
	t.Helper()
	left, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	right, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Equal(left, right)
}

// Every invalid file fixture and every pairing violation is unreadable.
func TestMessagesSetRefusesEveryInvalidFixtureFileAndPairingViolation(t *testing.T) {
	t.Parallel()
	fixtures := loadMessagesFixtures(t)
	cases := append(append([]directoryFixtureCase(nil), fixtures.Files.Invalid...), fixtures.PairingViolations.Files...)
	for _, fixture := range cases {
		t.Run(fixture.Name, func(t *testing.T) {
			_, err := parseMessagesFile(fixture.Body)
			if err == nil {
				t.Fatalf("an invalid file was read (%s)", fixture.Why)
			}
			if kind, _ := faultOf(t, err); kind != MessagesErrorKindUnreadable {
				t.Errorf("an invalid file is %s, want unreadable", kind)
			}
		})
	}
}

// What the generated structs would read differently from the bytes, and
// the rules the schema states in words, make a file unreadable too.
func TestMessagesSetRefusesAFileTheStructsWouldReadDifferently(t *testing.T) {
	t.Parallel()
	message := func(fields string) string {
		return `{"version":1,"sets":[{"name":"orders","messages":[{` + fields + `}]}]}`
	}
	for name, body := range map[string]string{
		"not JSON":                       `{"version":1,`,
		"two documents":                  `{"version":1,"sets":[]} {"version":1,"sets":[]}`,
		"an array":                       `[]`,
		"a key twice at the top":         `{"version":1,"version":1,"sets":[]}`,
		"a key twice in a message":       message(`"key":"a","key":"b","value":"v","valueType":"text","headers":[]`),
		"a key in another case":          `{"Version":1,"sets":[]}`,
		"a string version":               `{"version":"1","sets":[]}`,
		"a fractional version":           `{"version":1.0,"sets":[]}`,
		"an unknown member in a set":     `{"version":1,"sets":[{"name":"orders","messages":[],"note":"x"}]}`,
		"an unknown member in a header":  message(`"key":"a","value":"v","valueType":"text","headers":[{"name":"h","value":"v","timestamp":1}]`),
		"a null keyEncoding":             message(`"key":"a","keyEncoding":null,"value":"v","valueType":"text","headers":[]`),
		"a null headers":                 message(`"key":"a","value":"v","valueType":"text","headers":null`),
		"a null messages":                `{"version":1,"sets":[{"name":"orders","messages":null}]}`,
		"a null sets":                    `{"version":1,"sets":null}`,
		"a lone surrogate":               message(`"key":"a","value":"\ud800","valueType":"text","headers":[]`),
		"a NUL in a plain value":         message(`"key":"a","value":"a\u0000b","valueType":"text","headers":[]`),
		"a NUL in a plain key":           message(`"key":"\u0000","value":"v","valueType":"text","headers":[]`),
		"a json value that is not JSON":  message(`"key":"a","value":"{\"id\":","valueType":"json","headers":[]`),
		"base64 that does not decode":    message(`"key":"a","value":"gP8","valueEncoding":"base64","valueType":"text","headers":[]`),
		"a marker on a null key":         message(`"key":null,"keyEncoding":"base64","value":"v","valueType":"text","headers":[]`),
		"a marker on a null header":      message(`"key":"a","value":"v","valueType":"text","headers":[{"name":"h","value":null,"valueEncoding":"base64"}]`),
		"a value over the cap":           message(`"key":"a","value":"` + strings.Repeat("a", maxValueBytes+1) + `","valueType":"text","headers":[]`),
		"a key over the cap":             message(`"key":"` + strings.Repeat("a", maxKeyBytes+1) + `","value":"v","valueType":"text","headers":[]`),
		"a header name over the cap":     message(`"key":"a","value":"v","valueType":"text","headers":[{"name":"` + strings.Repeat("h", maxHeaderNameBytes+1) + `","value":"v"}]`),
		"a header value over the cap":    message(`"key":"a","value":"v","valueType":"text","headers":[{"name":"h","value":"` + strings.Repeat("v", maxHeaderValueBytes+1) + `"}]`),
		"set names differing only there": `{"version":1,"sets":[{"name":"a","messages":[]},{"name":"b","messages":[]},{"name":"a","messages":[]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseMessagesFile([]byte(body))
			if err == nil {
				t.Fatal("the file was read")
			}
			if kind, _ := faultOf(t, err); kind != MessagesErrorKindUnreadable {
				t.Errorf("the file is %s, want unreadable", kind)
			}
		})
	}
	// Set names are compared exactly, letter case included.
	if _, err := parseMessagesFile([]byte(`{"version":1,"sets":[{"name":"a","messages":[]},{"name":"A","messages":[]}]}`)); err != nil {
		t.Errorf("two names differing in case are refused: %v", err)
	}
}

func TestMessagesSetPutReplacesInPlaceAndCreatesAtTheEnd(t *testing.T) {
	t.Parallel()
	file := fileOf("a", "b", "c")
	replacement := StoredMessageSet{Name: "b", Messages: []StoredMessage{textMessage("new", "x"), textMessage("new2", "y")}}
	replaced, err := putMessageSet(file, replacement)
	if err != nil {
		t.Fatal(err)
	}
	if got := setNames(replaced); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("a replace moved the set: %v", got)
	}
	if len(replaced.Sets[1].Messages) != 2 || *replaced.Sets[1].Messages[0].Key != "new" {
		t.Errorf("the set was not replaced: %+v", replaced.Sets[1])
	}
	if len(file.Sets[1].Messages) != 1 {
		t.Error("put changed the file it was handed")
	}
	created, err := putMessageSet(file, StoredMessageSet{Name: "d", Messages: []StoredMessage{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := setNames(created); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Errorf("a create is not at the end: %v", got)
	}
	// A name in another case is another set.
	cased, err := putMessageSet(file, StoredMessageSet{Name: "B", Messages: []StoredMessage{}})
	if err != nil {
		t.Fatal(err)
	}
	if got := setNames(cased); !slices.Equal(got, []string{"a", "b", "c", "B"}) {
		t.Errorf("a name in another case replaced a set: %v", got)
	}
	// A set whose messages break a rule is refused with that rule.
	_, err = putMessageSet(file, StoredMessageSet{Name: "e", Messages: []StoredMessage{{Value: "{", ValueType: StoredValueTypeJson, Headers: []StoredHeader{}}}})
	if kind, rule := faultOf(t, err); kind != MessagesErrorKindInvalid || rule != ruleJSONValue {
		t.Errorf("a set with a broken json value is %s %s", kind, rule)
	}
	// So is an invalid name.
	_, err = putMessageSet(file, StoredMessageSet{Name: "../x", Messages: []StoredMessage{}})
	if kind, _ := faultOf(t, err); kind != MessagesErrorKindInvalid {
		t.Errorf("a set with a traversal name is %s", kind)
	}
}

func TestMessagesSetDeleteLeavesTheOthersInOrder(t *testing.T) {
	t.Parallel()
	file := fileOf("a", "b", "c")
	left, found := deleteMessageSet(file, "b")
	if !found || !slices.Equal(setNames(left), []string{"a", "c"}) {
		t.Errorf("delete answered %v %v", setNames(left), found)
	}
	if len(file.Sets) != 3 {
		t.Error("delete changed the file it was handed")
	}
	if _, found := deleteMessageSet(file, "B"); found {
		t.Error("a delete found a name in another case")
	}
	if _, found := deleteMessageSet(file, "gone"); found {
		t.Error("a delete of a missing set found it")
	}
	last, found := deleteMessageSet(fileOf("only"), "only")
	if !found || last.Sets == nil || len(last.Sets) != 0 {
		t.Fatalf("deleting the last set answered %+v %v", last, found)
	}
	rendered, err := renderMessagesFile(last)
	if err != nil {
		t.Fatal(err)
	}
	if string(rendered) != "{\n  \"version\": 1,\n  \"sets\": []\n}\n" {
		t.Errorf("an emptied file renders as %q", rendered)
	}
}

func TestMessagesSetRenderingIsDeterministicAndKeepsTheOrder(t *testing.T) {
	t.Parallel()
	file := fileOf("z", "a", "m")
	file.Sets[0].Messages[0].Headers = []StoredHeader{{Name: "h", Value: nil}, {Name: "h", Value: new(string)}}
	file.Sets[1].Messages[0].Value = `{"html":"<b>&</b>"}`
	file.Sets[1].Messages[0].ValueType = StoredValueTypeJson
	first, err := renderMessagesFile(file)
	if err != nil {
		t.Fatal(err)
	}
	second, err := renderMessagesFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("two renderings differ:\n%s\n%s", first, second)
	}
	if !bytes.HasSuffix(first, []byte("}\n")) || !bytes.HasPrefix(first, []byte("{\n  \"version\": 1,\n  \"sets\": [\n")) {
		t.Errorf("the rendering is not the two-space form with a trailing newline:\n%s", first)
	}
	again, err := parseMessagesFile(first)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(setNames(again), []string{"z", "a", "m"}) || !sameMessagesFile(t, again, file) {
		t.Errorf("the rendering reads back as %+v", again)
	}
	summaries := summariesOf(again)
	if len(summaries) != 3 || summaries[0].Name != "z" || summaries[0].Count != 1 {
		t.Errorf("the summaries are %+v", summaries)
	}
	if empty := summariesOf(MessagesFile{Version: 1}); empty == nil || len(empty) != 0 {
		t.Errorf("no sets summarise as %#v, want an empty list", empty)
	}
}

// The caps: at each one a set is saved, one over it is invalid naming the
// cap, and nothing of the content is in the sentence.
func TestMessagesSetCapsAtTheCapAndOneOver(t *testing.T) {
	t.Parallel()
	encoded := func(n int) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x80}, n)) }
	base64Value := func(n int) StoredMessage {
		m := textMessage("k", encoded(n))
		m.ValueEncoding = new(StoredEncodingBase64)
		return m
	}
	base64Key := func(n int) StoredMessage {
		m := textMessage(encoded(n), "v")
		m.KeyEncoding = new(StoredEncodingBase64)
		return m
	}
	headers := func(n int) StoredMessage {
		m := textMessage("k", "v")
		for i := range n {
			m.Headers = append(m.Headers, StoredHeader{Name: "h" + strings.Repeat("x", i%3), Value: new(string)})
		}
		return m
	}
	header := func(name, value string) StoredMessage {
		m := textMessage("k", "v")
		m.Headers = []StoredHeader{{Name: name, Value: &value}}
		return m
	}
	base64Header := func(n int) StoredMessage {
		m := header("h", encoded(n))
		m.Headers[0].ValueEncoding = new(StoredEncodingBase64)
		return m
	}
	many := func(n int) []StoredMessage {
		out := make([]StoredMessage, n)
		for i := range out {
			out[i] = textMessage("k", "v")
		}
		return out
	}
	for name, test := range map[string]struct {
		atTheCap, overIt []StoredMessage
		rule             messagesRule
	}{
		"messages":              {many(maxSetMessages), many(maxSetMessages + 1), ruleMessageCount},
		"headers":               {[]StoredMessage{headers(maxMessageHeaders)}, []StoredMessage{headers(maxMessageHeaders + 1)}, ruleHeaderCount},
		"a text value":          {[]StoredMessage{textMessage("k", strings.Repeat("a", maxValueBytes))}, []StoredMessage{textMessage("k", strings.Repeat("a", maxValueBytes+1))}, ruleValueBytes},
		"a text value in UTF-8": {[]StoredMessage{textMessage("k", strings.Repeat("é", maxValueBytes/2))}, []StoredMessage{textMessage("k", strings.Repeat("é", maxValueBytes/2)+"a")}, ruleValueBytes},
		"a base64 value":        {[]StoredMessage{base64Value(maxValueBytes)}, []StoredMessage{base64Value(maxValueBytes + 1)}, ruleValueBytes},
		"a text key":            {[]StoredMessage{textMessage(strings.Repeat("k", maxKeyBytes), "v")}, []StoredMessage{textMessage(strings.Repeat("k", maxKeyBytes+1), "v")}, ruleKeyBytes},
		"a base64 key":          {[]StoredMessage{base64Key(maxKeyBytes)}, []StoredMessage{base64Key(maxKeyBytes + 1)}, ruleKeyBytes},
		"a header name":         {[]StoredMessage{header(strings.Repeat("n", maxHeaderNameBytes), "v")}, []StoredMessage{header(strings.Repeat("n", maxHeaderNameBytes+1), "v")}, ruleHeaderNameBytes},
		"a header value":        {[]StoredMessage{header("h", strings.Repeat("v", maxHeaderValueBytes))}, []StoredMessage{header("h", strings.Repeat("v", maxHeaderValueBytes+1))}, ruleHeaderValueBytes},
		"a base64 header value": {[]StoredMessage{base64Header(maxHeaderValueBytes)}, []StoredMessage{base64Header(maxHeaderValueBytes + 1)}, ruleHeaderValueBytes},
	} {
		t.Run(name, func(t *testing.T) {
			if err := validateStoredMessages(test.atTheCap); err != nil {
				t.Errorf("at the cap: %v", err)
			}
			err := validateStoredMessages(test.overIt)
			if err == nil {
				t.Fatal("one over the cap was accepted")
			}
			kind, rule := faultOf(t, err)
			if kind != MessagesErrorKindInvalid || rule != test.rule {
				t.Errorf("one over the cap is %s %s, want invalid %s", kind, rule, test.rule)
			}
			if sentence := messagesInvalidSentence(rule); sentence == messagesRequestSentence || strings.Contains(sentence, "kk") {
				t.Errorf("the %s cap has no sentence of its own: %q", rule, sentence)
			}
		})
	}
	// Fifty sets, and a create of the fifty-first.
	names := make([]string, maxMessageSets)
	for i := range names {
		names[i] = "s" + strings.Repeat("x", i)
	}
	full := fileOf(names[:maxMessageSets-1]...)
	full, err := putMessageSet(full, StoredMessageSet{Name: "fiftieth", Messages: []StoredMessage{}})
	if err != nil {
		t.Fatalf("the fiftieth set was refused: %v", err)
	}
	if _, err := putMessageSet(full, StoredMessageSet{Name: "fiftieth", Messages: many(2)}); err != nil {
		t.Errorf("a replace in a full file was refused: %v", err)
	}
	_, err = putMessageSet(full, StoredMessageSet{Name: "one-more", Messages: []StoredMessage{}})
	if kind, rule := faultOf(t, err); kind != MessagesErrorKindInvalid || rule != ruleSetCount {
		t.Errorf("the fifty-first set is %s %s", kind, rule)
	}
}

// The name rules are the schema's messageName, and only those.
func TestMessagesSetTheNameTable(t *testing.T) {
	t.Parallel()
	for name, valid := range map[string]bool{
		"":                                  false,
		".":                                 false,
		"..":                                false,
		"a/b":                               false,
		"../x":                              false,
		"/abs":                              false,
		".a":                                false,
		"a.":                                false,
		"_a":                                false,
		"-a":                                false,
		"a b":                               false,
		" a":                                false,
		"café":                              false,
		"a\x00":                             false,
		"a\n":                               false,
		`a\b`:                               false,
		strings.Repeat("a", 65):             false,
		"a":                                 true,
		"7":                                 true,
		"a.b":                               true,
		"a_":                                true,
		"a-":                                true,
		"A.b-c_d":                           true,
		"orders.v1":                         true,
		strings.Repeat("a", 64):             true,
		"a" + strings.Repeat(".", 62) + "b": true,
	} {
		if got := validMessageName(name); got != valid {
			t.Errorf("validMessageName(%q) = %v, want %v", name, got, valid)
		}
	}
}

func TestMessagesSetValueRules(t *testing.T) {
	t.Parallel()
	b64 := new(StoredEncodingBase64)
	key := func(k string) StoredMessageKey { return &k }
	hv := func(v string) StoredHeaderValue { return &v }
	for name, test := range map[string]struct {
		message StoredMessage
		rule    messagesRule // "" when the message is saved
	}{
		"a json value":                  {StoredMessage{Key: key("k"), Value: `{"id":1}`, ValueType: StoredValueTypeJson, Headers: []StoredHeader{}}, ""},
		"a json scalar":                 {StoredMessage{Key: key("k"), Value: `42`, ValueType: StoredValueTypeJson, Headers: []StoredHeader{}}, ""},
		"an empty json payload":         {StoredMessage{Key: key("k"), Value: "", ValueType: StoredValueTypeJson, Headers: []StoredHeader{}}, ""},
		"a json value that is not":      {StoredMessage{Key: key("k"), Value: `{"id":`, ValueType: StoredValueTypeJson, Headers: []StoredHeader{}}, ruleJSONValue},
		"two json documents":            {StoredMessage{Key: key("k"), Value: `1 2`, ValueType: StoredValueTypeJson, Headers: []StoredHeader{}}, ruleJSONValue},
		"text that looks like JSON":     {StoredMessage{Key: key("k"), Value: `{"id":1}`, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ""},
		"text that is broken JSON":      {StoredMessage{Key: key("k"), Value: `{"id":`, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ""},
		"an empty text payload":         {StoredMessage{Key: key("k"), Value: "", ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ""},
		"base64 text":                   {StoredMessage{Key: key("k"), Value: "gP8=", ValueEncoding: b64, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ""},
		"an empty base64 payload":       {StoredMessage{Key: key("k"), Value: "", ValueEncoding: b64, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ""},
		"unpadded base64":               {StoredMessage{Key: key("k"), Value: "gP8", ValueEncoding: b64, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ruleBase64},
		"url-alphabet base64":           {StoredMessage{Key: key("k"), Value: "gP-_", ValueEncoding: b64, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ruleBase64},
		"base64 with a newline":         {StoredMessage{Key: key("k"), Value: "gP8=\n", ValueEncoding: b64, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ruleBase64},
		"base64 with stray bits":        {StoredMessage{Key: key("k"), Value: "gP9=", ValueEncoding: b64, ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ruleBase64},
		"base64 json":                   {StoredMessage{Key: key("k"), Value: "e30=", ValueEncoding: b64, ValueType: StoredValueTypeJson, Headers: []StoredHeader{}}, ruleEncodingPairing},
		"a base64 key":                  {StoredMessage{Key: key("gP8="), KeyEncoding: b64, Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ""},
		"a bad base64 key":              {StoredMessage{Key: key("gP8"), KeyEncoding: b64, Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ruleBase64},
		"a marker on a null key":        {StoredMessage{Key: nil, KeyEncoding: b64, Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, ruleEncodingPairing},
		"a NUL in a plain value":        {StoredMessage{Key: key("k"), Value: "a\x00", ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, rulePlainText},
		"a NUL in a plain key":          {StoredMessage{Key: key("\x00"), Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{}}, rulePlainText},
		"a NUL in a plain header":       {StoredMessage{Key: key("k"), Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{{Name: "h", Value: hv("\x00")}}}, rulePlainText},
		"a bad base64 header":           {StoredMessage{Key: key("k"), Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{{Name: "h", Value: hv("!"), ValueEncoding: b64}}}, ruleBase64},
		"a marker on a null header":     {StoredMessage{Key: key("k"), Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{{Name: "h", Value: nil, ValueEncoding: b64}}}, ruleEncodingPairing},
		"an empty header name":          {StoredMessage{Key: key("k"), Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{{Name: "", Value: hv("v")}}}, ruleRequest},
		"a value type the schema lacks": {StoredMessage{Key: key("k"), Value: "v", ValueType: "binary", Headers: []StoredHeader{}}, ruleRequest},
		"a nil header list":             {StoredMessage{Key: key("k"), Value: "v", ValueType: StoredValueTypeText}, ruleRequest},
	} {
		t.Run(name, func(t *testing.T) {
			err := validateStoredMessages([]StoredMessage{test.message})
			if test.rule == "" {
				if err != nil {
					t.Errorf("refused: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("accepted")
			}
			if kind, rule := faultOf(t, err); kind != MessagesErrorKindInvalid || rule != test.rule {
				t.Errorf("refused as %s %s, want invalid %s", kind, rule, test.rule)
			}
		})
	}
}

// A null and an empty key, a null and an empty header value, and repeated
// header names in order come back from a put, a rendering and a read exactly.
func TestMessagesSetNullAndEmptyStayDistinct(t *testing.T) {
	t.Parallel()
	empty, one, two := "", "1", "2"
	set := StoredMessageSet{Name: "orders", Messages: []StoredMessage{
		{Key: nil, Value: "", ValueType: StoredValueTypeText, Headers: []StoredHeader{}},
		{Key: &empty, Value: "v", ValueType: StoredValueTypeText, Headers: []StoredHeader{
			{Name: "h", Value: nil}, {Name: "h", Value: &empty}, {Name: "g", Value: &one}, {Name: "h", Value: &two},
		}},
	}}
	file, err := putMessageSet(fileOf(), set)
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := renderMessagesFile(file)
	if err != nil {
		t.Fatal(err)
	}
	again, err := parseMessagesFile(rendered)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"key:null", "key:empty", "header:null", "header:empty", "header:value", "header:value"}
	if got := storedNullStates(&again); !slices.Equal(got, want) {
		t.Errorf("the states read back as %v, want %v\n%s", got, want, rendered)
	}
	var headerNames []string
	for _, header := range again.Sets[0].Messages[1].Headers {
		headerNames = append(headerNames, header.Name)
	}
	if !slices.Equal(headerNames, []string{"h", "h", "g", "h"}) {
		t.Errorf("the headers read back as %v", headerNames)
	}
	if again.Sets[0].Messages[0].Value != "" || again.Sets[0].Messages[0].ValueEncoding != nil {
		t.Errorf("an empty payload read back as %+v", again.Sets[0].Messages[0])
	}
	for _, spelled := range []string{`"key": null`, `"key": ""`, `"value": null`, `"value": ""`} {
		if !strings.Contains(string(rendered), spelled) {
			t.Errorf("the file does not spell %s:\n%s", spelled, rendered)
		}
	}
}

// The messages of a PUT body are read through the generated structs and
// compared with the JSON sent: a member the schema does not have, a null
// where the struct would leave something out, or a key twice is the plain
// invalid; a count over its cap names the cap.
func TestMessagesSetDecodesTheRequestMessagesStrictly(t *testing.T) {
	t.Parallel()
	good := `{"key":"k","value":"v","valueType":"text","headers":[{"name":"h","value":"v"}]}`
	decoded, err := decodeStoredMessages([]byte("[" + good + "]"))
	if err != nil || len(decoded) != 1 || decoded[0].Headers[0].Name != "h" {
		t.Fatalf("a good message decodes as %+v, %v", decoded, err)
	}
	if decoded, err := decodeStoredMessages([]byte(`[]`)); err != nil || decoded == nil || len(decoded) != 0 {
		t.Errorf("no messages decode as %#v, %v", decoded, err)
	}
	headers := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = `{"name":"h","value":"v"}`
		}
		return `[{"key":"k","value":"v","valueType":"text","headers":[` + strings.Join(parts, ",") + `]}]`
	}
	for name, test := range map[string]struct {
		raw  string
		rule messagesRule
	}{
		"a timestamp in a message":      {`[{"key":"k","value":"v","valueType":"text","headers":[],"timestamp":"2026-12-21T00:00:00Z"}]`, ruleRequest},
		"a timestamp in a header":       {`[{"key":"k","value":"v","valueType":"text","headers":[{"name":"h","value":"v","timestamp":1}]}]`, ruleRequest},
		"a key twice":                   {`[{"key":"k","key":"j","value":"v","valueType":"text","headers":[]}]`, ruleRequest},
		"a key in another case":         {`[{"Key":"k","value":"v","valueType":"text","headers":[]}]`, ruleRequest},
		"a null value":                  {`[{"key":"k","value":null,"valueType":"text","headers":[]}]`, ruleRequest},
		"a null valueEncoding":          {`[{"key":"k","value":"v","valueEncoding":null,"valueType":"text","headers":[]}]`, ruleRequest},
		"no valueType":                  {`[{"key":"k","value":"v","headers":[]}]`, ruleRequest},
		"no headers":                    {`[{"key":"k","value":"v","valueType":"text"}]`, ruleRequest},
		"a value type the schema lacks": {`[{"key":"k","value":"v","valueType":"xml","headers":[]}]`, ruleRequest},
		"an encoding the schema lacks":  {`[{"key":"k","value":"v","valueEncoding":"hex","valueType":"text","headers":[]}]`, ruleRequest},
		"a number for a key":            {`[{"key":1,"value":"v","valueType":"text","headers":[]}]`, ruleRequest},
		"an object":                     {good, ruleRequest},
		"null":                          {`null`, ruleRequest},
		"a message that is null":        {`[null]`, ruleRequest},
		"101 messages":                  {"[" + strings.TrimSuffix(strings.Repeat(good+",", maxSetMessages+1), ",") + "]", ruleMessageCount},
		"65 headers":                    {headers(maxMessageHeaders + 1), ruleHeaderCount},
		"a json value that is not":      {`[{"key":"k","value":"{","valueType":"json","headers":[]}]`, ruleJSONValue},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := decodeStoredMessages([]byte(test.raw))
			if err == nil {
				t.Fatal("accepted")
			}
			if kind, rule := faultOf(t, err); kind != MessagesErrorKindInvalid || rule != test.rule {
				t.Errorf("refused as %s %s, want invalid %s", kind, rule, test.rule)
			}
		})
	}
	if _, err := decodeStoredMessages([]byte(headers(maxMessageHeaders))); err != nil {
		t.Errorf("64 headers were refused: %v", err)
	}
}

// Every rule an invalid answer can name has its own fixed sentence, and the
// plain one is the table's.
func TestMessagesSetEveryRuleHasASentence(t *testing.T) {
	t.Parallel()
	if messagesInvalidSentence(ruleRequest) != messagesRequestSentence {
		t.Error("the plain invalid sentence is not the table's")
	}
	seen := map[string]messagesRule{}
	for _, rule := range []messagesRule{ruleSetCount, ruleMessageCount, ruleHeaderCount, ruleValueBytes, ruleKeyBytes,
		ruleHeaderNameBytes, ruleHeaderValueBytes, ruleJSONValue, ruleBase64, ruleEncodingPairing, rulePlainText} {
		sentence := messagesInvalidSentence(rule)
		if sentence == "" || sentence == messagesRequestSentence {
			t.Errorf("%s has no sentence of its own", rule)
		}
		if other, taken := seen[sentence]; taken {
			t.Errorf("%s and %s share a sentence", rule, other)
		}
		seen[sentence] = rule
	}
}
