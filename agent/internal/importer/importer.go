// Package importer is the import service (#96, slice B): it lists the
// directories under the authorized roots that hold no pipeline.yaml,
// reports what detection (#41) finds in one of them, and — for the entry
// point the caller names from that report — parses it through the parser
// harness (#37) with its language's parser (#38–#40) and maps the result
// (#42) to the pipeline the graph draws. It writes nothing anywhere: the
// directory is pinned through the catalog and read through projectfs, no
// file is created, changed or removed in the project or in the agent's
// own stores, and no pipeline.yaml is ever made.
//
// An imported model is kept nowhere between requests (the decision
// recorded in internal/catalog/CLAUDE.md): every Detect and every Import
// pins the directory again, re-detects from disk, and an Import parses
// and maps again. The source project is the only truth, so a changed
// project is re-read as it now stands — at the price of choosing among
// the ranked candidates again on each import. Nothing is chosen
// silently: an Import names its entry point, and one detection did not
// offer is refused with nothing parsed.
//
// It is modelled on internal/deploy's Store: the catalog finds and pins
// the directory, and the parsers arrive as values from cmd/agent, one
// detect.Language each, so this package imports no parser package —
// httpapi holds a *Store in Options.Import and imports only this package
// of the pieces here.
package importer

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/detect"
	"github.com/zssvaidar/kpv/agent/internal/mapping"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/prereq"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// LanguageParser is one wired parser for one detected language, paired
// explicitly as internal/deploy pairs its generators.
type LanguageParser struct {
	Language detect.Language
	Parser   *parser.Parser
}

// Store imports existing projects. It holds no state between requests
// beyond its wiring: no imported model, no cache and no store file, so
// concurrent imports only ever read.
type Store struct {
	catalog *catalog.Catalog
	parsers map[detect.Language]*parser.Parser
	logger  *slog.Logger
}

// New returns the store over the catalog importable directories are
// listed and pinned through and the language-parser pairs selection
// runs. Nil or duplicated wiring is a startup failure (kind invalid),
// as deploy.New refuses its wiring. A language with no pair answers
// unavailable when an import chooses it. A nil logger discards
// everything.
func New(pipelines *catalog.Catalog, languages []LanguageParser, logger *slog.Logger) (*Store, error) {
	if pipelines == nil || len(languages) == 0 {
		return nil, &Error{Kind: KindInvalid}
	}
	parsers := make(map[detect.Language]*parser.Parser, len(languages))
	for _, pair := range languages {
		if pair.Language == "" || pair.Parser == nil {
			return nil, &Error{Kind: KindInvalid}
		}
		if _, duplicate := parsers[pair.Language]; duplicate {
			return nil, &Error{Kind: KindInvalid}
		}
		parsers[pair.Language] = pair.Parser
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Store{catalog: pipelines, parsers: parsers, logger: logger}, nil
}

// Directory is one importable directory: a root and the name inside it,
// "" for the root itself.
type Directory struct {
	Root      string
	Directory string
}

// Root is one stored root and its importable directories.
type Root struct {
	// Path is the real path of the root, as the roots store holds it.
	Path string
	// Available is true when the root could be looked in for this answer.
	Available bool
	// Reason is why the root is unavailable, "" when it is available.
	Reason projectfs.ErrorKind
	// Truncated is true when the root holds more than projectfs.MaxListing
	// entries, so not every directory in it was looked at.
	Truncated bool
	// SkippedLinks is how many symbolic links directly inside the root
	// were not followed.
	SkippedLinks int
	// Directories are the importable directories, the root itself first
	// when it holds no pipeline.yaml. Never nil.
	Directories []Directory
}

// List is every stored root with its importable directories.
type List struct {
	Roots []Root
}

// Directories lists every importable directory under every authorized
// root, through the catalog. It changes nothing on disk.
func (s *Store) Directories() List {
	listed := s.catalog.ListImportable()
	out := List{Roots: make([]Root, 0, len(listed.Roots))}
	for _, root := range listed.Roots {
		rootOut := Root{
			Path: root.Path, Available: root.Available, Reason: root.Reason,
			Truncated: root.Truncated, SkippedLinks: root.SkippedLinks,
			Directories: make([]Directory, 0, len(root.Directories)),
		}
		for _, directory := range root.Directories {
			rootOut.Directories = append(rootOut.Directories, Directory{
				Root: directory.Root, Directory: directory.Directory,
			})
		}
		out.Roots = append(out.Roots, rootOut)
	}
	return out
}

// LanguageFound is one supported language a directory holds, as
// internal/detect reports it.
type LanguageFound struct {
	Language    detect.Language
	Manifests   []string
	SourceFiles int
}

// Candidate is one ranked entry-point candidate, with every reason it is
// on the list. None is marked chosen.
type Candidate struct {
	Path     string
	Language detect.Language
	Reasons  []string
}

// Warning is one entry the detection walk skipped.
type Warning struct {
	Path string
	Kind detect.WarningKind
}

// Detection is one directory's detection report. Message is the outcome's
// own sentence, set exactly when Outcome is not found.
type Detection struct {
	Languages  []LanguageFound
	Candidates []Candidate
	Outcome    detect.Outcome
	Message    string
	Stopped    bool
	Warnings   []Warning
}

// The sentences a detection with nothing to choose carries, one per
// outcome that has none. They are the same sentences the import errors
// for those outcomes answer with (internal/httpapi's table, without the
// capital and the full stop).
const (
	// MessageNoCandidate is Detection.Message for a noCandidate outcome.
	MessageNoCandidate = "Supported source files were found here, but none of them imports a supported Kafka client, so there is no entry point to import."
	// MessageNoSupportedLanguage is Detection.Message for a
	// noSupportedLanguage outcome.
	MessageNoSupportedLanguage = "No supported source files were found here (Python, TypeScript or Go), so there is nothing to import."
)

// Detect pins the importable directory at location and reports its
// languages and ranked candidates, reading the disk as it now stands.
// Nothing is parsed and nothing is written. The directory answers as
// the catalog pins it (alreadyPipeline for one holding pipeline.yaml,
// notFound for one that is not importable, the root kinds for a root
// that is not authorized or not available).
func (s *Store) Detect(location catalog.Location) (*Detection, error) {
	pin, err := s.pin(location)
	if err != nil {
		return nil, err
	}
	defer func() { _ = pin.Close() }()
	report, fault := s.detectIn(pin.Path())
	if fault != nil {
		return nil, fault
	}
	return detectionOf(report), nil
}

// Imported is an import that ran: the entry point's language, the entry
// point as named, and the mapped pipeline as JSON
// (pipeline.schema.json's $defs/mappedPipeline). The JSON is handed on
// so no caller here needs the pipeline model to carry it.
type Imported struct {
	Language     detect.Language
	EntryPoint   string
	PipelineJSON []byte
}

// Import re-detects the importable directory at location from disk,
// refuses an entryPoint that fresh detection did not offer, then reads
// that one file through the pin, parses it with its language's parser
// and maps the result. Nothing is written — not into the project, not
// into any agent store — and nothing is kept: the next import of the
// same directory detects, chooses against that detection, parses and
// maps all over again.
//
// An entry point whose file no parser could read is still an import
// that ran: the mapped pipeline carries the parser's warnings and no
// blocks. What never runs answers a *Error: the location kinds, the
// detection outcomes (noCandidate, noSupportedLanguage), an entry point
// detection did not offer (notCandidate), a file over 1 MiB or not text
// (tooLarge, notText), a language with no parser available here
// (unavailable), and any other harness refusal (parseFailed).
func (s *Store) Import(ctx context.Context, location catalog.Location, entryPoint string) (*Imported, error) {
	source, err := s.Open(location, entryPoint)
	if err != nil {
		return nil, err
	}
	mapped, err := s.Map(ctx, source.Language, source.Text)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(mapped)
	if err != nil {
		s.logger.Debug("a mapped pipeline could not be encoded", "kind", string(KindIO))
		return nil, &Error{Kind: KindIO}
	}
	s.logger.Debug("a project was imported", "language", string(source.detected))
	return &Imported{Language: source.detected, EntryPoint: entryPoint, PipelineJSON: encoded}, nil
}

// Source is an offered entry point's text as Open read it, and its
// language in pipeline.schema.json's words.
type Source struct {
	Language pipeline.Language
	Text     []byte
	// detected is the language as detection named it.
	detected detect.Language
}

// Open is the first half of Import: it pins the importable directory at
// location, detects from disk, refuses an entryPoint that fresh detection
// did not offer, and reads that one file through the pin. It is the check
// that only an offered entry point is read, and so the only one a graph
// edit (internal/importedit) can be made in. Its errors are Import's, but
// for the parse: nothing is parsed and nothing is written.
func (s *Store) Open(location catalog.Location, entryPoint string) (*Source, error) {
	if entryPoint == "" || strings.Contains(entryPoint, "\\") || strings.IndexByte(entryPoint, 0) >= 0 {
		return nil, &Error{Kind: KindInvalid}
	}
	pin, pinFault := s.pin(location)
	if pinFault != nil {
		return nil, pinFault
	}
	defer func() { _ = pin.Close() }()

	report, fault := s.detectIn(pin.Path())
	if fault != nil {
		return nil, fault
	}
	switch report.Outcome {
	case detect.NoSupportedLanguage:
		s.logger.Debug("an import found no supported language", "kind", string(KindNoSupportedLanguage))
		return nil, &Error{Kind: KindNoSupportedLanguage}
	case detect.NoCandidate:
		s.logger.Debug("an import found no candidate", "kind", string(KindNoCandidate))
		return nil, &Error{Kind: KindNoCandidate}
	}
	var candidate *detect.Candidate
	for i := range report.Candidates {
		if report.Candidates[i].Path == entryPoint {
			candidate = &report.Candidates[i]
			break
		}
	}
	if candidate == nil {
		s.logger.Debug("an import named an entry point detection did not offer", "kind", string(KindNotCandidate))
		return nil, &Error{Kind: KindNotCandidate}
	}
	language, known := pipelineLanguage(candidate.Language)
	if !known {
		s.logger.Debug("a candidate's language is not a pipeline language", "kind", string(KindUnavailable))
		return nil, &Error{Kind: KindUnavailable}
	}
	text, fault := readCandidate(pin.Path(), entryPoint)
	if fault != nil {
		s.logger.Debug("an import's entry point could not be read", "kind", string(fault.Kind))
		return nil, fault
	}
	return &Source{Language: language, Text: text, detected: candidate.Language}, nil
}

// Map is the second half of Import: it parses text with language's parser
// and maps the result. A language with no parser wired is unavailable, a
// harness refusal is parseFailed or one of the kinds parseFailure keeps, and
// a result that cannot be mapped io. A text no parser could read still maps:
// the mapped pipeline carries the parser's warnings and no blocks. Nothing is
// written.
func (s *Store) Map(ctx context.Context, language pipeline.Language, text []byte) (*pipeline.MappedPipeline, error) {
	detected, known := detectLanguage(language)
	p, wired := s.parsers[detected]
	if !known || !wired || p == nil {
		s.logger.Debug("no parser is wired for an entry point's language", "kind", string(KindUnavailable))
		return nil, &Error{Kind: KindUnavailable}
	}
	result, err := p.Parse(ctx, text)
	if err != nil {
		fault := s.parseFailure(ctx, detected, err)
		s.logger.Debug("an import's parse did not run clean", "kind", string(fault.Kind), "parserKind", string(parser.KindOf(err)))
		return nil, fault
	}
	mapped, err := mapping.Map(result, text, language)
	if err != nil {
		s.logger.Debug("an import's result could not be mapped", "kind", string(KindIO))
		return nil, &Error{Kind: KindIO}
	}
	return mapped, nil
}

// pin pins the importable directory at location through the catalog, its
// refusal already in this package's kinds.
func (s *Store) pin(location catalog.Location) (*catalog.ImportableDir, *Error) {
	pin, err := s.catalog.PinImportable(location)
	if err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("an importable directory was not pinned", "kind", string(fault.Kind))
		return nil, fault
	}
	return pin, nil
}

// detectIn detects in a pinned directory. Detection's own error is the
// directory's: it cannot be looked in, or it stopped being authorized
// during the walk.
func (s *Store) detectIn(directory projectfs.Path) (detect.Report, *Error) {
	report, err := detect.Detect(directory)
	if err != nil {
		fault := fromProject(err)
		s.logger.Debug("a directory could not be detected in", "kind", string(fault.Kind))
		return detect.Report{}, fault
	}
	return report, nil
}

// detectionOf is a detect report in this package's words, message set
// exactly when there is nothing to choose.
func detectionOf(report detect.Report) *Detection {
	out := &Detection{
		Languages:  make([]LanguageFound, 0, len(report.Languages)),
		Candidates: make([]Candidate, 0, len(report.Candidates)),
		Outcome:    report.Outcome,
		Stopped:    report.Stopped,
		Warnings:   make([]Warning, 0, len(report.Warnings)),
	}
	for _, found := range report.Languages {
		manifests := found.Manifests
		if manifests == nil {
			manifests = []string{}
		}
		out.Languages = append(out.Languages, LanguageFound{
			Language: found.Language, Manifests: append([]string(nil), manifests...), SourceFiles: found.SourceFiles,
		})
	}
	for _, candidate := range report.Candidates {
		reasons := candidate.Reasons
		if reasons == nil {
			reasons = []string{}
		}
		out.Candidates = append(out.Candidates, Candidate{
			Path: candidate.Path, Language: candidate.Language, Reasons: append([]string(nil), reasons...),
		})
	}
	for _, warning := range report.Warnings {
		out.Warnings = append(out.Warnings, Warning{Path: warning.Path, Kind: warning.Kind})
	}
	switch report.Outcome {
	case detect.NoCandidate:
		out.Message = MessageNoCandidate
	case detect.NoSupportedLanguage:
		out.Message = MessageNoSupportedLanguage
	}
	return out
}

// pipelineLanguage is a detected language in pipeline.schema.json's
// words.
func pipelineLanguage(language detect.Language) (pipeline.Language, bool) {
	switch language {
	case detect.Python:
		return pipeline.LanguagePython, true
	case detect.TypeScript:
		return pipeline.LanguageTypescript, true
	case detect.Go:
		return pipeline.LanguageGo, true
	}
	return "", false
}

// detectLanguage is pipelineLanguage the other way round.
func detectLanguage(language pipeline.Language) (detect.Language, bool) {
	switch language {
	case pipeline.LanguagePython:
		return detect.Python, true
	case pipeline.LanguageTypescript:
		return detect.TypeScript, true
	case pipeline.LanguageGo:
		return detect.Go, true
	}
	return "", false
}

// parseFailure is a parser harness refusal in this package's kinds. The
// size and text kinds keep their own words, matching the read they can
// also come from; unavailable carries the missing program's own prereq
// sentence when prereq can name it (#51).
func (s *Store) parseFailure(ctx context.Context, language detect.Language, err error) *Error {
	switch parser.KindOf(err) {
	case parser.KindSourceTooLarge:
		return &Error{Kind: KindTooLarge}
	case parser.KindInvalidSource:
		return &Error{Kind: KindNotText}
	case parser.KindUnavailable:
		return &Error{Kind: KindUnavailable, Sentence: unavailableSentence(ctx, language)}
	}
	return &Error{Kind: KindParseFailed}
}

// unavailableSentence is prereq's sentence for the program a language's
// parser runs, when it is not installed, or "" when it cannot be named
// that way (the Go parser runs in process and is never unavailable, so
// it has no tool here).
func unavailableSentence(ctx context.Context, language detect.Language) string {
	var tool prereq.Tool
	switch language {
	case detect.Python:
		tool = prereq.Python3
	case detect.TypeScript:
		tool = prereq.Node
	default:
		return ""
	}
	if entry, ok := prereq.Check(ctx).Entry(tool); ok && entry.Kind == prereq.KindNotInstalled {
		return entry.Sentence
	}
	return ""
}

// candidateSegments splits an entry point path into its segments, or
// answers false for one that is not a relative path below the directory:
// empty, holding a backslash or a NUL, and any empty, "." or ".."
// segment (a trailing "/" is an empty segment). A dot-led file name is
// allowed: detection walked it, and the pin refuses a link on the way.
func candidateSegments(relative string) ([]string, bool) {
	if relative == "" || strings.ContainsAny(relative, "\\\x00") {
		return nil, false
	}
	segments := strings.Split(relative, "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return nil, false
		}
	}
	return segments, true
}

// readCandidate reads the file at relative in the pinned directory, the
// directories on its path pinned one name at a time and the file read by
// its single name in the last one. A file over the source limit is
// tooLarge without being read past it, and bytes that are not UTF-8 or
// hold a NUL notText — the same kinds a parse of them would answer. A
// link or a non-regular file on the path is io: detection never offers
// one, so only a swap reaches it.
func readCandidate(directory projectfs.Path, relative string) ([]byte, *Error) {
	segments, ok := candidateSegments(relative)
	if !ok {
		return nil, &Error{Kind: KindInvalid}
	}
	var pins []*projectfs.PinnedDir
	defer func() {
		for i := len(pins) - 1; i >= 0; i-- {
			_ = pins[i].Close()
		}
	}()
	current := directory
	for _, segment := range segments[:len(segments)-1] {
		next, err := current.Join(segment)
		if err != nil {
			return nil, &Error{Kind: KindInvalid}
		}
		pin, err := next.Pin()
		if err != nil {
			return nil, fromProject(err)
		}
		pins = append(pins, pin)
		current = pin.Path()
	}
	file, err := current.Join(segments[len(segments)-1])
	if err != nil {
		return nil, &Error{Kind: KindInvalid}
	}
	info, err := file.Lstat()
	if err != nil {
		return nil, fromProject(err)
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return nil, &Error{Kind: KindIO}
	case !info.Mode().IsRegular():
		return nil, &Error{Kind: KindIO}
	case info.Size() > detect.MaxSourceSize:
		return nil, &Error{Kind: KindTooLarge}
	}
	opened, err := file.OpenForRead()
	if err != nil {
		return nil, fromProject(err)
	}
	defer func() { _ = opened.Close() }()
	described, err := opened.Stat()
	switch {
	case err != nil:
		return nil, &Error{Kind: KindIO}
	case !described.Mode().IsRegular():
		return nil, &Error{Kind: KindIO}
	case described.Size() > detect.MaxSourceSize:
		return nil, &Error{Kind: KindTooLarge}
	}
	data, err := io.ReadAll(io.LimitReader(opened, detect.MaxSourceSize+1))
	switch {
	case err != nil:
		return nil, &Error{Kind: KindIO}
	case len(data) > detect.MaxSourceSize:
		return nil, &Error{Kind: KindTooLarge}
	case !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0:
		return nil, &Error{Kind: KindNotText}
	}
	return data, nil
}

// fromCatalog is a catalog failure as this package's *Error: the kinds
// the routes answer are kept by name, rootUnavailable with its reason, a
// pipeline directory alreadyPipeline, a link or changed directory
// notFound (not a directory an import may start from), anything else io.
func fromCatalog(err error) *Error {
	var fault *catalog.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	switch fault.Kind {
	case catalog.KindInvalid:
		return &Error{Kind: KindInvalid}
	case catalog.KindNotAuthorized:
		return &Error{Kind: KindNotAuthorized}
	case catalog.KindNotFound, catalog.KindLink:
		return &Error{Kind: KindNotFound}
	case catalog.KindRootIsPipeline:
		return &Error{Kind: KindAlreadyPipeline}
	case catalog.KindRootUnavailable:
		return &Error{Kind: KindRootUnavailable, Reason: fault.Reason}
	}
	return &Error{Kind: KindIO}
}

// fromProject is a projectfs refusal reaching this package's reads and
// detection: forbidden is the authorization answer (the root went away),
// a missing path not found, anything else io.
func fromProject(err error) *Error {
	switch projectfs.KindOf(err) {
	case projectfs.KindForbidden:
		return &Error{Kind: KindNotAuthorized}
	case projectfs.KindNotFound, projectfs.KindNotDirectory:
		return &Error{Kind: KindNotFound}
	}
	return &Error{Kind: KindIO}
}
