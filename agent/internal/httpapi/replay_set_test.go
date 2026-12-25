// Replaying a saved message set by its name (#28): POST
// /api/pipelines/replay with setName, through a real server, a real catalog
// and the real replay service, over sets saved with the real PUT
// /api/pipelines/messages/set except where the file must be broken.

package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/replay"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// replayTextYAML is a pipeline of no steps whose source carries text, so a
// message's output is its payload as the source reads it.
const replayTextYAML = `id: lines
language: python
source:
  id: source
  type: kafkaSource
  topic: lines.in
  messageFormat: text
destination:
  id: destination
  type: kafkaDestination
  topic: lines.out
runtimeConfiguration:
  networkMode: docker
`

// saveSet creates the directory's messages file holding one set, through
// the route the editor saves with.
func (tree *replayTree) saveSet(t *testing.T, directory, name string, messages []any) {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{
		"root": tree.root, "directory": directory, "name": name, "messages": messages, "expectedAbsent": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	request := tree.server.allowed("/api/pipelines/messages/set")
	request.method = http.MethodPut
	request.body = string(encoded)
	request.headers = http.Header{"Content-Type": []string{"application/json"}}
	messagesWrittenFrom(t, tree.server.do(t, request))
}

// setBody is a replay request naming a saved set of the directory.
func (tree *replayTree) setBody(directory, name string) map[string]any {
	return map[string]any{"root": tree.root, "directory": directory, "setName": name}
}

// inlineOf spells saved messages as the same messages sent inline: without
// valueType, and with the timestamp, partition and offset inline ones need.
func inlineOf(saved []any) []any {
	inline := make([]any, 0, len(saved))
	for index, stored := range saved {
		message := maps.Clone(stored.(map[string]any))
		delete(message, "valueType")
		message["timestamp"], message["partition"], message["offset"] = "2026-12-17T09:00:00.000Z", 3, index+1
		inline = append(inline, message)
	}
	return inline
}

// replayRefusedAs checks an answer is kind's status and fixed sentence.
func replayRefusedAs(t *testing.T, answer response, kind ReplayErrorKind) {
	t.Helper()
	if answer.Status != replayFailures[kind].status {
		t.Fatalf("answered %d, want %s: %s", answer.Status, kind, answer.Body)
	}
	var failure ReplayError
	if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Error != kind || failure.Message != replayFailures[kind].message {
		t.Errorf("want a %s error with its fixed message, got %+v", kind, failure)
	}
}

// recordingExecutor keeps every message it is handed. A key and the headers
// show in no result, so this is where a test sees what the service got.
type recordingExecutor struct {
	mu   sync.Mutex
	seen []replay.Message
}

func (e *recordingExecutor) Execute(_ context.Context, invocation replay.Invocation) (replay.Answer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen = append(e.seen, invocation.Message)
	return unchangedAnswer(invocation), nil
}

// take answers the messages handed over since the last take.
func (e *recordingExecutor) take() []replay.Message {
	e.mu.Lock()
	defer e.mu.Unlock()
	seen := e.seen
	e.seen = nil
	return seen
}

func TestReplayRunsASavedSetAsItsMessagesInline(t *testing.T) {
	t.Parallel()
	executor := &recordingExecutor{}
	tree := newReplayTree(t, replay.Options{Executor: executor})
	// The chain runs the payloads through every built-in step; the text
	// pipeline hands each message whole to the executor first.
	tree.writePipeline(t, "orders", replayChainYAML)
	tree.writePipeline(t, "lines", strings.Replace(customCodeFirstYAML("python", "py"),
		"  topic: orders.in\n", "  topic: orders.in\n  messageFormat: text\n", 1))

	const paid = `{"status":"paid","price":2,"quantity":3,"name":"ada"}`
	saved := []any{
		map[string]any{"key": nil, "value": paid, "valueType": "json", "headers": []any{
			map[string]any{"name": "trace", "value": "first"},
			map[string]any{"name": "trace", "value": "/wA=", "valueEncoding": "base64"},
			map[string]any{"name": "gone", "value": nil},
			map[string]any{"name": "trace", "value": ""},
		}},
		map[string]any{"key": "", "value": `{ "status": "paid", "price": 1, "quantity": 1, "name": "bo" }`,
			"valueType": "text", "headers": []any{}},
		map[string]any{"key": "/wA=", "keyEncoding": "base64", "value": base64.StdEncoding.EncodeToString([]byte(paid)),
			"valueEncoding": "base64", "valueType": "text", "headers": []any{}},
		map[string]any{"key": "k", "value": "", "valueType": "text", "headers": []any{}},
	}
	for _, directory := range []string{"orders", "lines"} {
		tree.saveSet(t, directory, "mixed", saved)
		inline := tree.replayOf(t, map[string]any{"root": tree.root, "directory": directory, "messages": inlineOf(saved)})
		inlineSeen := executor.take()
		fromSet := tree.replayOf(t, tree.setBody(directory, "mixed"))
		setSeen := executor.take()

		if len(fromSet.Messages) != len(saved) || !reflect.DeepEqual(fromSet.Messages, inline.Messages) {
			t.Errorf("%s: the saved set answered %+v, the same messages inline %+v", directory, fromSet.Messages, inline.Messages)
		}
		for index, message := range fromSet.Messages[:3] {
			if message.Outcome != ReplayOutcomeOk {
				t.Errorf("%s: message %d is %s, want ok: %v", directory, index, message.Outcome, stageSummaries(message))
			}
		}
		without := []ReplayDivergence{}
		for _, divergence := range inline.Divergences {
			if divergence.Kind != ReplayDivergenceKindTimestamps {
				without = append(without, divergence)
			}
		}
		if len(without) != len(inline.Divergences)-1 {
			t.Errorf("%s: the inline replay lists no timestamps divergence: %v", directory, divergenceKinds(inline))
		}
		// Only the text pipeline has a custom-code step, which was given 0
		// for what a saved message does not have.
		fromSetOnly := fromSet.Divergences
		if directory == "lines" {
			last := len(fromSetOnly) - 1
			if last < 0 || fromSetOnly[last].Kind != ReplayDivergenceKindRecordMetadataMissing {
				t.Fatalf("lines: the saved set's divergences are %v, want recordMetadataMissing last", divergenceKinds(fromSet))
			}
			fromSetOnly = fromSetOnly[:last]
		}
		if !reflect.DeepEqual(fromSetOnly, without) {
			t.Errorf("%s: the saved set's divergences are %v, want the inline ones without timestamps %v",
				directory, divergenceKinds(fromSet), divergenceKinds(inline))
		}

		if directory != "lines" {
			continue
		}
		if len(inlineSeen) != len(saved) {
			t.Fatalf("the executor was handed %d inline messages, want %d", len(inlineSeen), len(saved))
		}
		// A saved message has no timestamp, partition or offset.
		for index := range inlineSeen {
			inlineSeen[index].Timestamp, inlineSeen[index].Partition, inlineSeen[index].Offset = "", 0, 0
		}
		if !reflect.DeepEqual(setSeen, inlineSeen) {
			t.Errorf("the saved set was handed over as %+v, the same messages inline as %+v", setSeen, inlineSeen)
		}
	}
}

func TestReplayDeliversASavedTextThatLooksLikeJSONAsText(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "lines", replayTextYAML)
	const looksLikeJSON = `{"a": 1}`
	tree.saveSet(t, "lines", "typed", []any{
		map[string]any{"key": nil, "value": looksLikeJSON, "valueType": "text", "headers": []any{}},
		map[string]any{"key": nil, "value": looksLikeJSON, "valueType": "json", "headers": []any{}},
	})
	result := tree.replayOf(t, tree.setBody("lines", "typed"))
	if len(result.Messages) != 2 {
		t.Fatalf("got %d message entries, want 2", len(result.Messages))
	}
	for index, message := range result.Messages {
		if got := jsonOf(t, message.Output); got != "text:"+looksLikeJSON {
			t.Errorf("message %d came out as %s, want its text byte for byte", index, got)
		}
	}
}

func TestReplayOfAnEmptySavedSetIsAnEmptyResult(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	tree.saveSet(t, "orders", "none", []any{})
	answer := tree.post(t, tree.setBody("orders", "none"))
	if answer.Status != http.StatusOK || !strings.Contains(answer.Body, `"messages":[]`) || !strings.Contains(answer.Body, `"divergences":[]`) {
		t.Errorf("an empty set answered %d %s, want 200 with both lists empty", answer.Status, answer.Body)
	}
}

func TestReplayRunsASavedSetAtTheMessageCap(t *testing.T) {
	t.Parallel()
	// Held as values, as TestMessagesTheValueCapEqualsTheReplayAndSamplerCaps
	// holds the payload caps.
	saved, replayed := maxSetMessages, replay.MaxMessages
	if saved != replayed {
		t.Errorf("a set holds at most %d messages and a replay takes %d; they are one cap", saved, replayed)
	}
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	values := make([]string, saved)
	for index := range values {
		values[index] = fmt.Sprintf(`{"status":"paid","price":%d,"quantity":1,"name":"x"}`, index)
	}
	tree.saveSet(t, "orders", "full", messagesOf(values...))
	result := tree.replayOf(t, tree.setBody("orders", "full"))
	if len(result.Messages) != saved {
		t.Fatalf("a set at the cap answered %d entries, want %d", len(result.Messages), saved)
	}
	for index, message := range result.Messages {
		if message.Outcome != ReplayOutcomeOk {
			t.Errorf("message %d is %s, want ok", index, message.Outcome)
		}
	}
}

func TestReplayRefusesASavedSetItCannotRead(t *testing.T) {
	t.Parallel()
	const readable = `{"version":1,"sets":[{"name":"orders","messages":[]}]}`
	for _, bad := range []struct {
		name, data string
		link       bool
	}{
		{name: "malformed JSON", data: `{"version":1,`},
		{name: "a wrong version", data: strings.Replace(readable, `"version":1`, `"version":2`, 1)},
		{name: "a file over 1 MiB", data: readable + strings.Repeat(" ", catalog.MaxFileSize)},
		// The link's target would replay if it were followed.
		{name: "a symbolic link", data: readable, link: true},
	} {
		t.Run(bad.name, func(t *testing.T) {
			t.Parallel()
			tree := newReplayTree(t, replay.Options{})
			tree.writePipeline(t, "orders", replayChainYAML)
			file := filepath.Join(tree.root, "orders", catalog.MessagesFileName)
			if bad.link {
				target := filepath.Join(tree.root, "orders", "elsewhere.json")
				writeReplayFile(t, target, bad.data)
				if err := os.Symlink(target, file); err != nil {
					t.Fatal(err)
				}
			} else {
				writeReplayFile(t, file, bad.data)
			}
			before := sourcetest.Snapshot(t, tree.root)
			replayRefusedAs(t, tree.post(t, tree.setBody("orders", "orders")), ReplayErrorKindUnreadable)
			sameMessagesTree(t, tree.root, before)
		})
	}
}

func TestReplayOfAnUnknownSetNameIsNotFound(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	tree.saveSet(t, "orders", "paid", messagesOf(`{"status":"paid"}`))
	for _, name := range []string{"unknown", "Paid"} {
		t.Run(name, func(t *testing.T) {
			replayRefusedAs(t, tree.post(t, tree.setBody("orders", name)), ReplayErrorKindNotFound)
		})
	}
}

// setName is spelled out in replay.schema.json, which cannot refer to
// another schema's definition, so the two rules are held equal here.
func TestReplaySetNameRuleIsTheMessageNameRule(t *testing.T) {
	t.Parallel()
	var request struct {
		Properties struct {
			SetName struct {
				Pattern string `json:"pattern"`
			} `json:"setName"`
		} `json:"properties"`
	}
	var messages struct {
		Defs struct {
			MessageName struct {
				Pattern string `json:"pattern"`
			} `json:"messageName"`
		} `json:"$defs"`
	}
	for file, into := range map[string]any{replaySchemaCopy: &request, messagesSchemaCopy: &messages} {
		raw, err := os.ReadFile(filepath.Clean(file))
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatalf("decode %s: %v", file, err)
		}
	}
	setName, messageName := request.Properties.SetName.Pattern, messages.Defs.MessageName.Pattern
	if setName == "" || setName != messageName {
		t.Errorf("setName's pattern is %q and messageName's %q, want one rule", setName, messageName)
	}
}

func TestReplayOfASavedSetLogsKindsAndNoContent(t *testing.T) {
	t.Parallel()
	tree := newReplayTree(t, replay.Options{})
	tree.writePipeline(t, "orders", replayChainYAML)
	tree.writePipeline(t, "broken", replayChainYAML)
	const secret, secretName = "secretcontent", "secretname"
	tree.saveSet(t, "orders", secretName, []any{
		map[string]any{"key": secret + "key", "value": secret + "value", "valueType": "text",
			"headers": []any{map[string]any{"name": secret + "header", "value": secret + "headervalue"}}},
	})
	writeReplayFile(t, filepath.Join(tree.root, "broken", catalog.MessagesFileName), `{"version":1,"sets":["`+secret+`"`)

	tree.replayOf(t, tree.setBody("orders", secretName))
	both := tree.setBody("orders", secretName)
	both["messages"] = []any{jsonMessage(secret, 0)}
	for _, refused := range []struct {
		body map[string]any
		kind ReplayErrorKind
	}{
		{tree.setBody("orders", secretName+"gone"), ReplayErrorKindNotFound},
		{tree.setBody("broken", secretName), ReplayErrorKindUnreadable},
		{tree.setBody("orders", "../"+secretName), ReplayErrorKindInvalid},
		{both, ReplayErrorKindInvalid},
	} {
		answer := tree.post(t, refused.body)
		replayRefusedAs(t, answer, refused.kind)
		if strings.Contains(answer.Body, "secret") || strings.Contains(answer.Body, tree.home) {
			t.Errorf("a refusal carries content: %s", answer.Body)
		}
	}
	logs := tree.server.logs.String()
	for _, want := range []string{"a replay did not run", "kind=notFound", "kind=unreadable"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the refusals were not logged by kind (%s): %s", want, logs)
		}
	}
	if strings.Contains(logs, "secret") || strings.Contains(logs, tree.home) {
		t.Errorf("a log line carries a path, a name or content: %s", logs)
	}
}
