// Package deploy is the deploy operation (#32) and, since #33, the stop
// and the recreate beside it. Deploy is prerequisites, the pipeline's
// connection environment, generation, and one `docker compose up -d
// --build` — with a best-effort compose down cleanup when the up fails.
// Recreate is the same with one `docker compose down` before the up.
// Down is that compose down alone. Each is answered as one final report.
// Since slice 2 a run also streams: each step's progress and the compose
// runs' redacted, coalesced output lines are published through the
// Publisher httpapi backs with the channel hub as they happen
// (stream.go), one operation per location at a time whichever of the
// three it is, with a status query and a cancel route over the same
// in-memory state. The POST still answers the final report
// synchronously, its steps' output the bounded redacted tail of each
// run.
//
// It is modelled on internal/generated's Store: it opens the pipeline
// through the catalog, resolves its directory through the guard, selects
// the runtime generator its language wires plus the always-on generators
// (compose and the image generator) the factory cmd/agent
// supplies for its location, and imports no generator or parser
// package — cmd/agent hands it generator values, a parser per language,
// the compose package's ProjectName as a func, and the connectionenv
// mapping. httpapi holds a *Store in Options.Deploy and imports only
// this package of the pieces here.
//
// The steps, in order, each named in the report: prerequisites
// (prereq.Check; Docker and Compose v2 must be available), validation
// (predeploy.Check over the opened pipeline document, the connection
// refusals connectionenv.Mapping.Check answers without reading the .env,
// and each custom-code file read through the catalog and parsed, never
// run; an error finding stops before the environment is written or
// anything is generated and is reported as problem validationFailed with
// the findings, while a warning rides along), environment
// (connectionenv.Apply, whose refusal stops before anything is generated
// or built; a run canceled by then fails here before the write),
// generate (codegen.Run; a conflict or a
// generator failure stops before anything is built or started), down (a
// recreate only: compose down of the running container, whose failure
// stops before the up), up (the one compose call, which builds through
// the compose file's build section then starts), and cleanup (compose
// down, only after a failed up, under a fresh bounded context). A stop's
// report has the down step and no other.
//
// The network mode (#45) is the pipeline's runtimeConfiguration.networkMode,
// read once per run from the opened model into the plan, so the .env and the
// Compose file generation writes cannot disagree. A deploy or recreate
// report carries it as Networking, with every bootstrap address the
// environment step wrote differently from the connection. Host mode on an
// agent that does not run on Linux is KindUnsupported before anything is
// written. In host mode a good up, or the cleanup after a failed one, is
// followed by the removal of the bridge network an earlier docker-mode
// deploy left (process.RemoveProjectNetwork); its failure is logged by kind
// and changes nothing in the report.
package deploy

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"sync"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/predeploy"
	"github.com/zssvaidar/kpv/agent/internal/prereq"
	"github.com/zssvaidar/kpv/agent/internal/process"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// LanguageGenerator is one wired generator for one pipeline language,
// paired explicitly as internal/generated pairs them.
type LanguageGenerator struct {
	Language  pipeline.Language
	Generator codegen.Generator
}

// LanguageParser is one wired parser for one pipeline language, paired
// explicitly as internal/conflicts pairs them, so this package imports no
// parser package. Validation parses each custom-code file with the parser
// of its pipeline's language.
type LanguageParser struct {
	Language pipeline.Language
	Parser   *parser.Parser
}

// GeneratorFactory makes the language-agnostic generators for one
// pipeline location, as internal/generated's does: compose (#21) bound
// to its location and the image generator (#20) beside it.
type GeneratorFactory func(location catalog.Location) []codegen.Generator

// ProjectNamer names a pipeline's Compose project. cmd/agent wires
// internal/codegen/compose's ProjectName, the one naming helper (#21):
// deploy consumes it and never re-derives or sanitizes a name itself.
type ProjectNamer func(root, directory, pipelineID string) string

// StepName names one step of a deploy, a stop or a recreate.
type StepName string

// The step names, in a recreate's running order. A deploy has every one
// but down; a stop has down alone.
const (
	StepPrerequisites StepName = "prerequisites"
	StepValidation    StepName = "validation"
	StepEnvironment   StepName = "environment"
	StepGenerate      StepName = "generate"
	StepDown          StepName = "down"
	StepUp            StepName = "up"
	StepCleanup       StepName = "cleanup"
)

// The steps of each operation, in running order: what its report lists.
// A recreate is a deploy with a down before its up.
var (
	deploySteps = []StepName{
		StepPrerequisites, StepValidation, StepEnvironment, StepGenerate, StepUp, StepCleanup,
	}
	recreateSteps = []StepName{
		StepPrerequisites, StepValidation, StepEnvironment, StepGenerate, StepDown, StepUp, StepCleanup,
	}
	downSteps = []StepName{StepDown}
)

// StepStatus is what happened to one step.
type StepStatus string

// The step statuses.
const (
	StatusOK      StepStatus = "ok"
	StatusFailed  StepStatus = "failed"
	StatusSkipped StepStatus = "skipped"
)

// Step is one step's outcome. Output is present only on the steps that
// run compose — down, up and cleanup — and only when that run wrote
// anything: its bounded redacted tail (stream.go's tailBound), its lines
// joined, with every resolved credential value replaced by
// [redacted]. It is never logged.
type Step struct {
	Step   StepName
	Status StepStatus
	Output string
}

// ProblemKind says why an operation that ran did not complete cleanly. The
// values are schema/deploy.schema.json's DeployProblemKind.
type ProblemKind string

const (
	// ProblemValidationFailed stops a deploy at validation (#36): the
	// pre-deploy check found at least one error-level finding, listed in
	// the report's Findings. Nothing was written, generated or built; the
	// problem names no paths or other field.
	ProblemValidationFailed ProblemKind = "validationFailed"
	// ProblemConflicts stops a deploy at generate: hand-edited or
	// otherwise conflicting generated files, listed in Paths. Nothing
	// was built or started; the environment write stands.
	ProblemConflicts ProblemKind = "conflicts"
	// ProblemGeneratorFailed is a generator error inside codegen.Run,
	// before anything was built. Generator names it.
	ProblemGeneratorFailed ProblemKind = "generatorFailed"
	// ProblemGenerateFailed is any other generation failure: refused
	// generator paths (in Paths), a manifest or generated/ problem, a
	// guard refusal or a write that failed part-way. Nothing was built.
	ProblemGenerateFailed ProblemKind = "generateFailed"
	// ProblemEnvironmentRefused is connectionenv.Apply refusing on what
	// needs the .env or changed since validation: it names the variable,
	// block and connection it is about (each when the refusal has one)
	// and never a value. A run canceled after validation and before the
	// write is this kind too, with no field. Nothing was generated.
	ProblemEnvironmentRefused ProblemKind = "environmentRefused"
	// ProblemUpFailed is the compose up run failing, ProcessKind saying
	// how in process's own kind words (exited, canceled, timedOut,
	// outputTooLarge, ...). The cleanup down ran before this answers.
	ProblemUpFailed ProblemKind = "upFailed"
	// ProblemDownFailed is the compose down run of a stop or a recreate
	// failing, ProcessKind saying how as for upFailed. The container may
	// still run. A recreate stopped there: nothing was built or started.
	ProblemDownFailed ProblemKind = "downFailed"
)

// Problem is why an operation did not complete cleanly. Each optional field
// rides with exactly one kind (see the schema): Paths with conflicts and
// generateFailed, Generator with generatorFailed, Variable/BlockID/
// Connection with environmentRefused, ProcessKind with upFailed and
// downFailed.
type Problem struct {
	Kind        ProblemKind
	Paths       []string
	Generator   string
	Variable    string
	BlockID     string
	Connection  string
	ProcessKind string
}

// Finding is one pre-deploy validation finding (#36), as
// internal/predeploy reports it.
type Finding = predeploy.Finding

// Report is an operation's answer whenever it ran: every step of that
// operation in order, the pre-deploy validation's findings (always
// present, empty when clean and for a stop, which validates nothing),
// its problem when it did not complete cleanly, and the network it ran
// in — on every deploy and recreate report, nil on a stop's.
type Report struct {
	Steps      []Step
	Findings   []Finding
	Problem    *Problem
	Networking *Networking
}

// Translation is one bootstrap address the environment step wrote
// differently from how the connection holds it. An address is not a
// credential; it is still never logged.
type Translation = connectionenv.Translation

// Networking is the network mode a deploy or recreate ran in and what the
// environment step translated for it. Translations is never nil: empty
// when nothing was translated, always in host mode, and when the run
// stopped before the .env was written.
type Networking struct {
	Mode         connectionenv.NetworkMode
	Translations []Translation
}

// newReport is the report an operation starts from: its steps in order,
// each skipped until it runs, and no findings.
func newReport(steps []StepName) *Report {
	report := &Report{Steps: make([]Step, 0, len(steps)), Findings: []Finding{}}
	for _, step := range steps {
		report.Steps = append(report.Steps, Step{Step: step, Status: StatusSkipped})
	}
	return report
}

// set records what happened to step and answers its row, nil when the
// operation has no such step.
func (r *Report) set(step StepName, status StepStatus) *Step {
	for i := range r.Steps {
		if r.Steps[i].Step == step {
			r.Steps[i].Status = status
			return &r.Steps[i]
		}
	}
	return nil
}

// cleanupTimeout bounds the fresh context a cleanup down runs under. The
// down entry itself times out at 2 minutes in process's table; this is
// that bound plus the margin for the run to be classified, so the
// process timeout, not this context, is what ends a hung down.
const cleanupTimeout = 3 * time.Minute

// Store deploys, stops and recreates pipelines. It is safe for
// concurrent use; codegen's per-directory lock serializes generation for
// one pipeline directory. One operation per location runs at a time
// (stream.go's single flight): a concurrent Deploy, Down or Recreate for
// the same location is KindBusy before anything is looked at.
type Store struct {
	catalog     *catalog.Catalog
	guard       *projectfs.Guard
	generators  map[pipeline.Language]codegen.Generator
	parsers     map[pipeline.Language]*parser.Parser
	alwaysOn    GeneratorFactory
	projectName ProjectNamer
	environment *connectionenv.Mapping
	logger      *slog.Logger
	// platform is the GOOS the agent runs on, runtime.GOOS from New; the
	// package's own tests set it. Host networking is refused off linux.
	platform string

	mu           sync.Mutex
	publisher    Publisher
	logPublisher LogPublisher
	states       map[catalog.Location]*runState
	records      map[catalog.Location]*locationRecord
	published    map[string]RuntimeStatus
	interval     time.Duration
	started      bool
	closed       bool
	tickCancel   context.CancelFunc
	tickDone     chan struct{}
	followers    map[catalog.Location]*follower
	baseCtx      context.Context
	baseCancel   context.CancelFunc
}

// SetPublisher wires where deploy events go (#32, slice 2). httpapi
// calls it from New with the one channel hub its server serves, so the
// hub instance delivering subscriptions is the one publishing deploys.
// Until it is called — a test's store, an embedding that never serves
// the channel — deploys run unpublished: the status query still answers
// from the same in-memory state.
func (s *Store) SetPublisher(publisher Publisher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publisher = publisher
	if logPublisher, ok := publisher.(LogPublisher); ok {
		s.logPublisher = logPublisher
	} else {
		s.logPublisher = nil
	}
}

// New returns the store over the catalog pipelines are opened through,
// the guard directories are resolved through, the language-generator
// pairs and always-on factory selection runs, the language-parser pairs
// validation parses custom code with, the project namer, and the
// connection environment mapping. Nil or duplicated wiring is a startup
// failure (kind invalid), as generated.New refuses its wiring, and so is
// a wired generator language with no parser: validation could otherwise
// skip a pipeline's custom code without saying so. A parser for a
// language with no generator is allowed. A nil logger discards
// everything.
func New(pipelines *catalog.Catalog, guard *projectfs.Guard, languages []LanguageGenerator, parsers []LanguageParser, alwaysOn GeneratorFactory, projectName ProjectNamer, environment *connectionenv.Mapping, logger *slog.Logger) (*Store, error) {
	if pipelines == nil || guard == nil || len(languages) == 0 || alwaysOn == nil || projectName == nil || environment == nil {
		return nil, &Error{Kind: KindInvalid}
	}
	generators := make(map[pipeline.Language]codegen.Generator, len(languages))
	for _, pair := range languages {
		if pair.Language == "" || pair.Generator == nil {
			return nil, &Error{Kind: KindInvalid}
		}
		if _, duplicate := generators[pair.Language]; duplicate {
			return nil, &Error{Kind: KindInvalid}
		}
		generators[pair.Language] = pair.Generator
	}
	parsersByLanguage := make(map[pipeline.Language]*parser.Parser, len(parsers))
	for _, pair := range parsers {
		if pair.Language == "" || pair.Parser == nil {
			return nil, &Error{Kind: KindInvalid}
		}
		if _, duplicate := parsersByLanguage[pair.Language]; duplicate {
			return nil, &Error{Kind: KindInvalid}
		}
		parsersByLanguage[pair.Language] = pair.Parser
	}
	for language := range generators {
		if _, ok := parsersByLanguage[language]; !ok {
			return nil, &Error{Kind: KindInvalid}
		}
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Store{
		catalog: pipelines, guard: guard, generators: generators, parsers: parsersByLanguage, alwaysOn: alwaysOn,
		projectName: projectName, environment: environment, logger: logger, platform: runtime.GOOS,
		states: map[catalog.Location]*runState{}, records: map[catalog.Location]*locationRecord{},
		published: map[string]RuntimeStatus{}, interval: statusInterval,
		followers: map[catalog.Location]*follower{}, baseCtx: baseCtx, baseCancel: baseCancel,
	}, nil
}

// Close ends everything the store runs in the background: the runtime
// status tick (#35) and every container log follower (#34), which ends as
// stopped. It marks the store closed first, so no tick and no follower
// starts afterwards, then cancels all of them and waits: for the tick to
// return, and then for the followers, which get followerStopTimeout in
// total once the tick has returned. It is safe before Start and more than
// once; a later call returns at once.
func (s *Store) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	tickCancel, tickDone := s.tickCancel, s.tickDone
	recs := make([]*follower, 0, len(s.followers))
	for _, rec := range s.followers {
		recs = append(recs, rec)
	}
	s.mu.Unlock()

	// The reason is requested before anything is cancelled, so a follower
	// ends as stopped and not as failed.
	for _, rec := range recs {
		rec.requestStop(logReasonStopped)
	}
	s.baseCancel()
	if tickCancel != nil {
		tickCancel()
	}
	if tickDone != nil {
		<-tickDone
	}
	deadline := time.Now().Add(followerStopTimeout)
	for _, rec := range recs {
		timer := time.NewTimer(max(0, time.Until(deadline)))
		select {
		case <-rec.done:
		case <-timer.C:
			s.logger.Debug("a log follower did not stop in time", "reason", logReasonStopped)
		}
		timer.Stop()
	}
}

// located is one opened pipeline: its document, the pipeline directory
// resolved through the guard, its environment plan, its Compose project
// name, and — from locate only — the generators selected for it.
type located struct {
	document   *catalog.Document
	dir        projectfs.Path
	generators []codegen.Generator
	plan       connectionenv.Plan
	project    string
}

// open opens the pipeline at location, resolves its directory through
// the guard, and names its project and plan: all a stop needs, so a
// pipeline that could not be deployed as it stands can still be stopped.
// It selects no generator, looks at no language and writes nothing. A
// namer answering no name is kind io.
func (s *Store) open(location catalog.Location, operation Operation) (*located, error) {
	document, err := s.catalog.Open(location)
	if err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("a pipeline was not opened for "+string(operation), "kind", string(fault.Kind))
		return nil, fault
	}
	dir, err := s.guard.Resolve(document.Dir)
	if err != nil {
		fault := fromGuard(err)
		s.logger.Debug("a pipeline directory was not resolved for "+string(operation), "kind", string(fault.Kind))
		return nil, fault
	}
	project := s.projectName(document.Root, document.Directory, string(document.Pipeline.ID))
	if project == "" {
		s.logger.Debug("the project namer answered no name", "kind", string(KindIO))
		return nil, &Error{Kind: KindIO}
	}
	return &located{document: document, dir: dir, plan: planOf(document.Pipeline), project: project}, nil
}

// locate is open plus the generators a deploy or a recreate runs. A
// language with no wired runtime generator is kind unavailable, before
// the factory is called or anything is written. A factory answering a
// nil generator is kind io, likewise.
func (s *Store) locate(location catalog.Location, operation Operation) (*located, error) {
	found, err := s.open(location, operation)
	if err != nil {
		return nil, err
	}
	runtime, wired := s.generators[found.document.Pipeline.Language]
	if !wired {
		s.logger.Debug("no generator is wired for a pipeline's language", "kind", string(KindUnavailable))
		return nil, &Error{Kind: KindUnavailable}
	}
	generators := make([]codegen.Generator, 0, 1)
	generators = append(generators, runtime)
	generators = append(generators, s.alwaysOn(found.document.Location)...)
	for _, generator := range generators {
		if generator == nil {
			s.logger.Debug("a wired generator is nil", "kind", string(KindIO))
			return nil, &Error{Kind: KindIO}
		}
	}
	found.generators = generators
	return found, nil
}

// planOf is the model as connectionenv's Plan needs it: each Kafka
// block's id and the connection it names ("" when it names none), the
// pipeline's own environment variable names, and its network mode. The
// plan is made once per run from the model that was opened, and
// generation reads the same model, so the .env and the Compose file
// cannot disagree about the mode.
func planOf(model *pipeline.Pipeline) connectionenv.Plan {
	connection := func(name *pipeline.KafkaConnectionName) string {
		if name == nil {
			return ""
		}
		return string(*name)
	}
	return connectionenv.Plan{
		Source:                   connectionenv.Block{ID: string(model.Source.ID), Connection: connection(model.Source.Connection)},
		Destination:              connectionenv.Block{ID: string(model.Destination.ID), Connection: connection(model.Destination.Connection)},
		EnvironmentVariableNames: model.RuntimeConfiguration.EnvironmentVariableNames,
		NetworkMode:              connectionenv.NetworkMode(model.RuntimeConfiguration.NetworkMode),
	}
}

// Deploy runs the whole operation for the pipeline at location and
// answers its report whenever it ran. A prerequisites failure, a
// location failure (not authorized, unavailable root, no pipeline,
// unreadable) and a language with no wired generator are *Errors: the
// deploy never ran and nothing was written — .env included, because the
// prerequisites and the location are settled before the validation
// step. Everything from the validation step on is the report: an error
// finding, an env refusal, a run canceled before the environment write,
// a generation conflict or failure, and a failed up (with its cleanup
// attempted) are its steps and problem, never an error. A pipeline in host
// networking on an agent that does not run on Linux is KindUnsupported,
// settled with the location and as early: nothing is written.
func (s *Store) Deploy(ctx context.Context, location catalog.Location) (*Report, error) {
	return s.run(ctx, location, OperationDeploy, deploySteps)
}

// Recreate is Deploy with one compose down between generation and the
// up, so the pipeline always comes back in a new container. Its errors
// are Deploy's. Everything that can refuse it before the down —
// validation, the environment, generation — leaves the old container
// running and its log followed. A failed down stops it there: the old
// container may still run and nothing is built. After a good down a
// failed up is cleaned up as a deploy's is and leaves the pipeline
// stopped, which is why this is a down then an up and never compose's
// --force-recreate.
func (s *Store) Recreate(ctx context.Context, location catalog.Location) (*Report, error) {
	return s.run(ctx, location, OperationRecreate, recreateSteps)
}

// Down stops the pipeline at location: one compose down of its project,
// reported as one step. It opens the pipeline only for its project name
// and plan, so it validates, writes and generates nothing, needs no
// wired generator, and never answers unavailable or prerequisites — a
// Docker that is missing is the failed down's process kind. The other
// location failures are *Errors, as Deploy's. When there is certainly
// nothing to stop (nothingToStop) the step is ok with no output and no
// docker is run.
func (s *Store) Down(ctx context.Context, location catalog.Location) (*Report, error) {
	runCtx, state, err := s.acquire(ctx, location, StepDown)
	if err != nil {
		s.logger.Debug("a down was refused before it ran", "kind", string(KindOf(err)))
		return nil, err
	}
	defer s.release(location, state)

	found, err := s.open(location, OperationDown)
	if err != nil {
		return nil, err
	}
	sess := s.begin(location, state, found)
	defer sess.close()

	report := newReport(downSteps)
	sess.emitStep(StepDown, statusRunning)
	if s.nothingToStop(location, found.dir) {
		// Nothing is recorded: a pipeline that was never deployed still
		// reads neverDeployed after a stop of it.
		report.set(StepDown, StatusOK)
		sess.emitStep(StepDown, string(StatusOK))
		s.logger.Debug("a down had nothing to stop", "step", string(StepDown))
		return sess.finish(report), nil
	}
	s.stopFollower(location, logReasonStopped)
	if s.composeDown(runCtx, found, report, sess, OperationDown) {
		s.logger.Debug("a pipeline was stopped", "step", string(StepDown))
	}
	return sess.finish(report), nil
}

// nothingToStop reports whether a stop may answer ok without running
// compose: only when generated/compose.yaml is certainly absent, and
// this agent has recorded no operation here or a successful down last.
// Compose cannot read a project whose file is missing, so running it
// then would fail a stop that has nothing to do. With any other record
// this agent may have started a container whose compose file was deleted
// afterwards: the down runs, fails, and the report says so, rather than
// calling a container that may still run stopped.
func (s *Store) nothingToStop(location catalog.Location, dir projectfs.Path) bool {
	present, determined := composeGenerated(dir)
	if present || !determined {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[location]
	if !ok || !record.hasOperation {
		return true
	}
	return record.operation == OperationDown && record.succeeded
}

// begin starts streaming for a run that will answer a report: it names
// the pipeline in the run's state, records the location with its
// pipeline id now, so the status tick can derive it while the pipeline
// has a subscriber, during the run and afterwards, and publishes the
// started event. The caller closes the session.
func (s *Store) begin(location catalog.Location, state *runState, found *located) *session {
	pipelineID := string(found.document.Pipeline.ID)
	s.mu.Lock()
	state.pipelineID = pipelineID
	s.mu.Unlock()
	s.watch(location, pipelineID)
	sess := newSession(s, location, state)
	sess.emitStarted()
	return sess
}

// run is Deploy and Recreate: operation is which of the two, and steps
// its step list. They differ only in the down before the up and in what
// the up's outcome is recorded as.
func (s *Store) run(ctx context.Context, location catalog.Location, operation Operation, steps []StepName) (*Report, error) {
	runCtx, state, err := s.acquire(ctx, location, steps[0])
	if err != nil {
		s.logger.Debug("a "+string(operation)+" was refused before it ran", "kind", string(KindOf(err)))
		return nil, err
	}
	defer s.release(location, state)

	if sentences := unavailablePrerequisites(prereq.Check(runCtx)); len(sentences) > 0 {
		s.logger.Debug("a "+string(operation)+" was refused before it ran", "kind", string(KindPrerequisites))
		return nil, &Error{Kind: KindPrerequisites, Sentences: sentences}
	}
	found, err := s.locate(location, operation)
	if err != nil {
		return nil, err
	}
	// Host networking shares the Linux host's own network; elsewhere
	// Docker gives a container no such thing. Refused here, before the
	// first write and the started event, and never run in docker mode
	// instead. The deferred release frees the claim.
	if found.plan.NetworkMode == connectionenv.NetworkHost && s.platform != "linux" {
		s.logger.Debug("a "+string(operation)+" was refused before it ran", "kind", string(KindUnsupported))
		return nil, &Error{Kind: KindUnsupported}
	}

	// Streaming starts once the run will produce a report: prerequisites
	// and the location are settled (slice 1's order, unchanged), so the
	// started event can name the pipeline and the prerequisites step
	// event follows the check it reports. Pre-report failures answer
	// the POST as errors and publish nothing; a subscriber reconciles
	// them from the status query, which reads this same state.
	sess := s.begin(location, state, found)
	defer sess.close()

	report := newReport(steps)
	report.Networking = &Networking{Mode: found.plan.NetworkMode, Translations: []Translation{}}
	// skipAfter publishes every step after the one that ended the run as
	// skipped, which is what the report already says of them.
	skipAfter := func(step StepName) {
		after := false
		for _, later := range report.Steps {
			if after {
				sess.emitStep(later.Step, string(StatusSkipped))
			}
			after = after || later.Step == step
		}
	}

	report.set(StepPrerequisites, StatusOK)
	sess.emitStep(StepPrerequisites, statusRunning)
	sess.emitStep(StepPrerequisites, string(StatusOK))

	// Validation precedes the environment write and generation (#36):
	// an error finding stops the run here, writing nothing (no .env,
	// no generated files) and starting no compose run beyond the
	// prerequisite probes. Warnings ride along in the report and the
	// run proceeds. The connections are checked without the .env, and
	// custom code is read through the catalog and parsed, never run.
	sess.emitStep(StepValidation, statusRunning)
	documentLocation := found.document.Location
	findings := predeploy.Check(runCtx, predeploy.Input{
		JSON:               found.document.JSON,
		ConnectionProblems: s.environment.Check(found.plan),
		ReadSource: func(path string) ([]byte, error) {
			file, err := s.catalog.ReadSource(documentLocation, path)
			if err != nil {
				return nil, err
			}
			return file.Text, nil
		},
		Parsers: s.parsers,
	})
	if findings == nil {
		findings = make([]Finding, 0)
	}
	report.Findings = findings
	if hasErrorFinding(findings) {
		report.set(StepValidation, StatusFailed)
		report.Problem = &Problem{Kind: ProblemValidationFailed}
		s.logger.Debug("a "+string(operation)+" stopped at validation", "kind", string(ProblemValidationFailed))
		sess.emitStep(StepValidation, string(StatusFailed))
		skipAfter(StepValidation)
		return sess.finish(report), nil
	}
	report.set(StepValidation, StatusOK)
	sess.emitStep(StepValidation, string(StatusOK))

	// The environment, before generation: a refused mapping writes no
	// generated files, and both steps precede any docker invocation
	// beyond the prerequisites probes. A run canceled by now (during
	// validation, whose unchecked files are only warnings) stops here
	// without the write, reported as a cancel inside Apply is.
	sess.emitStep(StepEnvironment, statusRunning)
	if runCtx.Err() != nil {
		report.set(StepEnvironment, StatusFailed)
		report.Problem = &Problem{Kind: ProblemEnvironmentRefused}
		s.logger.Debug("a "+string(operation)+" was canceled before the environment", "kind", string(ProblemEnvironmentRefused))
		sess.emitStep(StepEnvironment, string(StatusFailed))
		skipAfter(StepEnvironment)
		return sess.finish(report), nil
	}
	applied, err := s.environment.Apply(runCtx, found.document.Dir, found.plan)
	// What was written stands, also when Apply wrote and then refused, so
	// the translations are reported from its report either way.
	if len(applied.Translations) > 0 {
		report.Networking.Translations = applied.Translations
	}
	if err != nil {
		report.set(StepEnvironment, StatusFailed)
		report.Problem = environmentProblem(err)
		s.logger.Debug("a "+string(operation)+" stopped at the environment", "kind", string(report.Problem.Kind))
		sess.emitStep(StepEnvironment, string(StatusFailed))
		skipAfter(StepEnvironment)
		return sess.finish(report), nil
	}
	report.set(StepEnvironment, StatusOK)
	// Addresses are not credentials, and still none is logged: the count.
	s.logger.Debug("a "+string(operation)+" wrote its environment", "step", string(StepEnvironment), "translations", len(report.Networking.Translations))
	sess.emitStep(StepEnvironment, string(StatusOK))

	sess.emitStep(StepGenerate, statusRunning)
	generated, err := codegen.Run(runCtx, found.dir, found.document.Pipeline, found.generators...)
	if err != nil {
		report.set(StepGenerate, StatusFailed)
		report.Problem = generateProblem(err, generated)
		s.logger.Debug("a "+string(operation)+" stopped at generation", "kind", string(report.Problem.Kind))
		sess.emitStep(StepGenerate, string(StatusFailed))
		skipAfter(StepGenerate)
		return sess.finish(report), nil
	}
	report.set(StepGenerate, StatusOK)
	sess.emitStep(StepGenerate, string(StatusOK))

	// A follower from an earlier up must stop before this run takes its
	// container away: that is not a natural stop, and the old ring
	// stays queryable with ended replaced until the new up succeeds and
	// starts a new generation with a fresh ring.
	s.stopFollower(location, logReasonReplaced)
	if operation == OperationRecreate {
		sess.emitStep(StepDown, statusRunning)
		if !s.composeDown(runCtx, found, report, sess, operation) {
			skipAfter(StepDown)
			return sess.finish(report), nil
		}
	}
	sess.emitStep(StepUp, statusRunning)
	_, err = process.RunComposeStreaming(runCtx, process.DockerComposeUp, found.project, found.document.Dir, sess.sinkFor(StepUp, found.plan))
	up := report.set(StepUp, StatusOK)
	up.Output = sess.stepOutput(StepUp)
	if err != nil {
		s.RecordOperation(location, operation, false)
		up.Status = StatusFailed
		report.Problem = &Problem{Kind: ProblemUpFailed, ProcessKind: string(process.KindOf(err))}
		s.logger.Debug("a "+string(operation)+"'s up failed", "step", string(StepUp), "kind", string(process.KindOf(err)))
		sess.emitStep(StepUp, string(StatusFailed))
		s.cleanup(found, report, sess, operation)
		return sess.finish(report), nil
	}
	s.RecordOperation(location, operation, true)
	sess.emitStep(StepUp, string(StatusOK))
	s.removeOldNetwork(runCtx, found)
	s.startFollower(location, found)
	sess.emitStep(StepCleanup, string(StatusSkipped))
	if operation == OperationRecreate {
		s.logger.Debug("a pipeline was recreated", "step", string(StepUp))
	} else {
		s.logger.Debug("a pipeline was deployed", "step", string(StepUp))
	}
	return sess.finish(report), nil
}

// composeDown runs the down step of a stop or a recreate under the run's
// own context, so a cancel ends it, and reports whether it succeeded.
// The caller has published the step as running. A failure is the step's
// failed status and the report's problem, recorded as operation failing;
// a success is recorded as a down whichever operation ran it, because
// that is what is true of the location until an up follows.
func (s *Store) composeDown(ctx context.Context, found *located, report *Report, sess *session, operation Operation) bool {
	location := found.document.Location
	_, err := process.RunComposeStreaming(ctx, process.DockerComposeDown, found.project, found.document.Dir, sess.sinkFor(StepDown, found.plan))
	down := report.set(StepDown, StatusOK)
	down.Output = sess.stepOutput(StepDown)
	if err != nil {
		s.RecordOperation(location, operation, false)
		down.Status = StatusFailed
		report.Problem = &Problem{Kind: ProblemDownFailed, ProcessKind: string(process.KindOf(err))}
		s.logger.Debug("a compose down failed", "operation", string(operation), "step", string(StepDown), "kind", string(process.KindOf(err)))
		sess.emitStep(StepDown, string(StatusFailed))
		return false
	}
	s.RecordOperation(location, OperationDown, true)
	sess.emitStep(StepDown, string(StatusOK))
	return true
}

// cleanup runs the best-effort compose down after a failed up, under a
// fresh bounded context: the request's context may already be canceled
// (that is one way an up fails), and the cleanup must not inherit it. Its
// step's output is this run's streamed tail, redacted like the up's. A
// cleanup failure is the step's failed status only: the up's problem is
// already the answer's reason, and a down that cannot run is logged by
// kind, never by its output. In host mode the old bridge network is
// removed after the down, under the same bounded context.
func (s *Store) cleanup(found *located, report *Report, sess *session, operation Operation) {
	s.stopFollower(found.document.Location, logReasonStopped)
	cleanup := report.set(StepCleanup, StatusOK)
	sess.emitStep(StepCleanup, statusRunning)
	ctx, stop := context.WithTimeout(context.Background(), cleanupTimeout)
	defer stop()
	_, err := process.RunComposeStreaming(ctx, process.DockerComposeDown, found.project, found.document.Dir, sess.sinkFor(StepCleanup, found.plan))
	cleanup.Output = sess.stepOutput(StepCleanup)
	s.removeOldNetwork(ctx, found)
	if err != nil {
		s.RecordOperation(found.document.Location, OperationDown, false)
		cleanup.Status = StatusFailed
		s.logger.Debug("a "+string(operation)+"'s cleanup down failed", "step", string(StepCleanup), "kind", string(process.KindOf(err)))
		sess.emitStep(StepCleanup, string(StatusFailed))
		return
	}
	s.RecordOperation(found.document.Location, OperationDown, true)
	sess.emitStep(StepCleanup, string(StatusOK))
}

// removeOldNetwork removes, in host mode only, the bridge network a
// docker-mode deploy of this pipeline left behind: Compose's up with the
// host-mode file recreates the container on the host's network and keeps
// <project>-net, and its down does not name it either. It runs after the
// up, or after the cleanup of a failed one, never before: Docker refuses
// to remove a network a container still uses, so this cannot cut off a
// running pipeline. A failure is not the operation's: the pipeline runs,
// the kind is logged and nothing else, and the next host-mode run tries
// again. Docker answers 0 when there is no such network. A switch from
// host to docker mode leaves nothing behind, so docker mode removes
// nothing.
func (s *Store) removeOldNetwork(ctx context.Context, found *located) {
	if found.plan.NetworkMode != connectionenv.NetworkHost {
		return
	}
	if err := process.RemoveProjectNetwork(ctx, found.project); err != nil {
		s.logger.Warn("a pipeline's old bridge network was not removed", "kind", string(process.KindOf(err)))
	}
}

// hasErrorFinding reports whether any finding blocks the deploy: an
// error-level finding does, a warning rides along and does not.
func hasErrorFinding(findings []Finding) bool {
	for _, finding := range findings {
		if finding.Level == predeploy.LevelError {
			return true
		}
	}
	return false
}

// unavailablePrerequisites is the sentences of the entries deploy cannot
// run without, Docker then Compose, or nil when both are available.
// python3 and node are not deploy's to require: the image carries them.
func unavailablePrerequisites(report prereq.Report) []string {
	var sentences []string
	for _, tool := range []prereq.Tool{prereq.Docker, prereq.Compose} {
		if entry, ok := report.Entry(tool); ok && entry.Kind != prereq.KindAvailable {
			sentences = append(sentences, entry.Sentence)
		}
	}
	return sentences
}

// environmentProblem is an Apply refusal as the report's problem: the
// variable, block and connection the refusal names, when it names them,
// and never a value (connectionenv's errors hold none).
func environmentProblem(err error) *Problem {
	problem := &Problem{Kind: ProblemEnvironmentRefused}
	var refused *connectionenv.Error
	if errors.As(err, &refused) && refused != nil {
		problem.Variable = refused.Variable
		problem.BlockID = refused.BlockID
		problem.Connection = refused.Connection
	}
	return problem
}

// generateProblem is a codegen.Run failure as the report's problem. The
// conflicts and generator kinds keep their own words, as the schema
// states; every other failure — refused paths, a manifest problem, a
// guard refusal, a partial write, an interruption — is generateFailed,
// with the paths Run reported for it when it reported any.
func generateProblem(err error, report codegen.Report) *Problem {
	var fault *codegen.Error
	if !errors.As(err, &fault) || fault == nil {
		return &Problem{Kind: ProblemGenerateFailed}
	}
	switch fault.Problem.Kind {
	case codegen.ProblemConflicts:
		return &Problem{Kind: ProblemConflicts, Paths: pathsWithStatus(report.Files, conflictStatuses)}
	case codegen.ProblemGeneratorFailed:
		return &Problem{Kind: ProblemGeneratorFailed, Generator: fault.Problem.Generator}
	case codegen.ProblemInvalidOutput:
		return &Problem{Kind: ProblemGenerateFailed, Paths: pathsWithStatus(report.Files, refusedStatuses)}
	default:
		return &Problem{Kind: ProblemGenerateFailed, Paths: pathsWithStatus(report.Files, failedStatuses)}
	}
}

// The file statuses each problem kind lists. Conflicts are the preview's
// conflict set (internal/generated's words), orphans included: Run
// reports them beside the files it may not overwrite.
var (
	conflictStatuses = map[codegen.Status]bool{
		codegen.StatusModified: true, codegen.StatusUnowned: true,
		codegen.StatusNotRegularFile: true, codegen.StatusBlocked: true,
		codegen.StatusFailed: true, codegen.StatusOrphaned: true,
	}
	refusedStatuses = map[codegen.Status]bool{
		codegen.StatusRefused: true, codegen.StatusNotWritten: true,
	}
	failedStatuses = map[codegen.Status]bool{
		codegen.StatusFailed: true, codegen.StatusNotWritten: true,
		codegen.StatusBlocked: true, codegen.StatusRefused: true,
	}
)

func pathsWithStatus(files []codegen.FileReport, statuses map[codegen.Status]bool) []string {
	var paths []string
	for _, file := range files {
		if statuses[file.Status] {
			paths = append(paths, file.Path)
		}
	}
	return paths
}

// fromCatalog is a catalog failure as this package's *Error, the same
// mapping internal/generated makes: the kinds the routes answer are kept
// by name, rootUnavailable with its reason, anything else io.
func fromCatalog(err error) *Error {
	var fault *catalog.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	switch ErrorKind(fault.Kind) {
	case KindInvalid, KindNotAuthorized, KindNotFound, KindUnreadable, KindIO:
		return &Error{Kind: ErrorKind(fault.Kind)}
	case KindRootUnavailable:
		return &Error{Kind: KindRootUnavailable, Reason: fault.Reason}
	}
	return &Error{Kind: KindIO}
}

// fromGuard is a guard refusal resolving an opened pipeline's own
// directory: forbidden is the authorization answer (the root went away
// between the open and the resolve), anything else io.
func fromGuard(err error) *Error {
	if projectfs.KindOf(err) == projectfs.KindForbidden {
		return &Error{Kind: KindNotAuthorized}
	}
	return &Error{Kind: KindIO}
}
