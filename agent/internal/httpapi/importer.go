package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/importer"
)

// The import endpoints (#96, slice B): GET /api/imports lists the
// directories under the authorized roots that hold no pipeline.yaml,
// GET /api/imports/detect reports one such directory's languages and
// ranked entry-point candidates, and POST /api/imports parses the named
// entry point and answers its mapped pipeline. They are registered by
// newHandler beside the pipeline endpoints, inside the same wrap, and
// go through the *importer.Store in Options.Import; this package imports
// only that service, never internal/parser, internal/detect,
// internal/mapping or internal/pipeline. Every shape they take and
// answer is generated from schema/import.schema.json.
//
// Nothing is written by any of them, into the project or anywhere else,
// and nothing is kept between requests: each one re-reads the directory
// as it now stands. POST reads only, so #58's relaxation does not reach
// it either, as for deployPattern.
const (
	importsListPattern   = "GET /api/imports"
	importsDetectPattern = "GET /api/imports/detect"
	importsPattern       = "POST /api/imports"
)

// maxImportRequestBytes caps an import body: a root path, a directory
// name and an entry-point path, nothing else. 8192 bytes is the deploy
// and workcopy bodies' cap.
const maxImportRequestBytes = 8192

// importFailure is the whole of a failed import request's answer: a
// status, a kind and a fixed sentence.
type importFailure struct {
	status  int
	message string
}

// importFailures is what each kind answers. Nothing from an underlying
// error is passed on, and no path but the root, directory and entry
// point the request named. The one exception is unavailable's message,
// which is the missing parser program's own sentence when the service
// carries one (see writeImportError).
var importFailures = map[ImportErrorKind]importFailure{
	ImportErrorKindInvalid: {http.StatusBadRequest,
		"name a listed root, its importable directory and an entry point detection offered"},
	ImportErrorKindNotAuthorized: {http.StatusForbidden,
		"this is not an authorized project directory"},
	ImportErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable"},
	ImportErrorKindNotFound: {http.StatusNotFound,
		"there is no importable directory here"},
	ImportErrorKindAlreadyPipeline: {http.StatusConflict,
		"this directory already holds a pipeline.yaml, so it is opened as a pipeline, not imported"},
	ImportErrorKindNoCandidate: {http.StatusUnprocessableEntity,
		"supported source files were found, but none imports a supported Kafka client, so there is no entry point to import"},
	ImportErrorKindNoSupportedLanguage: {http.StatusUnprocessableEntity,
		"no supported source files were found (Python, TypeScript or Go), so there is nothing to import"},
	ImportErrorKindNotCandidate: {http.StatusBadRequest,
		"this entry point is not one detection offered for this directory"},
	ImportErrorKindTooLarge: {http.StatusRequestEntityTooLarge,
		"the entry point is over 1 MiB"},
	ImportErrorKindNotText: {http.StatusUnprocessableEntity,
		"the entry point is not UTF-8 text without a NUL"},
	ImportErrorKindUnavailable: {http.StatusServiceUnavailable,
		"the parser for this entry point's language is not available here"},
	ImportErrorKindParseFailed: {http.StatusUnprocessableEntity,
		"the entry point could not be parsed"},
	ImportErrorKindIo: {http.StatusInternalServerError,
		"the import could not be read"},
}

// importsListRoute answers GET /api/imports.
func (g *guard) importsListRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if g.imports == nil {
			reject(w)
			return
		}
		writeJSONStatus(w, http.StatusOK, importListOf(g.imports.Directories()))
	}
}

// importsDetectRoute answers GET /api/imports/detect?root=...&directory=...
func (g *guard) importsDetectRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.imports == nil {
			reject(w)
			return
		}
		location, ok := readOpenQuery(r)
		if !ok {
			writeImportError(w, &importer.Error{Kind: importer.KindInvalid})
			return
		}
		detection, err := g.imports.Detect(location)
		if err != nil {
			g.logger.Debug("a directory was not detected for import", "kind", string(importer.KindOf(err)))
			writeImportError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, importDetectionOf(detection))
	}
}

// importsRoute answers POST /api/imports.
func (g *guard) importsRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.imports == nil {
			reject(w)
			return
		}
		location, entryPoint, ok := readImportRequest(w, r)
		if !ok {
			writeImportError(w, &importer.Error{Kind: importer.KindInvalid})
			return
		}
		imported, err := g.imports.Import(r.Context(), location, entryPoint)
		if err != nil {
			g.logger.Debug("an import did not run", "kind", string(importer.KindOf(err)))
			writeImportError(w, err)
			return
		}
		answer, ok := importAnswerOf(imported)
		if !ok {
			writeImportError(w, &importer.Error{Kind: importer.KindIO})
			return
		}
		writeJSONStatus(w, http.StatusOK, answer)
	}
}

// importFields are the import request's fields, each given at most once
// and spelled exactly so. root and entryPoint are required; directory
// is left out for the root itself.
var importFields = []string{"root", "directory", "entryPoint"}

// readImportRequest reads an ImportRequest body, or false for anything
// that is not exactly one: a Content-Type other than application/json,
// a body over maxImportRequestBytes or not UTF-8, a lone surrogate
// escape anywhere (refused from the bytes, as the deploy route refuses
// it), anything but one JSON object, a key that is not one of
// importFields exactly, a key given twice, root or entryPoint missing,
// empty or not a string, directory given empty or not a string, or an
// entryPoint holding a C0 control character. Those shape failures are
// invalid, for a request that never ran; what the location and the
// entry point mean against the disk is the service's to answer, and it
// re-detects before anything is parsed.
func readImportRequest(w http.ResponseWriter, r *http.Request) (catalog.Location, string, bool) {
	body, ok := readJSONBody(w, r, maxImportRequestBytes)
	if !ok || holdsLoneSurrogateEscape(body) {
		return catalog.Location{}, "", false
	}
	known := map[string]bool{}
	for _, field := range importFields {
		known[field] = true
	}
	fields, ok := readObjectFields(body, known)
	if !ok {
		return catalog.Location{}, "", false
	}
	byName := fieldsByName(fields)
	rootRaw, hasRoot := byName["root"]
	entryRaw, hasEntry := byName["entryPoint"]
	if !hasRoot || !hasEntry {
		return catalog.Location{}, "", false
	}
	root, isString := stringValue(rootRaw)
	if !isString || root == "" {
		return catalog.Location{}, "", false
	}
	entryPoint, isString := stringValue(entryRaw)
	if !isString || entryPoint == "" || holdsControlCharacter(entryPoint) {
		return catalog.Location{}, "", false
	}
	location := catalog.Location{Root: root}
	if directoryRaw, hasDirectory := byName["directory"]; hasDirectory {
		directory, isString := stringValue(directoryRaw)
		if !isString || directory == "" {
			return catalog.Location{}, "", false
		}
		location.Directory = directory
	}
	return location, entryPoint, true
}

// writeImportError answers an import that never ran from the
// *importer.Error err is: its kind's status and sentence, the root's
// reason for rootUnavailable, and for unavailable the missing program's
// own sentence when the service carries one.
func writeImportError(w http.ResponseWriter, err error) {
	var fault *importer.Error
	if !errors.As(err, &fault) {
		fault = &importer.Error{Kind: importer.KindIO}
	}
	kind := ImportErrorKind(fault.Kind)
	failure, known := importFailures[kind]
	if !known {
		kind = ImportErrorKindIo
		failure = importFailures[kind]
	}
	answer := ImportError{Error: kind, Message: failure.message}
	if kind == ImportErrorKindRootUnavailable {
		reason := ImportRootReason(importReasonOf(string(fault.Reason)))
		answer.Reason = &reason
	}
	if kind == ImportErrorKindUnavailable && fault.Sentence != "" {
		answer.Message = fault.Sentence
	}
	writeJSONStatus(w, failure.status, answer)
}

// importReasonOf maps a root's reason onto the schema's, io for anything
// the schema does not name.
func importReasonOf(kind string) string {
	for _, known := range enumValues_ImportRootReason {
		if kind == known {
			return kind
		}
	}
	return string(ImportRootReasonIo)
}

// importListOf turns the service's list into the list answer. An entry
// for the root itself carries no directory.
func importListOf(list importer.List) ImportableList {
	out := ImportableList{Roots: make([]ImportRoot, 0, len(list.Roots))}
	for _, root := range list.Roots {
		converted := ImportRoot{
			Path:         root.Path,
			Available:    root.Available,
			Truncated:    root.Truncated,
			SkippedLinks: root.SkippedLinks,
			Directories:  make([]ImportableDirectory, 0, len(root.Directories)),
		}
		if !root.Available {
			reason := ImportRootReason(importReasonOf(string(root.Reason)))
			converted.Reason = &reason
		}
		for _, directory := range root.Directories {
			converted.Directories = append(converted.Directories, ImportableDirectory{
				Directory: directoryOf(directory.Directory),
			})
		}
		out.Roots = append(out.Roots, converted)
	}
	return out
}

// importDetectionOf turns the service's detection into the detection
// answer. A detection with nothing to choose carries its sentence.
func importDetectionOf(detection *importer.Detection) ImportDetection {
	out := ImportDetection{
		Languages:  make([]ImportLanguageFound, 0, len(detection.Languages)),
		Candidates: make([]ImportCandidate, 0, len(detection.Candidates)),
		Outcome:    ImportOutcome(detection.Outcome),
		Stopped:    detection.Stopped,
		Warnings:   make([]ImportWarning, 0, len(detection.Warnings)),
	}
	for _, found := range detection.Languages {
		out.Languages = append(out.Languages, ImportLanguageFound{
			Language:    ImportLanguage(found.Language),
			Manifests:   append([]string{}, found.Manifests...),
			SourceFiles: found.SourceFiles,
		})
	}
	for _, candidate := range detection.Candidates {
		out.Candidates = append(out.Candidates, ImportCandidate{
			Path:     candidate.Path,
			Language: ImportLanguage(candidate.Language),
			Reasons:  append([]string{}, candidate.Reasons...),
		})
	}
	for _, warning := range detection.Warnings {
		out.Warnings = append(out.Warnings, ImportWarning{
			Path: warning.Path, Kind: ImportWarningKind(warning.Kind),
		})
	}
	if detection.Message != "" {
		out.Message = &detection.Message
	}
	return out
}

// importAnswerOf is the generated answer for an import that ran. The
// mapped pipeline's JSON is decoded into the plain object the schema
// gives it, which is all this package knows of it.
func importAnswerOf(imported *importer.Imported) (ImportAnswer, bool) {
	var object map[string]interface{}
	if err := json.Unmarshal(imported.PipelineJSON, &object); err != nil || object == nil {
		return ImportAnswer{}, false
	}
	return ImportAnswer{
		Language:   ImportLanguage(imported.Language),
		EntryPoint: imported.EntryPoint,
		Pipeline:   ImportAnswerPipeline(object),
	}, true
}
