package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/importedit"
)

// The import graph and edit endpoints (#97): POST /api/imports/graph takes an
// ImportRequest and answers the entry point's ImportGraph, drawn from the
// text the import's working copy stages for it when one is staged, so a
// reloaded page edits on top of what is staged; POST /api/imports/edit takes
// an ImportEditRequest, writes the edit back into that text, stages it and
// answers the new ImportGraph. Nothing is written into the project before the
// user applies the working copy (POST /api/workcopies/apply). Both go through
// the *importedit.Store in Options.ImportEdits; this package calls only that
// service and names no staging method (internal/workcopy/source_test.go), and
// imports no parser, mapping, pipeline or write-back package. Every shape is
// generated from schema/import.schema.json.
//
// An edit the file's conflict report stops answers the conflicts schema's
// ConflictError kind conflict with the report, as an apply does; every other
// refusal answers an ImportEditError.
const (
	importsGraphPattern = "POST /api/imports/graph"
	importsEditPattern  = "POST /api/imports/edit"
)

// maxImportEditRequestBytes caps an edit body: a location, an entry point, a
// hash, an action, a block id, a type and one block's settings.
const maxImportEditRequestBytes = 65536

// importEditNamePattern is what a step type and every settings key must be,
// because a refusal's message can name them.
var importEditNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,62}$`)

// importEditBlockIDPattern is the schema's importEditBlockId.
var importEditBlockIDPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,62}$`)

// importEditSHA256Pattern is the schema's sha256.
var importEditSHA256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// importEditFailures is what each kind answers: the import route's status and
// sentence for every import kind, and its own for the rest. Nothing from an
// underlying error is passed on and no path; a refusal's own sentence rides
// in refusal.message, never in message.
var importEditFailures = map[ImportEditErrorKind]sourceFailure{
	ImportEditErrorKindInvalid: {http.StatusBadRequest,
		"name a listed root, its importable directory, an entry point detection offered and, for an edit, its action, block, type and settings as the graph gave them"},
	ImportEditErrorKindNotAuthorized:       {importFailures[ImportErrorKindNotAuthorized].status, importFailures[ImportErrorKindNotAuthorized].message},
	ImportEditErrorKindRootUnavailable:     {importFailures[ImportErrorKindRootUnavailable].status, importFailures[ImportErrorKindRootUnavailable].message},
	ImportEditErrorKindNotFound:            {importFailures[ImportErrorKindNotFound].status, importFailures[ImportErrorKindNotFound].message},
	ImportEditErrorKindAlreadyPipeline:     {importFailures[ImportErrorKindAlreadyPipeline].status, importFailures[ImportErrorKindAlreadyPipeline].message},
	ImportEditErrorKindNoCandidate:         {importFailures[ImportErrorKindNoCandidate].status, importFailures[ImportErrorKindNoCandidate].message},
	ImportEditErrorKindNoSupportedLanguage: {importFailures[ImportErrorKindNoSupportedLanguage].status, importFailures[ImportErrorKindNoSupportedLanguage].message},
	ImportEditErrorKindNotCandidate:        {importFailures[ImportErrorKindNotCandidate].status, importFailures[ImportErrorKindNotCandidate].message},
	ImportEditErrorKindTooLarge:            {importFailures[ImportErrorKindTooLarge].status, importFailures[ImportErrorKindTooLarge].message},
	ImportEditErrorKindNotText:             {importFailures[ImportErrorKindNotText].status, importFailures[ImportErrorKindNotText].message},
	ImportEditErrorKindUnavailable:         {importFailures[ImportErrorKindUnavailable].status, importFailures[ImportErrorKindUnavailable].message},
	ImportEditErrorKindParseFailed:         {importFailures[ImportErrorKindParseFailed].status, importFailures[ImportErrorKindParseFailed].message},
	ImportEditErrorKindIo: {http.StatusInternalServerError,
		"the edit could not be read, written back or staged"},
	ImportEditErrorKindChanged: {http.StatusConflict,
		"the text this edit was made on is no longer the graph's, so nothing was staged"},
	ImportEditErrorKindRefused: {http.StatusUnprocessableEntity,
		"this edit cannot be written back into the source, so nothing was staged"},
	ImportEditErrorKindLink:           {workcopyFailures[WorkcopyErrorKindLink].status, "a symbolic link on the way to the entry point, or the file itself, is never followed, so nothing was staged"},
	ImportEditErrorKindGenerated:      {workcopyFailures[WorkcopyErrorKindGenerated].status, workcopyFailures[WorkcopyErrorKindGenerated].message},
	ImportEditErrorKindReserved:       {workcopyFailures[WorkcopyErrorKindReserved].status, "this path is one the tool keeps for itself, so it is never staged"},
	ImportEditErrorKindNotRegularFile: {workcopyFailures[WorkcopyErrorKindNotRegularFile].status, "the entry point names a directory, FIFO, socket or device, not a file"},
	ImportEditErrorKindUnreadable:     {workcopyFailures[WorkcopyErrorKindUnreadable].status, "the agent may not read the entry point or a directory on its path"},
	ImportEditErrorKindTooMany: {http.StatusUnprocessableEntity,
		"the working copy would hold too many files, so nothing was staged"},
}

// importsGraphRoute answers POST /api/imports/graph.
func (g *guard) importsGraphRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.importEdits == nil {
			reject(w)
			return
		}
		location, entryPoint, ok := readImportRequest(w, r)
		if !ok {
			writeImportEditError(w, &importedit.Error{Kind: importedit.KindInvalid})
			return
		}
		graph, err := g.importEdits.Graph(r.Context(), location, entryPoint)
		if err != nil {
			g.logger.Debug("an import's graph was not drawn", "kind", string(importedit.KindOf(err)))
			writeImportEditError(w, err)
			return
		}
		writeImportGraph(w, graph)
	}
}

// importsEditRoute answers POST /api/imports/edit.
func (g *guard) importsEditRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.importEdits == nil {
			reject(w)
			return
		}
		location, request, ok := readImportEditRequest(w, r)
		if !ok {
			writeImportEditError(w, &importedit.Error{Kind: importedit.KindInvalid})
			return
		}
		graph, err := g.importEdits.Edit(r.Context(), location, request)
		if err != nil {
			g.logger.Debug("an import edit was not staged", "kind", string(importedit.KindOf(err)))
			var fault *importedit.Error
			if errors.As(err, &fault) && fault.Kind == importedit.KindConflict && fault.Report != nil {
				writeConflictBlocked(w, fault.Report)
				return
			}
			writeImportEditError(w, err)
			return
		}
		writeImportGraph(w, graph)
	}
}

// writeImportGraph answers a graph, its pipeline decoded into the plain
// object the schema gives it.
func writeImportGraph(w http.ResponseWriter, graph *importedit.Graph) {
	var object map[string]interface{}
	if err := json.Unmarshal(graph.PipelineJSON, &object); err != nil || object == nil {
		writeImportEditError(w, &importedit.Error{Kind: importedit.KindIO})
		return
	}
	answer := ImportGraph{
		Language: ImportLanguage(graph.Language), EntryPoint: graph.EntryPoint,
		Pipeline: ImportGraphPipeline(object), Sha256: graph.SHA256, Staged: ImportStagedState(graph.Staged),
	}
	if graph.Note != "" {
		note := graph.Note
		answer.Note = &note
	}
	writeJSONStatus(w, http.StatusOK, answer)
}

// importEditFields are the edit request's fields, each given at most once
// and spelled exactly so.
var importEditFields = []string{"root", "directory", "entryPoint", "sha256", "action", "blockId", "type", "settings"}

// readImportEditRequest reads an ImportEditRequest body, or false for
// anything that is not exactly one, read as strictly as the import body: a
// Content-Type other than application/json, a body over
// maxImportEditRequestBytes or not UTF-8, a lone surrogate escape anywhere,
// anything but one JSON object, a key that is not one of importEditFields
// exactly or is given twice, root, entryPoint, sha256 or action missing or
// not as the schema has them, an entryPoint holding a C0 control character,
// and a request that does not hold exactly: for edit blockId and settings,
// for insert type and settings, for delete blockId. type and every settings
// key match importEditNamePattern, because a refusal's message can name
// them, and settings hold no key twice at any depth.
func readImportEditRequest(w http.ResponseWriter, r *http.Request) (catalog.Location, importedit.Request, bool) {
	none := importedit.Request{}
	body, ok := readJSONBody(w, r, maxImportEditRequestBytes)
	if !ok || holdsLoneSurrogateEscape(body) {
		return catalog.Location{}, none, false
	}
	known := map[string]bool{}
	for _, field := range importEditFields {
		known[field] = true
	}
	fields, ok := readObjectFields(body, known)
	if !ok {
		return catalog.Location{}, none, false
	}
	byName := fieldsByName(fields)
	text := func(name string) (string, bool, bool) {
		raw, present := byName[name]
		if !present {
			return "", false, true
		}
		value, isString := stringValue(raw)
		return value, true, isString && value != ""
	}
	root, hasRoot, rootOK := text("root")
	entryPoint, hasEntry, entryOK := text("entryPoint")
	sum, hasSum, sumOK := text("sha256")
	action, hasAction, actionOK := text("action")
	directory, hasDirectory, directoryOK := text("directory")
	blockID, hasBlock, blockOK := text("blockId")
	kind, hasType, typeOK := text("type")
	switch {
	case !hasRoot || !rootOK || !hasEntry || !entryOK || holdsControlCharacter(entryPoint),
		!hasSum || !sumOK || !importEditSHA256Pattern.MatchString(sum),
		!hasAction || !actionOK, !directoryOK,
		hasBlock && (!blockOK || !importEditBlockIDPattern.MatchString(blockID)),
		hasType && (!typeOK || !importEditNamePattern.MatchString(kind)):
		return catalog.Location{}, none, false
	}
	settingsRaw, hasSettings := byName["settings"]
	var settings map[string]any
	if hasSettings {
		settings, ok = readImportEditSettings(settingsRaw)
		if !ok {
			return catalog.Location{}, none, false
		}
	}
	switch {
	case action == string(ImportEditActionEdit) && hasBlock && !hasType && hasSettings,
		action == string(ImportEditActionInsert) && !hasBlock && hasType && hasSettings,
		action == string(ImportEditActionDelete) && hasBlock && !hasType && !hasSettings:
	default:
		return catalog.Location{}, none, false
	}
	location := catalog.Location{Root: root}
	if hasDirectory {
		location.Directory = directory
	}
	return location, importedit.Request{
		EntryPoint: entryPoint, SHA256: sum, Action: action, BlockID: blockID, Type: kind, Settings: settings,
	}, true
}

// readImportEditSettings reads the settings object: one JSON object holding
// no key twice at any depth, each top-level key matching
// importEditNamePattern.
func readImportEditSettings(raw json.RawMessage) (map[string]any, bool) {
	if !isJSONObject(raw) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var settings map[string]any
	if err := decoder.Decode(&settings); err != nil || settings == nil {
		return nil, false
	}
	for key := range settings {
		if !importEditNamePattern.MatchString(key) {
			return nil, false
		}
	}
	return settings, true
}

// writeImportEditError answers a graph or edit that never ran from the
// *importedit.Error err is: its kind's status and sentence, the root's reason
// for rootUnavailable, the missing program's own sentence for an unavailable
// that carries one, and the refusal for refused. A kind the schema does not
// name is io.
func writeImportEditError(w http.ResponseWriter, err error) {
	var fault *importedit.Error
	if !errors.As(err, &fault) {
		fault = &importedit.Error{Kind: importedit.KindIO}
	}
	kind := ImportEditErrorKind(fault.Kind)
	failure, known := importEditFailures[kind]
	if !known || (kind == ImportEditErrorKindRefused && fault.Refusal == nil) {
		kind = ImportEditErrorKindIo
		failure = importEditFailures[kind]
	}
	answer := ImportEditError{Error: kind, Message: failure.message}
	switch kind {
	case ImportEditErrorKindRootUnavailable:
		reason := ImportRootReason(importReasonOf(string(fault.Reason)))
		answer.Reason = &reason
	case ImportEditErrorKindUnavailable:
		if fault.Sentence != "" {
			answer.Message = fault.Sentence
		}
	case ImportEditErrorKindRefused:
		refusal := &ImportEditRefusal{Reason: ImportEditRefusalReason(fault.Refusal.Reason), Message: fault.Refusal.Message}
		var object map[string]interface{}
		if len(fault.Refusal.PipelineJSON) > 0 && json.Unmarshal(fault.Refusal.PipelineJSON, &object) == nil && object != nil {
			refusal.Pipeline = ImportEditRefusalPipeline(object)
		}
		answer.Refusal = refusal
	}
	writeJSONStatus(w, failure.status, answer)
}
