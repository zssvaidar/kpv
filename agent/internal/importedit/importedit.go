// Package importedit edits an imported pipeline's graph into its source text
// (#97): a graph edit of an offered entry point is written back into the
// text the graph was drawn from (internal/writeback) and staged in the
// import's working copy (internal/workcopy), and nothing reaches the project
// before the user applies it. It also answers the entry point's graph with
// its staged edits, so a reloaded page edits on top of what is staged, and
// it is the Writer a conflict resolve in an import stages its text through.
//
// It is the one place that joins the four services an edit needs: the
// importer (only an offered entry point is read), the conflict store (an
// edit is refused while the file does not parse or has a conflict, and is
// recorded there once staged), the write-back and the working copy. It is
// the only package besides internal/workcopy that names StageImported, and
// internal/httpapi calls it and no staging method (source_test.go).
//
// Locks. Edit holds this store's mutex for the whole edit, so two edits are
// serialized and the second is measured against the text the first staged.
// It takes the conflict store's and the working copy's locks inside it, one
// at a time. The Writer never takes this store's mutex: it runs inside the
// conflict store's lock (Resolve and Refresh call it there), so taking it
// would deadlock against an Edit waiting for that lock. Inside the conflict
// store's lock it takes the working copy's, which is safe because workcopy
// never calls conflicts.
//
// What a restart loses. The staged text is in the working copy and survives
// an agent restart; the conflict store's record of what was edited does not.
// Graph records the staged text again as an edit nothing is known about, so
// the graph still shows the staged text and further edits work, but a
// conflict in that file can only be left by discarding the staged change.
package importedit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/importer"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
	"github.com/zssvaidar/kpv/agent/internal/writeback"
)

// LanguageParser is one wired parser for one pipeline language, which the
// write-back reparses each new text with. It is paired as internal/conflicts
// pairs its parsers, so no parser package is imported here.
type LanguageParser struct {
	Language pipeline.Language
	Parser   *parser.Parser
}

// State is whether a graph is drawn from a staged text.
type State string

const (
	// StateNone is a file with nothing staged: the graph is the project's.
	StateNone State = "none"
	// StateStaged is a graph drawn from the staged text.
	StateStaged State = "staged"
	// StateOutdated is a staged text derived from a project file that has
	// changed since: the graph is the project's, and no edit is made until
	// the staged change is discarded or a conflict resolve stages it again.
	StateOutdated State = "outdated"
)

// InsertNote is the note a graph after an insert carries.
const InsertNote = "The new Kafka destination is a copy of the last one in this file with your topic. It keeps that one's key, value and options."

// Graph is one entry point's graph.
type Graph struct {
	Language   string
	EntryPoint string
	// PipelineJSON is the mapped pipeline, pipeline.schema.json's
	// $defs/mappedPipeline.
	PipelineJSON []byte
	// SHA256 is the hash of the text the graph was drawn from: an edit
	// names it.
	SHA256 string
	Staged State
	Note   string
}

// Request is one graph edit: the entry point, the SHA-256 of the text the
// graph was drawn from, and the write-back's action, block id, step type and
// settings.
type Request struct {
	EntryPoint, SHA256, Action, BlockID, Type string
	Settings                                  map[string]any
}

// Store edits imported graphs into staged text.
type Store struct {
	catalog    *catalog.Catalog
	importer   *importer.Store
	workcopies *workcopy.Store
	conflicts  *conflicts.Store
	parsers    map[pipeline.Language]*parser.Parser
	logger     *slog.Logger

	// mutex serializes Edit. The Writer never takes it.
	mutex sync.Mutex
}

// New returns the store over the catalog a plan's file is read through, the
// importer, the working copies, the conflict store and the parsers the
// write-back runs. Nil or duplicated wiring is KindInvalid, as conflicts.New
// refuses its wiring. A nil logger discards everything.
func New(pipelines *catalog.Catalog, imports *importer.Store, workcopies *workcopy.Store, conflictStore *conflicts.Store, languages []LanguageParser, logger *slog.Logger) (*Store, error) {
	if pipelines == nil || imports == nil || workcopies == nil || conflictStore == nil || len(languages) == 0 {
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
	return &Store{catalog: pipelines, importer: imports, workcopies: workcopies, conflicts: conflictStore, parsers: parsers, logger: logger}, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// opened is an entry point as Graph and Edit find it: the project's text,
// what is staged for it, and its conflict report.
type opened struct {
	entryPoint string
	source     *importer.Source
	// staged is whether the working copy stages the file, and ready
	// whether the project file is still what it was staged from; text is
	// the staged text, set when both are.
	staged, ready bool
	text          []byte
	report        *conflicts.Report
}

// open is steps 1 to 3 of Graph: the importer's offered-entry-point read,
// the working copy's review, and the conflict derivation with the staged
// paths.
func (s *Store) open(ctx context.Context, location catalog.Location, entryPoint string) (*opened, *Error) {
	source, err := s.importer.Open(location, entryPoint)
	if err != nil {
		fault := fromImporter(err)
		s.logger.Debug("an import's entry point was not opened for an edit", "kind", string(fault.Kind))
		return nil, fault
	}
	if kind := catalog.CheckStagedPath(entryPoint); kind != "" {
		return nil, &Error{Kind: ErrorKind(kind)}
	}
	out := &opened{entryPoint: entryPoint, source: source}
	paths, fault := s.review(location, out)
	if fault != nil {
		return nil, fault
	}
	report, err := s.conflicts.DeriveImported(ctx, location, source.Language, entryPoint, func(path string) bool { return paths[path] })
	if err != nil {
		fault := fromConflicts(err)
		s.logger.Debug("an import's conflicts were not derived for an edit", "kind", string(fault.Kind))
		return nil, fault
	}
	out.report = report
	return out, nil
}

// review reads what the working copy stages: every staged path, and whether
// and how the entry point is staged. No working copy of the location, and no
// config directory, mean nothing is staged.
func (s *Store) review(location catalog.Location, out *opened) (map[string]bool, *Error) {
	out.staged, out.ready, out.text = false, false, nil
	review, err := s.workcopies.Review(location)
	if err != nil {
		switch workcopy.KindOf(err) {
		case workcopy.KindNotFound, workcopy.KindUnavailable:
			return map[string]bool{}, nil
		}
		fault := fromWorkcopy(err)
		s.logger.Debug("what is staged was not read for an edit", "kind", string(fault.Kind))
		return nil, fault
	}
	paths := make(map[string]bool, len(review.Files))
	for _, file := range review.Files {
		paths[file.Path] = true
		if file.Path != out.entryPoint {
			continue
		}
		out.staged = true
		out.ready = file.State == workcopy.Ready && file.Change == workcopy.Modified
		if out.ready {
			out.text = append([]byte{}, file.Staged...)
		}
	}
	return paths, nil
}

// hasConflict reports whether the entry point's file is not parsed or has a
// conflict in the report.
func (o *opened) hasConflict() bool {
	for _, file := range o.report.Files {
		if file.Path != o.entryPoint {
			continue
		}
		if file.State != conflicts.Parsed {
			return true
		}
		for _, finding := range file.Findings {
			if finding.Outcome == conflicts.Conflict || finding.Outcome == conflicts.ParseFailed {
				return true
			}
		}
		return false
	}
	return true
}

// Graph answers the entry point's graph: the staged text's when the working
// copy stages one and the project file is still what it was derived from,
// otherwise the project's. In order: the importer opens the entry point (only
// an offered one, and a path catalog.CheckStagedPath refuses answers that
// kind), the working copy is reviewed, and the conflict store derives the
// file, which starts tracking it. A staged text the conflict store holds no
// record of (an agent restart) is recorded there as one nothing is known
// about. A staged text derived from a project file that changed since, in a
// file with no conflict, is planned again (conflicts.Refresh) and the review
// read once more; if it is still not ready the graph is the project's and
// its state outdated. Nothing is written but what Refresh stages.
func (s *Store) Graph(ctx context.Context, location catalog.Location, entryPoint string) (*Graph, error) {
	found, fault := s.open(ctx, location, entryPoint)
	if fault != nil {
		return nil, fault
	}
	if found.staged && !found.ready && !found.hasConflict() {
		if err := s.conflicts.Refresh(location, entryPoint, s.Writer(ctx, location)); err != nil {
			s.logger.Debug("a staged text was not planned again", "kind", string(conflicts.KindOf(err)))
		}
		if _, fault := s.review(location, found); fault != nil {
			return nil, fault
		}
	}
	graph, err := s.draw(ctx, location, found)
	if err != nil {
		return nil, err
	}
	return graph, nil
}

// draw is the graph of an opened entry point, recording a staged text the
// conflict store does not know of.
func (s *Store) draw(ctx context.Context, location catalog.Location, found *opened) (*Graph, *Error) {
	if found.staged && found.ready {
		mapped, fault := s.mapText(ctx, found.source.Language, found.text)
		if fault != nil {
			return nil, fault
		}
		if !s.conflicts.HasEdit(location, found.entryPoint) {
			s.conflicts.Staged(location, conflicts.StagedText{
				Path: found.entryPoint, Base: digest(found.source.Text), Text: found.text, Mapped: mapped,
			}, "", "", "")
		}
		return s.graphOf(found, mapped, found.text, StateStaged)
	}
	mapped, fault := s.mapText(ctx, found.source.Language, found.source.Text)
	if fault != nil {
		return nil, fault
	}
	state := StateNone
	if found.staged {
		state = StateOutdated
	}
	return s.graphOf(found, mapped, found.source.Text, state)
}

func (s *Store) mapText(ctx context.Context, language pipeline.Language, text []byte) (*pipeline.MappedPipeline, *Error) {
	mapped, err := s.importer.Map(ctx, language, text)
	if err != nil {
		fault := fromImporter(err)
		s.logger.Debug("a text was not mapped for an edit", "kind", string(fault.Kind))
		return nil, fault
	}
	return mapped, nil
}

func (s *Store) graphOf(found *opened, mapped *pipeline.MappedPipeline, text []byte, state State) (*Graph, *Error) {
	encoded, err := json.Marshal(mapped)
	if err != nil {
		return nil, &Error{Kind: KindIO}
	}
	return &Graph{
		Language: string(found.source.Language), EntryPoint: found.entryPoint,
		PipelineJSON: encoded, SHA256: digest(text), Staged: state,
	}, nil
}

// Edit makes one graph edit in the entry point's source text and stages it,
// answering the new graph. Nothing is written into the project.
//
// In order, holding this store's mutex: the entry point is opened as Graph
// opens it, and the project's text is mapped, so a parser that cannot run is
// unavailable and not a conflict. Then the gate: a file the conflict report
// does not hold as parsed, or holds a conflict for, is KindConflict with the
// report, and nothing is staged. The edit is made on the staged text when
// there is one, else on the project's; a staged text that is outdated, or a
// text whose SHA-256 is not the request's, is KindChanged. The write-back's
// refusal is KindRefused, and any other failure of it KindParseFailed. An
// edit that changes nothing answers the graph as it is. Otherwise the new
// text is staged with its basis, which the working copy checks under its own
// lock (KindChanged when the project file or the staged text moved), and the
// conflict store is told. A text equal to the project's unstages the file.
func (s *Store) Edit(ctx context.Context, location catalog.Location, request Request) (*Graph, error) {
	action, fault := actionOf(request)
	if fault != nil {
		return nil, fault
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	found, fault := s.open(ctx, location, request.EntryPoint)
	if fault != nil {
		return nil, fault
	}
	language := found.source.Language
	if _, fault := s.mapText(ctx, language, found.source.Text); fault != nil {
		return nil, fault
	}
	if found.hasConflict() {
		s.logger.Debug("an edit was stopped by the file's conflict report", "kind", string(KindConflict))
		return nil, &Error{Kind: KindConflict, Report: found.report}
	}
	if found.staged && !found.ready {
		return nil, &Error{Kind: KindChanged}
	}
	text, previous := found.source.Text, ""
	if found.staged {
		text, previous = found.text, digest(found.text)
	}
	if digest(text) != request.SHA256 {
		s.logger.Debug("an edit named a text that is no longer the graph's", "kind", string(KindChanged))
		return nil, &Error{Kind: KindChanged}
	}
	p, wired := s.parsers[language]
	if !wired {
		return nil, &Error{Kind: KindUnavailable}
	}
	result, err := writeback.Apply(ctx, p, language, text, writeback.Edit{
		Action: action, BlockID: request.BlockID, Type: request.Type, Wanted: request.Settings,
	})
	if err != nil {
		var refusal *writeback.Refusal
		if errors.As(err, &refusal) {
			s.logger.Debug("an edit was refused", "kind", string(KindRefused), "reason", string(refusal.Reason))
			return nil, &Error{Kind: KindRefused, Refusal: refusalOf(refusal)}
		}
		s.logger.Debug("an edit could not be written back", "kind", string(KindParseFailed))
		return nil, &Error{Kind: KindParseFailed}
	}
	if !result.Changed {
		return s.draw(ctx, location, found)
	}
	project := digest(found.source.Text)
	_, err = s.workcopies.StageImported(location, workcopy.Change{
		Path: request.EntryPoint, Text: result.Source,
		Basis: &workcopy.Basis{Project: project, Staged: previous},
	})
	if err != nil {
		fault := fromWorkcopy(err)
		s.logger.Debug("an edit was not staged", "kind", string(fault.Kind))
		return nil, fault
	}
	s.conflicts.Staged(location, conflicts.StagedText{
		Path: request.EntryPoint, Base: project, Text: result.Source, Mapped: result.Mapped,
	}, previous, conflicts.EditKind(action), request.BlockID)
	s.logger.Debug("an edit was staged", "action", string(action))
	state := StateStaged
	if digest(result.Source) == project {
		state = StateNone
	}
	graph, fault := s.graphOf(found, result.Mapped, result.Source, state)
	if fault != nil {
		return nil, fault
	}
	if action == writeback.ActionInsert {
		graph.Note = InsertNote
	}
	return graph, nil
}

// actionOf checks a request's shape: an edit names a block id and settings,
// an insert a type and settings, a delete a block id, and nothing else.
func actionOf(request Request) (writeback.Action, *Error) {
	if request.EntryPoint == "" || request.SHA256 == "" {
		return "", &Error{Kind: KindInvalid}
	}
	action := writeback.Action(request.Action)
	hasBlock, hasType, hasSettings := request.BlockID != "", request.Type != "", request.Settings != nil
	switch {
	case action == writeback.ActionEdit && hasBlock && !hasType && hasSettings,
		action == writeback.ActionInsert && !hasBlock && hasType && hasSettings,
		action == writeback.ActionDelete && hasBlock && !hasType && !hasSettings:
		return action, nil
	}
	return "", &Error{Kind: KindInvalid}
}

// Writer is the conflicts.Writer of the import at location: for each plan it
// reads the project file through the catalog (the plan names a file that was
// derived before, so no new detection runs), checks it against the plan's
// Project (else KindChanged), and runs the plan's edits in order through the
// write-back, each on the result of the one before; a refusal is KindInvalid.
// All final plans are staged in one StageImported call, each with its basis.
// A plan with no edits left stages the project's own text, which unstages the
// file, and when nothing is staged for it nothing is staged. A working copy's
// KindChanged is conflicts.KindChanged, any other kind the conflicts kind of
// the same name, else KindIO.
//
// It runs inside the conflict store's lock and never takes this store's
// mutex (the package comment says why).
func (s *Store) Writer(ctx context.Context, location catalog.Location) conflicts.Writer {
	return func(plans []conflicts.Plan) ([]conflicts.StagedText, error) {
		changes := []workcopy.Change{}
		out := []conflicts.StagedText{}
		for _, plan := range plans {
			text, mapped, fault := s.writePlan(ctx, location, plan)
			if fault != nil {
				s.logger.Debug("a resolve's plan was not written back", "kind", string(fault.Kind))
				return nil, fault
			}
			if !plan.Final {
				continue
			}
			out = append(out, conflicts.StagedText{Path: plan.Path, Base: plan.Project, Text: text, Mapped: mapped})
			if len(plan.Edits) == 0 && plan.Staged == "" {
				continue
			}
			changes = append(changes, workcopy.Change{
				Path: plan.Path, Text: text, Basis: &workcopy.Basis{Project: plan.Project, Staged: plan.Staged},
			})
		}
		if len(changes) > 0 {
			if _, err := s.workcopies.StageImported(location, changes...); err != nil {
				fault := workcopyToConflicts(err)
				s.logger.Debug("a resolve's text was not staged", "kind", string(fault.Kind))
				return nil, fault
			}
		}
		return out, nil
	}
}

// writePlan reads one plan's project file and runs its edits.
func (s *Store) writePlan(ctx context.Context, location catalog.Location, plan conflicts.Plan) ([]byte, *pipeline.MappedPipeline, *conflicts.Error) {
	file, err := s.catalog.ReadImportedSource(location, plan.Path)
	if err != nil {
		return nil, nil, catalogToConflicts(err)
	}
	if file.SHA256 != plan.Project {
		return nil, nil, &conflicts.Error{Kind: conflicts.KindChanged}
	}
	p, wired := s.parsers[plan.Language]
	if !wired {
		return nil, nil, &conflicts.Error{Kind: conflicts.KindUnavailable}
	}
	text := file.Text
	var mapped *pipeline.MappedPipeline
	for _, planned := range plan.Edits {
		edit := writeback.Edit{Action: writeback.Action(planned.Kind), BlockID: planned.BlockID, Type: planned.Type, Wanted: planned.Settings}
		result, err := writeback.Apply(ctx, p, plan.Language, text, edit)
		if err != nil {
			var refusal *writeback.Refusal
			if errors.As(err, &refusal) {
				return nil, nil, &conflicts.Error{Kind: conflicts.KindInvalid}
			}
			if parser.KindOf(err) == parser.KindUnavailable {
				return nil, nil, &conflicts.Error{Kind: conflicts.KindUnavailable}
			}
			return nil, nil, &conflicts.Error{Kind: conflicts.KindIO}
		}
		text, mapped = result.Source, result.Mapped
	}
	return text, mapped, nil
}
