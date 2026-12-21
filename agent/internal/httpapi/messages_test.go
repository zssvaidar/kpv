// The saved message set endpoints (#28), against a real server, a real
// catalog and a real tree in a scratch home.

package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/replay"
	"github.com/zssvaidar/kpv/agent/internal/sample"
	"github.com/zssvaidar/kpv/agent/internal/sourcetest"
)

// messagesFileInTree is the messages file's path relative to tree.root.
var messagesFileInTree = filepath.Join("orders", catalog.MessagesFileName)

// emptyMessagesFile is what deleting the last set leaves.
const emptyMessagesFile = "{\n  \"version\": 1,\n  \"sets\": []\n}\n"

func (tree *pipelinesTree) messagesFile() string {
	return filepath.Join(tree.root, messagesFileInTree)
}

func messagesPath(path string, query url.Values) string {
	return path + "?" + query.Encode()
}

func (tree *pipelinesTree) listMessages(t *testing.T) response {
	t.Helper()
	return tree.server.do(t, tree.server.allowed(messagesPath("/api/pipelines/messages", url.Values{"root": {tree.root}, "directory": {"orders"}})))
}

func (tree *pipelinesTree) getMessageSet(t *testing.T, name string) response {
	t.Helper()
	return tree.server.do(t, tree.server.allowed(messagesPath("/api/pipelines/messages/set",
		url.Values{"root": {tree.root}, "directory": {"orders"}, "name": {name}})))
}

// sendMessages sends body to the set route with method.
func (tree *pipelinesTree) sendMessages(t *testing.T, method, body string) response {
	t.Helper()
	want := tree.server.allowed("/api/pipelines/messages/set")
	want.method = method
	want.body = body
	want.headers = http.Header{"Content-Type": {"application/json"}}
	return tree.server.do(t, want)
}

// messagesBody is a body for the orders pipeline with fields added.
func (tree *pipelinesTree) messagesBody(fields map[string]any) string {
	body := map[string]any{"root": tree.root, "directory": "orders"}
	maps.Copy(body, fields)
	encoded, _ := json.Marshal(body)
	return string(encoded)
}

// putSet saves name with messages, guarded by guard (expectedAbsent or
// expectedSha256).
func (tree *pipelinesTree) putSet(t *testing.T, name string, messages any, guard map[string]any) response {
	t.Helper()
	fields := map[string]any{"name": name, "messages": messages}
	maps.Copy(fields, guard)
	return tree.sendMessages(t, http.MethodPut, tree.messagesBody(fields))
}

func (tree *pipelinesTree) deleteSet(t *testing.T, name, sum string) response {
	t.Helper()
	return tree.sendMessages(t, http.MethodDelete, tree.messagesBody(map[string]any{"name": name, "expectedSha256": sum}))
}

func absent() map[string]any { return map[string]any{"expectedAbsent": true} }

func guardedBy(sum string) map[string]any { return map[string]any{"expectedSha256": sum} }

// message is one text message as a request sends it.
func message(key, value string) map[string]any {
	return map[string]any{"key": key, "value": value, "valueType": "text", "headers": []any{}}
}

func messagesOf(values ...string) []any {
	out := []any{}
	for i, value := range values {
		out = append(out, message(fmt.Sprintf("k%d", i), value))
	}
	return out
}

func readMessagesFile(t *testing.T, tree *pipelinesTree) string {
	t.Helper()
	data, err := os.ReadFile(tree.messagesFile())
	if err != nil {
		t.Fatalf("read the messages file: %v", err)
	}
	return string(data)
}

// decodeAnswer validates an answer's body against schema and decodes it.
func decodeAnswer(t *testing.T, answer response, status int, validate func(any) error, into any) {
	t.Helper()
	if answer.Status != status {
		t.Fatalf("want %d, got %s", status, answer)
	}
	if err := validate(decodeDocument(t, []byte(answer.Body))); err != nil {
		t.Fatalf("the answer is not valid against the schema: %v\n%s", err, answer.Body)
	}
	if err := json.Unmarshal([]byte(answer.Body), into); err != nil {
		t.Fatal(err)
	}
	if !messagesPairingsHold(into) {
		t.Fatalf("the answer breaks a pairing the schema states: %s", answer.Body)
	}
}

func messagesListFrom(t *testing.T, answer response) MessagesList {
	t.Helper()
	var list MessagesList
	decodeAnswer(t, answer, http.StatusOK, messagesSchemas(t).list.Validate, &list)
	return list
}

func messagesSetFrom(t *testing.T, answer response) MessagesSet {
	t.Helper()
	var set MessagesSet
	decodeAnswer(t, answer, http.StatusOK, messagesSchemas(t).set.Validate, &set)
	return set
}

func messagesWrittenFrom(t *testing.T, answer response) MessagesWritten {
	t.Helper()
	var written MessagesWritten
	decodeAnswer(t, answer, http.StatusOK, messagesSchemas(t).written.Validate, &written)
	return written
}

// messagesFailureOf checks an answer is the schema's error with the status,
// kind and fixed sentence of the table, keeping the schema's pairings.
func messagesFailureOf(t *testing.T, answer response, kind MessagesErrorKind) MessagesError {
	t.Helper()
	want := messagesFailures[kind]
	var failure MessagesError
	decodeAnswer(t, answer, want.status, messagesSchemas(t).failure.Validate, &failure)
	if failure.Error != kind || failure.Message != want.message {
		t.Fatalf("want a %s error with its fixed message, got %+v", kind, failure)
	}
	return failure
}

// messagesRuleFailureOf checks an answer is invalid with rule's sentence.
func messagesRuleFailureOf(t *testing.T, answer response, rule messagesRule) {
	t.Helper()
	var failure MessagesError
	decodeAnswer(t, answer, http.StatusBadRequest, messagesSchemas(t).failure.Validate, &failure)
	if failure.Error != MessagesErrorKindInvalid || failure.Message != messagesInvalidSentence(rule) {
		t.Fatalf("want invalid naming %s, got %+v", rule, failure)
	}
}

// sameMessagesTree fails t with every path that differs between before and
// root as it is now, both snapshotted with skip left out.
func sameMessagesTree(t *testing.T, root string, before map[string]string, skip ...string) {
	t.Helper()
	after := sourcetest.Snapshot(t, root, skip...)
	if maps.Equal(before, after) {
		return
	}
	paths := slices.Sorted(maps.Keys(before))
	for path := range after {
		if _, ok := before[path]; !ok {
			paths = append(paths, path)
		}
	}
	for _, path := range paths {
		was, wasThere := before[path]
		now, isThere := after[path]
		switch {
		case !isThere:
			t.Errorf("%s was removed", path)
		case !wasThere:
			t.Errorf("%s was created", path)
		case was != now:
			t.Errorf("%s changed (%d bytes of description to %d)", path, len(was), len(now))
		}
	}
}

func TestMessagesRoundTripSaveListGetDelete(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	before := sourcetest.Snapshot(t, tree.root, messagesFileInTree)
	created := messagesWrittenFrom(t, tree.putSet(t, "orders", messagesOf(`{"id":1}`), absent()))
	if string(created.Sha256) != sha256Of(readMessagesFile(t, tree)) {
		t.Fatalf("the create answered %s, not the hash of the file", created.Sha256)
	}
	list := messagesListFrom(t, tree.listMessages(t))
	if !list.Present || list.Sha256 == nil || *list.Sha256 != created.Sha256 ||
		len(list.Sets) != 1 || list.Sets[0].Name != "orders" || list.Sets[0].Count != 1 {
		t.Fatalf("the list answered %+v", list)
	}
	set := messagesSetFrom(t, tree.getMessageSet(t, "orders"))
	if set.Name != "orders" || set.Sha256 != created.Sha256 || len(set.Messages) != 1 ||
		set.Messages[0].Value != `{"id":1}` || *set.Messages[0].Key != "k0" {
		t.Fatalf("the get answered %+v", set)
	}
	replaced := messagesWrittenFrom(t, tree.putSet(t, "orders", messagesOf("a", "b"), guardedBy(string(set.Sha256))))
	if string(replaced.Sha256) != sha256Of(readMessagesFile(t, tree)) || replaced.Sha256 == created.Sha256 {
		t.Fatalf("the replace answered %s", replaced.Sha256)
	}
	if again := messagesSetFrom(t, tree.getMessageSet(t, "orders")); len(again.Messages) != 2 || again.Sha256 != replaced.Sha256 {
		t.Fatalf("the replaced set reads as %+v", again)
	}
	deleted := messagesWrittenFrom(t, tree.deleteSet(t, "orders", string(replaced.Sha256)))
	if got := readMessagesFile(t, tree); got != emptyMessagesFile || string(deleted.Sha256) != sha256Of(got) {
		t.Fatalf("the delete left %q and answered %s", got, deleted.Sha256)
	}
	list = messagesListFrom(t, tree.listMessages(t))
	if !list.Present || list.Sha256 == nil || string(*list.Sha256) != sha256Of(emptyMessagesFile) || list.Sets == nil || len(list.Sets) != 0 {
		t.Fatalf("the list after the delete answered %+v", list)
	}
	if !strings.Contains(tree.listMessages(t).Body, `"sets":[]`) {
		t.Error("an emptied file's list does not answer an empty list")
	}
	sameMessagesTree(t, tree.root, before, messagesFileInTree)
}

func TestMessagesAListOfNoFileIsPresentFalse(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	before := sourcetest.Snapshot(t, tree.root)
	answer := tree.listMessages(t)
	list := messagesListFrom(t, answer)
	if list.Present || list.Sha256 != nil || list.Sets == nil || len(list.Sets) != 0 || strings.Contains(answer.Body, "sha256") {
		t.Fatalf("a list of no file answered %s", answer.Body)
	}
	failure := messagesFailureOf(t, tree.getMessageSet(t, "orders"), MessagesErrorKindNotFound)
	if failure.Sha256 != nil || failure.Reason != nil {
		t.Errorf("a get in no file answered %+v", failure)
	}
	// A delete with no file is notFound too, and creates nothing.
	messagesFailureOf(t, tree.deleteSet(t, "orders", sha256Of("x")), MessagesErrorKindNotFound)
	sameMessagesTree(t, tree.root, before)
}

func TestMessagesReplaceKeepsPlaceAndCreateAppends(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "first", messagesOf("1"), absent())).Sha256)
	sum = string(messagesWrittenFrom(t, tree.putSet(t, "second", messagesOf("2"), guardedBy(sum))).Sha256)
	sum = string(messagesWrittenFrom(t, tree.putSet(t, "third", messagesOf("3"), guardedBy(sum))).Sha256)
	messagesWrittenFrom(t, tree.putSet(t, "second", messagesOf("2a", "2b", "2c"), guardedBy(sum)))
	var file MessagesFile
	if err := json.Unmarshal([]byte(readMessagesFile(t, tree)), &file); err != nil {
		t.Fatal(err)
	}
	if got := setNames(file); !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Errorf("the sets are in the order %v", got)
	}
	if len(file.Sets[1].Messages) != 3 || file.Sets[1].Messages[2].Value != "2c" || file.Sets[2].Messages[0].Value != "3" {
		t.Errorf("the file holds %+v", file)
	}
	summaries := messagesListFrom(t, tree.listMessages(t)).Sets
	if len(summaries) != 3 || summaries[1].Name != "second" || summaries[1].Count != 3 {
		t.Errorf("the list answered %+v", summaries)
	}
}

func TestMessagesAWriteWithAWrongHashIsChangedWithTheCurrentHashAndWritesNothing(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "orders", messagesOf("1"), absent())).Sha256)
	held := readMessagesFile(t, tree)
	before := sourcetest.Snapshot(t, tree.root)
	stale := sha256Of("stale")
	for name, answer := range map[string]response{
		"a put":    tree.putSet(t, "orders", messagesOf("2"), guardedBy(stale)),
		"a create": tree.putSet(t, "more", messagesOf("2"), guardedBy(stale)),
		"a delete": tree.deleteSet(t, "orders", stale),
	} {
		failure := messagesFailureOf(t, answer, MessagesErrorKindChanged)
		if failure.Sha256 == nil || string(*failure.Sha256) != sum {
			t.Errorf("%s with a wrong hash answered %+v, want the current hash", name, failure)
		}
	}
	failure := messagesFailureOf(t, tree.putSet(t, "orders", messagesOf("2"), absent()), MessagesErrorKindExists)
	if failure.Sha256 != nil {
		t.Errorf("exists answered %+v", failure)
	}
	messagesFailureOf(t, tree.sendMessages(t, http.MethodPut, tree.messagesBody(map[string]any{"name": "orders", "messages": []any{}})), MessagesErrorKindInvalid)
	messagesFailureOf(t, tree.putSet(t, "orders", []any{}, map[string]any{"expectedAbsent": true, "expectedSha256": sum}), MessagesErrorKindInvalid)
	sameMessagesTree(t, tree.root, before)
	if got := readMessagesFile(t, tree); got != held {
		t.Errorf("a refused write changed the file to %q", got)
	}
	// With no file, expectedSha256 is notFound and nothing is created.
	other := newSourceTree(t)
	empty := sourcetest.Snapshot(t, other.root)
	messagesFailureOf(t, other.putSet(t, "orders", messagesOf("1"), guardedBy(sum)), MessagesErrorKindNotFound)
	sameMessagesTree(t, other.root, empty)
}

// sendRaw is a set-route request that is safe to make from another
// goroutine: it reports rather than failing the test.
func sendRaw(server *testServer, method, body string) (int, string, error) {
	r, err := http.NewRequest(method, server.URL()+"/api/pipelines/messages/set", strings.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	r.Header.Set(authorizationHeader, "Bearer "+server.Token().Secret())
	r.Header.Set("Origin", server.URL())
	r.Header.Set("Content-Type", "application/json")
	answer, err := server.client.Do(r)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = answer.Body.Close() }()
	data, err := io.ReadAll(answer.Body)
	return answer.StatusCode, string(data), err
}

func TestMessagesAConcurrentWriteIsChangedNotLost(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "base", messagesOf("0"), absent())).Sha256)
	type outcome struct {
		name, body string
		status     int
		err        error
	}
	release := make(chan struct{})
	outcomes := make([]outcome, 2)
	var wait sync.WaitGroup
	for i, name := range []string{"left", "right"} {
		body := tree.messagesBody(map[string]any{"name": name, "messages": messagesOf(name), "expectedSha256": sum})
		wait.Go(func() {
			<-release
			status, answer, err := sendRaw(tree.server, http.MethodPut, body)
			outcomes[i] = outcome{name: name, body: answer, status: status, err: err}
		})
	}
	close(release)
	wait.Wait()
	var winner string
	changed := 0
	for _, got := range outcomes {
		switch {
		case got.err != nil:
			t.Fatalf("%s: %v", got.name, got.err)
		case got.status == http.StatusOK:
			if winner != "" {
				t.Fatalf("both writes with the same hash were written: %+v", outcomes)
			}
			winner = got.name
		default:
			messagesFailureOf(t, response{Status: got.status, Body: got.body}, MessagesErrorKindChanged)
			changed++
		}
	}
	if winner == "" || changed != 1 {
		t.Fatalf("want one write and one changed, got %+v", outcomes)
	}
	list := messagesListFrom(t, tree.listMessages(t))
	var names []string
	for _, summary := range list.Sets {
		names = append(names, string(summary.Name))
	}
	if !slices.Equal(names, []string{"base", winner}) {
		t.Errorf("the file holds %v, want base and the winner %s", names, winner)
	}
}

func TestMessagesAnUnreadableFileIsRefusedByEveryOperationAndNeverOverwritten(t *testing.T) {
	t.Parallel()
	fixtures := loadMessagesFixtures(t)
	type badFile struct {
		data string
		// link and directory plant those instead of a file.
		link, directory bool
		want            MessagesErrorKind
	}
	cases := map[string]badFile{
		"not JSON":                  {data: `{"version":1,`, want: MessagesErrorKindUnreadable},
		"version 2":                 {data: `{"version":2,"sets":[]}`, want: MessagesErrorKindUnreadable},
		"an unknown member":         {data: `{"version":1,"sets":[],"extra":true}`, want: MessagesErrorKindUnreadable},
		"a set name twice":          {data: `{"version":1,"sets":[{"name":"orders","messages":[]},{"name":"orders","messages":[]}]}`, want: MessagesErrorKindUnreadable},
		"a message with no type":    {data: `{"version":1,"sets":[{"name":"orders","messages":[{"key":"k","value":"v","headers":[]}]}]}`, want: MessagesErrorKindUnreadable},
		"a lone surrogate":          {data: `{"version":1,"sets":[{"name":"orders","messages":[{"key":"\ud800","value":"v","valueType":"text","headers":[]}]}]}`, want: MessagesErrorKindUnreadable},
		"Latin-1 bytes":             {data: "{\"version\":1,\"sets\":[{\"name\":\"caf\xe9\",\"messages\":[]}]}", want: MessagesErrorKindUnreadable},
		"over 1 MiB":                {data: `{"version":1,"sets":[]}` + strings.Repeat(" ", catalog.MaxFileSize), want: MessagesErrorKindTooLarge},
		"a symbolic link":           {link: true, want: MessagesErrorKindUnreadable},
		"a directory with the name": {directory: true, want: MessagesErrorKindUnreadable},
	}
	for _, fixture := range append(append([]directoryFixtureCase(nil), fixtures.Files.Invalid...), fixtures.PairingViolations.Files...) {
		cases["fixture "+fixture.Name] = badFile{data: string(fixture.Body), want: MessagesErrorKindUnreadable}
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tree := newSourceTree(t)
			guard := sha256Of(bad.data)
			switch {
			case bad.link:
				target := filepath.Join(tree.root, "orders", "src", "main.py")
				if err := os.Symlink(target, tree.messagesFile()); err != nil {
					t.Fatal(err)
				}
				guard = sha256Of(sourceText)
			case bad.directory:
				mustMkdir(t, tree.messagesFile())
			default:
				if err := os.WriteFile(tree.messagesFile(), []byte(bad.data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before := sourcetest.Snapshot(t, tree.root)
			listed := messagesFailureOf(t, tree.listMessages(t), bad.want)
			if listed.Sha256 != nil || listed.Reason != nil {
				t.Errorf("the list answered %+v", listed)
			}
			messagesFailureOf(t, tree.getMessageSet(t, "orders"), bad.want)
			messagesFailureOf(t, tree.putSet(t, "orders", messagesOf("x"), guardedBy(guard)), bad.want)
			messagesFailureOf(t, tree.putSet(t, "fresh", messagesOf("x"), guardedBy(guard)), bad.want)
			messagesFailureOf(t, tree.deleteSet(t, "orders", guard), bad.want)
			sameMessagesTree(t, tree.root, before)
		})
	}
}

func TestMessagesTheNameTable(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	before := sourcetest.Snapshot(t, tree.root)
	invalid := []string{"", ".", "..", "../x", "../../etc/passwd", "a/b", "/abs", tree.root, ".hidden", "a.", "-a",
		"a b", "café", "a\x00", "a\\b", strings.Repeat("a", 65), "ab\n", "%2e%2e"}
	for _, name := range invalid {
		messagesFailureOf(t, tree.getMessageSet(t, name), MessagesErrorKindInvalid)
		messagesFailureOf(t, tree.putSet(t, name, messagesOf("x"), absent()), MessagesErrorKindInvalid)
		messagesFailureOf(t, tree.deleteSet(t, name, sha256Of("x")), MessagesErrorKindInvalid)
	}
	sameMessagesTree(t, tree.root, before)
	valid := []string{"a", "7", "a.b", "a_", "a-", "A.b-c_d", strings.Repeat("a", 64), "orders.v1"}
	sum := ""
	for i, name := range valid {
		guard := absent()
		if i > 0 {
			guard = guardedBy(sum)
		}
		sum = string(messagesWrittenFrom(t, tree.putSet(t, name, messagesOf(name), guard)).Sha256)
		if got := messagesSetFrom(t, tree.getMessageSet(t, name)); string(got.Name) != name {
			t.Errorf("%s reads back as %s", name, got.Name)
		}
	}
	sameMessagesTree(t, tree.root, before, messagesFileInTree)
	// A name is a label: nothing named after one exists.
	for _, name := range valid {
		if _, err := os.Lstat(filepath.Join(tree.root, "orders", name)); err == nil {
			t.Errorf("a file named %s exists", name)
		}
	}
}

func TestMessagesSaveTimeValidation(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "base", []any{}, absent())).Sha256)
	held := readMessagesFile(t, tree)
	for name, test := range map[string]struct {
		messages string
		rule     messagesRule
	}{
		"json-typed text that is not JSON": {`[{"key":"k","value":"{\"id\":","valueType":"json","headers":[]}]`, ruleJSONValue},
		"base64 that does not decode":      {`[{"key":"k","value":"gP8","valueEncoding":"base64","valueType":"text","headers":[]}]`, ruleBase64},
		"a json value marked base64":       {`[{"key":"k","value":"e30=","valueEncoding":"base64","valueType":"json","headers":[]}]`, ruleEncodingPairing},
		"a timestamp in a message":         {`[{"key":"k","value":"v","valueType":"text","headers":[],"timestamp":"2026-12-21T00:00:00Z"}]`, ruleRequest},
		"a timestamp in a header":          {`[{"key":"k","value":"v","valueType":"text","headers":[{"name":"h","value":"v","timestamp":"x"}]}]`, ruleRequest},
		"a NUL in a plain value":           {`[{"key":"k","value":"\u0000","valueType":"text","headers":[]}]`, rulePlainText},
		"a lone surrogate in a value":      {`[{"key":"k","value":"\udc00","valueType":"text","headers":[]}]`, ruleRequest},
	} {
		t.Run(name, func(t *testing.T) {
			messagesRuleFailureOf(t, tree.putSet(t, "orders", json.RawMessage(test.messages), guardedBy(sum)), test.rule)
		})
	}
	if got := readMessagesFile(t, tree); got != held {
		t.Fatalf("a refused save changed the file to %q", got)
	}
	looksLikeJSON := `{ "id" : 1 ,"note":"<b>&amp;</b>" }`
	binary := base64.StdEncoding.EncodeToString([]byte{0x00, 0x80, 0xff, 0x0a})
	saved := []any{
		map[string]any{"key": "a", "value": looksLikeJSON, "valueType": "text", "headers": []any{}},
		map[string]any{"key": "b", "value": "{\"id\":", "valueType": "text", "headers": []any{}},
		map[string]any{"key": "c", "value": binary, "valueEncoding": "base64", "valueType": "text", "headers": []any{}},
		map[string]any{"key": "d", "value": "", "valueType": "text", "headers": []any{}},
		map[string]any{"key": "e", "value": "", "valueType": "json", "headers": []any{}},
		map[string]any{"key": "f", "value": " [1, 2] ", "valueType": "json", "headers": []any{}},
	}
	messagesWrittenFrom(t, tree.putSet(t, "kept", saved, guardedBy(sum)))
	set := messagesSetFrom(t, tree.getMessageSet(t, "kept"))
	want := []string{looksLikeJSON, "{\"id\":", binary, "", "", " [1, 2] "}
	for i, message := range set.Messages {
		if message.Value != want[i] {
			t.Errorf("message %d reads back as %q, want %q", i, message.Value, want[i])
		}
	}
	if set.Messages[2].ValueEncoding == nil || set.Messages[3].ValueEncoding != nil || set.Messages[0].ValueType != StoredValueTypeText {
		t.Errorf("the encodings and types read back as %+v", set.Messages)
	}
	// The file spells text that looks like JSON as a string, unescaped.
	if file := readMessagesFile(t, tree); !strings.Contains(file, `"value": "{ \"id\" : 1 ,\"note\":\"<b>&amp;</b>\" }"`) {
		t.Errorf("the file does not hold the text as it was saved:\n%s", file)
	}
}

func TestMessagesNullAndEmptyStayDistinct(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	sent := `[{"key":null,"value":"v","valueType":"text","headers":[]},` +
		`{"key":"","value":"","valueType":"text","headers":[{"name":"h","value":null},{"name":"h","value":""},{"name":"g","value":"1"},` +
		`{"name":"h","value":"gP8=","valueEncoding":"base64"}]}]`
	messagesWrittenFrom(t, tree.putSet(t, "orders", json.RawMessage(sent), absent()))
	set := messagesSetFrom(t, tree.getMessageSet(t, "orders"))
	var want []StoredMessage
	if err := json.Unmarshal([]byte(sent), &want); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(set.Messages)
	wanted, _ := json.Marshal(want)
	if !bytes.Equal(got, wanted) {
		t.Errorf("the set reads back as %s, want %s", got, wanted)
	}
	if states := storedNullStates(&set); !slices.Equal(states, []string{"key:null", "key:empty", "header:null", "header:empty", "header:value", "header:value"}) {
		t.Errorf("the states read back as %v", states)
	}
	file := readMessagesFile(t, tree)
	for _, spelled := range []string{`"key": null`, `"key": ""`, `"value": null`, `"value": ""`, `"valueEncoding": "base64"`} {
		if !strings.Contains(file, spelled) {
			t.Errorf("the file does not spell %s:\n%s", spelled, file)
		}
	}
	var names []string
	for _, header := range set.Messages[1].Headers {
		names = append(names, header.Name)
	}
	if !slices.Equal(names, []string{"h", "h", "g", "h"}) {
		t.Errorf("the headers read back in the order %v", names)
	}
}

func TestMessagesCapsAtTheCapAndOneOver(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "base", []any{}, absent())).Sha256)
	encoded := func(n int) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0xfe}, n)) }
	withHeaders := func(headers ...map[string]any) []any {
		list := []any{}
		for _, header := range headers {
			list = append(list, header)
		}
		return []any{map[string]any{"key": "k", "value": "v", "valueType": "text", "headers": list}}
	}
	headers := func(n int) []any {
		list := make([]map[string]any, n)
		for i := range list {
			list[i] = map[string]any{"name": "h", "value": "v"}
		}
		return withHeaders(list...)
	}
	many := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = message("k", "v")
		}
		return out
	}
	for name, test := range map[string]struct {
		atTheCap, overIt []any
		rule             messagesRule
	}{
		"messages":       {many(maxSetMessages), many(maxSetMessages + 1), ruleMessageCount},
		"headers":        {headers(maxMessageHeaders), headers(maxMessageHeaders + 1), ruleHeaderCount},
		"a text value":   {[]any{message("k", strings.Repeat("v", maxValueBytes))}, []any{message("k", strings.Repeat("v", maxValueBytes+1))}, ruleValueBytes},
		"a base64 value": {[]any{map[string]any{"key": "k", "value": encoded(maxValueBytes), "valueEncoding": "base64", "valueType": "text", "headers": []any{}}}, []any{map[string]any{"key": "k", "value": encoded(maxValueBytes + 1), "valueEncoding": "base64", "valueType": "text", "headers": []any{}}}, ruleValueBytes},
		"a text key":     {[]any{message(strings.Repeat("k", maxKeyBytes), "v")}, []any{message(strings.Repeat("k", maxKeyBytes+1), "v")}, ruleKeyBytes},
		"a base64 key":   {[]any{map[string]any{"key": encoded(maxKeyBytes), "keyEncoding": "base64", "value": "v", "valueType": "text", "headers": []any{}}}, []any{map[string]any{"key": encoded(maxKeyBytes + 1), "keyEncoding": "base64", "value": "v", "valueType": "text", "headers": []any{}}}, ruleKeyBytes},
		"a header name":  {withHeaders(map[string]any{"name": strings.Repeat("n", maxHeaderNameBytes), "value": "v"}), withHeaders(map[string]any{"name": strings.Repeat("n", maxHeaderNameBytes+1), "value": "v"}), ruleHeaderNameBytes},
		"a header value": {withHeaders(map[string]any{"name": "h", "value": strings.Repeat("v", maxHeaderValueBytes)}), withHeaders(map[string]any{"name": "h", "value": strings.Repeat("v", maxHeaderValueBytes+1)}), ruleHeaderValueBytes},
		"a base64 header value": {withHeaders(map[string]any{"name": "h", "value": encoded(maxHeaderValueBytes), "valueEncoding": "base64"}),
			withHeaders(map[string]any{"name": "h", "value": encoded(maxHeaderValueBytes + 1), "valueEncoding": "base64"}), ruleHeaderValueBytes},
	} {
		held := readMessagesFile(t, tree)
		answer := tree.putSet(t, "capped", test.overIt, guardedBy(sum))
		messagesRuleFailureOf(t, answer, test.rule)
		if strings.Contains(answer.Body, "vvvv") || strings.Contains(answer.Body, "kkkk") || strings.Contains(answer.Body, "nnnn") {
			t.Errorf("%s: the refusal carries content: %s", name, answer.Body)
		}
		if got := readMessagesFile(t, tree); got != held {
			t.Fatalf("%s: one over the cap changed the file", name)
		}
		sum = string(messagesWrittenFrom(t, tree.putSet(t, "capped", test.atTheCap, guardedBy(sum))).Sha256)
	}
	// Fifty sets: base and capped are two, so 48 more, then the 51st.
	for i := range maxMessageSets - 2 {
		sum = string(messagesWrittenFrom(t, tree.putSet(t, fmt.Sprintf("set%02d", i), []any{}, guardedBy(sum))).Sha256)
	}
	if list := messagesListFrom(t, tree.listMessages(t)); len(list.Sets) != maxMessageSets {
		t.Fatalf("the file holds %d sets", len(list.Sets))
	}
	held := readMessagesFile(t, tree)
	messagesRuleFailureOf(t, tree.putSet(t, "one-more", []any{}, guardedBy(sum)), ruleSetCount)
	if got := readMessagesFile(t, tree); got != held {
		t.Fatal("the fifty-first set changed the file")
	}
	// A replace in a full file is still a save.
	messagesWrittenFrom(t, tree.putSet(t, "set00", messagesOf("x"), guardedBy(sum)))

	// Sets each within every per-set cap that together would make the file
	// over 1 MiB: the save that would cross it is tooLarge, and nothing is
	// written.
	big := newSourceTree(t)
	chunk := strings.Repeat("b", 60<<10)
	sum = string(messagesWrittenFrom(t, big.putSet(t, "first", messagesOf(slices.Repeat([]string{chunk}, 15)...), absent())).Sha256)
	held = readMessagesFile(t, big)
	before := sourcetest.Snapshot(t, big.root)
	failure := messagesFailureOf(t, big.putSet(t, "second", messagesOf(slices.Repeat([]string{chunk}, 5)...), guardedBy(sum)), MessagesErrorKindTooLarge)
	if failure.Sha256 != nil {
		t.Errorf("tooLarge answered %+v", failure)
	}
	if got := readMessagesFile(t, big); got != held {
		t.Error("a save over the file cap changed the file")
	}
	sameMessagesTree(t, big.root, before)
}

func TestMessagesTheBodyCapAndTheStrictBody(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "orders", messagesOf("1"), absent())).Sha256)
	before := sourcetest.Snapshot(t, tree.root)
	valid := tree.messagesBody(map[string]any{"name": "orders", "messages": messagesOf("2"), "expectedSha256": sum})
	validDelete := tree.messagesBody(map[string]any{"name": "orders", "expectedSha256": sum})
	jsonType := []string{"application/json"}
	over := tree.messagesBody(map[string]any{"name": "orders", "expectedSha256": sum,
		"messages": []any{message("k", strings.Repeat("\x01", maxMessagesRequestBytes/6+1))}})
	for name, test := range map[string]struct {
		method, body string
		contentTypes []string
	}{
		"a body over the cap":               {http.MethodPut, over, jsonType},
		"a delete body over the cap":        {http.MethodDelete, strings.Replace(validDelete, "{", "{"+strings.Repeat(" ", maxMessagesRequestBytes), 1), jsonType},
		"no Content-Type":                   {http.MethodPut, valid, nil},
		"a text Content-Type":               {http.MethodPut, valid, []string{"text/plain"}},
		"another charset":                   {http.MethodPut, valid, []string{"application/json; charset=latin1"}},
		"not JSON":                          {http.MethodPut, "name=orders", jsonType},
		"an empty body":                     {http.MethodPut, "", jsonType},
		"an array":                          {http.MethodPut, "[" + valid + "]", jsonType},
		"two objects":                       {http.MethodPut, valid + valid, jsonType},
		"a key twice":                       {http.MethodPut, strings.Replace(valid, "{", `{"name":"other",`, 1), jsonType},
		"a key twice inside a message":      {http.MethodPut, strings.Replace(valid, `"key":"k0"`, `"key":"k0","key":"k1"`, 1), jsonType},
		"a key in another case":             {http.MethodPut, strings.Replace(valid, `"name"`, `"Name"`, 1), jsonType},
		"an unknown key":                    {http.MethodPut, strings.Replace(valid, "{", `{"force":true,`, 1), jsonType},
		"a lone surrogate":                  {http.MethodPut, strings.Replace(valid, `"name":"orders"`, `"name":"orders\ud800"`, 1), jsonType},
		"invalid UTF-8":                     {http.MethodPut, strings.Replace(valid, `"value":"2"`, "\"value\":\"\xff\"", 1), jsonType},
		"the root missing":                  {http.MethodPut, strings.Replace(valid, `"root":`, `"rooted":`, 1), jsonType},
		"the name missing":                  {http.MethodPut, tree.messagesBody(map[string]any{"messages": []any{}, "expectedSha256": sum}), jsonType},
		"the messages missing":              {http.MethodPut, tree.messagesBody(map[string]any{"name": "orders", "expectedSha256": sum}), jsonType},
		"the root not a string":             {http.MethodPut, tree.messagesBody(map[string]any{"root": 1, "name": "orders", "messages": []any{}, "expectedSha256": sum}), jsonType},
		"the name not a string":             {http.MethodPut, tree.messagesBody(map[string]any{"name": []any{"orders"}, "messages": []any{}, "expectedSha256": sum}), jsonType},
		"the messages an object":            {http.MethodPut, tree.messagesBody(map[string]any{"name": "orders", "messages": map[string]any{}, "expectedSha256": sum}), jsonType},
		"the messages null":                 {http.MethodPut, tree.messagesBody(map[string]any{"name": "orders", "messages": nil, "expectedSha256": sum}), jsonType},
		"expectedAbsent false":              {http.MethodPut, tree.messagesBody(map[string]any{"name": "new", "messages": []any{}, "expectedAbsent": false}), jsonType},
		"expectedAbsent a string":           {http.MethodPut, tree.messagesBody(map[string]any{"name": "new", "messages": []any{}, "expectedAbsent": "true"}), jsonType},
		"an upper-case hash":                {http.MethodPut, tree.messagesBody(map[string]any{"name": "orders", "messages": []any{}, "expectedSha256": strings.ToUpper(sum)}), jsonType},
		"a short hash":                      {http.MethodPut, tree.messagesBody(map[string]any{"name": "orders", "messages": []any{}, "expectedSha256": sum[:10]}), jsonType},
		"an empty root":                     {http.MethodPut, tree.messagesBody(map[string]any{"root": "", "name": "orders", "messages": []any{}, "expectedSha256": sum}), jsonType},
		"an empty directory":                {http.MethodPut, tree.messagesBody(map[string]any{"directory": "", "name": "orders", "messages": []any{}, "expectedSha256": sum}), jsonType},
		"a delete without a hash":           {http.MethodDelete, tree.messagesBody(map[string]any{"name": "orders"}), jsonType},
		"a delete with expectedAbsent":      {http.MethodDelete, tree.messagesBody(map[string]any{"name": "orders", "expectedSha256": sum, "expectedAbsent": true}), jsonType},
		"a delete with messages":            {http.MethodDelete, tree.messagesBody(map[string]any{"name": "orders", "expectedSha256": sum, "messages": []any{}}), jsonType},
		"a delete with the name twice":      {http.MethodDelete, strings.Replace(validDelete, "{", `{"name":"orders",`, 1), jsonType},
		"a delete without a name":           {http.MethodDelete, tree.messagesBody(map[string]any{"expectedSha256": sum}), jsonType},
		"a delete with an empty root":       {http.MethodDelete, tree.messagesBody(map[string]any{"root": "", "name": "orders", "expectedSha256": sum}), jsonType},
		"a delete with a number hash":       {http.MethodDelete, tree.messagesBody(map[string]any{"name": "orders", "expectedSha256": 1}), jsonType},
		"a delete with a text Content-Type": {http.MethodDelete, validDelete, []string{"text/plain"}},
	} {
		t.Run(name, func(t *testing.T) {
			want := tree.server.allowed("/api/pipelines/messages/set")
			want.method = test.method
			want.body = test.body
			if test.contentTypes != nil {
				want.headers = http.Header{"Content-Type": test.contentTypes}
			}
			answer := tree.server.do(t, want)
			messagesFailureOf(t, answer, MessagesErrorKindInvalid)
			if strings.Contains(answer.Body, "\\u0001") || strings.Contains(answer.Body, tree.root) {
				t.Errorf("the refusal echoes the request: %s", answer.Body)
			}
		})
	}
	for name, query := range map[string]url.Values{
		"no root":            {"directory": {"orders"}},
		"an empty root":      {"root": {""}, "directory": {"orders"}},
		"two roots":          {"root": {tree.root, tree.root}, "directory": {"orders"}},
		"an empty directory": {"root": {tree.root}, "directory": {""}},
		"two directories":    {"root": {tree.root}, "directory": {"orders", "orders"}},
		"another parameter":  {"root": {tree.root}, "directory": {"orders"}, "follow": {"1"}},
		"a name on the list": {"root": {tree.root}, "directory": {"orders"}, "name": {"orders"}},
	} {
		messagesFailureOf(t, tree.server.do(t, tree.server.allowed(messagesPath("/api/pipelines/messages", query))), MessagesErrorKindInvalid)
		_ = name
	}
	for name, query := range map[string]url.Values{
		"no name":           {"root": {tree.root}, "directory": {"orders"}},
		"two names":         {"root": {tree.root}, "directory": {"orders"}, "name": {"orders", "orders"}},
		"an empty name":     {"root": {tree.root}, "directory": {"orders"}, "name": {""}},
		"another parameter": {"root": {tree.root}, "directory": {"orders"}, "name": {"orders"}, "path": {"x"}},
		"no root":           {"directory": {"orders"}, "name": {"orders"}},
	} {
		messagesFailureOf(t, tree.server.do(t, tree.server.allowed(messagesPath("/api/pipelines/messages/set", query))), MessagesErrorKindInvalid)
		_ = name
	}
	sameMessagesTree(t, tree.root, before)
	// A body of exactly the cap, padded with JSON whitespace, is read.
	padded := strings.Replace(valid, "{", "{"+strings.Repeat(" ", maxMessagesRequestBytes-len(valid)), 1)
	if len(padded) != maxMessagesRequestBytes {
		t.Fatalf("the padded body is %d bytes", len(padded))
	}
	messagesWrittenFrom(t, tree.sendMessages(t, http.MethodPut, padded))
}

var messagesPatterns = []string{messagesListPattern, messagesSetReadPattern, messagesSetWritePattern, messagesSetDeletePattern}

func TestMessagesTheEndpointsAreBehindTheChecks(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	server := tree.server
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "orders", messagesOf("1"), absent())).Sha256)
	held := readMessagesFile(t, tree)
	jsonType := http.Header{"Content-Type": {"application/json"}}
	query := url.Values{"root": {tree.root}, "directory": {"orders"}, "name": {"orders"}}
	for _, pattern := range messagesPatterns {
		method, path := methodAndPathOf(t, pattern)
		body := ""
		switch pattern {
		case messagesListPattern:
			path = messagesPath(path, url.Values{"root": {tree.root}, "directory": {"orders"}})
		case messagesSetReadPattern:
			path = messagesPath(path, query)
		case messagesSetWritePattern:
			body = tree.messagesBody(map[string]any{"name": "orders", "messages": messagesOf("attacker"), "expectedSha256": sum})
		case messagesSetDeletePattern:
			body = tree.messagesBody(map[string]any{"name": "orders", "expectedSha256": sum})
		}
		for name, want := range map[string]request{
			"no token":       {method: method, path: path, origins: []string{server.URL()}, body: body, headers: jsonType},
			"a wrong token":  {method: method, path: path, token: "wrong", origins: []string{server.URL()}, body: body, headers: jsonType},
			"a bad origin":   {method: method, path: path, token: server.Token().Secret(), origins: []string{"https://evil.example"}, body: body, headers: jsonType},
			"no origin":      {method: method, path: path, token: server.Token().Secret(), body: body, headers: jsonType},
			"nothing at all": {method: method, path: path},
		} {
			answer := server.do(t, want)
			if answer.Status != rejectionStatus || answer.Body != rejectionBody {
				t.Errorf("%s with %s was not rejected: %s", pattern, name, answer)
			}
		}
		recorded := httptest.NewRecorder()
		server.http.Handler.ServeHTTP(recorded, httptest.NewRequest(method, "http://"+server.Addr()+path, strings.NewReader(body)))
		if recorded.Code != rejectionStatus || recorded.Body.String() != rejectionBody {
			t.Errorf("the served handler answered an unauthorized %s with %d %q", pattern, recorded.Code, recorded.Body.String())
		}
		// A write with no Origin is refused even when fetch metadata vouches.
		if method != http.MethodGet {
			want := server.pageFetch("/api/pipelines/messages/set")
			want.method = method
			want.body = body
			want.headers.Set("Content-Type", "application/json")
			if answer := server.do(t, want); answer.Status != rejectionStatus {
				t.Errorf("an origin-less %s was answered %s", pattern, answer)
			}
		}
	}
	if got := readMessagesFile(t, tree); got != held {
		t.Errorf("a rejected request changed the file: %q", got)
	}
	// The page's own GETs are served, as #58 has it.
	if answer := server.do(t, server.pageFetch(messagesPath("/api/pipelines/messages", url.Values{"root": {tree.root}, "directory": {"orders"}}))); answer.Status != http.StatusOK {
		t.Errorf("the page's own list was answered %s", answer)
	}
	if answer := server.do(t, server.pageFetch(messagesPath("/api/pipelines/messages/set", query))); answer.Status != http.StatusOK {
		t.Errorf("the page's own read was answered %s", answer)
	}
}

func TestAServerWithNoCatalogRejectsTheMessagesEndpointsUniformly(t *testing.T) {
	t.Parallel()
	server := startServer(t, Options{})
	for _, pattern := range messagesPatterns {
		method, path := methodAndPathOf(t, pattern)
		want := server.allowed(path + "?root=/x&name=a")
		want.method = method
		want.body = `{"root":"/x","name":"a","messages":[],"expectedAbsent":true}`
		want.headers = http.Header{"Content-Type": {"application/json"}}
		if answer := server.do(t, want); answer.Status != rejectionStatus || answer.Body != rejectionBody {
			t.Errorf("a server with no catalog answered %s with %s", pattern, answer)
		}
	}
}

func TestMessagesEveryRefusalIsItsKind(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	// invalid
	messagesFailureOf(t, tree.getMessageSet(t, "../x"), MessagesErrorKindInvalid)
	// notFound: no file, a set no file holds, a pipeline not listed.
	messagesFailureOf(t, tree.getMessageSet(t, "orders"), MessagesErrorKindNotFound)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "orders", messagesOf("1"), absent())).Sha256)
	messagesFailureOf(t, tree.getMessageSet(t, "gone"), MessagesErrorKindNotFound)
	messagesFailureOf(t, tree.deleteSet(t, "gone", sum), MessagesErrorKindNotFound)
	at := func(root, directory string) response {
		return tree.server.do(t, tree.server.allowed(messagesPath("/api/pipelines/messages", url.Values{"root": {root}, "directory": {directory}})))
	}
	messagesFailureOf(t, at(tree.root, "gone"), MessagesErrorKindNotFound)
	// notAuthorized: a directory in home that is not an authorized root.
	outside := filepath.Join(tree.home, "outside")
	mustMkdir(t, filepath.Join(outside, "orders"))
	messagesFailureOf(t, at(outside, "orders"), MessagesErrorKindNotAuthorized)
	// changed and exists
	changed := messagesFailureOf(t, tree.putSet(t, "orders", messagesOf("2"), guardedBy(sha256Of("x"))), MessagesErrorKindChanged)
	if changed.Sha256 == nil || string(*changed.Sha256) != sum {
		t.Errorf("changed answered %+v", changed)
	}
	messagesFailureOf(t, tree.putSet(t, "orders", messagesOf("2"), absent()), MessagesErrorKindExists)
	// unreadable and tooLarge, on a second pipeline.
	tree.write(t, "broken", minimalPipeline)
	broken := filepath.Join(tree.root, "broken", catalog.MessagesFileName)
	if err := os.WriteFile(broken, []byte(`{"version":3,"sets":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	messagesFailureOf(t, at(tree.root, "broken"), MessagesErrorKindUnreadable)
	if err := os.WriteFile(broken, bytes.Repeat([]byte(" "), catalog.MaxFileSize+1), 0o644); err != nil {
		t.Fatal(err)
	}
	messagesFailureOf(t, at(tree.root, "broken"), MessagesErrorKindTooLarge)
	// rootUnavailable, with the reason the open route gives.
	if err := os.Rename(tree.root, tree.root+"-moved"); err != nil {
		t.Fatal(err)
	}
	unavailable := messagesFailureOf(t, tree.listMessages(t), MessagesErrorKindRootUnavailable)
	opened := pipelinesFailureOf(t, tree.open(t, "orders"), PipelinesErrorKindRootUnavailable)
	if unavailable.Reason == nil || string(*unavailable.Reason) != string(*opened.Reason) {
		t.Errorf("an unavailable root lists as %+v and opens as %+v", unavailable, opened)
	}
	for _, answer := range []response{
		tree.getMessageSet(t, "orders"),
		tree.putSet(t, "orders", messagesOf("3"), guardedBy(sum)),
		tree.deleteSet(t, "orders", sum),
	} {
		messagesFailureOf(t, answer, MessagesErrorKindRootUnavailable)
	}
	// io: nothing a real tree can do to a write reaches it, so the answer
	// is held directly, from the catalog's kind and from a foreign error.
	for _, err := range []error{&catalog.Error{Kind: catalog.KindIO}, os.ErrPermission} {
		recorded := httptest.NewRecorder()
		if kind := writeMessagesError(recorded, err); kind != MessagesErrorKindIo {
			t.Errorf("%v answered %s", err, kind)
		}
		messagesFailureOf(t, response{Status: recorded.Code, Body: recorded.Body.String()}, MessagesErrorKindIo)
	}
}

// Every kind the schema names has an answer, valid and fixed, and every
// catalog kind maps onto one.
func TestEveryMessagesErrorTheEndpointsSendIsValidAndFixed(t *testing.T) {
	t.Parallel()
	schemas := messagesSchemas(t)
	if len(messagesFailures) != len(enumValues_MessagesErrorKind) {
		t.Errorf("there are %d error kinds with an answer, want the schema's %d", len(messagesFailures), len(enumValues_MessagesErrorKind))
	}
	for _, kind := range enumValues_MessagesErrorKind {
		failure, ok := messagesFailures[MessagesErrorKind(kind.(string))]
		if !ok {
			t.Errorf("the schema's %s has no answer", kind)
			continue
		}
		recorded := httptest.NewRecorder()
		writeMessagesError(recorded, &catalog.Error{Kind: catalog.ErrorKind(kind.(string)), Reason: projectfs.KindChanged, SHA256: sha256Of("x")})
		if recorded.Code != failure.status {
			t.Errorf("%s answered %d, want %d", kind, recorded.Code, failure.status)
		}
		if err := schemas.failure.Validate(decodeDocument(t, recorded.Body.Bytes())); err != nil {
			t.Errorf("the %s error is not valid: %v", kind, err)
		}
		var answer MessagesError
		if err := json.Unmarshal(recorded.Body.Bytes(), &answer); err != nil {
			t.Fatal(err)
		}
		if answer.Message != failure.message || !messagesPairingsHold(&answer) {
			t.Errorf("%s answered %+v", kind, answer)
		}
	}
	for catalogKind, want := range map[catalog.ErrorKind]MessagesErrorKind{
		catalog.KindNotText: MessagesErrorKindUnreadable, catalog.KindLink: MessagesErrorKindUnreadable,
		catalog.KindNotRegularFile: MessagesErrorKindUnreadable, catalog.KindUnreadable: MessagesErrorKindUnreadable,
		catalog.KindReserved: MessagesErrorKindIo, catalog.KindGenerated: MessagesErrorKindIo,
		catalog.KindNotDirectory: MessagesErrorKindIo, catalog.ErrorKind("somethingNew"): MessagesErrorKindIo,
	} {
		if got := messagesKindOf(catalogKind); got != want {
			t.Errorf("the catalog's %s maps to %s, want %s", catalogKind, got, want)
		}
	}
}

func TestMessagesLogsCarryKindsAndNoContent(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	secret := "secretcontent" + strings.Repeat("z", 8)
	secretName := "secretname" + strings.Repeat("q", 4)
	withSecrets := []any{map[string]any{"key": secret + "key", "value": secret + "value", "valueType": "text",
		"headers": []any{map[string]any{"name": "h", "value": secret + "header"}}}}
	var answers []response
	written := messagesWrittenFrom(t, tree.putSet(t, secretName, withSecrets, absent()))
	answers = append(answers,
		tree.listMessages(t),
		tree.getMessageSet(t, secretName),
		tree.getMessageSet(t, secretName+"gone"),
		tree.putSet(t, secretName, withSecrets, guardedBy(sha256Of("stale"))),
		tree.putSet(t, secretName, withSecrets, absent()),
		tree.putSet(t, secretName, []any{map[string]any{"key": secret, "value": secret + "{", "valueType": "json", "headers": []any{}}}, guardedBy(string(written.Sha256))),
		tree.putSet(t, "../"+secretName, withSecrets, guardedBy(string(written.Sha256))),
		tree.deleteSet(t, secretName+"gone", string(written.Sha256)),
	)
	logs := tree.server.logs.String()
	for _, kind := range []string{"kind=notFound", "kind=changed", "kind=exists", "kind=invalid"} {
		if !strings.Contains(logs, kind) {
			t.Errorf("the refusals were not logged by kind (%s): %s", kind, logs)
		}
	}
	for _, line := range []string{"a message set was not read", "a message set was not written", "a message set was not deleted"} {
		if !strings.Contains(logs, line) {
			t.Errorf("no %q line: %s", line, logs)
		}
	}
	if strings.Contains(logs, tree.home) || strings.Contains(logs, "secret") || strings.Contains(logs, "orders") {
		t.Errorf("a log line carries a path, a name or content: %s", logs)
	}
	for _, answer := range answers[2:] {
		if strings.Contains(answer.Body, "secret") || strings.Contains(answer.Body, tree.home) {
			t.Errorf("a refusal carries content: %s", answer.Body)
		}
	}
}

func TestMessagesOtherFilesAreByteIdentical(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	before := sourcetest.Snapshot(t, tree.root)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "orders", messagesOf("1"), absent())).Sha256)
	sum = string(messagesWrittenFrom(t, tree.putSet(t, "more", messagesOf("2"), guardedBy(sum))).Sha256)
	messagesWrittenFrom(t, tree.deleteSet(t, "orders", sum))
	after := sourcetest.Snapshot(t, tree.root)
	for path := range after {
		if _, was := before[path]; !was && path != messagesFileInTree {
			t.Errorf("%s was left behind", path)
		}
	}
	delete(after, messagesFileInTree)
	if !maps.Equal(before, after) {
		t.Errorf("a file other than the messages file changed:\nbefore %v\nafter %v", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
	}
	if got, _ := os.ReadFile(filepath.Join(tree.root, "orders", "pipeline.yaml")); string(got) != minimalPipeline {
		t.Errorf("pipeline.yaml changed: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(tree.root, "orders", "src", "main.py")); string(got) != sourceText {
		t.Errorf("src/main.py changed: %q", got)
	}
	if info, err := os.Stat(tree.messagesFile()); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("the messages file is %v, %v", info, err)
	}
}

func TestMessagesTheSourceRoutesStillRefuseTheFile(t *testing.T) {
	t.Parallel()
	tree := newSourceTree(t)
	sum := string(messagesWrittenFrom(t, tree.putSet(t, "orders", messagesOf("1"), absent())).Sha256)
	held := readMessagesFile(t, tree)
	sourceFailureOf(t, tree.readSource(t, catalog.MessagesFileName), SourceErrorKindReserved)
	sourceFailureOf(t, tree.writeSource(t, tree.writeBody(catalog.MessagesFileName, "{}", map[string]any{"expectedSha256": sum})), SourceErrorKindReserved)
	sourceFailureOf(t, tree.writeSource(t, tree.writeBody("KPV-Messages.JSON", "{}", map[string]any{"expectedSha256": sum})), SourceErrorKindReserved)
	if got := readMessagesFile(t, tree); got != held {
		t.Errorf("a source write changed the messages file: %q", got)
	}
	listing := filesOf(t, tree.listFiles(t, ""))
	found := false
	for _, entry := range listing.Entries {
		if entry.Name == catalog.MessagesFileName {
			found = true
			if !entry.Reserved || entry.Kind != SourceFileEntryKindFile {
				t.Errorf("the messages file is listed as %+v", entry)
			}
		}
	}
	if !found {
		t.Errorf("the messages file is not listed: %+v", listing.Entries)
	}
	// Deeper than the top it is an ordinary source file.
	nested := "sub/" + catalog.MessagesFileName
	sourceWrittenFrom(t, tree.writeSource(t, tree.writeBody(nested, "{}\n", map[string]any{"expectedAbsent": true})))
	if file := sourceFileFrom(t, tree.readSource(t, nested)); file.Text != "{}\n" {
		t.Errorf("the nested file reads as %+v", file)
	}
	for _, entry := range filesOf(t, tree.listFiles(t, "sub")).Entries {
		if entry.Name == catalog.MessagesFileName && entry.Reserved {
			t.Errorf("the nested file is listed reserved: %+v", entry)
		}
	}
	if got := readMessagesFile(t, tree); got != held {
		t.Errorf("the nested write changed the messages file: %q", got)
	}
}

// A saved value is replayable and was samplable: the three payload caps are
// one number, so a sampled message pastes into a set whole and a saved set
// replays whole (the schema's root description holds them equal).
func TestMessagesTheValueCapEqualsTheReplayAndSamplerCaps(t *testing.T) {
	t.Parallel()
	// Held as values: vet would call a comparison of the constants
	// themselves suspect, which is the point of the test.
	caps := map[string]int{"saved value": maxValueBytes, "replay": replay.MaxPayloadBytes, "sampler": sample.DefaultMaxPayloadBytes}
	for name, value := range caps {
		if value != caps["saved value"] {
			t.Errorf("the %s cap is %d and the saved value cap %d; they are one cap", name, value, caps["saved value"])
		}
	}
}
