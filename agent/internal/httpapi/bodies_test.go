// Bodies over their cap (#104) and headers over theirs (#105), against a
// running server: both are about when an answer arrives and whether a request
// was acted on, so both are sent as bytes on a socket or with a header a
// client library would not build.

package httpapi

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// bodyRoute is one body-taking route and the cap it reads its body under.
type bodyRoute struct {
	pattern string
	cap     int
	// field is a string field of its body, which the never-ending body is
	// built as the start of.
	field string
}

// bodyRoutes are the routes whose cap is under net/http's 256 KiB
// post-handler read (maxPostHandlerReadBytes), which is every route #104
// names. The routes with a cap of 256 KiB and more are not here: net/http
// closes the connection for them by itself, which is why they already passed.
func bodyRoutes() []bodyRoute {
	return []bodyRoute{
		{rootsAuthorizePattern, maxRootRequestBytes, "path"},
		{rootsRevokePattern, maxRootRequestBytes, "path"},
		{pipelinesCreatePattern, maxCreateRequestBytes, "root"},
		{workcopyApplyPattern, maxWorkcopyRequestBytes, "root"},
		{workcopyRestorePattern, maxWorkcopyRequestBytes, "root"},
		{workcopyDiscardPattern, maxWorkcopyRequestBytes, "root"},
		{workcopySnapshotPattern, maxWorkcopyRequestBytes, "root"},
	}
}

// A chunked body that never ends is answered before the client has sent twice
// the cap. It used to wait for about 256 KiB more, because the handler read
// the body through io.LimitReader and net/http discards what a handler left
// unread before it writes the answer out (#104).
//
// The read here is bounded well inside readTimeout, so a server still waiting
// for the rest is a failure rather than a pass once it gives up.
func TestABodyThatNeverEndsIsAnsweredWithoutWaitingForMore(t *testing.T) {
	t.Parallel()
	tree := newWorkcopyTree(t, true)

	for _, route := range bodyRoutes() {
		t.Run(route.pattern, func(t *testing.T) {
			method, path := methodAndPathOf(t, route.pattern)
			sent, answer := tree.server.neverEndingBody(t, method, path, route)
			if sent < 2*route.cap {
				t.Fatalf("only %d bytes of %d were sent, so the answer did not come after twice the cap", sent, 2*route.cap)
			}
			switch {
			case answer == nil:
				// The connection was closed instead of answered, which #46
				// accepts: nothing is waiting for the rest of the body.
			case answer.Status != http.StatusBadRequest:
				t.Errorf("%s with a body that never ends answered %d %q, want the route's invalid", route.pattern, answer.Status, answer.Body)
			default:
				var failure struct {
					Error   string `json:"error"`
					Message string `json:"message"`
				}
				if err := json.Unmarshal([]byte(answer.Body), &failure); err != nil || failure.Error != "invalid" {
					t.Errorf("%s with a body that never ends answered %q, want the route's invalid", route.pattern, answer.Body)
				}
				if strings.Contains(answer.Body, "aaaa") {
					t.Errorf("%s answered a byte of the body: %q", route.pattern, answer.Body)
				}
			}
		})
	}

	// Nothing on disk changed, and the agent still answers.
	if health := tree.server.do(t, tree.server.allowed("/api/health")); health.Status != http.StatusOK {
		t.Errorf("after the never-ending bodies /api/health answered %s", health)
	}
	if roots := tree.roots.List(); len(roots) != 1 || roots[0].Path != tree.root {
		t.Errorf("the authorized roots are %v after the never-ending bodies", roots)
	}
}

// neverEndingBody sends a chunked body of twice the cap and then stops,
// without ever sending the terminating chunk. It answers how many bytes it
// managed to send and what came back, or nil when the connection was closed
// rather than answered.
func (ts *testServer) neverEndingBody(t *testing.T, method, path string, route bodyRoute) (int, *response) {
	t.Helper()
	connection, err := net.DialTimeout("tcp", ts.Addr(), dialTimeout)
	if err != nil {
		t.Fatalf("connect to the agent API: %v", err)
	}
	defer func() { _ = connection.Close() }()
	// Well inside readTimeout (30s), so a server waiting for the rest of the
	// body fails this rather than passing it late.
	deadline := 10 * time.Second
	if err := connection.SetDeadline(time.Now().Add(deadline)); err != nil {
		t.Fatalf("set a deadline: %v", err)
	}
	head := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nOrigin: %s\r\n"+
		"Content-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n",
		method, path, ts.Addr(), ts.Token().Secret(), ts.URL())
	if _, err := connection.Write([]byte(head)); err != nil {
		t.Fatalf("write the request: %v", err)
	}

	answered := make(chan *response, 1)
	go func() {
		reader := bufio.NewReader(connection)
		built, _ := http.NewRequest(method, "http://x/", nil)
		got, err := http.ReadResponse(reader, built)
		if err != nil {
			answered <- nil
			return
		}
		body, _ := io.ReadAll(got.Body)
		_ = got.Body.Close()
		answered <- &response{Status: got.StatusCode, Body: string(body)}
	}()

	chunk := []byte(`{"` + route.field + `":"` + strings.Repeat("a", 4000))
	sent := 0
	for sent < 2*route.cap {
		if _, err := fmt.Fprintf(connection, "%x\r\n%s\r\n", len(chunk), chunk); err != nil {
			break // the agent closed the connection, which is an answer too
		}
		sent += len(chunk)
		chunk = []byte(strings.Repeat("a", 4000))
	}
	select {
	case got := <-answered:
		return sent, got
	case <-time.After(deadline):
		t.Fatalf("%s %s: no answer and no close after %d bytes, which is the agent waiting for more than twice its cap of %d", method, path, sent, route.cap)
		return sent, nil
	}
}

// A body over the cap is still the route's own invalid, and the connection it
// came on is marked to close rather than left open for a body nobody read.
//
// The answer is read off a socket of its own, because the Connection header is
// hop by hop: net/http's client deletes it from the header map and records it
// as Response.Close, so a test that looks at the headers a client kept sees
// nothing either way.
func TestABodyOverTheCapIsInvalidAndClosesTheConnection(t *testing.T) {
	t.Parallel()
	tree := newWorkcopyTree(t, true)

	for _, route := range bodyRoutes() {
		method, path := methodAndPathOf(t, route.pattern)
		// One JSON object, padded with the whitespace JSON allows, so that
		// the size is the only difference between the two requests below.
		// Every route refuses it for what it says as well, which is not what
		// is being measured: the cap is, and the one over it is refused
		// before a byte of it is reasoned about.
		object := `{"root":"` + tree.root + `"}`
		padded := func(size int) string { return "{" + strings.Repeat(" ", size-len(object)) + object[1:] }

		over := tree.server.sendOnItsOwnConnection(t, method, path, padded(route.cap+1))
		if over.StatusCode != http.StatusBadRequest {
			t.Errorf("%s with a body one byte over its cap answered %d, want invalid", route.pattern, over.StatusCode)
		}
		if !over.Close {
			t.Errorf("%s with a body over its cap left the connection open for the rest of a body it did not read", route.pattern)
		}
		// The same body at exactly the cap is read and reasoned about, so the
		// boundary has not moved and nothing closes a connection it need not.
		atCap := tree.server.sendOnItsOwnConnection(t, method, path, padded(route.cap))
		if atCap.Close {
			t.Errorf("%s with a body at exactly its cap closed the connection", route.pattern)
		}
	}
}

// sendOnItsOwnConnection sends one authorized request with a body on a
// connection of its own and reads the whole answer, so hop-by-hop headers and
// whether the agent means to close are visible.
func (ts *testServer) sendOnItsOwnConnection(t *testing.T, method, path, body string) *http.Response {
	t.Helper()
	connection, err := net.DialTimeout("tcp", ts.Addr(), dialTimeout)
	if err != nil {
		t.Fatalf("connect to the agent API: %v", err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	if err := connection.SetDeadline(time.Now().Add(dialTimeout)); err != nil {
		t.Fatalf("set a deadline: %v", err)
	}
	head := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nOrigin: %s\r\n"+
		"Content-Type: application/json\r\nContent-Length: %d\r\n\r\n",
		method, path, ts.Addr(), ts.Token().Secret(), ts.URL(), len(body))
	if _, err := connection.Write([]byte(head + body)); err != nil {
		t.Fatalf("write the request: %v", err)
	}
	built, _ := http.NewRequest(method, "http://x/", nil)
	answer, err := http.ReadResponse(bufio.NewReader(connection), built)
	if err != nil {
		t.Fatalf("%s %s: read the answer: %v", method, path, err)
	}
	if _, err := io.ReadAll(answer.Body); err != nil {
		t.Fatalf("%s %s: read the body: %v", method, path, err)
	}
	_ = answer.Body.Close()
	return answer
}

// Headers over maxHeaderBytes get 431 at any size over it, and the request is
// not acted on (#105). net/http's own enforcement allows 4096 bytes of slack
// and buffers more, so an authorized POST /api/roots whose headers were
// 64 KiB + 1 byte was served and authorized the directory; 128 KiB got 431.
func TestHeadersOverTheCapGet431AtAnySize(t *testing.T) {
	t.Parallel()
	tree := newPipelinesTree(t)
	target := filepath.Join(tree.home, "projects", "delta")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}

	authorize := func(t *testing.T, padding int) response {
		t.Helper()
		want := tree.server.allowed("/api/roots")
		want.method = http.MethodPost
		want.body = `{"path":"` + target + `"}`
		want.headers = http.Header{"Content-Type": {"application/json"}, "X-Padding": {strings.Repeat("p", padding)}}
		return tree.server.do(t, want)
	}

	// Just over the written cap, over it by net/http's slack, and well over
	// both. Every one of them is 431, and none of them authorizes anything.
	for _, padding := range []int{maxHeaderBytes + 1, maxHeaderBytes + 4096, 2 * maxHeaderBytes} {
		answer := authorize(t, padding)
		if answer.Status != tooLargeStatus {
			t.Errorf("headers of about %d bytes answered %d %q, want %d", padding, answer.Status, answer.Body, tooLargeStatus)
		}
		if roots := tree.roots.List(); len(roots) != 1 || roots[0].Path != tree.root {
			t.Fatalf("a request with headers of about %d bytes was acted on: the roots are now %v", padding, roots)
		}
	}

	// Just under it, which is served: the cap is a cap and not a refusal of
	// anything large. The padding leaves room for the request line, the Host,
	// the token and the rest.
	answer := authorize(t, maxHeaderBytes-2048)
	if answer.Status != http.StatusOK {
		t.Fatalf("headers just under the cap answered %d %q, want 200", answer.Status, answer.Body)
	}
	if roots := tree.roots.List(); len(roots) != 2 {
		t.Fatalf("the authorize just under the cap did not take effect: %v", roots)
	}

	// Unauthorized, the same oversized request learns nothing more than the
	// status: no body of the agent's, nothing about the token or the routes.
	unauthorized := request{
		method: http.MethodPost, path: "/api/roots",
		headers: http.Header{"X-Padding": {strings.Repeat("p", maxHeaderBytes+1)}},
	}
	if got := tree.server.do(t, unauthorized); got.Status != tooLargeStatus || got.Body != tooLargeBody {
		t.Errorf("an unauthorized request with oversized headers answered %d %q, want %d %q", got.Status, got.Body, tooLargeStatus, tooLargeBody)
	}
}

// The measurement itself, which is a reconstruction of what net/http read:
// the request line, the Host it moved out of the header map, every name and
// value, and the blank line.
func TestTheHeaderSizeIsMeasuredFromTheWholeRequest(t *testing.T) {
	t.Parallel()

	build := func(padding int) *http.Request {
		r, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:1234/api/health", nil)
		if err != nil {
			t.Fatal(err)
		}
		if padding > 0 {
			r.Header.Set("X-Padding", strings.Repeat("p", padding))
		}
		return r
	}
	if !headersWithinCap(build(0)) {
		t.Error("a request with no headers at all is over the cap")
	}
	if !headersWithinCap(build(maxHeaderBytes - 1024)) {
		t.Error("a request a kilobyte under the cap is over it")
	}
	if headersWithinCap(build(maxHeaderBytes)) {
		t.Error("a request whose one header value is the whole cap is within it, so the name, the request line and the Host are not being counted")
	}
	if headersWithinCap(build(maxHeaderBytes + 1)) {
		t.Error("a request one byte over the cap is within it")
	}

	// Exactly at the bound, from both sides: the largest padding still within
	// the cap, and one byte more. It is searched for rather than computed, so
	// the test does not restate the measurement it is checking.
	at := sort.Search(maxHeaderBytes+1, func(padding int) bool { return !headersWithinCap(build(padding)) }) - 1
	if at <= 0 || at >= maxHeaderBytes {
		t.Fatalf("the largest padding within the cap is %d, which is not a bound inside it", at)
	}
	if !headersWithinCap(build(at)) {
		t.Errorf("a request of exactly the cap (padding %d) is over it", at)
	}
	if headersWithinCap(build(at + 1)) {
		t.Errorf("a request one byte over the cap (padding %d) is within it", at+1)
	}

	// Many headers count as much as one long one.
	many := build(0)
	for i := 0; i < 64; i++ {
		many.Header.Add("X-Padding", strings.Repeat("p", 1024))
	}
	if headersWithinCap(many) {
		t.Error("64 header values of a kilobyte each are within the 64 KiB cap, so repeated values are not being counted")
	}

	// And the Host, which net/http keeps out of the header map: a request
	// whose headers are otherwise at the cap is over it because of the Host.
	host := build(maxHeaderBytes - 128)
	host.Host = strings.Repeat("h", 256)
	if headersWithinCap(host) {
		t.Error("a long Host is not being counted")
	}
}
