// Package httpapi is the agent's local HTTP API: a net/http server bound to
// loopback on an ephemeral port, behind a session token and an origin
// allowlist that every route inherits.
//
// The shape of it, and why:
//
//   - the listener is bound by New, not by Serve, so the port is known before
//     anything can be asked of the server and a caller never has to wait and
//     hope to find out which port it got
//   - the address is 127.0.0.1 and nothing configures that, so the socket is
//     not reachable from another machine even if a firewall is not
//   - the token is minted by New from crypto/rand, fresh for the process, and
//     is written in exactly one place: the startup line the operator reads
//   - the served handler is built once, from a route table, already wrapped in
//     the guard, so a new route cannot be registered outside the checks
//   - the push channel (#5) is a route on that same mux, so a handshake is
//     checked before it is accepted and a refused one answers the same 404 as
//     everything else; internal/channel is what runs a connection once it is
package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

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

// loopbackHost is the only address the agent binds. It is IPv4 loopback
// literally rather than "localhost", which resolves to whatever the host says
// and can include an address that is not loopback at all.
const loopbackHost = "127.0.0.1"

// The timeouts on the server. None of them is left unbounded: a client that
// opens a connection and then stops talking holds a goroutine and a file
// descriptor, and on a loopback socket the only client that behaves that way
// is one that means to.
const (
	// readHeaderTimeout bounds the slowest part to abuse: a client that sends
	// a request line and then dribbles headers forever.
	readHeaderTimeout = 5 * time.Second
	// readTimeout bounds headers plus body.
	readTimeout = 30 * time.Second
	// writeTimeout bounds how long a response may take to write.
	writeTimeout = 30 * time.Second
	// idleTimeout bounds a kept-alive connection between requests.
	idleTimeout = 2 * time.Minute
	// maxHeaderBytes caps the headers a request may carry. net/http's default
	// is 1MB, which is a lot of memory to hand an unauthorized caller.
	//
	// It is not a cap net/http enforces where it is written (#105): the
	// server reads the request line and the headers through a limit of
	// MaxHeaderBytes + 4096 ("bufio slop", Server.initialReadLimitSize), and
	// answers 431 only when that larger limit is hit. So headers of 64 KiB + 1
	// byte were read, parsed and served -- an authorized POST /api/roots with
	// 64 KiB + 1 of headers authorized the directory -- while 128 KiB got 431.
	// The guard enforces the written number itself, with headersWithinCap
	// below; what net/http does above it is unchanged and still the backstop.
	maxHeaderBytes = 64 << 10
)

// headersWithinCap reports whether a request's headers are within
// maxHeaderBytes.
//
// The size is measured from the parsed request rather than counted off the
// wire, because by the time any Go code of ours runs the wire is gone: this
// reconstructs what net/http read, as it would have been written. The request
// line, every header name with each of its values, the Host net/http moved out
// of the header map, and the blank line that ends them.
//
// It is a reconstruction, so it is accurate to a few bytes and not to the
// byte: a name spelled in another case has the same length, but a header sent
// without the space after its colon, or with extra optional whitespace, is
// counted as the canonical spelling. That is good enough for what the cap is
// for -- refusing kilobytes of headers -- and the direction of the error is
// not load-bearing either way, because net/http's own limit, 4096 bytes
// further up, still catches anything this is short of.
func headersWithinCap(r *http.Request) bool {
	// "<method> <target> <proto>\r\n", then "\r\n" for the blank line.
	size := len(r.Method) + len(r.RequestURI) + len(r.Proto) + 2 + 2 + 2
	// Host is not in the header map: net/http reads it into Request.Host.
	if r.Host != "" {
		size += len("Host") + 2 + len(r.Host) + 2
	}
	for name, values := range r.Header {
		for _, value := range values {
			size += len(name) + 2 + len(value) + 2
			if size > maxHeaderBytes {
				return false
			}
		}
	}
	return size <= maxHeaderBytes
}

// Options configures a Server. The zero value is what the agent uses: every
// field is optional, and the two that matter most, the address and the port,
// are deliberately not fields at all.
type Options struct {
	// AllowedOrigins are origins allowed in addition to the server's own,
	// which is always allowed. Each has to be a bare origin, a scheme, a host
	// and a port; a wildcard or a path is a startup failure, not a rule.
	AllowedOrigins []string
	// Logger receives server events. It never receives the token, nor
	// anything a client presented. A nil Logger discards everything.
	Logger *slog.Logger
	// Channel configures the push channel's timings and bounds: how often a
	// peer is pinged, how long a write may take, how far behind a client may
	// fall. The zero value is the channel's documented defaults, which is
	// what the agent runs with; a test sets them small so that it does not
	// have to sit out a real interval. Its Logger is ignored: the channel
	// logs to the server's logger, so there is one log.
	Channel channel.Options
	// Browser is what the directory browsing endpoint reads through: the
	// authorized project roots plus the user's home directory, read-only.
	// The caller owns it and closes it. A nil Browser serves no directory
	// browsing, and the route answers the uniform rejection.
	Browser *projectfs.Browser
	// Roots is what the project root endpoints list, authorize and revoke
	// through (#63). It should be built over the same Browser, so a root
	// authorized here is browsable at once. The caller owns it. A nil Roots
	// serves none of those routes, and they answer the uniform rejection.
	Roots *projectfs.Roots
	// Pipelines is what the pipeline endpoints list, open and create through
	// (#48), built over the same Roots. The caller owns it. A nil Pipelines
	// serves none of those routes, and they answer the uniform rejection.
	Pipelines *catalog.Catalog
	// Connections is what the connection endpoints list, create, update and
	// delete through (#24), whose reference check reads the same catalog. The
	// caller owns it. A nil Connections serves none of those routes, and they
	// answer the uniform rejection.
	Connections *connections.Store
	// Workcopies is what the working-copy endpoints list, review, apply,
	// restore and discard through (#43), built over the same catalog. The
	// caller owns it. A nil Workcopies serves none of those routes, and they
	// answer the uniform rejection.
	Workcopies *workcopy.Store
	// Generated is what the generated-files preview and resolve endpoints
	// (#70) show and act through, built over the same catalog and guard
	// with the wired language generators. The caller owns it. A nil
	// Generated serves none of those routes, and they answer the uniform
	// rejection.
	Generated *generated.Store
	// Deploy is what the deploy endpoint (#32) runs through, built over
	// the same catalog and guard with the wired language generators, the
	// always-on generators, the project namer and the connection
	// environment mapping. The caller owns it. A nil Deploy serves no
	// deploy route, and it answers the uniform rejection.
	Deploy *deploy.Store
	// Import is what the import endpoints (#96) run through, built over
	// the same catalog with the wired language parsers. The caller owns
	// it. A nil Import serves none of those routes, and they answer the
	// uniform rejection.
	Import *importer.Store
	// ImportEdits is what the import graph and edit endpoints (#97) run
	// through, built over the same catalog, importer, working copies and
	// conflict store. The caller owns it. A nil ImportEdits serves neither
	// route, and they answer the uniform rejection.
	ImportEdits *importedit.Store
	// Replay is what the replay endpoint (#29) runs through, built over
	// the same catalog. The caller owns it. A nil Replay serves no
	// replay route, and it answers the uniform rejection.
	Replay *replay.Store
	// Sampler is what the sample endpoints (#26) run through, built over
	// the same connection store. The caller owns it. A nil Sampler serves
	// none of those routes, and they answer the uniform rejection.
	Sampler *sample.Sampler
	// Probe is what the connectivity probe route (#25) runs through, built
	// over the connection store and the agent's private scratch directory.
	// The caller owns it. A nil Probe serves no probe route, and it answers
	// the uniform rejection.
	Probe Prober
	// Conflicts is what the conflict query and resolve endpoints (#44) run
	// through, built over the same catalog with the wired language parsers,
	// and what the apply route pre-checks with. The caller owns it. A nil
	// Conflicts serves none of those routes, which answer the uniform
	// rejection, and gates no apply.
	Conflicts *conflicts.Store
}

// Server is the agent's local HTTP API, bound and ready to serve.
type Server struct {
	token    Token
	listener net.Listener
	address  *net.TCPAddr
	origins  *originPolicy
	channel  *channel.Hub
	http     *http.Server
	logger   *slog.Logger
	deploy   *deploy.Store
}

// New mints a session token, binds the loopback listener on an ephemeral port
// and builds the guarded handler. It does not serve: when it returns, the port
// is already chosen and reportable, and nothing is answering yet.
func New(options Options) (*Server, error) {
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	token, err := NewToken()
	if err != nil {
		return nil, err
	}

	// Port 0 asks the kernel for a free port, so there is no fixed port to
	// collide with another process or with a second agent.
	listener, err := net.Listen("tcp", net.JoinHostPort(loopbackHost, "0"))
	if err != nil {
		return nil, &ServerError{
			Op: "new", Kind: KindBind,
			Message: "the loopback listener could not be bound",
			Err:     err,
		}
	}
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		_ = listener.Close()
		return nil, &ServerError{
			Op: "new", Kind: KindBind,
			Message: "the loopback listener did not report a TCP address",
		}
	}

	origins, err := newOriginPolicy(address.Port, options.AllowedOrigins)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}

	// The channel's own origin check is defence in depth behind the guard's,
	// so it is given the same allowlist; the guard has already refused
	// anything this would, and more.
	channelOptions := options.Channel
	channelOptions.Logger = logger
	channelOptions.AllowedOrigins = origins.origins()
	hub := channel.New(channelOptions)

	g := &guard{token: token, origins: origins, logger: logger, address: address.String(), channel: hub, browser: options.Browser, roots: options.Roots, pipelines: options.Pipelines, connections: options.Connections, workcopies: options.Workcopies, generatedFiles: options.Generated, deploy: options.Deploy, imports: options.Import, importEdits: options.ImportEdits, sampler: options.Sampler, replay: options.Replay, prober: options.Probe, conflicts: options.Conflicts}
	// Deploy progress publishes on this same hub (#32, slice 2): the
	// instance serving channel subscriptions is the one a deploy emits
	// on, wired here because the hub is built here. A nil Deploy wires
	// nothing, as it serves no deploy route.
	if options.Deploy != nil {
		options.Deploy.SetPublisher(deployPublisher{hub: hub})
		// #35: the derivation tick runs for the server's lifetime over the
		// locations the deploy service watches, and stops in Close and
		// Shutdown below.
		options.Deploy.Start()
	}
	server := &Server{
		token:    token,
		listener: listener,
		address:  address,
		origins:  origins,
		channel:  hub,
		logger:   logger,
		deploy:   options.Deploy,
		http: &http.Server{
			Handler: newHandler(g, apiRoutes()),
			// net/http answers OPTIONS * itself, from its own
			// globalOptionsHandler, before it ever calls Handler: an
			// unauthorized OPTIONS * got a 200 with an empty body while every
			// other unauthorized request got the uniform 404, which is
			// exactly the signal the uniform rejection exists to withhold.
			// Disabling it sends OPTIONS * through the guard like anything
			// else. This is the only request shape net/http serves ahead of
			// Handler that it also lets us take back. The two it does not are
			// 400 for a request with no Host, or with two (#101's rule never
			// sees one), and 431 for headers past net/http's own limit; both
			// are answered before a handler could exist, and they distinguish
			// none of the checks from each other. Headers over the written
			// cap but inside that limit are the guard's to answer, which is
			// headersWithinCap above (#105).
			DisableGeneralOptionsHandler: true,
			ReadHeaderTimeout:            readHeaderTimeout,
			ReadTimeout:                  readTimeout,
			WriteTimeout:                 writeTimeout,
			IdleTimeout:                  idleTimeout,
			MaxHeaderBytes:               maxHeaderBytes,
			// The server's own log goes through slog as well, so a connection
			// error cannot reach stderr by a path nothing here controls.
			ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
		},
	}
	logger.Info("the agent API is bound", "address", server.Addr(), "allowedOrigins", origins.origins())
	return server, nil
}

// Addr is the address the server is bound to: 127.0.0.1 and the port the
// kernel chose.
func (s *Server) Addr() string {
	return s.address.String()
}

// Port is the ephemeral port the kernel chose, known as soon as New returns.
func (s *Server) Port() int {
	return s.address.Port
}

// URL is the base URL of the API, without the token.
func (s *Server) URL() string {
	return "http://" + net.JoinHostPort(loopbackHost, strconv.Itoa(s.Port()))
}

// StartupURL is the URL to open: the base URL carrying the session token, so
// that opening it is what hands the token to the browser session.
//
// This is the one place the token is written out. It goes to the operator's own
// terminal on purpose, and never to the logger.
func (s *Server) StartupURL() string {
	query := url.Values{tokenParameter: []string{s.token.Secret()}}
	return s.URL() + "/?" + query.Encode()
}

// Token is the session token. It redacts itself when formatted, so reaching
// the secret takes a deliberate call to Secret.
func (s *Server) Token() Token {
	return s.token
}

// Channel is the push channel behind the WebSocket route: what the agent
// publishes logs and status on, once #34 and #35 produce them. It is the one
// way to reach a connected client, and it is reachable only from inside the
// agent: a client cannot ask it for anything but a subscription.
func (s *Server) Channel() *channel.Hub {
	return s.channel
}

// AllowedOrigins is the origin allowlist, the server's own origin included.
func (s *Server) AllowedOrigins() []string {
	return s.origins.origins()
}

// Serve answers requests on the listener New bound, and blocks until the
// server is shut down or closed. A clean stop is not an error.
func (s *Server) Serve() error {
	err := s.http.Serve(s.listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	if err != nil {
		return &ServerError{Op: "serve", Kind: KindBind, Message: "the agent API stopped serving", Err: err}
	}
	return nil
}

// Shutdown stops the server gracefully: no new connections, and in-flight
// requests get until ctx is done to finish.
func (s *Server) Shutdown(ctx context.Context) error {
	// The deploy service stops with the server: Deploy.Close stops the
	// runtime status tick (#35) and the container log followers (#34),
	// cancelling each and waiting bounded, so a followed compose process is
	// killed with its process group. It comes before the channel closes so
	// a follower's ended event still has a hub to publish on.
	if s.deploy != nil {
		s.deploy.Close()
	}
	// The channel first, and not as a courtesy: a hijacked connection is one
	// net/http has forgotten about, so http.Shutdown neither closes a
	// WebSocket nor waits for one. Without this a shut-down agent would keep
	// every channel client, and its goroutine, until the process exited.
	s.channel.Close()
	if err := s.http.Shutdown(ctx); err != nil {
		return &ServerError{Op: "shutdown", Kind: KindShutdown, Message: "the agent API did not shut down cleanly", Err: err}
	}
	s.logger.Info("the agent API has shut down", "address", s.Addr())
	return nil
}

// Close stops the server at once, dropping anything in flight. It is what a
// test defers and what a failed startup path uses.
func (s *Server) Close() error {
	if s.deploy != nil {
		s.deploy.Close()
	}
	// As in Shutdown: http.Close does not know about a hijacked connection,
	// so the channel is closed here or not at all.
	s.channel.Close()
	if err := s.http.Close(); err != nil {
		return &ServerError{Op: "shutdown", Kind: KindShutdown, Message: "the agent API did not close cleanly", Err: err}
	}
	return nil
}
