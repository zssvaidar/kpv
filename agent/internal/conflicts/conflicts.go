// Package conflicts detects where a pipeline's graph state and its source
// disagree (#44, slice 1): it keeps, per opened pipeline location, the
// snapshot each representation was derived from, reparses and remaps the
// affected files at the agent's trigger points, compares stage by stage, and
// answers a structured report with both versions for everything it may not
// synchronize on its own.
//
// Detection is never live. There is no file watcher and none is added, so an
// external edit is observed at the next trigger and not before. The triggers
// are the three the agent has:
//
//  1. a (re)open derivation, which Derive runs: the first one for a file
//     establishes its snapshot and finds nothing by definition (or, when the
//     file does not parse yet, its first clean reparse does), and a later
//     one reparses and compares;
//  2. the query route's recheck, Check, which also runs after a staged
//     graph edit of an import: internal/importedit stages the edit and tells
//     this store with Staged (staged.go), which reads nothing, and the next
//     trigger compares the file against the staged text;
//  3. the apply pre-check, which Precheck runs before internal/workcopy's
//     Apply (the gate itself is in internal/httpapi, so no workcopy ->
//     conflicts import exists and workcopy is unchanged). It compares and
//     takes no update, because an apply that goes through shows nobody the
//     report; the next Derive or Check reports the update and takes it.
//     DeriveImported takes none either: its caller, internal/importedit,
//     does not show its report.
//
// The pipeline save in internal/httpapi runs Precheck too, and refuses the
// save while a tracked file is one the parser read and refused
// (File.Unparseable); it is a gate, not a fourth trigger, because it takes no
// update.
//
// Snapshots are session state, kept in memory in this process and nowhere
// else, exactly as #96's imported model is kept nowhere between sessions:
// Forget drops a pipeline's, an agent restart drops all of them, and the next
// derivation rebuilds what it is asked for.
//
// Synchronization is limited to what maps reliably. Reliability is read from
// internal/mapping's outcome and never judged again here: a stage is reliable
// when the mapping made it the typed block of its type, and unreliable when it
// became an opaque unsupportedCode block (an invalid configuration, a region
// no parser recognized, or a gap holding code). A reliable stage that matched
// and whose source changed is auto-updated, unless its file also has a staged
// change; everything else — either side unreliable, no match for a block id, a
// graph version the user chose to keep whose source has changed again, or a
// source edit under a staged change — is a conflict carrying both versions.
//
// A resolve acts only on the standing report: a resolution naming a path or
// block id the report holds no conflict for is KindNotFound, there is no
// such conflict to resolve in this pipeline, and the whole request is refused
// with nothing resolved. Only a request that is not well formed, or keepGraph
// on a stage the graph holds no version of, is KindInvalid; in an import
// (#97) also keepGraph on a version that cannot be written back, and a file
// whose staged edit is not known.
//
// For an imported file (#97) the graph side is what its staged text maps to,
// or the source when nothing is staged (staged.go). A resolve there plans the
// edits that make the graph side true of the source and hands them to a
// Writer, which internal/importedit gives it.
//
// Nothing here writes to the project. It reads source files through the
// catalog's guarded reads only, and no path in it rewrites or deletes an
// opaque block's source text; no file bytes ride the report either, because an
// unreliable stage's version is the SHA-256 of its block text and not the text
// (opaqueVersion).
package conflicts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/mapping"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// LanguageParser is one wired parser for one pipeline language, paired
// explicitly as internal/importer pairs its parsers, so this package imports
// no parser package and internal/httpapi imports none either.
type LanguageParser struct {
	Language pipeline.Language
	Parser   *parser.Parser
}

// Outcome is what the compare made of one stage.
type Outcome string

// The outcomes, schema/conflicts.schema.json's conflictOutcome.
const (
	// AutoUpdated is a reliable matched stage whose source changed: the
	// graph block takes the source configuration, and the snapshot advances
	// when the Derive or Check that reports it ends (a Precheck reports it
	// and leaves it to the next of those).
	AutoUpdated Outcome = "autoUpdated"
	// Conflict is a stage that may not be synchronized on a guess; both
	// versions are kept and the apply is blocked until it is resolved.
	Conflict Outcome = "conflict"
	// Warning blocks nothing; today it is only an edit next to an opaque
	// block.
	Warning Outcome = "warning"
	// ParseFailed is pipeline-level: the file no longer parses, or is gone.
	ParseFailed Outcome = "parseFailed"
)

// Reason is why a finding is what it is.
type Reason string

// The reasons, schema/conflicts.schema.json's conflictReason.
const (
	ReasonUpdated          Reason = "updated"
	ReasonUnreliableSource Reason = "unreliableSource"
	ReasonUnreliableGraph  Reason = "unreliableGraph"
	ReasonUnmatched        Reason = "unmatched"
	ReasonKeptGraph        Reason = "keptGraph"
	ReasonStagedChange     Reason = "stagedChange"
	ReasonOpaqueAdjacent   Reason = "opaqueAdjacent"
	ReasonParseFailed      Reason = "parseFailed"
	ReasonMissing          Reason = "missing"
)

// Messages is the one sentence each reason answers with. They name no path
// and no file bytes, as every other failure table in the agent does.
var Messages = map[Reason]string{
	ReasonUpdated:          "The source changed and this stage maps reliably on both sides, so the graph block took the source configuration.",
	ReasonUnreliableSource: "This stage is not readable as a typed block in the source as it now reads, so it is not synchronized and both versions are kept.",
	ReasonUnreliableGraph:  "The version the graph holds for this stage is not a typed block, so it is not synchronized and both versions are kept.",
	ReasonUnmatched:        "No stage of this block id is on the other side, so a match would be a guess; both sides are kept as they are.",
	ReasonKeptGraph:        "This is the version you chose to keep, and the source has changed again since, so it was not overwritten.",
	ReasonStagedChange:     "This file also has a staged change, so the source's version was not taken; both sides are kept as they are.",
	ReasonOpaqueAdjacent:   "This change is next to a block the tool cannot read, so it may affect that block.",
	ReasonParseFailed:      "This file no longer parses, so the graph keeps its last good state and nothing was compared.",
	ReasonMissing:          "This file is no longer there, so the graph keeps its last good state and nothing was compared.",
}

// Reliability is whether the mapping made the stage a typed block.
type Reliability string

// The two reliabilities, schema/conflicts.schema.json's conflictReliability.
const (
	Reliable   Reliability = "reliable"
	Unreliable Reliability = "unreliable"
)

// FileState is what the last trigger found a tracked file to be.
type FileState string

// The file states, schema/conflicts.schema.json's conflictFileState.
const (
	Parsed       FileState = "parsed"
	ParseFailure FileState = "parseFailed"
	Missing      FileState = "missing"
)

// Choice is one resolution's choice.
type Choice string

// The two choices, schema/conflicts.schema.json's conflictChoice. There is no
// field-level merge: two edits to the same stage are never merged here.
const (
	KeepGraph  Choice = "keepGraph"
	KeepSource Choice = "keepSource"
)

// Resolution is one stage resolved: the file it is in, its block id and the
// choice.
type Resolution struct {
	Path    string
	BlockID string
	Choice  Choice
}

// Finding is one thing the compare found. Graph is set exactly when the graph
// side holds a version of the stage and Source exactly when the source as it
// now reads does, so an inserted or a deleted stage carries one of them, and
// a pipeline-level finding or an adjacency warning carries neither. Both are
// plain stage-configuration objects, the block's own properties without type
// and id, which BlockID already says.
type Finding struct {
	Outcome     Outcome
	Reason      Reason
	Reliability Reliability
	Message     string
	// BlockID is set for every finding about one stage, and empty for a
	// pipeline-level one.
	BlockID string
	// OpaqueBlockID is the neighbouring opaque block, set exactly with
	// ReasonOpaqueAdjacent.
	OpaqueBlockID string
	Graph         map[string]any
	HasGraph      bool
	Source        map[string]any
	HasSource     bool
}

// File is one tracked source file in a report.
type File struct {
	Path  string
	State FileState
	// SHA256 is the hash of the exact bytes the last trigger read, set
	// unless the file was gone.
	SHA256 string
	// Findings are in source order with the pipeline-level ones first.
	Findings []Finding
	// Messages are the parser's warnings for a file that no longer parses.
	Messages []string
	// Unparseable is true only when the parser read the file and refused
	// it, which is what blocks a pipeline save in internal/httpapi. A parser
	// that could not run (no python3, a timeout, a crash) leaves it false,
	// because that says nothing about the file, and so never blocks a save.
	// A trigger that could not read the file, or map its reparse, clears it
	// and keeps the rest of the file as it was. It is internal and not in
	// the schema.
	Unparseable bool
}

// Report is what the last detection made of one pipeline.
type Report struct {
	catalog.Location
	// Files are sorted by path in byte order; empty for a pipeline nothing
	// has been derived for in this session.
	Files []File
	// Blocked is true exactly when a file is not parsed or a finding is a
	// conflict or a parse failure, which is what stops the apply. The block
	// is pipeline-scoped because an apply is atomic per working copy.
	Blocked bool
}

// stage is one stage of one file in the snapshot: the mapping's block id, the
// range it was last seen at, the version each side holds and whether each is
// reliable. standing marks a graph version the user chose to keep, and
// settled the source version at that resolution, which is what keeps the same
// divergence from reporting again. unmatched marks a stage whose block id
// stopped naming the same stage on both sides — it was gone from the source,
// or the file shifted while its two sides differed — and it stays set until
// the two sides read the same again or a resolution clears it, so a later
// trigger that no longer sees the shift still reports the stage as a conflict
// and never auto-updates it from another stage's configuration.
type stage struct {
	blockID        string
	start, end     int
	graph          map[string]any
	hasGraph       bool
	graphReliable  bool
	source         map[string]any
	hasSource      bool
	sourceReliable bool
	standing       bool
	settled        map[string]any
	hasSettled     bool
	unmatched      bool
	// pending marks an update the last compare found and has not taken yet:
	// Derive and Check take it once every file was visited, so it is taken
	// only by a trigger whose report names it. Every compare clears it first.
	pending bool
	// base is the source version when an imported file's staged edit was
	// made (#97), set while snapshot.edit is; a source that still reads as
	// it is no finding, because the difference is the user's own edit.
	base         map[string]any
	hasBase      bool
	baseReliable bool
	// deleted marks a stage the staged edit deletes; it has no graph side.
	deleted bool
}

// snapshot is one tracked source file's session state: the hash of the bytes
// it was last derived from, what the parser made of them, the stages in
// source order and the findings the last trigger left standing.
type snapshot struct {
	path     string
	sha256   string
	state    FileState
	messages []string
	stages   []*stage
	findings []Finding
	// unparseable is File.Unparseable: the last trigger that read the file
	// handed it to the parser, which refused it. A trigger that cannot read
	// or map the file clears it, because the bytes the parser refused are no
	// longer what it found.
	unparseable bool
	// established is whether the file has held a good parse at least once.
	// A parse failure or a missing file never sets it, and nothing resets it.
	established bool
	// language is the language an imported file (#97) was derived with,
	// which its reparse keeps; one import can have entry points in several
	// languages. It is empty for a pipeline's file, whose language is the
	// pipeline's.
	language pipeline.Language
	// edit is the imported file's staged edit, nil when nothing of this
	// session is staged for it (staged.go).
	edit *stagedEdit
}

// Store keeps the snapshots of every pipeline opened in this agent session.
// It is safe for concurrent use; every method holds the one mutex for the
// whole of its work, so two triggers on one pipeline are serialized and
// neither reads a half-updated snapshot.
type Store struct {
	catalog *catalog.Catalog
	parsers map[pipeline.Language]*parser.Parser
	logger  *slog.Logger

	mutex    sync.Mutex
	sessions map[string]map[string]*snapshot
}

// New returns the store over the catalog source files are read through and
// the language-parser pairs reparsing runs. Nil or duplicated wiring is a
// startup failure (kind invalid), as importer.New refuses its wiring. A
// language with no pair answers unavailable when a derivation names it. A nil
// logger discards everything.
func New(pipelines *catalog.Catalog, languages []LanguageParser, logger *slog.Logger) (*Store, error) {
	if pipelines == nil || len(languages) == 0 {
		return nil, &Error{Kind: KindInvalid}
	}
	parsers := make(map[pipeline.Language]*parser.Parser, len(languages))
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
	return &Store{catalog: pipelines, parsers: parsers, sessions: map[string]map[string]*snapshot{}, logger: logger}, nil
}

// key identifies one pipeline's session state. The location's root and
// directory are the identity everywhere in the agent, never the pipeline id,
// and a NUL cannot be in either, so it separates them unambiguously.
func key(location catalog.Location) string {
	return location.Root + "\x00" + location.Directory
}

// Derive runs the (re)open derivation trigger for one source file of the
// pipeline at location: it reads the file through the catalog, parses it with
// the pipeline's language's parser and maps the result. The first derivation
// of a path establishes its snapshot and finds nothing, by definition (when it
// does not parse, its first clean reparse does instead); a later one compares stage by stage against the snapshot, auto-updates what maps
// reliably on both sides and reports everything else.
//
// It answers the pipeline's whole report, so a caller sees the other tracked
// files' standing findings beside this one's. Nothing is written.
//
// staged says whether a path has a staged change in the pipeline's working
// copy (#43); nil means nothing is staged. A stage that would auto-update in a
// file with a staged change is a stagedChange conflict instead, because the
// staged change and the source's are two edits to one file. The caller works
// it out before the call, so this package never imports internal/workcopy and
// never holds its lock while the working copy is read.
func (s *Store) Derive(ctx context.Context, location catalog.Location, path string, staged func(path string) bool) (*Report, error) {
	if kind := catalog.CheckStagedPath(path); kind != "" {
		return nil, &Error{Kind: ErrorKind(kind)}
	}
	if catalog.IsPipelineFile(path) {
		return nil, &Error{Kind: KindReserved}
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	language, fault := s.languageOf(location)
	if fault != nil {
		return nil, fault
	}
	// The directory was opened as a pipeline, so what was derived there as
	// an import is dropped.
	s.dropKind(location, true)
	files := s.sessions[key(location)]
	_, tracked := files[path]
	if fault := s.visit(ctx, location, language, false, path, tracked, isStaged(staged, path)); fault != nil {
		return nil, fault
	}
	report := s.reportLocked(location)
	s.advancePending(location)
	return report, nil
}

// DeriveImported is Derive for one source file of the importable directory
// at location (#97), one holding no pipeline.yaml, parsed with the parser of
// language: an import has no pipeline.yaml to declare one, and one import
// can have entry points in several languages, so each file keeps the
// language it was first derived with. The path checks are Derive's. A
// language with no parser wired is KindUnavailable, and a path already
// derived here with another language is KindInvalid.
//
// The directory is pinned through the catalog (PinImportable, and the file
// read with ReadImportedSource), so a pipeline directory is refused
// (KindChanged: it is no longer the import it was opened as) and every other
// location refusal is the catalog's. What was derived at the location as a
// pipeline is dropped, because the directory was opened again as an import.
// The first derivation of a path establishes its snapshot and finds nothing;
// a later one compares as Derive does, and takes no update, as Precheck takes
// none: its caller does not show its report, and an update is taken only by a
// trigger whose report names it, so the next Check reports and takes it.
// Nothing is written.
func (s *Store) DeriveImported(ctx context.Context, location catalog.Location, language pipeline.Language, path string, staged func(path string) bool) (*Report, error) {
	if kind := catalog.CheckStagedPath(path); kind != "" {
		return nil, &Error{Kind: ErrorKind(kind)}
	}
	if catalog.IsPipelineFile(path) {
		return nil, &Error{Kind: KindReserved}
	}
	if language == "" {
		return nil, &Error{Kind: KindInvalid}
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if _, wired := s.parsers[language]; !wired {
		s.logger.Debug("no parser is wired for an import's language", "kind", string(KindUnavailable))
		return nil, &Error{Kind: KindUnavailable}
	}
	pinned, err := s.catalog.PinImportable(location)
	if err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("an import was not pinned for a conflict check", "kind", string(fault.Kind))
		return nil, fault
	}
	_ = pinned.Close()
	files := s.sessions[key(location)]
	file, tracked := files[path]
	if tracked && file.language != "" && file.language != language {
		return nil, &Error{Kind: KindInvalid}
	}
	s.dropKind(location, false)
	_, tracked = s.sessions[key(location)][path]
	if fault := s.visit(ctx, location, language, true, path, tracked, isStaged(staged, path)); fault != nil {
		return nil, fault
	}
	if file := s.sessions[key(location)][path]; file != nil {
		file.language = language
	}
	return s.reportOf(location, s.kindOf(location, true)), nil
}

// dropKind drops a location's snapshots of one kind: imported files when
// imported is set, a pipeline's otherwise. The caller holds the mutex.
func (s *Store) dropKind(location catalog.Location, imported bool) {
	files := s.sessions[key(location)]
	for path, file := range files {
		if (file.language != "") == imported {
			delete(files, path)
		}
	}
}

// kindOf is a location's snapshots of one kind: imported files when imported
// is set, a pipeline's otherwise. The other kind's are left where they are:
// a directory that changed kind without being derived again keeps them, and
// they are neither compared nor reported until it is. The caller holds the
// mutex.
func (s *Store) kindOf(location catalog.Location, imported bool) map[string]*snapshot {
	out := map[string]*snapshot{}
	for path, file := range s.sessions[key(location)] {
		if (file.language != "") == imported {
			out[path] = file
		}
	}
	return out
}

// Check runs the staged-edit trigger and the query route's recheck: every
// file already tracked for the pipeline is reparsed, remapped and compared
// again. The apply gate runs Precheck, the same compare without taking an
// update.
//
// The pipeline is opened through the catalog first, on every call, so the
// location is validated as every other pipeline route validates it: a root
// outside the roots is KindNotAuthorized, a stored root that is gone
// KindRootUnavailable, a directory holding no listed pipeline KindNotFound and
// a language with no parser wired KindUnavailable, and no empty report ever
// echoes a location the catalog refuses. A pipeline nothing has been derived
// for is opened (so the location is validated) but nothing is read; it
// answers an empty report, which is not a claim that there is no divergence,
// only that nothing was derived here to compare with.
//
// The cost is one read of pipeline.yaml per call, tracked or not.
//
// Only when the catalog answers KindNotFound is the location tried as an
// import (#97): an importable directory, pinned with PinImportable and
// released at once, has its imported files compared, each with the language
// it was derived with and read with ReadImportedSource, and with nothing
// imported tracked answers an empty report with no error, because a working
// copy survives an agent restart and these snapshots do not. A directory that
// is neither answers that first KindNotFound, and so does one whose
// pipeline's files are still tracked here (a pipeline that went away). The
// files of the other kind of directory are left as they are, not compared
// and not reported.
//
// staged is Derive's: whether a path has a staged change, nil for none.
//
// An update the compare finds is taken (the graph advances to the source)
// only after every file was visited without an error, and the report answered
// carries the graph version from before it: an update is taken only by a
// trigger whose report names it. A check that stops at an error takes none,
// so the next one reports them.
func (s *Store) Check(ctx context.Context, location catalog.Location, staged func(path string) bool) (*Report, error) {
	return s.check(ctx, location, staged, true)
}

// Precheck is Check without taking any update: it compares every tracked file
// and answers the report, and the graph stays where it was, so an update it
// finds is reported, and taken, by the next Derive or Check. The apply gate
// and the pipeline-save gate in internal/httpapi run it on every apply and
// every save, because a request that goes through shows nobody the report.
//
// Unlike Check it does not stop at a file it cannot read: it visits every
// tracked file and answers the report as it then stands together with the
// first fault in path order, so the save gate still sees a file that does not
// parse when another one is a link. The apply gate reads the fault first and
// answers it. A pipeline that does not open, or a language with no parser,
// fails before any file is visited and answers a nil report with its fault,
// as Check does. Its errors are Check's.
func (s *Store) Precheck(ctx context.Context, location catalog.Location, staged func(path string) bool) (*Report, error) {
	return s.check(ctx, location, staged, false)
}

// check is Check when advance is set and Precheck when it is not. Every
// tracked file is visited in path order. Check stops at the first fault and
// answers a nil report, so it takes no update; Precheck visits the rest and
// answers the report beside the first fault, and takes no update either way.
// With no fault the error is a plain nil, never a nil *Error.
func (s *Store) check(ctx context.Context, location catalog.Location, staged func(path string) bool, advance bool) (*Report, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	language, imported, fault := s.locate(location)
	if fault != nil {
		return nil, fault
	}
	files := s.kindOf(location, imported)
	if len(files) == 0 {
		return s.reportOf(location, files), nil
	}
	var first *Error
	for _, path := range sortedPaths(files) {
		fileLanguage := language
		if imported {
			fileLanguage = files[path].language
		}
		fault := s.visit(ctx, location, fileLanguage, imported, path, true, isStaged(staged, path))
		if fault == nil {
			continue
		}
		if advance {
			return nil, fault
		}
		if first == nil {
			first = fault
		}
	}
	report := s.reportOf(location, files)
	if first != nil {
		return report, first
	}
	if advance {
		advancePending(files)
	}
	return report, nil
}

// locate opens the location as Check, Precheck and Resolve need it: as a
// pipeline through the catalog, with its declared language, and only when
// that is KindNotFound as an import (#97), pinned with PinImportable and
// released at once, with imported set and no language (each imported file
// keeps its own). A directory that is neither answers the first KindNotFound.
// So does a directory that was opened as a pipeline in this session, whose
// pipeline's files are still tracked here, and that holds no pipeline.yaml
// any more: it is a pipeline that went away, as before, until it is derived
// again as an import. The caller holds the mutex.
func (s *Store) locate(location catalog.Location) (pipeline.Language, bool, *Error) {
	language, fault := s.languageOf(location)
	if fault == nil || fault.Kind != KindNotFound {
		return language, false, fault
	}
	pinned, err := s.catalog.PinImportable(location)
	if err != nil {
		return "", false, fault
	}
	_ = pinned.Close()
	if len(s.kindOf(location, false)) > 0 {
		return "", false, fault
	}
	return "", true, nil
}

// advancePending takes every update the last compares found in the
// pipeline: the graph side of each pending stage becomes its source side.
// The caller holds the mutex and has already drawn the report.
func (s *Store) advancePending(location catalog.Location) {
	advancePending(s.sessions[key(location)])
}

// advancePending takes every pending update of the files given.
func advancePending(files map[string]*snapshot) {
	for _, file := range files {
		for _, found := range file.stages {
			if !found.pending {
				continue
			}
			found.graph, found.hasGraph, found.graphReliable = copyOf(found.source), found.hasSource, found.sourceReliable
			found.pending = false
		}
	}
}

// clearPending drops every update a file's last compare found and nothing
// took; the trigger visiting it now decides afresh.
func clearPending(file *snapshot) {
	for _, found := range file.stages {
		found.pending = false
	}
}

// isStaged is staged(path), false when staged is nil.
func isStaged(staged func(path string) bool, path string) bool {
	return staged != nil && staged(path)
}

// Report answers the pipeline's standing report, from the last trigger, with
// nothing reparsed and nothing read.
func (s *Store) Report(location catalog.Location) *Report {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.reportLocked(location)
}

// Forget drops a pipeline's session state, which is what closing a pipeline
// does; the next derivation rebuilds it from disk. An agent restart drops
// every pipeline's the same way, because nothing here is persisted.
func (s *Store) Forget(location catalog.Location) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.sessions, key(location))
}

// Resolve records one choice per stage and answers the report as it then
// stands. A resolve either applies all of its resolutions or applies none.
//
// The shape is checked first, for every resolution, before anything is
// looked up: no resolutions, a choice that is neither keepGraph nor
// keepSource, or the same path and block id twice is KindInvalid. Then the
// pipeline is opened through the catalog, as Check opens it, so a location
// the catalog refuses answers its kind (KindInvalid for a malformed one,
// KindNotAuthorized, KindRootUnavailable, KindNotFound) and never reads as a
// missing conflict; that is one read of pipeline.yaml per resolve. A
// location the catalog does not find is tried as an import as Check tries
// it, and then only the imported files are resolved in. Then every
// resolution has to name a stage the standing report holds a conflict for: a
// path or block id it holds no conflict for is KindNotFound ("there is no
// such conflict to resolve in this pipeline"), because the request is well
// formed and names something that is not there, and the whole request is
// refused with nothing recorded.
//
// A resolution names a path, a block id and a choice and carries no hash, so
// it acts on the stage as the last trigger left it in the snapshot, not on the
// version the user was shown if the source has changed since without a
// trigger. The next trigger compares the file as it then reads, so a source
// changed after the report is a fresh finding there and is never settled
// unseen.
//
// In a pipeline's files write is not called and nothing is staged:
//
//   - keepGraph keeps the graph version. The stage's snapshot advances to the
//     source as it now reads, with the graph version recorded as the standing
//     version and the source version it was resolved against settled, so the
//     same divergence does not report again and a later change to that stage
//     in the source is a fresh conflict. On a stage the graph holds no
//     version of it is KindInvalid, because there is nothing to keep.
//   - keepSource gives the graph block the source configuration, so the next
//     compare finds the two sides equal.
//
// In an import's files (#97) the graph side is what the staged text maps to,
// so a choice is a text to stage. A nil write is KindUnavailable, and a file
// whose staged edit is not known (the agent started again) is KindInvalid:
// what was edited is not known any more, so the way out is to discard the
// staged change. keepSource gives the stage the source side and clears a
// delete. keepGraph needs a typed version on both sides, or a deleted stage
// whose source is typed, else KindInvalid: an opaque block is never
// rewritten, and a stage gone from the source is not put back on a guess.
// The choices are made on a copy; then every file touched gets a plan
// (planOf), and write is called once with all of them. A plan is final when
// no conflict is left in its file, and only a final one is staged; the others
// are checked, so a choice that cannot be written is refused at once. An
// error from write answers that error, its kind passed through, and records
// nothing, so the same resolve can be sent again. On success the copy is
// kept and each final file's staged edit is the text write answered.
//
// write runs while the store's mutex is held, as the parser runs already do,
// so it must never call back into the store.
func (s *Store) Resolve(location catalog.Location, resolutions []Resolution, write Writer) (*Report, error) {
	if len(resolutions) == 0 {
		return nil, &Error{Kind: KindInvalid}
	}
	seen := map[string]bool{}
	for _, resolution := range resolutions {
		if resolution.Choice != KeepGraph && resolution.Choice != KeepSource {
			return nil, &Error{Kind: KindInvalid}
		}
		at := resolution.Path + "\x00" + resolution.BlockID
		if seen[at] {
			return nil, &Error{Kind: KindInvalid}
		}
		seen[at] = true
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	_, imported, fault := s.locate(location)
	if fault != nil {
		return nil, fault
	}
	files := s.kindOf(location, imported)
	type target struct {
		file  *snapshot
		stage *stage
	}
	targets := make([]target, 0, len(resolutions))
	for _, resolution := range resolutions {
		file := files[resolution.Path]
		if file == nil || !hasConflictFor(file, resolution.BlockID) {
			return nil, &Error{Kind: KindNotFound}
		}
		found := stageOf(file, resolution.BlockID)
		if found == nil {
			return nil, &Error{Kind: KindInvalid}
		}
		if !imported && resolution.Choice == KeepGraph && !found.hasGraph {
			// A stage only the source has: the graph holds no version to
			// keep, so keepGraph would silence the finding while the graph
			// never gains the block, and the gate would then let the apply
			// through on a divergence nobody resolved.
			return nil, &Error{Kind: KindInvalid}
		}
		targets = append(targets, target{file: file, stage: found})
	}
	if imported {
		return s.resolveImport(location, files, resolutions, write)
	}
	for index, resolution := range resolutions {
		apply(targets[index].file, targets[index].stage, resolution.Choice)
	}
	s.logger.Debug("conflicts were resolved", "stages", len(resolutions))
	return s.reportOf(location, files), nil
}

// resolveImport is Resolve in an import's files, once every resolution
// names a standing conflict. The caller holds the mutex.
func (s *Store) resolveImport(location catalog.Location, files map[string]*snapshot, resolutions []Resolution, write Writer) (*Report, error) {
	if write == nil {
		s.logger.Debug("an import's conflicts were not resolved", "kind", string(KindUnavailable))
		return nil, &Error{Kind: KindUnavailable}
	}
	work := map[string]*working{}
	for _, resolution := range resolutions {
		file := files[resolution.Path]
		if file.edit != nil && !file.edit.known {
			return nil, &Error{Kind: KindInvalid}
		}
		w := work[resolution.Path]
		if w == nil {
			w = workOn(file)
			work[resolution.Path] = w
		}
		found := stageOf(&snapshot{stages: w.stages}, resolution.BlockID)
		if found == nil {
			return nil, &Error{Kind: KindInvalid}
		}
		if resolution.Choice == KeepGraph && !keepableGraph(found) {
			return nil, &Error{Kind: KindInvalid}
		}
		resolveImported(w, found, resolution.Choice)
	}
	paths := make([]string, 0, len(work))
	for path := range work {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	plans := make([]Plan, 0, len(paths))
	for _, path := range paths {
		plans = append(plans, planOf(work[path]))
	}
	texts, fault := writeAll(write, plans)
	if fault != nil {
		s.logger.Debug("an import's conflicts were not resolved", "kind", string(fault.Kind))
		return nil, fault
	}
	for index, path := range paths {
		commit(work[path], plans[index], texts[path])
	}
	s.logger.Debug("an import's conflicts were resolved", "stages", len(resolutions))
	return s.reportOf(location, files), nil
}

// apply records one choice on one stage and clears the finding it resolved.
func apply(file *snapshot, found *stage, choice Choice) {
	switch choice {
	case KeepGraph:
		found.standing, found.unmatched = true, false
		found.settled, found.hasSettled = copyOf(found.source), found.hasSource
	case KeepSource:
		found.graph, found.hasGraph = copyOf(found.source), found.hasSource
		found.graphReliable = found.sourceReliable
		found.standing, found.settled, found.hasSettled, found.unmatched = false, nil, false, false
		if !found.hasSource {
			// The stage is gone from the source and the source wins, so the
			// graph drops it rather than keeping a block nothing maps to.
			remaining := make([]*stage, 0, len(file.stages))
			for _, other := range file.stages {
				if other != found {
					remaining = append(remaining, other)
				}
			}
			file.stages = remaining
		}
	}
	kept := make([]Finding, 0, len(file.findings))
	for _, finding := range file.findings {
		if finding.Outcome == Conflict && finding.BlockID == found.blockID {
			continue
		}
		kept = append(kept, finding)
	}
	file.findings = kept
}

func hasConflictFor(file *snapshot, blockID string) bool {
	for _, finding := range file.findings {
		if finding.Outcome == Conflict && finding.BlockID == blockID {
			return true
		}
	}
	return false
}

func stageOf(file *snapshot, blockID string) *stage {
	for _, found := range file.stages {
		if found.blockID == blockID {
			return found
		}
	}
	return nil
}

// languageOf is the pipeline's declared language, which selects the parser
// reparsing runs. It opens the pipeline through the catalog, so a pipeline
// that is not listed, or whose root is not authorized or available, answers
// as every other guarded read does; a pipeline.yaml that does not parse or
// does not validate is KindUnreadable, the catalog's own kind for it.
func (s *Store) languageOf(location catalog.Location) (pipeline.Language, *Error) {
	document, err := s.catalog.Open(location)
	if err != nil {
		fault := fromCatalog(err)
		s.logger.Debug("a pipeline was not opened for a conflict check", "kind", string(fault.Kind))
		return "", fault
	}
	if document.Pipeline == nil {
		return "", &Error{Kind: KindIO}
	}
	language := document.Pipeline.Language
	if _, wired := s.parsers[language]; !wired {
		s.logger.Debug("no parser is wired for a pipeline's language", "kind", string(KindUnavailable))
		return "", &Error{Kind: KindUnavailable}
	}
	return language, nil
}

// visit reads, parses, maps and compares one file, read with
// ReadImportedSource when imported is set and ReadSource otherwise, and
// parsed with language's parser. tracked says whether a
// snapshot for it already exists: a file that is gone is KindNotFound for a
// first derivation, which derived nothing, and the missing state for one that
// was tracked, whose last good state stands. staged is whether the file has a
// staged change, which compare reads.
//
// A tracked file that cannot be read, or whose reparse cannot be mapped,
// answers the fault with its unparseable flag cleared and the rest of its
// snapshot as it was: what the parser refused before is not what is on disk
// now, so it no longer blocks a save. An untracked file gets no snapshot.
func (s *Store) visit(ctx context.Context, location catalog.Location, language pipeline.Language, imported bool, path string, tracked, staged bool) *Error {
	read := s.catalog.ReadSource
	if imported {
		read = s.catalog.ReadImportedSource
	}
	parse, wired := s.parsers[language]
	if !wired {
		return &Error{Kind: KindUnavailable}
	}
	file, err := read(location, path)
	if err != nil {
		fault := fromCatalog(err)
		if fault.Kind == KindNotFound && tracked {
			s.markMissing(location, path)
			return nil
		}
		s.clearUnparseable(location, path)
		s.logger.Debug("a source file was not read for a conflict check", "kind", string(fault.Kind))
		return fault
	}
	source := []byte(file.Text)
	result, parseErr := parse.Parse(ctx, source)
	if parseErr != nil {
		s.markParseFailed(location, path, file.SHA256, []string{parserSentence(parseErr)}, false)
		return nil
	}
	mapped, mapErr := mapping.Map(result, source, language)
	if mapErr != nil {
		s.clearUnparseable(location, path)
		s.logger.Debug("a reparse could not be mapped", "kind", string(KindIO))
		return &Error{Kind: KindIO}
	}
	if result.Status == parser.ParserStatusUnparseable {
		s.markParseFailed(location, path, file.SHA256, warningsOf(mapped), true)
		return nil
	}
	s.compare(location, path, file.SHA256, blocksOf(mapped, source), source, staged)
	return nil
}

// parserSentence is the one sentence a harness refusal rides into the report
// as. It names the refusal's kind and nothing else: no path, no stderr and no
// file bytes.
func parserSentence(err error) string {
	return fmt.Sprintf("The parser did not run clean (%s), so nothing was compared.", parser.KindOf(err))
}

// warningsOf is a mapped pipeline's warning messages, in order. A warning's
// range and block id are not carried: the message is what is shown.
func warningsOf(mapped *pipeline.MappedPipeline) []string {
	out := make([]string, 0, len(mapped.Warnings))
	for _, warning := range mapped.Warnings {
		out = append(out, warning.Message)
	}
	return out
}

// block is one mapped block as the compare reads it: its id, its range, and
// the version that rides the report.
type block struct {
	blockID    string
	start, end int
	reliable   bool
	version    map[string]any
}

// blocksOf is the mapped pipeline's blocks in source order, each with the
// version of it that may ride a report: a reliable block's own properties
// without type and id (the blockId says both), and an unreliable one's
// opaqueVersion, which holds the hash of its text and never the text.
func blocksOf(mapped *pipeline.MappedPipeline, source []byte) []block {
	out := make([]block, 0, len(mapped.Blocks))
	for _, mappedBlock := range mapped.Blocks {
		object := objectOf(mappedBlock.Block)
		id, _ := object["id"].(string)
		reliable := object["type"] != mapping.UnsupportedCode
		entry := block{blockID: id, start: mappedBlock.Range.Start, end: mappedBlock.Range.End, reliable: reliable}
		if reliable {
			delete(object, "id")
			delete(object, "type")
			entry.version = object
		} else {
			entry.version = opaqueVersion(source[mappedBlock.Range.Start:mappedBlock.Range.End], object)
		}
		out = append(out, entry)
	}
	return out
}

// opaqueVersion is what an opaque block's side of a finding carries: the
// SHA-256 of its exact source text, so a change to it is seen, and the reason
// the mapping or the parser gave when there was one. The text itself never
// rides the report, and nothing here rewrites or deletes it.
func opaqueVersion(text []byte, object map[string]any) map[string]any {
	sum := sha256.Sum256(text)
	version := map[string]any{"sha256": hex.EncodeToString(sum[:])}
	if reason, ok := object["reason"].(string); ok && reason != "" {
		version["reason"] = reason
	}
	return version
}

// objectOf is a mapped block as a plain object, with its numbers kept by
// value: the mapping hands a map for a typed block and a struct for an opaque
// one, and json.Number keeps a parser's literal rather than turning 3 into 3.0.
func objectOf(value pipeline.GraphBlock) map[string]any {
	encoded, err := json.Marshal(value)
	if err != nil {
		return map[string]any{}
	}
	decoder := json.NewDecoder(strings.NewReader(string(encoded)))
	decoder.UseNumber()
	var object map[string]any
	if err := decoder.Decode(&object); err != nil || object == nil {
		return map[string]any{}
	}
	return object
}

// markMissing records that a tracked file is gone: its last good stages
// stand, the graph is not emptied, and the pipeline's apply is blocked.
func (s *Store) markMissing(location catalog.Location, path string) {
	file := s.snapshotFor(location, path)
	clearPending(file)
	file.state, file.sha256, file.messages, file.unparseable = Missing, "", nil, false
	file.findings = []Finding{{Outcome: ParseFailed, Reason: ReasonMissing, Reliability: Unreliable, Message: Messages[ReasonMissing]}}
	s.logger.Debug("a tracked source file is gone", "state", string(Missing))
}

// markParseFailed records a file that no longer parses: the last good stages
// are kept and still drawn, and the parser's own warnings are carried as the
// messages. Until a clean reparse the apply is blocked (the gate reads the
// report) and so is the pipeline save when the parser read the file and
// refused it (unparseable; internal/httpapi's save gate), and for an import
// so is a graph edit (internal/importedit's gate refuses an edit while the
// file is not parsed). The source write is left open on purpose: it is
// how the file is repaired. No stage compare is attempted, so nothing is
// auto-updated from a failed parse and the graph is never emptied.
func (s *Store) markParseFailed(location catalog.Location, path, sha string, messages []string, unparseable bool) {
	file := s.snapshotFor(location, path)
	clearPending(file)
	file.state, file.sha256, file.unparseable = ParseFailure, sha, unparseable
	file.messages = append([]string{}, messages...)
	file.findings = []Finding{{Outcome: ParseFailed, Reason: ReasonParseFailed, Reliability: Unreliable, Message: Messages[ReasonParseFailed]}}
	s.logger.Debug("a tracked source file no longer parses", "state", string(ParseFailure), "warnings", len(messages))
}

// clearUnparseable clears the unparseable flag of a tracked file and changes
// nothing else; a file with no snapshot gets none. The caller holds the mutex.
func (s *Store) clearUnparseable(location catalog.Location, path string) {
	if file := s.sessions[key(location)][path]; file != nil {
		file.unparseable = false
	}
}

// snapshotFor is the snapshot of one file, created empty when the pipeline or
// the file is not tracked yet. The caller holds the mutex.
func (s *Store) snapshotFor(location catalog.Location, path string) *snapshot {
	at := key(location)
	files := s.sessions[at]
	if files == nil {
		files = map[string]*snapshot{}
		s.sessions[at] = files
	}
	file := files[path]
	if file == nil {
		file = &snapshot{path: path, stages: []*stage{}, findings: []Finding{}}
		files[path] = file
	}
	return file
}

// compare is the stage-by-stage compare of one file's reparse against its
// snapshot. Stages are matched by the mapping's block id, which is the block's
// type and its ordinal in source order, so an insertion or a deletion that
// shifts the ordinals leaves ids without a match and fails closed into a
// conflict rather than a guessed match. Configurations are compared as mapped
// structures, numbers by value.
//
// A file that has not yet held a good parse is established rather than
// compared, from its first clean reparse: one nothing was tracked for, and one
// whose first derivation did not parse or was gone, which has no good state to
// compare with. Its stages become the snapshot with both sides holding the
// source version, and there are no findings, by definition.
//
// staged is whether the file has a staged change. It is read afresh at every
// trigger and recorded nowhere, so a stage it held back auto-updates at the
// first trigger after the staged change is discarded.
func (s *Store) compare(location catalog.Location, path, sha string, blocks []block, source []byte, staged bool) {
	file := s.snapshotFor(location, path)
	clearPending(file)
	establishing := !file.established
	file.state, file.sha256, file.messages, file.unparseable = Parsed, sha, nil, false
	if file.edit != nil && !establishing {
		// An imported file with a staged edit (#97). None of these rows is
		// an update of the user's graph, so they run in Precheck too.
		switch {
		case sha == file.edit.sha:
			// The staged text was applied.
			file.stages, file.findings, file.edit = copyStages(file.edit.after), []Finding{}, nil
			s.logger.Debug("a staged edit is on disk")
			return
		case staged && sha == file.edit.base:
			// Nothing changed outside; the user's own edit is never a
			// finding.
			file.findings = []Finding{}
			return
		case !staged:
			// The staged change was discarded: the graph is the source's
			// again, and the file is compared as usual.
			discardEdit(file)
		}
	}
	if establishing {
		file.stages = make([]*stage, 0, len(blocks))
		for _, entry := range blocks {
			file.stages = append(file.stages, &stage{
				blockID: entry.blockID, start: entry.start, end: entry.end,
				graph: copyOf(entry.version), hasGraph: true, graphReliable: entry.reliable,
				source: copyOf(entry.version), hasSource: true, sourceReliable: entry.reliable,
			})
		}
		file.findings = []Finding{}
		file.established = true
		s.logger.Debug("a source file's conflict snapshot was established", "stages", len(file.stages))
		return
	}

	byID := make(map[string]block, len(blocks))
	order := make(map[string]int, len(blocks))
	for index, entry := range blocks {
		byID[entry.blockID] = entry
		order[entry.blockID] = index
	}
	// Whether the block ids themselves moved. An insertion or a deletion
	// renumbers the ordinals a block id is made of, so the same id can name
	// a different stage after it; matching by id would then be a guessed
	// match, and auto-updating on it would overwrite one stage from another.
	// So when the set of ids is not the one the snapshot holds, nothing is
	// auto-updated in this file: every stage that differs fails closed into
	// a conflict carrying both versions, and the user chooses.
	// Equal ids are not proof that nothing moved: deleting one stage and
	// adding another of the same type leaves the same set, so movedIDs looks
	// for a stage whose new version is another changed stage's old one.
	shifted := !sameIDs(file.stages, blocks) || movedIDs(file.stages, byID)

	// edited is a staged edit with a change outside (#97): the rows above
	// left only that case.
	edited := file.edit != nil
	matched := map[string]bool{}
	findings := []Finding{}
	dropped := map[*stage]bool{}
	for _, found := range file.stages {
		entry, present := byID[found.blockID]
		if !present && edited && found.deleted {
			// Deleted by the staged edit and gone from the source too.
			dropped[found] = true
			continue
		}
		if !present {
			found.source, found.hasSource, found.sourceReliable = nil, false, false
			if settledOn(found, nil, false) {
				continue
			}
			found.unmatched = true
			findings = append(findings, findingFor(found, ReasonUnmatched))
			continue
		}
		matched[found.blockID] = true
		found.start, found.end = entry.start, entry.end
		found.source, found.hasSource, found.sourceReliable = copyOf(entry.version), true, entry.reliable
		// The order matters. A stage only the source has is unmatched before
		// its reliability is looked at, because it has no graph side to be
		// reliable or not. A shifted file marks every stage whose sides differ
		// as unmatched, and the mark keeps it a conflict at the next trigger,
		// which compares against the source this one stored and so no longer
		// sees the shift.
		ownEdit := edited && !shifted && !found.unmatched
		switch {
		case ownEdit && found.hasBase && found.baseReliable == entry.reliable && sameValue(found.base, entry.version):
			// The source still reads as it did when the edit was made, so
			// the difference is the user's own edit.
		case ownEdit && found.deleted:
			// The staged edit deletes the stage and the source changed it:
			// both are kept, and the graph has no version.
			findings = append(findings, findingFor(found, ReasonStagedChange))
		case settledOn(found, entry.version, true):
		case found.hasGraph && found.graphReliable == entry.reliable && sameValue(found.graph, entry.version):
			found.unmatched = false
		case !found.hasGraph:
			found.unmatched = true
			findings = append(findings, findingFor(found, ReasonUnmatched))
		case !found.graphReliable || !entry.reliable:
			found.unmatched = found.unmatched || shifted
			reason := ReasonUnreliableGraph
			if !entry.reliable {
				reason = ReasonUnreliableSource
			}
			findings = append(findings, findingFor(found, reason))
		case found.standing:
			found.unmatched = found.unmatched || shifted
			findings = append(findings, findingFor(found, ReasonKeptGraph))
		case shifted || found.unmatched:
			found.unmatched = true
			findings = append(findings, findingFor(found, ReasonUnmatched))
		case staged:
			// The file has a staged change, so the source's edit is the
			// second of two: the graph does not advance and both are kept.
			findings = append(findings, findingFor(found, ReasonStagedChange))
		default:
			// The graph does not advance here: the stage is pending, and
			// Derive or Check takes the update once the whole trigger ran
			// clean, so the finding carries the graph version as it stands.
			found.pending = true
			findings = append(findings, findingFor(found, ReasonUpdated))
		}
	}
	for _, entry := range blocks {
		if matched[entry.blockID] {
			continue
		}
		added := &stage{
			blockID: entry.blockID, start: entry.start, end: entry.end,
			source: copyOf(entry.version), hasSource: true, sourceReliable: entry.reliable,
			unmatched: true,
		}
		file.stages = append(file.stages, added)
		findings = append(findings, findingFor(added, ReasonUnmatched))
	}
	if len(dropped) > 0 {
		kept := make([]*stage, 0, len(file.stages))
		for _, found := range file.stages {
			if !dropped[found] {
				kept = append(kept, found)
			}
		}
		file.stages = kept
	}
	sort.SliceStable(file.stages, func(i, j int) bool { return file.stages[i].start < file.stages[j].start })
	file.findings = withAdjacency(findings, blocks, order, source)
	s.logger.Debug("a source file was compared", "findings", len(file.findings))
}

// sameIDs reports whether the reparse holds exactly the block ids the
// snapshot does. The snapshot's stages are the ids the graph knows of,
// including one the source has already dropped, which is itself a shift.
func sameIDs(stages []*stage, blocks []block) bool {
	if len(stages) != len(blocks) {
		return false
	}
	present := make(map[string]bool, len(blocks))
	for _, entry := range blocks {
		present[entry.blockID] = true
	}
	for _, found := range stages {
		if !present[found.blockID] {
			return false
		}
	}
	return true
}

// movedIDs reports whether two stages of one type changed and one now reads
// what the other last read or what the other's graph version holds. The ids
// are then the same but the stages behind them moved, so matching by id would
// take one stage's configuration from another. stages still hold the version
// the previous trigger read and the graph version as it stands. The two
// differ after a Precheck, which takes no update, so both are compared: a
// stage changed against either counts as changed, and a stage reading the
// other's graph version moved even when it shares nothing with the source
// the Precheck read.
func movedIDs(stages []*stage, now map[string]block) bool {
	changed := make([]*stage, 0, len(stages))
	for _, found := range stages {
		entry, present := now[found.blockID]
		if !present || !entry.reliable {
			continue
		}
		sourceChanged := found.hasSource && found.sourceReliable && !sameValue(found.source, entry.version)
		graphChanged := found.hasGraph && found.graphReliable && !sameValue(found.graph, entry.version)
		if sourceChanged || graphChanged {
			changed = append(changed, found)
		}
	}
	for _, found := range changed {
		version := now[found.blockID].version
		for _, other := range changed {
			if found == other || blockType(found.blockID) != blockType(other.blockID) {
				continue
			}
			if (other.hasSource && other.sourceReliable && sameValue(version, other.source)) ||
				(other.hasGraph && other.graphReliable && sameValue(version, other.graph)) {
				return true
			}
		}
	}
	return false
}

// blockType is a block id without its ordinal: kafkaSource for kafkaSource-1.
func blockType(blockID string) string {
	return strings.TrimRight(blockID, "0123456789")
}

// settledOn reports whether a standing graph version was resolved against
// exactly this source version, in which case the divergence the user settled
// is not reported again. A later change to the stage in the source does not
// match the settled version, so it is a fresh conflict.
func settledOn(found *stage, version map[string]any, present bool) bool {
	return found.standing && found.hasSettled == present && sameValue(found.settled, version)
}

// findingFor is the finding for one stage and reason: the outcome the reason
// belongs to, the reliability of the two sides together, and both versions as
// each side holds them.
func findingFor(found *stage, reason Reason) Finding {
	outcome := Conflict
	if reason == ReasonUpdated {
		outcome = AutoUpdated
	}
	reliability := Reliable
	if (found.hasGraph && !found.graphReliable) || (found.hasSource && !found.sourceReliable) {
		reliability = Unreliable
	}
	return Finding{
		Outcome: outcome, Reason: reason, Reliability: reliability, Message: Messages[reason],
		BlockID: found.blockID,
		Graph:   copyOf(found.graph), HasGraph: found.hasGraph,
		Source: copyOf(found.source), HasSource: found.hasSource,
	}
}

// withAdjacency adds the opaque-adjacency warning: a changed stage whose
// range abuts an opaque block's, with only whitespace between them, may
// affect code the tool cannot read, so it is warned about — never blocked and
// never silent. Adjacency is the mapping's ranges (#42, #96 slice A): the two
// blocks are neighbours in source order and every rune between them is
// whitespace. Nothing on this path rewrites or deletes the opaque block's
// text.
func withAdjacency(findings []Finding, blocks []block, order map[string]int, source []byte) []Finding {
	out := make([]Finding, 0, len(findings)*2)
	for _, finding := range findings {
		out = append(out, finding)
		if finding.Reliability != Reliable || finding.BlockID == "" {
			continue
		}
		index, known := order[finding.BlockID]
		if !known {
			continue
		}
		for _, neighbour := range []int{index - 1, index + 1} {
			if neighbour < 0 || neighbour >= len(blocks) || blocks[neighbour].reliable {
				continue
			}
			if !whitespaceBetween(source, blocks[index], blocks[neighbour]) {
				continue
			}
			out = append(out, Finding{
				Outcome: Warning, Reason: ReasonOpaqueAdjacent, Reliability: Unreliable,
				Message: Messages[ReasonOpaqueAdjacent], BlockID: finding.BlockID,
				OpaqueBlockID: blocks[neighbour].blockID,
			})
		}
	}
	return out
}

// whitespaceBetween reports whether every rune between two blocks is
// whitespace, which is what pins adjacency. The mapping already makes an
// opaque block of any gap holding code, so two neighbouring blocks have only
// whitespace between them; the check is written out rather than assumed.
func whitespaceBetween(source []byte, one, other block) bool {
	start, end := one.end, other.start
	if other.end <= one.start {
		start, end = other.end, one.start
	}
	if start > end || end > len(source) {
		return false
	}
	gap := source[start:end]
	for len(gap) > 0 {
		character, width := utf8.DecodeRune(gap)
		if !unicode.IsSpace(character) {
			return false
		}
		gap = gap[width:]
	}
	return true
}

// reportLocked is the pipeline's report from the snapshots as they stand. The
// caller holds the mutex.
func (s *Store) reportLocked(location catalog.Location) *Report {
	return s.reportOf(location, s.sessions[key(location)])
}

// reportOf is the report of the files given, which are the location's
// snapshots of one kind. The caller holds the mutex.
func (s *Store) reportOf(location catalog.Location, files map[string]*snapshot) *Report {
	report := &Report{Location: location, Files: make([]File, 0, len(files))}
	for _, path := range sortedPaths(files) {
		file := files[path]
		entry := File{
			Path: file.path, State: file.state, SHA256: file.sha256,
			Findings: append([]Finding{}, file.findings...), Messages: append([]string{}, file.messages...),
			Unparseable: file.unparseable,
		}
		if entry.State != Parsed {
			report.Blocked = true
		}
		for _, finding := range entry.Findings {
			if finding.Outcome == Conflict || finding.Outcome == ParseFailed {
				report.Blocked = true
			}
		}
		report.Files = append(report.Files, entry)
	}
	return report
}

func sortedPaths(files map[string]*snapshot) []string {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// copyOf is a shallow-immutable copy of a configuration object: the snapshot
// and every report hold their own, so nothing a caller is handed can change
// what the next compare reads. Values inside are only read.
func copyOf(object map[string]any) map[string]any {
	if object == nil {
		return nil
	}
	out := make(map[string]any, len(object))
	for name, value := range object {
		out[name] = value
	}
	return out
}

// sameValue compares two mapped structures by value: objects by their keys,
// arrays by order, and numbers by their numeric value, so a parser's 3 and
// another's 3.0 are the same configuration while 3 and 4 are not. It is the
// deep compare the per-stage match uses; nothing here compares file bytes.
func sameValue(one, other any) bool {
	switch left := one.(type) {
	case map[string]any:
		right, ok := other.(map[string]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for name, value := range left {
			counterpart, present := right[name]
			if !present || !sameValue(value, counterpart) {
				return false
			}
		}
		return true
	case []any:
		right, ok := other.([]any)
		if !ok || len(left) != len(right) {
			return false
		}
		for index := range left {
			if !sameValue(left[index], right[index]) {
				return false
			}
		}
		return true
	case nil:
		return other == nil
	}
	if leftNumber, ok := numberOf(one); ok {
		rightNumber, alsoNumber := numberOf(other)
		return alsoNumber && leftNumber == rightNumber
	}
	return one == other
}

// numberOf is a JSON number's value, whichever way it was decoded.
func numberOf(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Float64()
		return number, err == nil
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	}
	return 0, false
}
