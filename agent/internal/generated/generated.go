// Package generated is the show/preview surface and the resolve/regenerate
// service for the files a regeneration will not overwrite (#70, slice 2):
// it opens a pipeline through the catalog, selects the generator wired for
// the pipeline's language, and hands the pipeline directory to
// internal/codegen's Preview and Resolve through the guard. It is the
// service httpapi holds in Options.Generated and calls with a
// catalog.Location and plain values, as it calls workcopy over the
// catalog; httpapi itself imports neither internal/codegen nor
// internal/pipeline, and never touches the parsed model.
//
// The only generator wired today is Python's (cmd/agent passes exactly
// that pair). A pipeline whose language has no wired generator — TypeScript
// and Go until #18 and #19 land — answers kind unavailable on both
// operations and nothing is shown or written. Selection is by the opened
// document's language, never by passing every generator to every pipeline:
// the Python generator refuses a non-Python model, and a language-agnostic
// generator joining later (#20, #21) will change selection here, in this
// package, not in callers.
//
// Every write and delete still goes through codegen's pinned tree and the
// projectfs guard. This package reaches no file of its own: the pipeline
// directory it hands codegen is the catalog document's directory resolved
// through the guard again, and the model is the document the catalog read.
package generated

import (
	"context"
	"errors"
	"log/slog"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/codegen"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// LanguageGenerator is one wired generator for one pipeline language. The
// pairing is explicit — the language a document declares selects here —
// never guessed from a generator's name.
type LanguageGenerator struct {
	Language  pipeline.Language
	Generator codegen.Generator
}

// Choice is the user's decision for one previewed file, in plain values:
// the action's word and the hash the preview showed. The service turns it
// into a codegen.Choice; httpapi never names that type.
type Choice struct {
	Path           string
	Action         string
	ExpectedSHA256 string
}

// File is one previewed conflict, in plain values. The texts are pointers
// so an eligible empty file is told apart from a file with no text shown.
type File struct {
	Path   string
	Status string
	// ExpectedSHA256 is the hash of the disk bytes, "" when no regular
	// file is there to hash.
	ExpectedSHA256 string
	DiskText       *string
	GeneratedText  *string
	Reason         string
	Kind           string
}

// Preview is what Preview answers: the location as asked, the hash of the
// pipeline.yaml the model was loaded from, and the conflicts only, sorted
// by path.
type Preview struct {
	Root           string
	Directory      string
	PipelineSHA256 string
	Files          []File
}

// FileReport is one path in a resolve report, codegen's FileReport in
// plain values.
type FileReport struct {
	Path   string
	Status string
	Reason string
	Kind   string
	At     string
}

// Problem is why a resolve did not complete cleanly, codegen's Problem in
// plain values.
type Problem struct {
	Kind      string
	Generator string
	GuardKind string
}

// Report is a resolve's answer whenever the resolve ran: every file it
// reports, whether it wrote a manifest, and its problem when it did not
// complete cleanly.
type Report struct {
	Files           []FileReport
	ManifestWritten bool
	Problem         *Problem
}

// Store previews and resolves generated-file conflicts. It is safe for
// concurrent use; the per-directory lock inside codegen serializes each
// pipeline directory.
type Store struct {
	catalog    *catalog.Catalog
	guard      *projectfs.Guard
	generators map[pipeline.Language]codegen.Generator
	logger     *slog.Logger
}

// New returns the store over the catalog pipelines are opened through and
// the guard pipeline directories are resolved through, with exactly the
// language-generator pairs wired. A nil catalog or guard, no pairs, a
// duplicate language or a nil generator is a startup failure (kind
// invalid), as workcopy.New refuses its wiring. A nil logger discards
// everything.
func New(pipelines *catalog.Catalog, guard *projectfs.Guard, languages []LanguageGenerator, logger *slog.Logger) (*Store, error) {
	if pipelines == nil || guard == nil || len(languages) == 0 {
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
	return &Store{catalog: pipelines, guard: guard, generators: generators, logger: logger}, nil
}

// located is one opened pipeline ready for codegen: its document, the
// pipeline directory resolved through the guard, and the generator its
// language selects.
type located struct {
	document  *catalog.Document
	dir       projectfs.Path
	generator codegen.Generator
}

// locate opens the pipeline at location, resolves its directory through
// the guard, and selects the generator for its language. A language with
// no wired generator is kind unavailable, before anything is examined,
// shown or written.
func (s *Store) locate(location catalog.Location) (*located, error) {
	document, err := s.catalog.Open(location)
	if err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("a pipeline was not opened for the generated files", "kind", string(fault.Kind))
		return nil, fault
	}
	dir, err := s.guard.Resolve(document.Dir)
	if err != nil {
		fault := fromGuard(err)
		s.logger.Debug("a pipeline directory was not resolved for the generated files", "kind", string(fault.Kind))
		return nil, fault
	}
	generator, wired := s.generators[document.Pipeline.Language]
	if !wired {
		s.logger.Debug("no generator is wired for a pipeline's language", "kind", string(KindUnavailable))
		return nil, &Error{Kind: KindUnavailable}
	}
	return &located{document: document, dir: dir, generator: generator}, nil
}

// Preview answers the files a regeneration of the pipeline at location
// will not overwrite or delete on its own, each with the hash of its disk
// bytes and, when both sides are text-eligible, both exact texts. It
// writes nothing.
func (s *Store) Preview(ctx context.Context, location catalog.Location) (*Preview, error) {
	found, err := s.locate(location)
	if err != nil {
		return nil, err
	}
	files, err := codegen.Preview(ctx, found.dir, found.document.Pipeline, found.generator)
	if err != nil {
		return nil, fromCodegen(err)
	}
	out := &Preview{
		Root:           location.Root,
		Directory:      location.Directory,
		PipelineSHA256: found.document.SHA256,
		Files:          make([]File, 0, len(files)),
	}
	for _, file := range files {
		out.Files = append(out.Files, File{
			Path:           file.Path,
			Status:         string(file.Status),
			ExpectedSHA256: file.ExpectedSHA256,
			DiskText:       file.DiskText,
			GeneratedText:  file.GeneratedText,
			Reason:         string(file.Reason),
			Kind:           string(file.Kind),
		})
	}
	return out, nil
}

// Resolve regenerates the pipeline at location acting on the user's
// choices (#70, slice 1's semantics verbatim). The pipeline is opened
// fresh and its hash compared with pipelineSHA256, the hash the preview
// the user decided on answered: a mismatch is kind changed and nothing is
// written, the model's input having moved under the decision.
//
// A resolve that ran answers its report here with no error, including
// conflicts, an invalid choice set, and a write that failed part-way:
// those are the per-file answer, not request failures. Only a request
// that never ran — a location, language, hash, manifest or generator
// failure before the examination — is an *Error.
func (s *Store) Resolve(ctx context.Context, location catalog.Location, pipelineSHA256 string, choices []Choice) (*Report, error) {
	found, err := s.locate(location)
	if err != nil {
		return nil, err
	}
	if found.document.SHA256 != pipelineSHA256 {
		return nil, &Error{Kind: KindChanged}
	}
	codegenChoices := make([]codegen.Choice, 0, len(choices))
	for _, choice := range choices {
		codegenChoices = append(codegenChoices, codegen.Choice{
			Path:           choice.Path,
			Action:         codegen.ResolveAction(choice.Action),
			ExpectedSHA256: choice.ExpectedSHA256,
		})
	}
	report, err := codegen.Resolve(ctx, found.dir, found.document.Pipeline, codegenChoices, found.generator)
	if err != nil {
		if fault := fromCodegenAfterRun(err, report); fault != nil {
			return nil, fault
		}
	}
	return reportOf(report), nil
}

func reportOf(report codegen.Report) *Report {
	out := &Report{
		Files:           make([]FileReport, 0, len(report.Files)),
		ManifestWritten: report.ManifestWritten,
	}
	for _, file := range report.Files {
		out.Files = append(out.Files, FileReport{
			Path:   file.Path,
			Status: string(file.Status),
			Reason: string(file.Reason),
			Kind:   string(file.Kind),
			At:     file.At,
		})
	}
	if report.Problem != nil {
		out.Problem = &Problem{
			Kind:      string(report.Problem.Kind),
			Generator: report.Problem.Generator,
			GuardKind: string(report.Problem.GuardKind),
		}
	}
	return out
}

// fromCatalog is a catalog failure as this package's *Error: the kinds the
// routes answer are kept by name, rootUnavailable with its reason,
// anything else io.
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

// fromCodegen is a codegen failure from Preview, which writes nothing and
// has no report: a generator failure or refused output is kind generator,
// a manifest or generated/ problem kind unreadable, anything else io.
func fromCodegen(err error) *Error {
	var fault *codegen.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	return fromProblem(fault.Problem.Kind)
}

// fromCodegenAfterRun is a codegen failure from Resolve, whose report
// decides: the problems that stop a resolve before it examines anything
// (a generator failure, refused output, a manifest or generated/
// problem, the guard refusing the tree at open) are *Errors here and
// nothing was shown or written; the problems a resolve that ran reports
// (conflicts, an invalid choice set, a failure part-way) return nil and
// the caller answers the report. An interrupted or guard failure with
// files already reported is a partial run's answer; with none, it never
// ran.
func fromCodegenAfterRun(err error, report codegen.Report) *Error {
	var fault *codegen.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	switch fault.Problem.Kind {
	case codegen.ProblemConflicts, codegen.ProblemInvalidChoice, codegen.ProblemWriteFailed:
		return nil
	case codegen.ProblemInterrupted, codegen.ProblemGuard:
		if len(report.Files) > 0 || report.ManifestWritten {
			return nil
		}
		return &Error{Kind: KindIO}
	}
	return fromProblem(fault.Problem.Kind)
}

// fromProblem is a pre-write codegen problem as this package's *Error.
func fromProblem(kind codegen.ProblemKind) *Error {
	switch kind {
	case codegen.ProblemGeneratorFailed, codegen.ProblemInvalidOutput:
		return &Error{Kind: KindGenerator}
	case codegen.ProblemManifestUnreadable, codegen.ProblemManifestInvalid,
		codegen.ProblemManifestUnknownVersion, codegen.ProblemGeneratedIsLink,
		codegen.ProblemGeneratedNotDirectory:
		return &Error{Kind: KindUnreadable}
	}
	return &Error{Kind: KindIO}
}
