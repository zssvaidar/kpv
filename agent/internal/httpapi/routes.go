package httpapi

import (
	"encoding/json"
	"net/http"

	"github.com/zssvaidar/kpv/agent/internal/version"
)

// route is one route of the local API: a net/http pattern, method included,
// and the handler for it.
//
// Routes are values in a table rather than calls on a mux because of what the
// table makes impossible. newHandler is the only place a mux exists, it builds
// that mux from a table and immediately wraps it in the guard, and the mux
// never escapes. Adding a route means adding a row, and a row cannot be behind
// anything other than the guard.
type route struct {
	pattern string
	handler http.HandlerFunc
}

// apiRoutes is every route the agent serves.
//
// None of them touches the filesystem; these two answer out of memory and out
// of the build. The routes that reach the filesystem are the directory
// browsing endpoint and the project root endpoints, which are not rows here
// (see directoriesPattern and rootsListPattern) and reach it only through the
// projectfs.Browser and projectfs.Roots the guard carries, and the pipeline
// and source file endpoints, which reach it only through the catalog.Catalog
// it carries, and
// the generated-files endpoints, which reach it only through the
// generated.Store it carries, and the connection endpoints, which reach it
// only through the connections.Store it carries, and the working-copy
// endpoints, which reach it only through the workcopy.Store it carries.
func apiRoutes() []route {
	return []route{
		{"GET /api/health", handleHealth},
		{"GET /api/version", handleVersion},
	}
}

// newHandler builds the handler the server serves: a fresh ServeMux carrying
// routes and the channel endpoint, wrapped in the guard. Nothing else in this
// package creates a mux or registers a pattern, so every route and every
// unmatched path is checked.
func newHandler(g *guard, routes []route) http.Handler {
	mux := http.NewServeMux()
	for _, r := range routes {
		mux.Handle(r.pattern, r.handler)
	}
	// The channel is a route on this mux like any other, which is what puts
	// it inside the wrap below: the token and the origin are checked before
	// the handshake is looked at, never after it is accepted. See
	// channelPattern in channel.go for why it is registered here instead of
	// being a row in the table.
	mux.Handle(channelPattern, g.channelRoute())
	// The directory browsing endpoint is registered here for the same reason;
	// see directoriesPattern in directories.go.
	mux.Handle(directoriesPattern, g.directoriesRoute())
	// The project root endpoints (#63), for the same reason again; see
	// rootsListPattern in roots.go.
	mux.Handle(rootsListPattern, g.rootsListRoute())
	mux.Handle(rootsAuthorizePattern, g.rootsAuthorizeRoute())
	mux.Handle(rootsRevokePattern, g.rootsRevokeRoute())
	// The pipeline endpoints (#48, #78), for the same reason again; see
	// pipelinesListPattern in pipelines.go.
	mux.Handle(pipelinesListPattern, g.pipelinesListRoute())
	mux.Handle(pipelinesOpenPattern, g.pipelinesOpenRoute())
	mux.Handle(pipelinesCreatePattern, g.pipelinesCreateRoute())
	mux.Handle(pipelinesSavePattern, g.pipelinesSaveRoute())
	// The source file endpoints (#87), for the same reason again; see
	// sourceReadPattern in sources.go.
	mux.Handle(sourceReadPattern, g.sourceReadRoute())
	mux.Handle(sourceWritePattern, g.sourceWriteRoute())
	// The pipeline files endpoint (#91), for the same reason again; see
	// sourceFilesPattern in sourcefiles.go.
	mux.Handle(sourceFilesPattern, g.sourceFilesRoute())
	// The generated-files endpoints (#70), for the same reason again; see
	// generatedPreviewPattern in generated.go.
	mux.Handle(generatedPreviewPattern, g.generatedPreviewRoute())
	mux.Handle(generatedResolvePattern, g.generatedResolveRoute())
	// The deploy endpoints (#32) and the stop and recreate (#33), for the
	// same reason again; see deployPattern in deploy.go.
	mux.Handle(deployPattern, g.deployRoute())
	mux.Handle(deployStatusPattern, g.deployStatusRoute())
	mux.Handle(deployCancelPattern, g.deployCancelRoute())
	mux.Handle(deployDownPattern, g.deployDownRoute())
	mux.Handle(deployRecreatePattern, g.deployRecreateRoute())
	// The container log snapshot (#34, slice 1), beside them; see logsPattern
	// in logs.go.
	mux.Handle(logsPattern, g.deployLogsRoute())
	// The replay endpoint (#29), for the same reason again; see
	// replayPattern in replay.go.
	mux.Handle(replayPattern, g.replayRoute())
	// The import endpoints (#96), for the same reason again; see
	// importsListPattern in importer.go.
	mux.Handle(importsListPattern, g.importsListRoute())
	mux.Handle(importsDetectPattern, g.importsDetectRoute())
	mux.Handle(importsPattern, g.importsRoute())
	// The import graph and edit endpoints (#97), for the same reason
	// again; see importsGraphPattern in importedit.go.
	mux.Handle(importsGraphPattern, g.importsGraphRoute())
	mux.Handle(importsEditPattern, g.importsEditRoute())
	// The conflict endpoints (#44), for the same reason again; see
	// conflictsQueryPattern in conflicts.go.
	mux.Handle(conflictsQueryPattern, g.conflictsQueryRoute())
	mux.Handle(conflictsResolvePattern, g.conflictsResolveRoute())
	// The connection endpoints (#24), for the same reason again; see
	// connectionsListPattern in connections.go.
	mux.Handle(connectionsListPattern, g.connectionsListRoute())
	mux.Handle(connectionsNamesPattern, g.connectionsNamesRoute())
	mux.Handle(connectionsCreatePattern, g.connectionsCreateRoute())
	mux.Handle(connectionsUpdatePattern, g.connectionsUpdateRoute())
	mux.Handle(connectionsDeletePattern, g.connectionsDeleteRoute())
	// The connectivity probe (#25), for the same reason again; see
	// connectionsProbePattern in connections.go.
	mux.Handle(connectionsProbePattern, g.connectionsProbeRoute())
	// The sample endpoint (#26), for the same reason again; see
	// connectionsSamplePattern in sample.go.
	mux.Handle(connectionsSamplePattern, g.connectionsSampleRoute())
	// The working-copy endpoints (#43), for the same reason again; see
	// workcopiesListPattern in workcopies.go.
	mux.Handle(workcopiesListPattern, g.workcopiesListRoute())
	mux.Handle(workcopyReviewPattern, g.workcopyReviewRoute())
	mux.Handle(workcopyApplyPattern, g.workcopyApplyRoute())
	mux.Handle(workcopyRestorePattern, g.workcopyRestoreRoute())
	mux.Handle(workcopyDiscardPattern, g.workcopyDiscardRoute())
	mux.Handle(workcopySnapshotPattern, g.workcopySnapshotRoute())
	// The saved message set endpoints (#28), for the same reason again; see
	// messagesListPattern in messages.go.
	mux.Handle(messagesListPattern, g.messagesListRoute())
	mux.Handle(messagesSetReadPattern, g.messagesSetReadRoute())
	mux.Handle(messagesSetWritePattern, g.messagesSetWriteRoute())
	mux.Handle(messagesSetDeletePattern, g.messagesSetDeleteRoute())
	return g.wrap(mux)
}

// handleHealth answers that the agent is up. It is the route the page polls,
// so it reads nothing and allocates almost nothing.
func handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]string{"status": "ok"})
}

// handleVersion answers with the agent's build version, the same string the
// startup line prints.
func handleVersion(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]string{"version": version.String()})
}

// writeJSON writes a response body. The value is marshalled before anything is
// written, so a marshalling failure cannot leave a half-written body behind a
// 200; it is also why no handler can accidentally stream a partial answer.
func writeJSON(w http.ResponseWriter, value any) {
	writeJSONStatus(w, http.StatusOK, value)
}

// writeJSONStatus is writeJSON with a status other than 200, which is how the
// directory browsing endpoint answers a request it could not serve.
func writeJSONStatus(w http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		// Nothing in this package marshals anything that can fail, so this is
		// unreachable; it answers with the same empty rejection as everything
		// else rather than describing the problem to a client.
		reject(w)
		return
	}
	body = append(body, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
