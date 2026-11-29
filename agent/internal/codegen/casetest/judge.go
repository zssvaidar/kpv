package casetest

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

// DriverRecord is one record in the driver protocol (CLAUDE.md): bytes as
// standard padded base64, nil for no key, no value or no header value.
type DriverRecord struct {
	Topic          string         `json:"topic,omitempty"`
	Partition      int32          `json:"partition"`
	Offset         int64          `json:"offset"`
	Timestamp      int64          `json:"timestamp"`
	Key            *string        `json:"key"`
	Value          *string        `json:"value"`
	Headers        []DriverHeader `json:"headers"`
	ProduceRefused bool           `json:"produceRefused,omitempty"`
}

// DriverHeader is one header in the driver protocol.
type DriverHeader struct {
	Name  string  `json:"name"`
	Value *string `json:"value"`
}

// DriverInput is what the driver reads: the records its fake consumer
// delivers, in order.
type DriverInput struct {
	Records []DriverRecord `json:"records"`
}

// DriverReport is what the driver writes when the run ends: every record its
// fake producer acknowledged, in produce order, and the offset committed for
// each partition.
type DriverReport struct {
	Produced []DriverRecord `json:"produced"`
	Commits  []Commit       `json:"commits"`
}

// Result is what a runtime reports for one case: the driver's report (the
// DriverReport JSON; empty when the run wrote none), the process's exit code
// and its stdout.
type Result struct {
	Report   []byte
	ExitCode int
	Stdout   []byte
}

// DriverInput is the case's input in the driver protocol, as JSON.
func (c Case) DriverInput() ([]byte, error) {
	input := DriverInput{Records: []DriverRecord{}}
	for _, record := range c.Input {
		key, err := encode(record.Key)
		if err != nil {
			return nil, err
		}
		value, err := encode(record.Value)
		if err != nil {
			return nil, err
		}
		headers, err := encodeHeaders(record.Headers)
		if err != nil {
			return nil, err
		}
		input.Records = append(input.Records, DriverRecord{
			Partition: record.Partition, Offset: record.Offset, Timestamp: record.Timestamp,
			Key: key, Value: value, Headers: headers, ProduceRefused: record.ProduceRefused,
		})
	}
	return json.Marshal(input)
}

func encode(b *Bytes) (*string, error) {
	if b == nil {
		return nil, nil
	}
	raw, err := b.Raw()
	if err != nil {
		return nil, err
	}
	encoded := base64.StdEncoding.EncodeToString(raw)
	return &encoded, nil
}

func encodeHeaders(headers []Header) ([]DriverHeader, error) {
	out := []DriverHeader{}
	for _, h := range headers {
		value, err := encode(h.Value)
		if err != nil {
			return nil, err
		}
		out = append(out, DriverHeader{Name: h.Name, Value: value})
	}
	return out, nil
}

// Judge marks c run and compares result with its expect: the exit code,
// the destination records, the dead letters, the commits and the log lines,
// in that order. The error names the case and the first difference.
func (s *Suite) Judge(c Case, result Result) error {
	s.markRun(c.Name)
	if err := s.compare(c, result); err != nil {
		return fmt.Errorf("case %s: %w", c.Name, err)
	}
	return nil
}

func (s *Suite) compare(c Case, result Result) error {
	if result.ExitCode != c.Expect.ExitCode {
		return fmt.Errorf("exit code %d, want %d", result.ExitCode, c.Expect.ExitCode)
	}
	report := DriverReport{}
	if len(bytes.TrimSpace(result.Report)) > 0 {
		if err := strictDecode(result.Report, &report); err != nil {
			return fmt.Errorf("the driver's report does not decode: %v", err)
		}
	}
	var destination, deadLetters []DriverRecord
	for _, produced := range report.Produced {
		if produced.Topic == c.DestinationTopic {
			destination = append(destination, produced)
		} else {
			deadLetters = append(deadLetters, produced)
		}
	}
	if err := compareRecords("destination record", destination, c.Expect.Destination, false); err != nil {
		return err
	}
	if err := compareRecords("dead letter", deadLetters, c.Expect.DeadLetters, true); err != nil {
		return err
	}
	if err := compareCommits(report.Commits, c.Expect.Commits); err != nil {
		return err
	}
	return compareLogs(result.Stdout, c.Expect.Logs, s.Language)
}

func compareRecords(what string, got []DriverRecord, want []Record, withTopic bool) error {
	for i := 0; i < len(got) || i < len(want); i++ {
		switch {
		case i >= len(want):
			return fmt.Errorf("%s %d is extra: %s", what, i, describe(got[i]))
		case i >= len(got):
			return fmt.Errorf("%s %d is missing", what, i)
		}
		g, w := got[i], want[i]
		if withTopic && g.Topic != w.Topic {
			return fmt.Errorf("%s %d topic %q, want %q", what, i, g.Topic, w.Topic)
		}
		if err := compareBytes("key", g.Key, w.Key); err != nil {
			return fmt.Errorf("%s %d %w", what, i, err)
		}
		if err := compareBytes("value", g.Value, w.Value); err != nil {
			return fmt.Errorf("%s %d %w", what, i, err)
		}
		if len(g.Headers) != len(w.Headers) {
			return fmt.Errorf("%s %d has %d headers, want %d", what, i, len(g.Headers), len(w.Headers))
		}
		for j := range g.Headers {
			if g.Headers[j].Name != w.Headers[j].Name {
				return fmt.Errorf("%s %d header %d name %q, want %q", what, i, j, g.Headers[j].Name, w.Headers[j].Name)
			}
			if err := compareBytes(fmt.Sprintf("header %d value", j), g.Headers[j].Value, w.Headers[j].Value); err != nil {
				return fmt.Errorf("%s %d %w", what, i, err)
			}
		}
		if g.Timestamp != w.Timestamp {
			return fmt.Errorf("%s %d timestamp %d, want %d", what, i, g.Timestamp, w.Timestamp)
		}
	}
	return nil
}

func describe(r DriverRecord) string {
	raw, _ := json.Marshal(r)
	return string(raw)
}

// compareBytes is #89's rule: json by value with numbers as doubles, text
// and base64 as bytes, nil as absent.
func compareBytes(what string, got *string, want *Bytes) error {
	if want == nil || got == nil {
		if (want == nil) != (got == nil) {
			return fmt.Errorf("%s present is %v, want %v", what, got != nil, want != nil)
		}
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(*got)
	if err != nil {
		return fmt.Errorf("%s is not base64 in the report: %v", what, err)
	}
	if want.JSON != nil {
		gotValue, err := decodeJSON(raw)
		if err != nil {
			return fmt.Errorf("%s %q is not JSON: %v", what, raw, err)
		}
		wantValue, err := decodeJSON(want.JSON)
		if err != nil {
			return fmt.Errorf("%s: the case's json does not decode: %v", what, err)
		}
		if !reflect.DeepEqual(gotValue, wantValue) {
			return fmt.Errorf("%s %s, want %s by value", what, raw, want.JSON)
		}
		return nil
	}
	wantRaw, err := want.Raw()
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, wantRaw) {
		return fmt.Errorf("%s %q, want %q", what, raw, wantRaw)
	}
	return nil
}

// decodeJSON decodes one JSON value, every number a float64, and refuses
// anything after it.
func decodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, fmt.Errorf("more than one value")
	}
	var rest any
	if err := decoder.Decode(&rest); err == nil {
		return nil, fmt.Errorf("more than one value")
	}
	return value, nil
}

func compareCommits(got, want []Commit) error {
	got = append([]Commit(nil), got...)
	want = append([]Commit(nil), want...)
	sort.Slice(got, func(i, j int) bool { return got[i].Partition < got[j].Partition })
	sort.Slice(want, func(i, j int) bool { return want[i].Partition < want[j].Partition })
	if len(got) == 0 && len(want) == 0 {
		return nil
	}
	if !reflect.DeepEqual(got, want) {
		return fmt.Errorf("commits %v, want %v", got, want)
	}
	return nil
}

var logTime = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// compareLogs compares stdout line by line with the expected lines: each
// line one JSON object with a time in RFC 3339 UTC milliseconds, compared
// without it; the expected startup line gets language added.
func compareLogs(stdout []byte, want []map[string]any, language string) error {
	text := strings.TrimSuffix(string(stdout), "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	for i := 0; i < len(lines) || i < len(want); i++ {
		if i >= len(lines) {
			return fmt.Errorf("log line %d is missing, want %v", i, want[i])
		}
		var got map[string]any
		if err := json.Unmarshal([]byte(lines[i]), &got); err != nil || got == nil {
			return fmt.Errorf("log line %d is not one JSON object: %q", i, lines[i])
		}
		stamp, _ := got["time"].(string)
		if !logTime.MatchString(stamp) {
			return fmt.Errorf("log line %d has time %v, want RFC 3339 UTC with milliseconds", i, got["time"])
		}
		delete(got, "time")
		if i >= len(want) {
			return fmt.Errorf("log line %d is extra: %s", i, lines[i])
		}
		expected := map[string]any{}
		for k, v := range want[i] {
			expected[k] = v
		}
		if expected["event"] == "startup" {
			expected["language"] = language
		}
		if !reflect.DeepEqual(got, expected) {
			return fmt.Errorf("log line %d is %s, want %s", i, mustJSON(got), mustJSON(expected))
		}
	}
	return nil
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// JudgeRefusal marks r run and checks generating it failed with an error
// naming its step id. That nothing was written is the caller's to check.
func (s *Suite) JudgeRefusal(r Refusal, generateErr error) error {
	s.markRun(r.Name)
	if generateErr == nil {
		return fmt.Errorf("refusal %s: generation succeeded, want an error naming step %s", r.Name, r.StepID)
	}
	if !strings.Contains(generateErr.Error(), r.StepID) {
		return fmt.Errorf("refusal %s: the error %q does not name step %s", r.Name, generateErr, r.StepID)
	}
	return nil
}

// JudgeEvaluation marks e run and compares outcome, the JSON object
// {"value": v} or {"error": kind} the runtime reports, with its expect: a
// value by value with numbers as doubles, an error kind exactly.
func (s *Suite) JudgeEvaluation(e Evaluation, outcome []byte) error {
	s.markRun("evaluate/" + e.Name)
	var got map[string]json.RawMessage
	if err := json.Unmarshal(outcome, &got); err != nil {
		return fmt.Errorf("evaluate case %s: the outcome %q is not a JSON object", e.Name, outcome)
	}
	if want, ok := e.Expect["error"]; ok {
		if !bytes.Equal(bytes.TrimSpace(got["error"]), bytes.TrimSpace(want)) {
			return fmt.Errorf("evaluate case %s (%s): got %s, want error %s", e.Name, e.Expression, outcome, want)
		}
		return nil
	}
	gotValue, present := got["value"]
	if !present || got["error"] != nil {
		return fmt.Errorf("evaluate case %s (%s): got %s, want value %s", e.Name, e.Expression, outcome, e.Expect["value"])
	}
	g, err := decodeJSON(gotValue)
	if err != nil {
		return fmt.Errorf("evaluate case %s: the value %s does not decode: %v", e.Name, gotValue, err)
	}
	w, err := decodeJSON(e.Expect["value"])
	if err != nil {
		return fmt.Errorf("evaluate case %s: the expected value does not decode: %v", e.Name, err)
	}
	if !reflect.DeepEqual(g, w) {
		return fmt.Errorf("evaluate case %s (%s): value %s, want %s", e.Name, e.Expression, gotValue, e.Expect["value"])
	}
	return nil
}
