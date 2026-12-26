package httpapi

import (
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/channel"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/deploy"
	"github.com/zssvaidar/kpv/agent/internal/generated"
	"github.com/zssvaidar/kpv/agent/internal/importedit"
	"github.com/zssvaidar/kpv/agent/internal/importer"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/replay"
	"github.com/zssvaidar/kpv/agent/internal/sample"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
)

// tokenParameter is the query parameter the session token may arrive in, and
// the one the startup URL carries.
const tokenParameter = "token"

// authorizationHeader and bearerScheme are the preferred way to present the
// token: a header, so it stays out of the browser's address bar, its history
// and any referrer.
const (
	authorizationHeader = "Authorization"
	bearerScheme        = "bearer"
)

// guard is the token and origin check. It wraps a handler rather than being a
// handler, and newHandler is the only thing that builds the served handler, so
// there is no way to register a route that is not behind it.
type guard struct {
	token   Token
	origins *originPolicy
	logger  *slog.Logger
	// address is the agent's own address, 127.0.0.1 and the port the kernel
	// gave it, and it is the only Host a request may carry (#101, host.go).
	// The zero value is no address at all, which every request's Host
	// differs from, so a guard built without one answers nothing: that is
	// the fail-closed direction, and only a test builds one.
	address string
	// channel is the push channel the WebSocket route serves (#5). It rides
	// on the guard because newHandler is handed the guard and the route
	// table, and nothing else: the table's rows are plain handlers with no
	// state behind them, and the two tests that make the checks impossible to
	// forget pin both of those shapes -- newHandler(g, apiRoutes()) is the
	// only expression allowed to be the served handler. So the one object the
	// handler needs is carried by the one object that reaches it.
	//
	// A nil channel means a server with no channel, which answers the route
	// with the same rejection as anything else. Only a test builds one.
	channel *channel.Hub
	// browser is what the directory browsing endpoint reads through (#7),
	// carried here for the same reason the channel is. It is a read-only
	// view: nothing reachable from it writes, and it hands out descriptions,
	// never a path to open. A nil browser answers the route with the same
	// rejection as anything else.
	browser *projectfs.Browser
	// roots is what the project root endpoints authorize and revoke through
	// (#63), carried here for the same reason again. It decides which
	// directory may be a root and hands back strings, never a Guard or a
	// Path. A nil roots answers those routes with the uniform rejection.
	roots *projectfs.Roots
	// pipelines is what the pipeline endpoints list, open and create through
	// (#48), carried here for the same reason again. It answers kinds,
	// locations and JSON, and this package never touches the parsed model it
	// also carries. A nil pipelines answers those routes with the uniform
	// rejection.
	pipelines *catalog.Catalog
	// connections is what the connection endpoints list, create, update and
	// delete through (#24), carried here for the same reason again. It answers
	// summaries without credentials; this package never calls its in-process
	// read. A nil connections answers those routes with the uniform rejection.
	connections *connections.Store
	// workcopies is what the working-copy endpoints list, review, apply,
	// restore and discard through (#43). A nil workcopies answers those
	// routes with the uniform rejection. No route stages.
	workcopies *workcopy.Store
	// generatedFiles is what the generated-files preview and resolve
	// endpoints (#70) show and act through, carrying the codegen
	// examination behind it. A nil generatedFiles answers those routes
	// with the uniform rejection.
	generatedFiles *generated.Store
	// deploy is what the deploy endpoint (#32) runs through. A nil
	// deploy answers that route with the uniform rejection.
	deploy *deploy.Store
	// imports is what the import endpoints (#96) run through. A nil
	// imports answers those routes with the uniform rejection.
	imports *importer.Store
	// importEdits is what the import graph and edit endpoints (#97) run
	// through, and the writer a conflict resolve in an import stages its
	// text through. A nil importEdits answers those routes with the
	// uniform rejection, and such a resolve answers unavailable.
	importEdits *importedit.Store
	// sampler is what the sample endpoints (#26) run through. A nil
	// sampler answers those routes with the uniform rejection.
	sampler *sample.Sampler
	// replay is what the replay endpoint (#29) runs through, carried here
	// for the same reason again. It opens a pipeline through the same
	// catalog, interprets its processing steps in the agent, and reaches
	// no broker, no file and no process at all. A nil replay answers the
	// route with the uniform rejection.
	replay *replay.Store
	// prober is what the connectivity probe route (#25) runs through. A nil
	// prober answers that route with the uniform rejection.
	prober Prober
	// conflicts is what the conflict query and resolve endpoints (#44) run
	// through, and what the apply gate in workcopies.go pre-checks with. A
	// nil conflicts answers those routes with the uniform rejection and
	// gates no apply.
	conflicts *conflicts.Store
}

// wrap returns next behind the checks. Every request, including one that
// matches no route at all, is answered by the rejection below unless it is
// addressed to the agent's own Host and carries the right token and an
// allowed origin.
func (g *guard) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The header cap, ahead of the checks and so ahead of every route
		// (#105). It is not one of the checks and it does not answer like
		// one: it is the limit in maxHeaderBytes, enforced here because
		// net/http's own enforcement of it is not a hard cap, and it says
		// nothing about the token, the origin or which paths exist. See
		// headersWithinCap in server.go for the bound and why it is measured
		// rather than trusted.
		if !headersWithinCap(r) {
			g.logger.Debug("refused a request whose headers are over the cap", "method", r.Method, "path", r.URL.Path)
			rejectHeadersTooLarge(w)
			return
		}
		// All three checks run before any of them is acted on, in the order
		// they are written. Short-circuiting here would make a missing token
		// measurably cheaper than a wrong one and a bad origin cheaper than
		// both, which is the same leak the uniform response below exists to
		// close; `&&` would short-circuit, so the results are computed into
		// variables first and only then combined.
		hostOK := g.addressedToThisAgent(r)
		tokenOK := g.token.matches(presentedToken(r))
		originOK := g.origins.allowsRequest(r)
		if !hostOK || !tokenOK || !originOK {
			// Which of the three failed is deliberately not recorded, not even
			// in the log, so that a log the operator pastes somewhere cannot
			// answer the question the response refuses to.
			g.logger.Debug("rejected a request to the agent API", "method", r.Method, "path", r.URL.Path)
			reject(w)
			return
		}
		// The token has been read, and this is where it stops travelling with
		// the request (#103). See stripToken.
		stripToken(r)
		next.ServeHTTP(w, r)
	})
}

// stripToken removes the token query parameter from the request's URL, which
// the guard has just read and nothing downstream may see.
//
// It exists because of what net/http does with the URL after the guard: a
// request to an unclean path ("//api//connections", "/api/health/..") is
// answered by http.ServeMux with a 301 whose Location it builds from
// r.URL.Path and r.URL.RawQuery, so the token the startup URL carries came
// back in a response header (#103, #46: the token "is never in ... a response
// body or header (Location included)"). Stripping it here fixes that at the
// source rather than at each place a URL could be written out: after this,
// no handler, no redirect and no log line can carry it, because it is not in
// the request any more.
//
// RequestURI is left alone, as net/http sets it: it is the bytes the client
// sent, nothing in this package reads it, and rewriting it would mean a
// handler could not tell what was received. Only r.URL, which is what
// net/http builds answers from, is rewritten.
func stripToken(r *http.Request) {
	if r.URL == nil || r.URL.RawQuery == "" {
		return
	}
	if stripped := withoutTokenParameter(r.URL.RawQuery); stripped != r.URL.RawQuery {
		r.URL.RawQuery = stripped
	}
}

// withoutTokenParameter is a raw query string with every token parameter
// taken out of it, and every other byte of it left exactly as it arrived.
//
// It works on the raw string rather than on url.Values so that re-encoding
// cannot change a query a handler then reads: a pair whose key or value
// net/url would refuse to parse is passed through untouched, and the order of
// what is left is the order it was sent in.
//
// A pair is dropped when net/url reads it as a token parameter, which is
// exactly what presentedToken saw: "%74oken=<secret>" presents the token, so
// it leaves with it. A pair net/url refuses -- a bad escape, or the semicolon
// it has rejected as a separator since Go 1.17 -- is kept as it is, because
// the guard never read a token out of it and no handler sees it either:
// r.URL.Query() drops the same pair.
func withoutTokenParameter(rawQuery string) string {
	pairs := strings.Split(rawQuery, "&")
	kept := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		if values, err := url.ParseQuery(pair); err == nil && values.Has(tokenParameter) {
			continue
		}
		kept = append(kept, pair)
	}
	return strings.Join(kept, "&")
}

// The one rejection every failed check produces.
//
// It is 404 with a fixed body: no detail, no header that varies, and the same
// answer an unauthorized request to a path that does not exist gets. Nothing
// without the token can tell a missing token from a wrong token from a
// disallowed origin from a route that was never there, so an unauthorized
// caller cannot even enumerate the API. A caller holding the token does see
// net/http's own 404 and 405, which is routing, not a check.
//
// 401 with a uniform body would satisfy the same criterion and would be the
// more conventional status; it is not used because it would confirm that
// something is listening and that the path exists, and the agent's job here is
// to say nothing useful to anything that is not the session that owns it.
const (
	rejectionStatus      = http.StatusNotFound
	rejectionBody        = "not found\n"
	rejectionContentType = "text/plain; charset=utf-8"
)

// The answer to a request whose headers are over maxHeaderBytes (#105).
//
// It is 431 rather than the uniform rejection, and deliberately so: net/http
// answers 431 itself for a larger request, before any handler exists, so a
// caller can already learn that there is a header cap. What it could not
// learn, and what this closes, is where the cap is -- and, far worse, that a
// request between the two bounds was *served*. The status is the same one
// net/http would have sent, so the two bounds answer alike; the body says
// nothing about the token, the origin or which paths exist.
const (
	tooLargeStatus = http.StatusRequestHeaderFieldsTooLarge
	tooLargeBody   = "request header fields too large\n"
)

func rejectHeadersTooLarge(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Content-Type", rejectionContentType)
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	// The headers were read in full, but whatever body follows them was not,
	// and a client that sent 64 KiB of headers is not one to keep a connection
	// open for. net/http closes the connection after this answer, as it does
	// after its own 431.
	header.Set("Connection", "close")
	w.WriteHeader(tooLargeStatus)
	_, _ = w.Write([]byte(tooLargeBody))
}

func reject(w http.ResponseWriter) {
	header := w.Header()
	header.Set("Content-Type", rejectionContentType)
	// Nothing about a rejection is worth storing, and no cache may answer for
	// us. Both headers are constants, so they do not distinguish the cases.
	header.Set("Cache-Control", "no-store")
	header.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(rejectionStatus)
	// The error is ignored deliberately: the client hanging up is not
	// something a rejection reports, and there is nothing else to say.
	_, _ = w.Write([]byte(rejectionBody))
}

// presentedToken returns the token a request presents, or "" when it presents
// none. "" is then compared like any other wrong guess, so a request with no
// token takes the same path as a request with the wrong one.
//
// Two places are accepted, and the order matters:
//
//   - Authorization: Bearer <token>, which is where a fetch from the agent's
//     own page puts it.
//   - the token query parameter, which is how the token reaches that page in
//     the first place: the startup URL carries it, and a browser cannot attach
//     a header to a navigation or to a WebSocket handshake (#5).
//
// A malformed Authorization header is not retried as a query parameter: a
// request that presents something has presented it, and falling back would
// turn one bad guess into two.
func presentedToken(r *http.Request) string {
	if presented, ok := bearerToken(r.Header.Values(authorizationHeader)); ok {
		return presented
	}
	return r.URL.Query().Get(tokenParameter)
}

// bearerToken pulls the token out of the Authorization header values. It
// reports false only when there is no Authorization header at all; a header
// that is there but unusable yields "" and true, so it is compared and
// rejected rather than ignored.
func bearerToken(values []string) (string, bool) {
	if len(values) == 0 {
		return "", false
	}
	if len(values) > 1 {
		// More than one Authorization header is not a request to work out the
		// intent of.
		return "", true
	}
	scheme, credentials, found := strings.Cut(values[0], " ")
	if !found || !strings.EqualFold(scheme, bearerScheme) {
		return "", true
	}
	return strings.TrimSpace(credentials), true
}
