package httpapi

import (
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

// maxDeployRequestBytes caps a deploy body: a root path and a directory
// name, nothing else. 8192 bytes is the workcopy bodies' cap
// (workcopyCap's precedent in the security suite).
const maxDeployRequestBytes = 8192

// deployWriteTimeout extends the connection's write deadline for this
// one route: a deploy builds and starts, which legitimately takes
// minutes (the compose up entry in internal/process is bounded at
// 10 minutes, its cleanup down at 2), and the server's 30-second write
// timeout would otherwise expire under a healthy build and drop the
// report. 15 minutes covers the up bound, the cleanup bound and the
// mapping and generation before them, with margin. Setting it fails
// quietly where the writer cannot (a test recorder), which changes
// nothing there.
const deployWriteTimeout = 15 * time.Minute

// deployFailure is the whole of a failed deploy request's answer: a
// status, a kind and a fixed sentence.
type deployFailure struct {
	status  int
	message string
}

// deployFailures is what each kind answers. Nothing from an underlying
// error is passed on, and no path but the root and directory the request
// named. A deploy that ran — an environment refusal, a conflict, a
// failed build included — is never answered from this table: its report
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
		"a deploy is already running for this pipeline"},
	DeployErrorKindIo: {http.StatusInternalServerError,
		"the pipeline could not be deployed"},
}

// deployRoute answers POST /api/pipelines/deploy.
func (g *guard) deployRoute() http.HandlerFunc {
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
		report, err := g.deploy.Deploy(r.Context(), location)
		if err != nil {
			g.logger.Debug("a deploy did not run", "kind", string(deploy.KindOf(err)))
			writeDeployError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, deployReportOf(report))
	}
}

// deployStatusRoute answers GET /api/pipelines/deploy?root=&directory=
// (#32, slice 2): the pipeline's running deploy (id, step, tail) or its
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
// slice 2): it cancels the running deploy's context and answers that
// deploy's status as it stood. The finished channel event and report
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

// writeDeployError answers a deploy that never ran from the *deploy.Error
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

// deployReportOf turns the service's report into the deploy answer. The
// output the service redacted is passed through exactly; a step with no
// output carries none here either.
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
	return out
}
