package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
)

// The conflict endpoints (#44, slice 1): GET /api/pipelines/conflicts answers
// what the last detection made of one pipeline's graph against its source, and
// POST /api/pipelines/conflicts/resolve records one choice per stage. They are
// registered by newHandler beside the generated and deploy endpoints, inside
// the same wrap, and go through the *conflicts.Store in Options.Conflicts;
// this package imports only that service, never internal/parser,
// internal/mapping or internal/pipeline. Every shape is generated from
// schema/conflicts.schema.json.
//
// The query route is the (re)open derivation trigger, which is why a GET may
// read the disk: with a path it derives that file — establishing its snapshot
// the first time and reparsing and comparing afterwards — and without one it
// rechecks every file already tracked for the pipeline. It is not a watcher
// and nothing claims it is: an external edit is seen at the next of the
// agent's three triggers and not before.
//
// The apply gate is the third trigger and lives in workcopies.go, as a
// pre-check (conflicts.Precheck, which takes no update) before
// workcopy.Apply: an unresolved conflict answers the
// ConflictError kind conflict (409) carrying the report, and nothing is
// applied. It is here rather than in internal/workcopy so that no
// workcopy -> conflicts import exists and workcopy itself is unchanged.
const (
	conflictsQueryPattern   = "GET /api/pipelines/conflicts"
	conflictsResolvePattern = "POST /api/pipelines/conflicts/resolve"
)

// maxConflictsRequestBytes caps a resolve body: a root, a directory and up to
// a working copy's worth of per-stage choices, each a path, a block id and a
// verb. 262144 bytes is the generated-resolve body's cap, whose shape this
// one follows.
const maxConflictsRequestBytes = 262144

// conflictFailures is what each kind answers: a status and a fixed sentence,
// nothing from an underlying error and no path.
var conflictFailures = map[ConflictErrorKind]sourceFailure{
	ConflictErrorKindInvalid: {http.StatusBadRequest,
		"name a listed root, its pipeline directory, a source file of it and, for a resolve, one choice per stage, keepGraph only for a stage the graph holds a version of that can be written into the source"},
	ConflictErrorKindNotAuthorized: {http.StatusForbidden,
		"this is not an authorized project directory"},
	ConflictErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable"},
	ConflictErrorKindNotFound: {http.StatusNotFound,
		"there is no such pipeline, source file or conflict"},
	ConflictErrorKindReserved: {http.StatusForbidden,
		"pipeline.yaml is the pipeline itself, not a source file the graph is drawn from"},
	ConflictErrorKindGenerated: {http.StatusForbidden,
		"files under generated/ belong to the tool, so the graph is never drawn from them"},
	ConflictErrorKindLink: {http.StatusConflict,
		"a symbolic link on the way to the source file, or the file itself, is never followed"},
	ConflictErrorKindChanged: {http.StatusConflict,
		"a directory on the way to the source file changed while it was being read, or the file changed since the check"},
	ConflictErrorKindNotRegularFile: {http.StatusUnprocessableEntity,
		"this path names a directory, FIFO, socket or device, not a file"},
	ConflictErrorKindTooLarge: {http.StatusRequestEntityTooLarge,
		"the source file is over 1 MiB"},
	ConflictErrorKindNotText: {http.StatusUnprocessableEntity,
		"the source file is not UTF-8 text without a NUL"},
	ConflictErrorKindUnreadable: {http.StatusUnprocessableEntity,
		"the agent cannot read the pipeline or its source file"},
	ConflictErrorKindUnavailable: {http.StatusServiceUnavailable,
		"the parser for this pipeline's language is not available here"},
	ConflictErrorKindConflict: {http.StatusConflict,
		"an unresolved conflict between the graph and the source blocks this pipeline, so nothing was written"},
	ConflictErrorKindIo: {http.StatusInternalServerError,
		"the conflict report could not be drawn"},
}

// conflictsQueryRoute answers
// GET /api/pipelines/conflicts?root=...&directory=...&path=...
func (g *guard) conflictsQueryRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.conflicts == nil {
			reject(w)
			return
		}
		location, path, ok := readSourceFilesQuery(r)
		if !ok {
			writeConflictError(w, &conflicts.Error{Kind: conflicts.KindInvalid})
			return
		}
		report, err := g.deriveOrCheck(r, location, path)
		if err != nil {
			g.logger.Debug("a conflict report was not drawn", "kind", string(conflicts.KindOf(err)))
			writeConflictError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, conflictReportOf(report))
	}
}

// deriveOrCheck is the query route's trigger: a named path is derived, which
// establishes its snapshot the first time and reparses and compares
// afterwards, and no path rechecks every file already tracked.
func (g *guard) deriveOrCheck(r *http.Request, location catalog.Location, path string) (*conflicts.Report, error) {
	staged := g.stagedPaths(location)
	if path != "" {
		return g.conflicts.Derive(r.Context(), location, path, staged)
	}
	return g.conflicts.Check(r.Context(), location, staged)
}

// stagedPaths answers which paths have a staged change in the pipeline's
// working copy (#43), which the conflict compare holds back from an
// auto-update. It reads the review before the conflicts store takes its lock,
// so the two stores' locks are never held together. With no working-copy
// service, or one with no config directory (unavailable), nothing is staged.
// Any other refusal means what is staged is not known, so every path counts
// as staged and nothing auto-updates.
func (g *guard) stagedPaths(location catalog.Location) func(path string) bool {
	if g.workcopies == nil {
		return nil
	}
	review, err := g.workcopies.Review(location)
	if err != nil {
		if workcopy.KindOf(err) == workcopy.KindUnavailable {
			return nil
		}
		g.logger.Debug("what is staged was not read for a conflict check", "kind", string(workcopy.KindOf(err)))
		return func(string) bool { return true }
	}
	paths := make(map[string]bool, len(review.Files))
	for _, file := range review.Files {
		paths[file.Path] = true
	}
	return func(path string) bool { return paths[path] }
}

// conflictsResolveRoute answers POST /api/pipelines/conflicts/resolve.
func (g *guard) conflictsResolveRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.conflicts == nil {
			reject(w)
			return
		}
		location, resolutions, ok := readConflictResolveRequest(w, r)
		if !ok {
			writeConflictError(w, &conflicts.Error{Kind: conflicts.KindInvalid})
			return
		}
		// In an import the choices are a text to stage, which the import
		// edit service writes back and stages; without it such a resolve is
		// unavailable. A pipeline's resolve never calls it.
		var write conflicts.Writer
		if g.importEdits != nil {
			write = g.importEdits.Writer(r.Context(), location)
		}
		report, err := g.conflicts.Resolve(location, resolutions, write)
		if err != nil {
			g.logger.Debug("conflicts were not resolved", "kind", string(conflicts.KindOf(err)))
			writeConflictError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, ConflictResolved{
			Resolved: len(resolutions), Report: conflictReportOf(report),
		})
	}
}

// conflictResolveFields are the resolve request's fields, each given at most
// once and spelled exactly so. root and resolutions are required; directory
// is left out for a root that is itself the pipeline.
var conflictResolveFields = []string{"root", "directory", "resolutions"}

// conflictResolutionFields are one resolution's fields, all three required.
var conflictResolutionFields = []string{"path", "blockId", "choice"}

// readConflictResolveRequest reads a ConflictResolveRequest body, or false
// for anything that is not exactly one: a Content-Type other than
// application/json, a body over maxConflictsRequestBytes or not UTF-8, a lone
// surrogate escape anywhere (refused from the bytes, as the import route
// refuses it), anything but one JSON object, a key that is not one of
// conflictResolveFields exactly, a key given twice, root missing, empty or
// not a string, directory given empty or not a string, resolutions missing or
// not a non-empty array of objects of exactly conflictResolutionFields, a
// path or block id that is empty or holds a C0 control character, or a choice
// that is neither keepGraph nor keepSource.
//
// Those shape failures are invalid, for a request that never ran; whether a
// named stage actually has a conflict is the service's to answer, and it
// refuses the whole request as notFound when one of them does not.
func readConflictResolveRequest(w http.ResponseWriter, r *http.Request) (catalog.Location, []conflicts.Resolution, bool) {
	body, ok := readJSONBody(w, r, maxConflictsRequestBytes)
	if !ok || holdsLoneSurrogateEscape(body) {
		return catalog.Location{}, nil, false
	}
	known := map[string]bool{}
	for _, field := range conflictResolveFields {
		known[field] = true
	}
	fields, ok := readObjectFields(body, known)
	if !ok {
		return catalog.Location{}, nil, false
	}
	byName := fieldsByName(fields)
	rootRaw, hasRoot := byName["root"]
	resolutionsRaw, hasResolutions := byName["resolutions"]
	if !hasRoot || !hasResolutions {
		return catalog.Location{}, nil, false
	}
	root, isString := stringValue(rootRaw)
	if !isString || root == "" {
		return catalog.Location{}, nil, false
	}
	location := catalog.Location{Root: root}
	if directoryRaw, hasDirectory := byName["directory"]; hasDirectory {
		directory, isString := stringValue(directoryRaw)
		if !isString || directory == "" {
			return catalog.Location{}, nil, false
		}
		location.Directory = directory
	}
	resolutions, ok := readConflictResolutions(resolutionsRaw)
	if !ok {
		return catalog.Location{}, nil, false
	}
	return location, resolutions, true
}

// readConflictResolutions reads the resolutions array token by token, as the
// generated-resolve route reads its choices: a non-empty array of objects,
// each exactly path, blockId and choice, each key once and spelled exactly.
func readConflictResolutions(raw json.RawMessage) ([]conflicts.Resolution, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('[') {
		return nil, false
	}
	known := map[string]bool{}
	for _, field := range conflictResolutionFields {
		known[field] = true
	}
	resolutions := []conflicts.Resolution{}
	for decoder.More() {
		var object json.RawMessage
		if err := decoder.Decode(&object); err != nil {
			return nil, false
		}
		fields, ok := readObjectFields(object, known)
		if !ok || len(fields) != len(conflictResolutionFields) {
			return nil, false
		}
		byName := fieldsByName(fields)
		path, pathIsString := stringValue(byName["path"])
		blockID, blockIsString := stringValue(byName["blockId"])
		choice, choiceIsString := stringValue(byName["choice"])
		if !pathIsString || !blockIsString || !choiceIsString {
			return nil, false
		}
		if path == "" || blockID == "" || holdsControlCharacter(path) || holdsControlCharacter(blockID) {
			return nil, false
		}
		if choice != string(ConflictChoiceKeepGraph) && choice != string(ConflictChoiceKeepSource) {
			return nil, false
		}
		resolutions = append(resolutions, conflicts.Resolution{Path: path, BlockID: blockID, Choice: conflicts.Choice(choice)})
	}
	if closing, err := decoder.Token(); err != nil || closing != json.Delim(']') {
		return nil, false
	}
	if len(resolutions) == 0 {
		return nil, false
	}
	return resolutions, true
}

// conflictReportOf turns the service's report into the generated answer. The
// two versions ride as the plain stage-configuration objects the service
// built; no file bytes are among them, because an unreliable stage's version
// is the hash of its block text (internal/conflicts).
func conflictReportOf(report *conflicts.Report) ConflictReport {
	out := ConflictReport{
		Root: report.Root, Directory: directoryOf(report.Directory),
		Files: make([]ConflictFile, 0, len(report.Files)), Blocked: report.Blocked,
	}
	for _, file := range report.Files {
		converted := ConflictFile{
			Path: ConflictPath(file.Path), State: ConflictFileState(file.State),
			Findings: make([]ConflictFinding, 0, len(file.Findings)),
			Messages: append([]string{}, file.Messages...),
		}
		if file.SHA256 != "" {
			sha := file.SHA256
			converted.Sha256 = &sha
		}
		for _, finding := range file.Findings {
			converted.Findings = append(converted.Findings, conflictFindingOf(finding))
		}
		out.Files = append(out.Files, converted)
	}
	return out
}

func conflictFindingOf(finding conflicts.Finding) ConflictFinding {
	converted := ConflictFinding{
		Outcome:     ConflictOutcome(finding.Outcome),
		Reliability: ConflictReliability(finding.Reliability),
		Reason:      ConflictReason(finding.Reason),
		Message:     finding.Message,
	}
	if finding.BlockID != "" {
		id := ConflictBlockID(finding.BlockID)
		converted.BlockID = &id
	}
	if finding.OpaqueBlockID != "" {
		id := ConflictBlockID(finding.OpaqueBlockID)
		converted.OpaqueBlockID = &id
	}
	if finding.HasGraph {
		converted.Graph = ConflictFindingGraph(finding.Graph)
		if converted.Graph == nil {
			converted.Graph = ConflictFindingGraph{}
		}
	}
	if finding.HasSource {
		converted.Source = ConflictFindingSource(finding.Source)
		if converted.Source == nil {
			converted.Source = ConflictFindingSource{}
		}
	}
	return converted
}

// conflictKindOf is a conflicts kind as the schema's, io for anything the
// schema does not name.
func conflictKindOf(kind conflicts.ErrorKind) ConflictErrorKind {
	if _, known := conflictFailures[ConflictErrorKind(kind)]; known {
		return ConflictErrorKind(kind)
	}
	return ConflictErrorKindIo
}

// writeConflictError answers a conflicts request that never ran from the
// *conflicts.Error err is: its kind's status and sentence, and the root's
// reason for rootUnavailable. The apply gate's own answer goes through
// writeConflictBlocked, which is the one place a report rides an error.
func writeConflictError(w http.ResponseWriter, err error) {
	var fault *conflicts.Error
	if !errors.As(err, &fault) {
		fault = &conflicts.Error{Kind: conflicts.KindIO}
	}
	kind := conflictKindOf(fault.Kind)
	failure := conflictFailures[kind]
	answer := ConflictError{Error: kind, Message: failure.message}
	if kind == ConflictErrorKindRootUnavailable {
		reason := ConflictRootReason(rootReasonOf(string(fault.Reason)))
		answer.Reason = &reason
	}
	writeJSONStatus(w, failure.status, answer)
}

// writeConflictBlocked answers an apply the conflict gate stopped: the
// conflict kind at 409 with the report the apply was refused on, so the
// client can show both versions without asking again. Nothing was written.
func writeConflictBlocked(w http.ResponseWriter, report *conflicts.Report) {
	failure := conflictFailures[ConflictErrorKindConflict]
	answer := conflictReportOf(report)
	writeJSONStatus(w, failure.status, ConflictError{
		Error: ConflictErrorKindConflict, Message: failure.message, Report: &answer,
	})
}
