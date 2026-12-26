package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/channel"
	"github.com/zssvaidar/kpv/agent/internal/deploy"
)

// The deploy endpoints (#32): POST /api/pipelines/deploy runs the
// whole operation synchronously — prerequisites, environment,
// generation, one compose up — and answers the report, while the run
// streams over the channel (deployPublisher below, slice 2). Registered
// by newHandler beside the pipeline endpoints, inside the same wrap, and
// goes through the *deploy.Store in Options.Deploy; this package imports
// only that service, never internal/codegen, internal/pipeline or
// internal/process. Every shape it takes and answers is generated from
// schema/deploy.schema.json.
//
// POST changes state, so #58's relaxation does not reach it, as for
// rootsAuthorizePattern.
const deployPattern = "POST /api/pipelines/deploy"

// The status query and cancel (#32, slice 2): GET answers the running
// or last deploy's state (the channel has no replay, so this is how a
// late subscriber reconciles), POST /cancel cancels the running
// deploy's context. Both patterns are method+path on the same path as
// the deploy POST, beside it in newHandler.
const deployStatusPattern = "GET /api/pipelines/deploy"
const deployCancelPattern = "POST /api/pipelines/deploy/cancel"

// The stop and the recreate (#33): each takes the deploy POST's body,
// runs one operation of the same service under the same one-at-a-time
// claim, and answers the same report. The status query above and the
// cancel route serve them as they serve a deploy. They change state, so
// #58's relaxation does not reach them either.
const deployDownPattern = "POST /api/pipelines/down"
const deployRecreatePattern = "POST /api/pipelines/recreate"

// maxDeployRequestBytes caps a deploy body: a root path and a directory
// name, nothing else. 8192 bytes is the workcopy bodies' cap
// (workcopyCap's precedent in the security suite).
const maxDeployRequestBytes = 8192

// deployWriteTimeout extends the connection's write deadline for the
// deploy, down and recreate routes: each runs compose, which legitimately
// takes minutes, and the server's 30-second write timeout would otherwise
// expire under a healthy run and drop the report. 20 minutes covers the
// longest of them, a recreate: 2 minutes for its down and 10 for its up
// (the bounds in internal/process), 3 for the cleanup (the service's own
// bound), and the prerequisites, mapping and generation before them, with
// margin. Setting it fails quietly where the writer cannot (a test
// recorder), which changes nothing there.
const deployWriteTimeout = 20 * time.Minute

// deployFailure is the whole of a failed request's answer: a
// status, a kind and a fixed sentence.
type deployFailure struct {
	status  int
	message string
}

// deployFailures is what each kind answers. Nothing from an underlying
// error is passed on, and no path but the root and directory the request
// named. An operation that ran — an environment refusal, a conflict, a
// failed down or a failed build included — is never answered from this table: its report
// is the answer, at 200.
var deployFailures = map[DeployErrorKind]deployFailure{
	DeployErrorKindInvalid: {http.StatusBadRequest,
		"name a listed root and its pipeline directory"},
	DeployErrorKindNotAuthorized: {http.StatusForbidden,
		"this is not an authorized project directory"},
	DeployErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable"},
	DeployErrorKindNotFound: {http.StatusNotFound,
		"there is no pipeline in this directory"},
	DeployErrorKindUnreadable: {http.StatusUnprocessableEntity,
		"this pipeline.yaml could not be read"},
	DeployErrorKindUnavailable: {http.StatusServiceUnavailable,
		"no generator is wired for this pipeline's language yet"},
	DeployErrorKindPrerequisites: {http.StatusServiceUnavailable,
		"Docker and Compose v2 are needed to deploy, and they are not both available"},
	DeployErrorKindBusy: {http.StatusConflict,
		"a deploy, stop or recreate is already running for this pipeline"},
	DeployErrorKindUnsupported: {http.StatusUnprocessableEntity,
		"host networking works only on Linux: choose Docker (bridge) networking for this pipeline"},
	DeployErrorKindIo: {http.StatusInternalServerError,
		"this could not be done for the pipeline"},
}

// deployRoute answers POST /api/pipelines/deploy.
func (g *guard) deployRoute() http.HandlerFunc {
	return g.deployOperation("deploy", (*deploy.Store).Deploy)
}

// deployDownRoute answers POST /api/pipelines/down (#33).
func (g *guard) deployDownRoute() http.HandlerFunc {
	return g.deployOperation("down", (*deploy.Store).Down)
}

// deployRecreateRoute answers POST /api/pipelines/recreate (#33).
func (g *guard) deployRecreateRoute() http.HandlerFunc {
	return g.deployOperation("recreate", (*deploy.Store).Recreate)
}

// deployOperation is the one body of those three handlers: the request's
// location, the write deadline, then the service's operation under the
// request's context, answered as its report or its error. name is the
// operation's word in the log line.
func (g *guard) deployOperation(name string, run func(*deploy.Store, context.Context, catalog.Location) (*deploy.Report, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.deploy == nil {
			reject(w)
			return
		}
		location, ok := readDeployRequest(w, r)
		if !ok {
			writeDeployError(w, &deploy.Error{Kind: deploy.KindInvalid})
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(deployWriteTimeout))
		report, err := run(g.deploy, r.Context(), location)
		if err != nil {
			g.logger.Debug("a "+name+" did not run", "kind", string(deploy.KindOf(err)))
			writeDeployError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, deployReportOf(report))
	}
}

// deployStatusRoute answers GET /api/pipelines/deploy?root=&directory=
// (#32, slice 2): the pipeline's running operation (id, step, tail) or its
// last finished report, from the service's in-memory state. Failures
// are the deploy kinds the location settles, as for the POST.
func (g *guard) deployStatusRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.deploy == nil {
			reject(w)
			return
		}
		location, ok := readOpenQuery(r)
		if !ok {
			writeDeployError(w, &deploy.Error{Kind: deploy.KindInvalid})
			return
		}
		status, err := g.deploy.Status(r.Context(), location)
		if err != nil {
			g.logger.Debug("a deploy status was not answered", "kind", string(deploy.KindOf(err)))
			writeDeployError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, deployStatusOf(status))
	}
}

// deployCancelRoute answers POST /api/pipelines/deploy/cancel (#32,
// slice 2): it cancels the running deploy's, stop's or recreate's context
// and answers that run's status as it stood. The finished channel event and report
// are the confirmation; with nothing running the answer is notFound.
func (g *guard) deployCancelRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.deploy == nil {
			reject(w)
			return
		}
		location, ok := readDeployRequest(w, r)
		if !ok {
			writeDeployError(w, &deploy.Error{Kind: deploy.KindInvalid})
			return
		}
		status, err := g.deploy.Cancel(r.Context(), location)
		if err != nil {
			g.logger.Debug("a deploy cancel was not answered", "kind", string(deploy.KindOf(err)))
			writeDeployError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, deployStatusOf(status))
	}
}

// deployStatusOf turns the service's status into the wire shape. The
// tail is never nil (it marshals as []), the step rides exactly with
// running, and the report goes through the one conversion the POST
// uses, so the status a late subscriber reconciles from is the report
// the finished event carried. derivedAt is the derivation's own time,
// sent as it is and never made up here: every Status and Cancel answer
// carries one. An empty state still falls back to unknown.
func deployStatusOf(status *deploy.Status) DeployStatus {
	state := status.Runtime.State
	if state == "" {
		state = deploy.StateUnknown
	}
	out := DeployStatus{
		Running:   status.Running,
		Tail:      append([]string{}, status.Tail...),
		State:     DeployRuntimeState(state),
		DerivedAt: status.Runtime.DerivedAt,
	}
	if status.Runtime.Reason != "" {
		reason := DeployStatusReason(status.Runtime.Reason)
		out.Reason = &reason
	}
	if status.Runtime.ExitCode != nil {
		exitCode := *status.Runtime.ExitCode
		out.ExitCode = &exitCode
	}
	if status.DeployID != "" {
		deployID := status.DeployID
		out.DeployID = &deployID
	}
	if status.Running && status.Step != "" {
		step := DeployStepName(status.Step)
		out.Step = &step
	}
	if !status.Running && status.Report != nil {
		report := deployReportOf(status.Report)
		out.Report = &report
	}
	return out
}

// deployPublisher backs deploy's Publisher seam with the channel hub
// this server serves (#32, slice 2; #35 adds status): every event becomes
// one deploy message for its pipeline only, payload {event, deployId,
// seq, step?, status?, stream?, lines?, report?} per channel.schema.json,
// the report converted by deployReportOf so the finished payload and the
// POST answer are one shape; every changed runtime status becomes one
// status message with payload {state, reason?, exitCode?, derivedAt}.
// Publish never blocks (the hub's contract), which is what keeps the
// deploy sink non-blocking and the derivation tick off the hub's queue.
type deployPublisher struct {
	hub *channel.Hub
}

func (p deployPublisher) PublishDeploy(pipelineID string, event deploy.Event) {
	payload := channel.ChannelPayload{
		"event":    event.Event,
		"deployId": event.DeployID,
		"seq":      event.Seq,
	}
	if event.Step != "" {
		payload["step"] = string(event.Step)
	}
	if event.Status != "" {
		payload["status"] = event.Status
	}
	if event.Stream != "" {
		payload["stream"] = event.Stream
	}
	if len(event.Lines) > 0 {
		payload["lines"] = event.Lines
	}
	if event.Report != nil {
		payload["report"] = deployReportOf(event.Report)
	}
	p.hub.Publish(channel.ChannelMessage{
		Kind:       channel.ChannelMessageKindDeploy,
		PipelineID: channel.PipelineID(pipelineID),
		Payload:    payload,
	})
}

// Subscribed answers deploy's Publisher from the hub: whether a connection
// is subscribed to the pipeline now. The hub holds its lock only for the
// map walk, so this does not block on a client.
func (p deployPublisher) Subscribed(pipelineID string) bool {
	return p.hub.Subscribed(channel.PipelineID(pipelineID))
}

func (p deployPublisher) PublishStatus(pipelineID string, status deploy.RuntimeStatus) {
	payload := channel.ChannelPayload{
		"state":     string(status.State),
		"derivedAt": status.DerivedAt.UTC().Format(time.RFC3339),
	}
	if status.Reason != "" {
		payload["reason"] = string(status.Reason)
	}
	if status.ExitCode != nil {
		payload["exitCode"] = *status.ExitCode
	}
	p.hub.Publish(channel.ChannelMessage{
		Kind:       channel.ChannelMessageKindStatus,
		PipelineID: channel.PipelineID(pipelineID),
		Payload:    payload,
	})
}

// deployFields are the deploy request's fields, each given at most once
// and spelled exactly so. root is required; directory is left out for a
// root that is itself the pipeline.
var deployFields = []string{"root", "directory"}

// readDeployRequest reads a DeployRequest body, or false for anything
// that is not exactly one: a Content-Type other than application/json, a
// body over maxDeployRequestBytes or not UTF-8, anything but one JSON
// object, a key that is not one of deployFields exactly (a key that
// matches one only ignoring case is refused), a key given twice, root
// missing or empty or not a string, or directory given empty or not a
// string. Those shape failures are invalid, for a request that never
// ran; what the location means against the roots store is the deploy's
// to answer.
func readDeployRequest(w http.ResponseWriter, r *http.Request) (catalog.Location, bool) {
	body, ok := readJSONBody(w, r, maxDeployRequestBytes)
	// A lone surrogate escape anywhere is invalid, refused from the
	// bytes here as the pipeline create route refuses it (pipelines.go):
	// encoding/json has already replaced one with U+FFFD by the time a
	// decoded string could be checked, and U+FFFD is a name a directory
	// may legitimately hold.
	if !ok || holdsLoneSurrogateEscape(body) {
		return catalog.Location{}, false
	}
	known := map[string]bool{}
	for _, field := range deployFields {
		known[field] = true
	}
	fields, ok := readObjectFields(body, known)
	if !ok {
		return catalog.Location{}, false
	}
	byName := fieldsByName(fields)
	rootRaw, hasRoot := byName["root"]
	if !hasRoot {
		return catalog.Location{}, false
	}
	root, isString := stringValue(rootRaw)
	if !isString || root == "" {
		return catalog.Location{}, false
	}
	location := catalog.Location{Root: root}
	if directoryRaw, hasDirectory := byName["directory"]; hasDirectory {
		directory, isString := stringValue(directoryRaw)
		if !isString || directory == "" {
			return catalog.Location{}, false
		}
		location.Directory = directory
	}
	return location, true
}

// writeDeployError answers an operation that never ran from the *deploy.Error
// err is: its kind's status and sentence, the root's reason for
// rootUnavailable, and the prerequisites' sentences for prerequisites.
func writeDeployError(w http.ResponseWriter, err error) {
	var fault *deploy.Error
	if !errors.As(err, &fault) {
		fault = &deploy.Error{Kind: deploy.KindIO}
	}
	kind := DeployErrorKind(fault.Kind)
	failure, known := deployFailures[kind]
	if !known {
		kind = DeployErrorKindIo
		failure = deployFailures[kind]
	}
	answer := DeployError{Error: kind, Message: failure.message}
	if kind == DeployErrorKindRootUnavailable {
		reason := DeployRootReason(rootReasonOf(string(fault.Reason)))
		answer.Reason = &reason
	}
	if kind == DeployErrorKindPrerequisites && len(fault.Sentences) > 0 {
		answer.Sentences = append([]string(nil), fault.Sentences...)
	}
	writeJSONStatus(w, failure.status, answer)
}

// deployReportOf turns the service's report into the wire answer. The
// output the service redacted is passed through exactly; a step with no
// output carries none here either. The networking a deploy or recreate
// reports is carried with its translations always a list, empty when
// there are none; a stop's report has none and carries none.
func deployReportOf(report *deploy.Report) DeployReport {
	findings := make([]DeployFinding, 0, len(report.Findings))
	for _, finding := range report.Findings {
		converted := DeployFinding{
			Level:   DeployFindingLevel(finding.Level),
			Kind:    DeployFindingKind(finding.Kind),
			Message: finding.Message,
		}
		if finding.BlockID != nil {
			blockID := *finding.BlockID
			converted.BlockID = &blockID
		}
		findings = append(findings, converted)
	}
	out := DeployReport{
		Steps:    make([]DeployStep, 0, len(report.Steps)),
		Findings: findings,
	}
	for _, step := range report.Steps {
		converted := DeployStep{
			Step:   DeployStepName(step.Step),
			Status: DeployStepStatus(step.Status),
		}
		if step.Output != "" {
			output := step.Output
			converted.Output = &output
		}
		out.Steps = append(out.Steps, converted)
	}
	if report.Problem != nil {
		problem := &DeployProblem{Kind: DeployProblemKind(report.Problem.Kind)}
		if len(report.Problem.Paths) > 0 {
			paths := make([]DeployGeneratedPath, 0, len(report.Problem.Paths))
			for _, path := range report.Problem.Paths {
				paths = append(paths, DeployGeneratedPath(path))
			}
			problem.Paths = paths
		}
		if report.Problem.Generator != "" {
			generator := report.Problem.Generator
			problem.Generator = &generator
		}
		if report.Problem.Variable != "" {
			variable := report.Problem.Variable
			problem.Variable = &variable
		}
		if report.Problem.BlockID != "" {
			blockID := report.Problem.BlockID
			problem.BlockID = &blockID
		}
		if report.Problem.Connection != "" {
			connection := report.Problem.Connection
			problem.Connection = &connection
		}
		if report.Problem.ProcessKind != "" {
			processKind := report.Problem.ProcessKind
			problem.ProcessKind = &processKind
		}
		out.Problem = problem
	}
	if report.Networking != nil {
		networking := &DeployNetworking{
			Mode:         DeployNetworkingMode(report.Networking.Mode),
			Translations: make([]DeployTranslation, 0, len(report.Networking.Translations)),
		}
		for _, translation := range report.Networking.Translations {
			networking.Translations = append(networking.Translations, DeployTranslation{
				BlockID: translation.BlockID, From: translation.From, To: translation.To,
			})
		}
		out.Networking = networking
	}
	return out
}
