package httpapi

import "net/http"

// hostMustBeTheOwnAddress is the Host rule itself, as originRequired is the
// origin rule: the agent answers only a request addressed to its own address.
// The rule, every spelling it refuses and why, is the comment on hostAllowed
// below, which rule_test.go holds the code to.
const hostMustBeTheOwnAddress = true

// hostAllowed reports whether a request's Host may be answered: own is the
// agent's own address, as Server.Addr reports it. It is the rule for a
// request's Host header (#101), and the comment is that rule.
//
// A request is answered only when its Host is exactly the agent's own address,
// the 127.0.0.1 and the ephemeral port it is listening on. Anything else is
// the uniform rejection, whatever else the request carries.
//
// Why there is a rule at all, when the token already exists:
//
//   - DNS rebinding. A page on http://rebind.example:<port>, a name whose
//     answer has been rebound to 127.0.0.1, is same-origin to itself and its
//     GETs reach this socket. Under #58's rule such a GET carries no Origin
//     and carries Sec-Fetch-Site: same-origin, so the origin check accepts it;
//     the token is then the only thing refusing it. The page cannot know the
//     token, so nothing was reachable without this rule either -- but it was
//     one control where the design wants two, and it was the control #58's
//     relaxation leaned on.
//   - The browser puts the name the page used in Host, and it is a forbidden
//     header name, so a page cannot forge it: Host is where a rebound name
//     shows through. The dev proxy in #8 already treats a foreign Host as
//     hostile (packages/web/dev/agent-proxy.ts); the agent did not.
//
// The comparison is exact, byte for byte, and the spellings that are refused
// are refused deliberately rather than overlooked:
//
//   - "localhost:<port>": localhost resolves to whatever the host says, which
//     is why the agent binds 127.0.0.1 literally (loopbackHost, server.go) and
//     why it is not its own origin either (#102, newOriginPolicy). It is not
//     its own Host for the same reason.
//   - another name, a rebound one included, with or without the right port.
//   - the right name on another port: that is a different socket.
//   - no port at all ("127.0.0.1"), which no browser sends to a non-default
//     port and which names port 80.
//   - an IPv6 form ("[::1]:<port>"): the listener is IPv4 loopback, and a
//     second spelling of "loopback" is a second thing to keep in step.
//   - a trailing dot ("127.0.0.1.:<port>"), the absolute-DNS form, which some
//     stacks resolve to the same address and which is not the same string.
//   - two Host values. net/http refuses those itself, before any handler
//     exists ("too many Host headers", answered 400); a request that reaches
//     this rule has one Host or none.
//
// Whether a Host naming an origin in Options.AllowedOrigins is accepted --
// the Vite dev server's, say -- was decided here: no. The allowlist is about
// which page may call, and this rule is about which socket the caller thinks
// it is talking to; they are different questions and sharing one list would
// make the dev server's name an accepted Host in a shipped agent. Nothing
// needs it: the dev proxy forwards to the agent with the agent's own Host
// (forwardedHeaders in packages/web/dev/agent-proxy.ts sets host to
// agent.host), which is why `pnpm dev` and packages/web/dev/dev.test.ts pass
// with this rule as it stands. A deployment that really has to answer another
// name would add an option and a comment of its own, not quietly inherit one.
//
// Fail closed: a Host the request does not carry, or one net/http could not
// make sense of, is refused rather than waved through. An HTTP/1.1 request
// with no Host is 400 from net/http before the handler, as is a request with
// two; an HTTP/1.0 request with none reaches here with an empty Host and is
// refused by this rule, because "" is not the agent's address.
func hostAllowed(host, own string) bool {
	if !hostMustBeTheOwnAddress {
		return true
	}
	// An exact comparison. The agent's address holds no letter, so there is
	// no case to fold, and every spelling that differs from it is one of the
	// cases the rule above refuses.
	return host == own
}

// addressedToThisAgent reports whether r is addressed to the agent's own
// address. It is the one place a request meets the Host rule, and it reads
// r.Host rather than the header, because that is where net/http puts the
// authority of an absolute-form request target too (RFC 7230 section 5.3: a
// Host line is ignored when the target carries one).
func (g *guard) addressedToThisAgent(r *http.Request) bool {
	return hostAllowed(r.Host, g.address)
}
