package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/generated"
)

// The generated-files preview and resolve endpoints (#70, slice 2): show
// the files a regeneration will not overwrite or delete on its own, with
// the hash of each file's disk bytes and both texts for a discard, and
// act on the user's per-file choices. They are registered by newHandler
// beside the pipeline endpoints, inside the same wrap, for the reason
// directoriesPattern gives, and go through the *generated.Store in
// Options.Generated. This package imports only that service: it never
// names internal/codegen, whose locked examination computes the hashes
// and texts, nor internal/pipeline, whose model it never touches. Every
// shape they take and answer is generated from
// schema/generated.schema.json.
//
// POST changes state, so #58's relaxation does not reach it, as for
// rootsAuthorizePattern.
const (
	generatedPreviewPattern = "GET /api/pipelines/generated/preview"
	generatedResolvePattern = "POST /api/pipelines/generated/resolve"
)

// maxGeneratedResolveRequestBytes caps a resolve body: a root path, a
// hash, and a list of per-file choices (a path, an action and a hash
// each). 262144 bytes is the connections-body precedent
// (maxConnectionRequestBytes). A body over this is invalid without being
// read further.
const maxGeneratedResolveRequestBytes = 262144

// generatedFailure is the whole of a failed generated-files request's
// answer: a status, a kind and a fixed sentence.
type generatedFailure struct {
	status  int
	message string
}

// generatedFailures is what each kind answers. Nothing from an underlying
// error is passed on, and no path but the root and directory the request
// named. A request that ran — a stale, unknown, duplicated or wrong-verb
// choice included — is never answered from this table: its report is the
// answer, at 200.
var generatedFailures = map[GeneratedErrorKind]generatedFailure{
	GeneratedErrorKindInvalid: {http.StatusBadRequest,
		"name a listed root and its pipeline directory, and send the preview's pipelineSha256 with per-file choices"},
	GeneratedErrorKindNotAuthorized: {http.StatusForbidden,
		"this is not an authorized project directory"},
	GeneratedErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable"},
	GeneratedErrorKindNotFound: {http.StatusNotFound,
		"there is no pipeline in this directory"},
	GeneratedErrorKindUnreadable: {http.StatusUnprocessableEntity,
		"this pipeline's generated files or manifest could not be read"},
	GeneratedErrorKindUnavailable: {http.StatusServiceUnavailable,
		"no generator is wired for this pipeline's language yet"},
	GeneratedErrorKindChanged: {http.StatusConflict,
		"this pipeline.yaml changed since the preview, so nothing was resolved"},
	GeneratedErrorKindGenerator: {http.StatusInternalServerError,
		"the generator could not produce this pipeline's files, so nothing was shown or written"},
	GeneratedErrorKindIo: {http.StatusInternalServerError,
		"the generated files could not be read or resolved"},
}

// generatedPreviewRoute answers GET /api/pipelines/generated/preview?root=...&directory=...
func (g *guard) generatedPreviewRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.generatedFiles == nil {
			reject(w)
			return
		}
		location, ok := readOpenQuery(r)
		if !ok {
			writeGeneratedError(w, &generated.Error{Kind: generated.KindInvalid})
			return
		}
		preview, err := g.generatedFiles.Preview(r.Context(), location)
		if err != nil {
			g.logger.Debug("a generated preview was not answered", "kind", string(generated.KindOf(err)))
			writeGeneratedError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, generatedPreviewOf(preview))
	}
}

// generatedResolveRoute answers POST /api/pipelines/generated/resolve.
func (g *guard) generatedResolveRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.generatedFiles == nil {
			reject(w)
			return
		}
		location, pipelineSHA256, choices, ok := readGeneratedResolveRequest(w, r)
		if !ok {
			writeGeneratedError(w, &generated.Error{Kind: generated.KindInvalid})
			return
		}
		report, err := g.generatedFiles.Resolve(r.Context(), location, pipelineSHA256, choices)
		if err != nil {
			g.logger.Debug("a generated resolve did not run", "kind", string(generated.KindOf(err)))
			writeGeneratedError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, generatedReportOf(report))
	}
}

// generatedResolveFields are the resolve request's fields, each given at
// most once and spelled exactly so. root, pipelineSha256 and choices are
// required; directory is left out for a root that is itself the pipeline.
var generatedResolveFields = []string{"root", "directory", "pipelineSha256", "choices"}

// readGeneratedResolveRequest reads a GeneratedResolveRequest body, or
// false for anything that is not exactly one: a Content-Type other than
// application/json, a body over maxGeneratedResolveRequestBytes or not
// UTF-8, anything but one JSON object, a key that is not one of
// generatedResolveFields exactly (a key that matches one only ignoring
// case is refused), a key given twice, root or directory missing or
// empty or not a string, a pipelineSha256 that is not a lowercase hex
// SHA-256, choices missing or not an array of choice objects, or a
// choice that is not exactly path, action and expectedSha256 as strings
// with a path that is present and non-empty, an action of discard,
// delete or keep, and the hash the action needs: present and a SHA-256
// for discard and delete, a SHA-256 when present for keep. Those shape
// failures are invalid, for a request that never ran; what a choice then
// means against the disk — stale, unknown, duplicated, the wrong verb —
// is the resolve's to report, not this reader's.
func readGeneratedResolveRequest(w http.ResponseWriter, r *http.Request) (catalog.Location, string, []generated.Choice, bool) {
	body, ok := readJSONBody(w, r, maxGeneratedResolveRequestBytes)
	if !ok {
		return catalog.Location{}, "", nil, false
	}
	known := map[string]bool{}
	for _, field := range generatedResolveFields {
		known[field] = true
	}
	fields, ok := readObjectFields(body, known)
	if !ok {
		return catalog.Location{}, "", nil, false
	}
	byName := fieldsByName(fields)
	rootRaw, hasRoot := byName["root"]
	directoryRaw, hasDirectory := byName["directory"]
	pipelineRaw, hasPipeline := byName["pipelineSha256"]
	choicesRaw, hasChoices := byName["choices"]
	if !hasRoot || !hasPipeline || !hasChoices {
		return catalog.Location{}, "", nil, false
	}
	root, isString := stringValue(rootRaw)
	if !isString || root == "" {
		return catalog.Location{}, "", nil, false
	}
	location := catalog.Location{Root: root}
	if hasDirectory {
		directory, isString := stringValue(directoryRaw)
		if !isString || directory == "" {
			return catalog.Location{}, "", nil, false
		}
		location.Directory = directory
	}
	pipelineSHA256, isString := stringValue(pipelineRaw)
	if !isString || !sha256Pattern.MatchString(pipelineSHA256) {
		return catalog.Location{}, "", nil, false
	}
	choices, ok := readGeneratedChoices(choicesRaw)
	if !ok {
		return catalog.Location{}, "", nil, false
	}
	return location, pipelineSHA256, choices, true
}

// readGeneratedChoices reads the choices value as an array of choice
// objects, each read token by token like the top-level object: a key
// outside path, action and expectedSha256, a key given twice, a value
// that is not a string, or a missing path or action refuses the whole
// body. Duplicate paths and paths the framework refuses are not this
// reader's to refuse: they come back in the resolve's report.
func readGeneratedChoices(raw json.RawMessage) ([]generated.Choice, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('[') {
		return nil, false
	}
	choices := []generated.Choice{}
	for decoder.More() {
		choice, ok := readGeneratedChoice(decoder)
		if !ok {
			return nil, false
		}
		choices = append(choices, choice)
	}
	if closing, err := decoder.Token(); err != nil || closing != json.Delim(']') {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return choices, true
}

func readGeneratedChoice(decoder *json.Decoder) (generated.Choice, bool) {
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') {
		return generated.Choice{}, false
	}
	values := map[string]string{}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		name, isString := token.(string)
		if err != nil || !isString || seen[name] {
			return generated.Choice{}, false
		}
		switch name {
		case "path", "action", "expectedSha256":
		default:
			return generated.Choice{}, false
		}
		seen[name] = true
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return generated.Choice{}, false
		}
		text, isString := stringValue(value)
		if !isString {
			return generated.Choice{}, false
		}
		values[name] = text
	}
	if closing, err := decoder.Token(); err != nil || closing != json.Delim('}') {
		return generated.Choice{}, false
	}
	path, hasPath := values["path"]
	action, hasAction := values["action"]
	sum, hasSum := values["expectedSha256"]
	switch action {
	case "discard", "delete", "keep":
	default:
		return generated.Choice{}, false
	}
	switch {
	case !hasPath || path == "" || !hasAction:
		return generated.Choice{}, false
	case action != "keep" && (!hasSum || !sha256Pattern.MatchString(sum)):
		return generated.Choice{}, false
	case action == "keep" && hasSum && !sha256Pattern.MatchString(sum):
		return generated.Choice{}, false
	}
	return generated.Choice{Path: path, Action: action, ExpectedSHA256: sum}, true
}

// writeGeneratedError answers a failed generated-files request from the
// *generated.Error err is: its kind's status and sentence, and the root's
// reason for rootUnavailable.
func writeGeneratedError(w http.ResponseWriter, err error) {
	var fault *generated.Error
	if !errors.As(err, &fault) {
		fault = &generated.Error{Kind: generated.KindIO}
	}
	kind := GeneratedErrorKind(fault.Kind)
	failure, known := generatedFailures[kind]
	if !known {
		kind = GeneratedErrorKindIo
		failure = generatedFailures[kind]
	}
	answer := GeneratedError{Error: kind, Message: failure.message}
	if kind == GeneratedErrorKindRootUnavailable {
		reason := GeneratedRootReason(rootReasonOf(string(fault.Reason)))
		answer.Reason = &reason
	}
	writeJSONStatus(w, failure.status, answer)
}

// generatedPreviewOf turns the service's preview into the generated
// answer. A hash, text, reason or kind the service did not set is absent.
func generatedPreviewOf(preview *generated.Preview) GeneratedPreview {
	out := GeneratedPreview{
		Root:           preview.Root,
		Directory:      directoryOf(preview.Directory),
		PipelineSha256: GeneratedSha256(preview.PipelineSHA256),
		Files:          make([]GeneratedPreviewFile, 0, len(preview.Files)),
	}
	for _, file := range preview.Files {
		converted := GeneratedPreviewFile{
			Path:          GeneratedPath(file.Path),
			Status:        GeneratedPreviewStatus(file.Status),
			DiskText:      file.DiskText,
			GeneratedText: file.GeneratedText,
		}
		if file.ExpectedSHA256 != "" {
			sum := GeneratedSha256(file.ExpectedSHA256)
			converted.ExpectedSha256 = &sum
		}
		if file.Reason != "" {
			reason := GeneratedReason(file.Reason)
			converted.Reason = &reason
		}
		if file.Kind != "" {
			kind := file.Kind
			converted.Kind = &kind
		}
		out.Files = append(out.Files, converted)
	}
	return out
}

// generatedReportOf turns the service's report into the generated answer.
func generatedReportOf(report *generated.Report) GeneratedReport {
	out := GeneratedReport{
		Files:           make([]GeneratedFileReport, 0, len(report.Files)),
		ManifestWritten: report.ManifestWritten,
	}
	for _, file := range report.Files {
		converted := GeneratedFileReport{
			Path:   GeneratedPath(file.Path),
			Status: GeneratedStatus(file.Status),
		}
		if file.Reason != "" {
			reason := GeneratedReason(file.Reason)
			converted.Reason = &reason
		}
		if file.Kind != "" {
			kind := file.Kind
			converted.Kind = &kind
		}
		if file.At != "" {
			at := GeneratedPath(file.At)
			converted.At = &at
		}
		out.Files = append(out.Files, converted)
	}
	if report.Problem != nil {
		problem := &GeneratedProblem{Kind: GeneratedProblemKind(report.Problem.Kind)}
		if report.Problem.Generator != "" {
			generator := report.Problem.Generator
			problem.Generator = &generator
		}
		if report.Problem.GuardKind != "" {
			guardKind := report.Problem.GuardKind
			problem.GuardKind = &guardKind
		}
		out.Problem = problem
	}
	return out
}
