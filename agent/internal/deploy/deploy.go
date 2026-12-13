// Package deploy is the deploy operation (#32, slice 1): prerequisites,
// the pipeline's connection environment, generation, and one synchronous
// `docker compose up -d --build` — with a best-effort compose down
// cleanup when the up fails — answered as one final report. There is no
// live streaming and no web control in this slice: the build's output is
// captured until the run ends and reported, bounded and redacted (see
// CLAUDE.md for the honest limits that follow from process.Run's capture
// semantics).
//
// It is modelled on internal/generated's Store: it opens the pipeline
// through the catalog, resolves its directory through the guard, selects
// the runtime generator its language wires plus the always-on generators
// (compose and the image generator) the factory cmd/agent
// supplies for its location, and imports no generator package —
// cmd/agent hands it generator values, the compose package's ProjectName
// as a func, and the connectionenv mapping. httpapi holds a *Store in
// Options.Deploy and imports only this package of the pieces here.
//
// The steps, in order, each named in the report: prerequisites
// (prereq.Check; Docker and Compose v2 must be available), environment
// (connectionenv.Apply, whose refusal stops before anything is generated
// or built), generate (codegen.Run; a conflict or a generator failure
// stops before anything is built or started), up (the one compose call,
// which builds through the compose file's build section then starts),
// and cleanup (compose down, only after a failed up, under a fresh
// bounded context).
package deploy

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/connectionenv"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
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

// GeneratorFactory makes the language-agnostic generators for one
// pipeline location, as internal/generated's does: compose (#21) bound
// to its location and the image generator (#20) beside it.
type GeneratorFactory func(location catalog.Location) []codegen.Generator

// ProjectNamer names a pipeline's Compose project. cmd/agent wires
// internal/codegen/compose's ProjectName, the one naming helper (#21):
// deploy consumes it and never re-derives or sanitizes a name itself.
type ProjectNamer func(root, directory, pipelineID string) string

// StepName names one step of a deploy, in the order they run.
type StepName string

// The step names, in running order.
const (
	StepPrerequisites StepName = "prerequisites"
	StepEnvironment   StepName = "environment"
	StepGenerate      StepName = "generate"
	StepUp            StepName = "up"
	StepCleanup       StepName = "cleanup"
)

// StepStatus is what happened to one step.
type StepStatus string

// The step statuses.
const (
	StatusOK      StepStatus = "ok"
	StatusFailed  StepStatus = "failed"
	StatusSkipped StepStatus = "skipped"
)

// Step is one step's outcome. Output is present only on the up step
// (and, when a cleanup down wrote anything, the cleanup step): the
// bounded captured stdout and retained stderr of that run, with every
// resolved credential value replaced by [redacted]. It is never logged.
type Step struct {
	Step   StepName
	Status StepStatus
	Output string
}

// ProblemKind says why a deploy that ran did not complete cleanly. The
// values are schema/deploy.schema.json's DeployProblemKind.
type ProblemKind string

const (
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
	// ProblemEnvironmentRefused is connectionenv.Apply refusing: it
	// names the variable, block and connection it is about (each when
	// the refusal has one) and never a value. Nothing was generated.
	ProblemEnvironmentRefused ProblemKind = "environmentRefused"
	// ProblemUpFailed is the compose up run failing, ProcessKind saying
	// how in process's own kind words (exited, canceled, timedOut,
	// outputTooLarge, ...). The cleanup down ran before this answers.
	ProblemUpFailed ProblemKind = "upFailed"
)

// Problem is why a deploy did not complete cleanly. Each optional field
// rides with exactly one kind (see the schema): Paths with conflicts and
// generateFailed, Generator with generatorFailed, Variable/BlockID/
// Connection with environmentRefused, ProcessKind with upFailed.
type Problem struct {
	Kind        ProblemKind
	Paths       []string
	Generator   string
	Variable    string
	BlockID     string
	Connection  string
	ProcessKind string
}

// Report is a deploy's answer whenever the operation ran: every step in
// order, and its problem when it did not complete cleanly.
type Report struct {
	Steps   []Step
	Problem *Problem
}

// cleanupTimeout bounds the fresh context a cleanup down runs under. The
// down entry itself times out at 2 minutes in process's table; this is
// that bound plus the margin for the run to be classified, so the
// process timeout, not this context, is what ends a hung down.
const cleanupTimeout = 3 * time.Minute

// Store deploys pipelines. It is safe for concurrent use; codegen's
// per-directory lock serializes generation for one pipeline directory,
// and compose itself serializes a project's up.
type Store struct {
	catalog     *catalog.Catalog
	guard       *projectfs.Guard
	generators  map[pipeline.Language]codegen.Generator
	alwaysOn    GeneratorFactory
	projectName ProjectNamer
	environment *connectionenv.Mapping
	logger      *slog.Logger
}

// New returns the store over the catalog pipelines are opened through,
// the guard directories are resolved through, the language-generator
// pairs and always-on factory selection runs, the project namer, and
// the connection environment mapping. Nil or duplicated wiring is a
// startup failure (kind invalid), as generated.New refuses its wiring.
// A nil logger discards everything.
func New(pipelines *catalog.Catalog, guard *projectfs.Guard, languages []LanguageGenerator, alwaysOn GeneratorFactory, projectName ProjectNamer, environment *connectionenv.Mapping, logger *slog.Logger) (*Store, error) {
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
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Store{catalog: pipelines, guard: guard, generators: generators, alwaysOn: alwaysOn, projectName: projectName, environment: environment, logger: logger}, nil
}

// located is one opened pipeline ready to deploy: its document, the
// pipeline directory resolved through the guard, the selected
// generators, its environment plan, and its Compose project name.
type located struct {
	document   *catalog.Document
	dir        projectfs.Path
	generators []codegen.Generator
	plan       connectionenv.Plan
	project    string
}

// locate opens the pipeline at location, resolves its directory through
// the guard, and selects its generators, plan and project name. A
// language with no wired runtime generator is kind unavailable, before
// the factory is called or anything is written. A factory answering a
// nil generator, or a namer answering no name, is kind io, likewise.
func (s *Store) locate(location catalog.Location) (*located, error) {
	document, err := s.catalog.Open(location)
	if err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("a pipeline was not opened for deploy", "kind", string(fault.Kind))
		return nil, fault
	}
	dir, err := s.guard.Resolve(document.Dir)
	if err != nil {
		fault := fromGuard(err)
		s.logger.Debug("a pipeline directory was not resolved for deploy", "kind", string(fault.Kind))
		return nil, fault
	}
	runtime, wired := s.generators[document.Pipeline.Language]
	if !wired {
		s.logger.Debug("no generator is wired for a pipeline's language", "kind", string(KindUnavailable))
		return nil, &Error{Kind: KindUnavailable}
	}
	generators := make([]codegen.Generator, 0, 1)
	generators = append(generators, runtime)
	generators = append(generators, s.alwaysOn(document.Location)...)
	for _, generator := range generators {
		if generator == nil {
			s.logger.Debug("a wired generator is nil", "kind", string(KindIO))
			return nil, &Error{Kind: KindIO}
		}
	}
	project := s.projectName(document.Root, document.Directory, string(document.Pipeline.ID))
	if project == "" {
		s.logger.Debug("the project namer answered no name", "kind", string(KindIO))
		return nil, &Error{Kind: KindIO}
	}
	return &located{document: document, dir: dir, generators: generators, plan: planOf(document.Pipeline), project: project}, nil
}

// planOf is the model as connectionenv's Plan needs it: each Kafka
// block's id and the connection it names ("" when it names none), and
// the pipeline's own environment variable names.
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
	}
}

// Deploy runs the whole operation for the pipeline at location and
// answers its report whenever it ran. A prerequisites failure, a
// location failure (not authorized, unavailable root, no pipeline,
// unreadable) and a language with no wired generator are *Errors: the
// deploy never ran and nothing was written — .env included, because the
// prerequisites and the location are settled before the environment
// step. Everything from the environment step on is the report: an env
// refusal, a generation conflict or failure, and a failed up (with its
// cleanup attempted) are its steps and problem, never an error.
func (s *Store) Deploy(ctx context.Context, location catalog.Location) (*Report, error) {
	if sentences := unavailablePrerequisites(prereq.Check(ctx)); len(sentences) > 0 {
		s.logger.Debug("a deploy was refused before it ran", "kind", string(KindPrerequisites))
		return nil, &Error{Kind: KindPrerequisites, Sentences: sentences}
	}
	found, err := s.locate(location)
	if err != nil {
		return nil, err
	}

	report := &Report{Steps: []Step{
		{Step: StepPrerequisites, Status: StatusOK},
		{Step: StepEnvironment, Status: StatusSkipped},
		{Step: StepGenerate, Status: StatusSkipped},
		{Step: StepUp, Status: StatusSkipped},
		{Step: StepCleanup, Status: StatusSkipped},
	}}
	setStatus := func(step StepName, status StepStatus) *Step {
		for i := range report.Steps {
			if report.Steps[i].Step == step {
				report.Steps[i].Status = status
				return &report.Steps[i]
			}
		}
		return nil
	}

	// The environment, before generation: a refused mapping writes no
	// generated files, and both steps precede any docker invocation
	// beyond the prerequisites probes.
	if _, err := s.environment.Apply(ctx, found.document.Dir, found.plan); err != nil {
		setStatus(StepEnvironment, StatusFailed)
		report.Problem = environmentProblem(err)
		s.logger.Debug("a deploy stopped at the environment", "kind", string(report.Problem.Kind))
		return report, nil
	}
	setStatus(StepEnvironment, StatusOK)

	generated, err := codegen.Run(ctx, found.dir, found.document.Pipeline, found.generators...)
	if err != nil {
		setStatus(StepGenerate, StatusFailed)
		report.Problem = generateProblem(err, generated)
		s.logger.Debug("a deploy stopped at generation", "kind", string(report.Problem.Kind))
		return report, nil
	}
	setStatus(StepGenerate, StatusOK)

	out, err := process.RunCompose(ctx, process.DockerComposeUp, found.project, found.document.Dir)
	up := setStatus(StepUp, StatusOK)
	up.Output = s.environment.Redact(found.plan, combined(out))
	if err != nil {
		up.Status = StatusFailed
		report.Problem = &Problem{Kind: ProblemUpFailed, ProcessKind: string(process.KindOf(err))}
		s.logger.Debug("a deploy's up failed", "step", string(StepUp), "kind", string(process.KindOf(err)))
		s.cleanup(found, setStatus)
		return report, nil
	}
	s.logger.Debug("a pipeline was deployed", "step", string(StepUp))
	return report, nil
}

// cleanup runs the best-effort compose down after a failed up, under a
// fresh bounded context: the request's context may already be canceled
// (that is one way an up fails), and the cleanup must not inherit it. Its
// step's output is this run's captured output, redacted like the up's.
// A cleanup failure is the step's failed status only: the up's problem
// is already the answer's reason, and a down that cannot run is logged
// by kind, never by its output.
func (s *Store) cleanup(found *located, setStatus func(StepName, StepStatus) *Step) {
	cleanup := setStatus(StepCleanup, StatusOK)
	ctx, stop := context.WithTimeout(context.Background(), cleanupTimeout)
	defer stop()
	out, err := process.RunCompose(ctx, process.DockerComposeDown, found.project, found.document.Dir)
	cleanup.Output = s.environment.Redact(found.plan, combined(out))
	if err != nil {
		cleanup.Status = StatusFailed
		s.logger.Debug("a deploy's cleanup down failed", "step", string(StepCleanup), "kind", string(process.KindOf(err)))
	}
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

// combined is one run's captured output in report order: stdout, then
// the retained stderr (its first process.MaxStderr bytes; more was read
// and dropped inside process). Redaction happens in the caller, over the
// whole of it, before it is returned anywhere.
//
// When the retained stderr was truncated, its trailing partial line is
// dropped before redaction: the cut can fall inside a credential value
// (a build echoing the .env, say), leaving the value's leading bytes at
// the end of the retained text — a prefix no whole-value replacement can
// match, and one that would otherwise reach the report (B1). The tail
// was already cut inside process, so dropping its incomplete last line
// here loses nothing that was retained whole; connectionenv.Redact
// additionally strips any trailing credential prefix, for a multi-line
// value cut mid-text. Stdout needs no such drop: the cap empties its
// buffer on overflow rather than cutting it.
func combined(out process.Output) string {
	text := string(out.Stdout)
	stderr := string(out.Stderr)
	if out.StderrTruncated {
		if i := strings.LastIndexByte(stderr, '\n'); i >= 0 {
			stderr = stderr[:i+1]
		} else {
			stderr = ""
		}
	}
	if stderr != "" {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += stderr
	}
	return text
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
