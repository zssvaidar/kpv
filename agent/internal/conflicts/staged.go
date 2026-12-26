package conflicts

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
)

// An imported file's staged edits (#97). The rule behind everything here: for
// an imported file the graph side is what the staged text maps to, or the
// source when nothing is staged. internal/importedit stages the text the
// user's graph edits were written back into, and tells this store with
// Staged; an apply that wrote it is told with Applied. A resolve or a refresh
// in an imported file plans the edits that make the graph side true of the
// source again and hands them to a Writer, which writes them back and stages
// the result. This package itself still stages nothing and writes nothing.

// EditKind is what one staged graph edit did.
type EditKind string

// The three edits, the write-back's actions.
const (
	EditChange EditKind = "edit"
	EditInsert EditKind = "insert"
	EditDelete EditKind = "delete"
)

// StagedText is a text staged for an imported file: its path, the SHA-256 of
// the project text it was derived from, the text and the text mapped.
type StagedText struct {
	Path string
	// Base is the SHA-256 of the project text it was derived from.
	Base   string
	Text   []byte
	Mapped *pipeline.MappedPipeline
}

// PlannedEdit is one edit a plan asks the writer to write back, in the
// write-back's own terms: an edit's Settings are all the block's settings
// (the graph version), an insert's the topic alone, and a delete has none.
// Type is the step type of an insert.
type PlannedEdit struct {
	Kind     EditKind
	BlockID  string
	Type     string
	Settings map[string]any
}

// Plan is the edits that make one imported file's graph side true of its
// source, against the source as the last trigger read it.
type Plan struct {
	Path     string
	Language pipeline.Language
	// Project is the SHA-256 of the project text the edits are for.
	Project string
	// Staged is the SHA-256 of the text staged now, "" for none.
	Staged string
	// Edits are in the order they are to be run, each on the result of the
	// one before: edits, then inserts, then deletes, the last in the file
	// first, so no edit renumbers a block id a later one names.
	Edits []PlannedEdit
	// Final is true when no conflict is left in the file, so the text is
	// staged; a plan that is not final is only checked.
	Final bool
}

// Writer writes plans back and stages the final ones: it answers one
// StagedText for every Final plan, and an error, which stages nothing, for a
// plan whose project text is no longer Project (KindChanged) or whose edits
// cannot be written back (KindInvalid). It runs while the store's mutex is
// held, as the parser runs do, so it must never call back into the store.
type Writer func(plans []Plan) ([]StagedText, error)

// stagedEdit is what an imported file's staged text was made of.
type stagedEdit struct {
	// base is the SHA-256 of the project text the staged text was derived
	// from, and sha the staged text's.
	base, sha string
	// after is the staged text's stages, both sides equal: what the
	// snapshot becomes once the text is applied.
	after []*stage
	// inserted is the inserted destinations, in order. They are not in the
	// snapshot's stages, so sameIDs and movedIDs keep comparing source with
	// source.
	inserted []insertedStage
	// known is false when what was edited is not known: the agent started
	// again and only the staged text is left, or an edit came that did not
	// follow the last one.
	known bool
}

// insertedStage is one inserted block: its block type prefix (kafkaDestination-)
// and its version.
type insertedStage struct {
	prefix  string
	version map[string]any
}

// destinationPrefix is the block id prefix of a Kafka destination, the one
// step an insert adds.
const destinationPrefix = string(parser.ParserStageTypeKafkaDestination) + "-"

func digestOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// stagesOf is a text's blocks as stages whose two sides are equal.
func stagesOf(blocks []block) []*stage {
	out := make([]*stage, 0, len(blocks))
	for _, entry := range blocks {
		out = append(out, &stage{
			blockID: entry.blockID, start: entry.start, end: entry.end,
			graph: copyOf(entry.version), hasGraph: true, graphReliable: entry.reliable,
			source: copyOf(entry.version), hasSource: true, sourceReliable: entry.reliable,
		})
	}
	return out
}

// copyStage is a copy of one stage that shares no map with it.
func copyStage(found *stage) *stage {
	out := *found
	out.graph, out.source, out.settled, out.base = copyOf(found.graph), copyOf(found.source), copyOf(found.settled), copyOf(found.base)
	return &out
}

func copyStages(stages []*stage) []*stage {
	out := make([]*stage, 0, len(stages))
	for _, found := range stages {
		out = append(out, copyStage(found))
	}
	return out
}

func copyInserted(inserted []insertedStage) []insertedStage {
	out := make([]insertedStage, 0, len(inserted))
	for _, entry := range inserted {
		out = append(out, insertedStage{prefix: entry.prefix, version: copyOf(entry.version)})
	}
	return out
}

// Staged records that text was staged for an imported file. previous is the
// SHA-256 of the staged text it replaced, "" for none; kind and blockID are
// the edit made, blockID an id in the graph, that is in the text the edit was
// made on. kind "" records a staged text nothing is known about (the agent
// started again and only the staged text is left).
//
// The first edit of a file needs a snapshot that is established, parsed and
// whose hash is text.Base; every stage's graph side and base then become its
// source side, because the user's graph was that source. A later edit needs
// the last one's text to be previous and its base to be text.Base. When a
// precondition does not hold, or kind is "", the graph sides are kept as
// they are and the edit is recorded as not known, which Resolve refuses. A
// text that hashes to text.Base (every edit undone) puts the graph back. It
// never fails, reads no file and writes nothing; a file not tracked here as
// an import is left alone.
func (s *Store) Staged(location catalog.Location, text StagedText, previous string, kind EditKind, blockID string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	file := s.kindOf(location, true)[text.Path]
	if file == nil || text.Mapped == nil {
		return
	}
	clearPending(file)
	sha := digestOf(text.Text)
	if sha == text.Base {
		discardEdit(file)
		s.logger.Debug("a staged edit was undone")
		return
	}
	after := stagesOf(blocksOf(text.Mapped, text.Text))
	known := kind != ""
	if file.edit == nil {
		known = known && previous == "" && file.established && file.state == Parsed && file.sha256 == text.Base
	} else {
		known = known && file.edit.known && file.edit.sha == previous && file.edit.base == text.Base
	}
	if known && file.edit == nil {
		startEdit(file)
	}
	if known {
		known = recordEdit(file, kind, blockID, after)
	}
	if file.edit == nil {
		file.edit = &stagedEdit{}
		for _, found := range file.stages {
			found.base, found.hasBase, found.baseReliable = copyOf(found.graph), found.hasGraph, found.graphReliable
		}
	}
	file.edit.base, file.edit.sha, file.edit.after, file.edit.known = text.Base, sha, after, known
	if !known {
		file.edit.inserted = nil
	}
	s.logger.Debug("a staged edit was recorded", "known", known)
}

// startEdit begins a file's first staged edit: the graph the user edited was
// the source, so every stage's graph side and base become its source side,
// and a stage the source no longer has is dropped.
func startEdit(file *snapshot) {
	kept := make([]*stage, 0, len(file.stages))
	for _, found := range file.stages {
		if !found.hasSource {
			continue
		}
		found.graph, found.hasGraph, found.graphReliable = copyOf(found.source), true, found.sourceReliable
		found.base, found.hasBase, found.baseReliable = copyOf(found.source), true, found.sourceReliable
		found.standing, found.settled, found.hasSettled, found.unmatched, found.deleted = false, nil, false, false, false
		kept = append(kept, found)
	}
	file.stages = kept
	file.edit = &stagedEdit{known: true}
}

// recordEdit applies one known edit to the graph sides, from the staged
// text's stages after. It answers false when the block id names no stage of
// the graph or the text holds no block the edit made.
func recordEdit(file *snapshot, kind EditKind, blockID string, after []*stage) bool {
	switch kind {
	case EditChange:
		found, inserted := graphStage(file, blockID)
		now := stageOf(&snapshot{stages: after}, blockID)
		if now == nil || (found == nil && inserted < 0) {
			return false
		}
		if inserted >= 0 {
			file.edit.inserted[inserted].version = copyOf(now.source)
			return true
		}
		found.graph, found.hasGraph, found.graphReliable = copyOf(now.source), true, now.sourceReliable
		return true
	case EditInsert:
		var last *stage
		for _, now := range after {
			if blockType(now.blockID) == destinationPrefix {
				last = now
			}
		}
		if last == nil {
			return false
		}
		file.edit.inserted = append(file.edit.inserted, insertedStage{prefix: destinationPrefix, version: copyOf(last.source)})
		return true
	case EditDelete:
		found, inserted := graphStage(file, blockID)
		switch {
		case inserted >= 0:
			file.edit.inserted = append(file.edit.inserted[:inserted], file.edit.inserted[inserted+1:]...)
		case found != nil:
			found.deleted, found.graph, found.hasGraph, found.graphReliable = true, nil, false, false
		default:
			return false
		}
		return true
	}
	return false
}

// graphStage finds the stage a block id of the graph names: the stages that
// are not deleted in source order, then the inserted ones, with ordinals
// counted per type. It answers the stage, or the index of the inserted
// entry, or nil and -1.
func graphStage(file *snapshot, blockID string) (*stage, int) {
	counts := map[string]int{}
	for _, found := range file.stages {
		if found.deleted {
			continue
		}
		prefix := blockType(found.blockID)
		counts[prefix]++
		if prefix+strconv.Itoa(counts[prefix]) == blockID {
			return found, -1
		}
	}
	if file.edit == nil {
		return nil, -1
	}
	for index, entry := range file.edit.inserted {
		counts[entry.prefix]++
		if entry.prefix+strconv.Itoa(counts[entry.prefix]) == blockID {
			return nil, index
		}
	}
	return nil, -1
}

// discardEdit drops a file's staged edit: every graph side goes back to the
// base it had when the edit was made, and nothing is deleted any more.
func discardEdit(file *snapshot) {
	if file.edit == nil {
		return
	}
	for _, found := range file.stages {
		if found.hasBase || found.deleted {
			found.graph, found.hasGraph, found.graphReliable = copyOf(found.base), found.hasBase, found.baseReliable
		}
		found.base, found.hasBase, found.baseReliable, found.deleted = nil, false, false, false
	}
	file.edit = nil
}

// HasEdit reports whether an imported file has a staged edit recorded here,
// known or not. internal/importedit asks it after an agent restart, which
// keeps the staged text and drops this record.
func (s *Store) HasEdit(location catalog.Location, path string) bool {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	file := s.kindOf(location, true)[path]
	return file != nil && file.edit != nil
}

// Applied records that these paths of an import were written by an apply:
// each one with a staged edit takes the staged text's stages, its hash and no
// findings, so the next trigger compares against the applied text. A path
// with no staged edit, or not tracked, is left alone.
func (s *Store) Applied(location catalog.Location, paths []string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	files := s.kindOf(location, true)
	for _, path := range paths {
		file := files[path]
		if file == nil || file.edit == nil {
			continue
		}
		clearPending(file)
		file.stages, file.sha256, file.state = copyStages(file.edit.after), file.edit.sha, Parsed
		file.findings, file.messages, file.unparseable = []Finding{}, nil, false
		file.edit = nil
	}
}

// working is a copy of one imported file's stages, findings and inserted
// destinations, which a resolve changes before anything is recorded.
type working struct {
	file     *snapshot
	stages   []*stage
	findings []Finding
	inserted []insertedStage
}

func workOn(file *snapshot) *working {
	out := &working{file: file, stages: copyStages(file.stages), findings: append([]Finding{}, file.findings...)}
	if file.edit != nil {
		out.inserted = copyInserted(file.edit.inserted)
	}
	return out
}

// resolveImported records one choice on a working copy's stage. keepSource
// gives the graph side the source side, clears a delete and drops a stage the
// source no longer has. keepGraph keeps the graph side, and a standing
// version until the file's text is staged: it holds the choice while another
// conflict in the file is still open. Either way the stage's base becomes
// its source, because the user has now seen that source.
func resolveImported(w *working, found *stage, choice Choice) {
	switch choice {
	case KeepSource:
		found.graph, found.hasGraph, found.graphReliable = copyOf(found.source), found.hasSource, found.sourceReliable
		found.standing, found.settled, found.hasSettled, found.unmatched, found.deleted = false, nil, false, false, false
		if !found.hasSource {
			w.stages = without(w.stages, found)
		}
	case KeepGraph:
		found.standing, found.unmatched = true, false
		found.settled, found.hasSettled = copyOf(found.source), found.hasSource
	}
	found.base, found.hasBase, found.baseReliable = copyOf(found.source), found.hasSource, found.sourceReliable
	kept := make([]Finding, 0, len(w.findings))
	for _, finding := range w.findings {
		if finding.Outcome == Conflict && finding.BlockID == found.blockID {
			continue
		}
		kept = append(kept, finding)
	}
	w.findings = kept
}

func without(stages []*stage, gone *stage) []*stage {
	out := make([]*stage, 0, len(stages))
	for _, found := range stages {
		if found != gone {
			out = append(out, found)
		}
	}
	return out
}

// keepableGraph reports whether keepGraph can be written back for a stage:
// a typed version on both sides, or a deleted stage whose source is typed.
// An opaque block is never rewritten, and a stage gone from the source is not
// put back on a guess.
func keepableGraph(found *stage) bool {
	if found.deleted {
		return found.hasSource && found.sourceReliable
	}
	return found.hasGraph && found.graphReliable && found.hasSource && found.sourceReliable
}

// planOf is the plan for one working copy, against the source as the last
// trigger read it: an edit for each typed stage whose graph and source differ
// and which is no longer in conflict, then an insert for each inserted
// destination, then a delete for each deleted stage, the last in the file
// first. A stage still in conflict gets no edit, and a pending update is the
// source's and gets none either.
func planOf(w *working) Plan {
	file := w.file
	inConflict := map[string]bool{}
	for _, finding := range w.findings {
		if finding.Outcome == Conflict || finding.Outcome == ParseFailed {
			inConflict[finding.BlockID] = true
		}
	}
	plan := Plan{Path: file.path, Language: file.language, Project: file.sha256, Edits: []PlannedEdit{}, Final: len(inConflict) == 0}
	if file.edit != nil {
		plan.Staged = file.edit.sha
	}
	stages := append([]*stage{}, w.stages...)
	sort.SliceStable(stages, func(i, j int) bool { return stages[i].start < stages[j].start })
	for _, found := range stages {
		if found.deleted || found.pending || inConflict[found.blockID] {
			continue
		}
		if found.hasGraph && found.graphReliable && found.hasSource && found.sourceReliable && !sameValue(found.graph, found.source) {
			plan.Edits = append(plan.Edits, PlannedEdit{Kind: EditChange, BlockID: found.blockID, Settings: copyOf(found.graph)})
		}
	}
	for _, entry := range w.inserted {
		settings := map[string]any{}
		if topic, present := entry.version["topic"]; present {
			settings["topic"] = topic
		}
		plan.Edits = append(plan.Edits, PlannedEdit{Kind: EditInsert, Type: strings.TrimSuffix(entry.prefix, "-"), Settings: settings})
	}
	for index := len(stages) - 1; index >= 0; index-- {
		if found := stages[index]; found.deleted && !inConflict[found.blockID] {
			plan.Edits = append(plan.Edits, PlannedEdit{Kind: EditDelete, BlockID: found.blockID})
		}
	}
	return plan
}

// commit records a working copy that was written back: its stages, findings
// and inserted destinations become the file's, and a final plan's staged
// text becomes the file's staged edit, with every stage's base its source
// version and no standing version left, because the staged text now holds
// the graph side. A text that hashes to the plan's project text leaves no
// edit.
func commit(w *working, plan Plan, text *StagedText) {
	file := w.file
	file.stages, file.findings = w.stages, w.findings
	if file.edit != nil {
		file.edit.inserted = w.inserted
	}
	if !plan.Final || text == nil {
		return
	}
	for _, found := range file.stages {
		found.standing, found.settled, found.hasSettled = false, nil, false
	}
	sha := digestOf(text.Text)
	if sha == plan.Project {
		for _, found := range file.stages {
			found.base, found.hasBase, found.baseReliable, found.deleted = nil, false, false, false
		}
		file.edit = nil
		return
	}
	for _, found := range file.stages {
		found.base, found.hasBase, found.baseReliable = copyOf(found.source), found.hasSource, found.sourceReliable
	}
	after := []*stage{}
	if text.Mapped != nil {
		after = stagesOf(blocksOf(text.Mapped, text.Text))
	}
	file.edit = &stagedEdit{base: plan.Project, sha: sha, after: after, inserted: w.inserted, known: true}
}

// writeAll runs write once over the plans and pairs every final plan with
// the text it answered. An error answers that error as this package's
// *Error, and so does a final plan the writer answered no text for.
func writeAll(write Writer, plans []Plan) (map[string]*StagedText, *Error) {
	texts, err := write(plans)
	if err != nil {
		var own *Error
		if errors.As(err, &own) && own != nil {
			return nil, own
		}
		return nil, &Error{Kind: KindIO}
	}
	byPath := map[string]*StagedText{}
	for index := range texts {
		byPath[texts[index].Path] = &texts[index]
	}
	for _, plan := range plans {
		if plan.Final && byPath[plan.Path] == nil {
			return nil, &Error{Kind: KindIO}
		}
	}
	return byPath, nil
}

// Refresh plans an imported file's staged edits again against the source as
// it now reads, for a file that has a known staged edit, no conflict, and a
// source that is no longer the one the staged text was derived from: an
// outside change that touched no stage would otherwise leave a staged text
// that can only be discarded. The plan is the one a resolve makes, with no
// resolution, and it is final. In every other case, and with a nil write, it
// does nothing and answers nil. write runs under the store's mutex, as
// Resolve's does, and its error passes through as a *Error with nothing
// recorded.
func (s *Store) Refresh(location catalog.Location, path string, write Writer) error {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	file := s.kindOf(location, true)[path]
	if write == nil || file == nil || file.edit == nil || !file.edit.known || file.state != Parsed || file.sha256 == file.edit.base {
		return nil
	}
	for _, finding := range file.findings {
		if finding.Outcome == Conflict || finding.Outcome == ParseFailed {
			return nil
		}
	}
	w := workOn(file)
	plan := planOf(w)
	texts, fault := writeAll(write, []Plan{plan})
	if fault != nil {
		s.logger.Debug("a staged edit was not planned again", "kind", string(fault.Kind))
		return fault
	}
	commit(w, plan, texts[plan.Path])
	s.logger.Debug("a staged edit was planned again", "edits", len(plan.Edits))
	return nil
}
