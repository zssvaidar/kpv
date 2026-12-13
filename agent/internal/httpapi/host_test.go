// The Host rule (#101): the agent answers only a request addressed to its own
// address, so a page served from a name rebound to 127.0.0.1 is refused by the
// agent itself and not by the token alone.
//
// Every case here presents the right token and an allowed origin, so what is
// being measured is the Host and nothing else. The shapes a hostile page can
// really produce are the interesting ones: a browser writes the name the page
// was served from into Host and a page cannot override it, so a rebinding
// page's requests carry the rebound name.

package httpapi

import (
	"net/http"
	"strings"
	"testing"
)

// otherHosts is every Host that is not the agent's own, each with the token
// and an allowed origin behind it.
func otherHosts(server *testServer) map[string]string {
	port := itoa(server.Port())
	return map[string]string{
		"localhost for 127.0.0.1":    "localhost:" + port,
		"a rebound name":             "rebind.example:" + port,
		"a rebound name, no port":    "rebind.example",
		"the own address, no port":   loopbackHost,
		"the own address, port 80":   loopbackHost + ":80",
		"the own address, next port": loopbackHost + ":" + itoa(otherPortOf(server.Port())),
		"an IPv6 loopback":           "[::1]:" + port,
		"an IPv4-mapped IPv6":        "[::ffff:127.0.0.1]:" + port,
		"a trailing dot":             loopbackHost + ".:" + port,
		"a trailing dot on a name":   "localhost.:" + port,
		"an uppercase name":          "LOCALHOST:" + port,
		"the own origin, not a host": server.URL(),
		"a host with a path":         loopbackHost + ":" + port + "/api",
		"a host with a space":        loopbackHost + ": " + port,
		"the own address twice":      loopbackHost + ":" + port + "," + loopbackHost + ":" + port,
	}
}

// otherPortOf is a port that is not this one.
func otherPortOf(port int) int {
	if port == 65535 {
		return 1024
	}
	return port + 1
}

// The rule, against the running server: every other Host is the uniform
// rejection on every route, and the agent's own Host is served.
func TestARequestToAnotherHostIsRejectedOnEveryRoute(t *testing.T) {
	t.Parallel()
	server := startServer(t, Options{})
	secret := server.Token().Secret()

	routes := apiRoutes()
	if len(routes) == 0 {
		t.Fatal("there are no routes, so this test proves nothing")
	}
	for _, r := range routes {
		_, path := methodAndPathOf(t, r.pattern)
		for name, host := range otherHosts(server) {
			want := server.allowed(path)
			want.host = host
			answer := server.do(t, want)
			if answer.Status != rejectionStatus || answer.Body != rejectionBody {
				t.Errorf("%s with %s (Host %q) was answered %d %q, want the uniform rejection", path, name, host, answer.Status, answer.Body)
			}
		}
		// The control: the same request addressed to the agent's own address.
		if answer := server.do(t, server.allowed(path)); answer.Status != http.StatusOK {
			t.Errorf("%s addressed to the agent's own Host was answered %d, so the rejections above prove nothing: %s", path, answer.Status, answer)
		}
	}

	// And the shape the rule exists for, which the origin check lets through:
	// the rebinding page's own GET carries no Origin and the fetch metadata a
	// browser attaches, and it has the token.
	rebinding := server.pageFetch("/api/health")
	rebinding.host = "rebind.example:" + itoa(server.Port())
	if answer := server.do(t, rebinding); answer.Status != rejectionStatus || answer.Body != rejectionBody {
		t.Errorf("a GET from a rebinding page with the token, no Origin and vouching metadata was answered %d %q, want the uniform rejection", answer.Status, answer.Body)
	}
	// With the own Host the same request is the page's own read, so the
	// rejection above is the Host and not the metadata.
	if answer := server.do(t, server.pageFetch("/api/health")); answer.Status != http.StatusOK {
		t.Errorf("the page's own read was answered %d, so the rejection above proves nothing: %s", answer.Status, answer)
	}

	// Nothing in any of it tells a client which check failed.
	for name, host := range otherHosts(server) {
		want := server.allowed("/api/health")
		want.host = host
		if answer := server.do(t, want); answer != server.do(t, request{path: "/api/does-not-exist"}) {
			t.Errorf("%s is told apart from an unauthorized stranger: %s", name, answer)
		}
	}
	if logged := server.logs.String(); strings.Contains(logged, "rebind.example") {
		t.Errorf("a refused Host reached the log:\n%s", logged)
	}
	if logged := server.logs.String(); strings.Contains(logged, secret) {
		t.Errorf("the token reached the log:\n%s", logged)
	}
}

// The same rule on the channel handshake, which is the request a rebinding
// page would most like to have: a refused upgrade is the same 404.
func TestAChannelHandshakeToAnotherHostIsRejected(t *testing.T) {
	t.Parallel()
	server := startServer(t, Options{})

	for name, host := range otherHosts(server) {
		want := request{
			path: "/api/channel", queryToken: server.Token().Secret(),
			origins: []string{server.URL()}, headers: upgradeHeaders(t), host: host,
		}
		answer := server.do(t, want)
		if answer.Status != rejectionStatus || answer.Body != rejectionBody {
			t.Errorf("a handshake with %s (Host %q) was answered %d %q, want the uniform rejection", name, host, answer.Status, answer.Body)
		}
	}

	// The control: the same handshake addressed to the agent's own address is
	// upgraded, so the rejections above are the Host and not the handshake.
	client := channelClient()
	defer client.CloseIdleConnections()
	ws := server.connect(t, client)
	_ = ws.CloseNow()
}

// A request with no Host at all, and one with two, over raw bytes, because a
// client library will not send either. Both are refused; which of the two
// refuses them is net/http's to decide for the shapes it answers itself, and
// the point of the test is that neither is served.
func TestARequestWithNoHostOrWithTwoIsRefused(t *testing.T) {
	t.Parallel()
	server := startServer(t, Options{})
	address := server.Addr()
	own := server.URL()
	secret := server.Token().Secret()
	authorized := "Authorization: Bearer " + secret + "\r\nOrigin: " + own + "\r\n"

	// HTTP/1.0 with no Host reaches the handler with an empty Host, so this
	// is the agent's own rule refusing it, byte for byte like everything else.
	status, body := rawRequest(t, address, "GET /api/health HTTP/1.0\r\n"+authorized+"Connection: close\r\n\r\n")
	if code := statusCodeOf(t, status); code != rejectionStatus || body != rejectionBody {
		t.Errorf("an HTTP/1.0 request with the token, an allowed origin and no Host was answered %q with body %q, want the uniform rejection", status, body)
	}

	// HTTP/1.1 with no Host, and with two, never reach a handler: net/http
	// answers both 400 out of readRequest ("missing required Host header",
	// "too many Host headers"), as server.go's comment on
	// DisableGeneralOptionsHandler says. They are refused, not served, which
	// is what this asserts; the agent cannot make them its own 404.
	for name, wire := range map[string]string{
		"no Host on HTTP/1.1":                     "GET /api/health HTTP/1.1\r\n" + authorized + "Connection: close\r\n\r\n",
		"two Host headers":                        "GET /api/health HTTP/1.1\r\nHost: " + address + "\r\nHost: rebind.example\r\n" + authorized + "Connection: close\r\n\r\n",
		"two Host headers, the foreign one first": "GET /api/health HTTP/1.1\r\nHost: rebind.example\r\nHost: " + address + "\r\n" + authorized + "Connection: close\r\n\r\n",
		"an empty Host with the token":            "GET /api/health HTTP/1.1\r\nHost: \r\n" + authorized + "Connection: close\r\n\r\n",
	} {
		status, body := rawRequest(t, address, wire)
		code := statusCodeOf(t, status)
		if code >= 200 && code < 300 {
			t.Errorf("%s was answered %q with body %q, a success", name, status, body)
		}
		if strings.Contains(body, secret) {
			t.Errorf("%s was answered a body carrying the token: %q", name, body)
		}
	}
}
