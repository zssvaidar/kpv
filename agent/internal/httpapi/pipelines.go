package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
)

// The pipeline endpoints (#48, #78): list every pipeline under the
// authorized roots, open one by its root and directory, create one, and save
// an opened one's edits back to its pipeline.yaml. They are
// registered by newHandler beside the root endpoints, inside the same wrap,
// for the reason directoriesPattern gives: they need state the guard carries
// and answer structured errors. Every shape they take and answer is
// generated from schema/pipelines.schema.json.
//
// POST and PUT change state, so #58's relaxation does not reach them, as for
// rootsAuthorizePattern.
const (
	pipelinesListPattern   = "GET /api/pipelines"
	pipelinesOpenPattern   = "GET /api/pipelines/open"
	pipelinesCreatePattern = "POST /api/pipelines"
	pipelinesSavePattern   = "PUT /api/pipelines"
)

// The open route's query parameters. directory is left out for a root that
// is itself the pipeline; present and empty is invalid.
const (
	rootParameter      = "root"
	directoryParameter = "directory"
)

// maxCreateRequestBytes caps a create body: a root path of at most 4096
// bytes, a name of at most 256 characters and three short values.
const maxCreateRequestBytes = 8192

// maxSaveRequestBytes caps a save body (#78). A pipeline.yaml is at most
// catalog.MaxFileSize, and the JSON of a pipeline that renders to that much
// YAML is bounded by the same multiple of it that a source write allows
// (maxSourceRequestBytes), plus room for the root, directory, hash and keys.
// A body over this is invalid without being read further; a pipeline that
// fits it and renders to over catalog.MaxFileSize is tooLarge.
const maxSaveRequestBytes = 6*catalog.MaxFileSize + 16384

// pipelinesFailure is the whole of a failed pipeline request's answer: a
// status, a kind and a fixed sentence.
type pipelinesFailure struct {
	status  int
	message string
}

// pipelinesFailures is what each kind answers. Nothing from an underlying
// error is passed on, and no path but the root and directory the request
// named; the one addition is the document's own problems, which describe what
// is in pipeline.yaml (or would be), not the disk.
var pipelinesFailures = map[PipelinesErrorKind]pipelinesFailure{
	PipelinesErrorKindInvalid: {http.StatusBadRequest,
		"name a listed root and one directory name in it, and send a create request whose fields make a valid pipeline or a save whose pipeline is one"},
	PipelinesErrorKindNotAuthorized: {http.StatusForbidden,
		"this is not an authorized project directory"},
	PipelinesErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable"},
	PipelinesErrorKindNotFound: {http.StatusNotFound,
		"there is no pipeline in this directory"},
	PipelinesErrorKindUnreadable: {http.StatusUnprocessableEntity,
		"this pipeline's pipeline.yaml did not load"},
	PipelinesErrorKindRootIsPipeline: {http.StatusConflict,
		"this project directory is itself a pipeline, so a pipeline cannot be created inside it"},
	PipelinesErrorKindChanged: {http.StatusConflict,
		"nothing was written: this pipeline.yaml changed on disk since it was opened, or the new pipeline's directory was replaced before it was written into"},
	PipelinesErrorKindTooLarge: {http.StatusRequestEntityTooLarge,
		"this pipeline is over 1 MiB written out, more than a pipeline.yaml the agent reads back"},
	PipelinesErrorKindNoFreeID: {http.StatusConflict,
		"every id this name gives is already taken"},
	PipelinesErrorKindIo: {http.StatusInternalServerError,
		"the pipeline could not be read or written"},
}

// pipelinesListRoute answers GET /api/pipelines.
func (g *guard) pipelinesListRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		writeJSONStatus(w, http.StatusOK, pipelineListOf(g.pipelines.List()))
	}
}

// pipelinesOpenRoute answers GET /api/pipelines/open?root=...&directory=...
func (g *guard) pipelinesOpenRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		location, ok := readOpenQuery(r)
		if !ok {
			writePipelinesError(w, &catalog.Error{Kind: catalog.KindInvalid})
			return
		}
		document, err := g.pipelines.Open(location)
		if err != nil {
			g.logger.Debug("a pipeline was not opened", "kind", string(catalog.KindOf(err)))
			writePipelinesError(w, err)
			return
		}
		answer, ok := documentOf(document)
		if !ok {
			writePipelinesError(w, &catalog.Error{Kind: catalog.KindIO})
			return
		}
		writeJSONStatus(w, http.StatusOK, answer)
	}
}

// pipelinesCreateRoute answers POST /api/pipelines.
func (g *guard) pipelinesCreateRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		request, ok := readCreateRequest(w, r)
		if !ok {
			writePipelinesError(w, &catalog.Error{Kind: catalog.KindInvalid})
			return
		}
		document, err := g.pipelines.Create(request)
		if err != nil {
			writePipelinesError(w, err)
			return
		}
		answer, ok := documentOf(document)
		if !ok {
			writePipelinesError(w, &catalog.Error{Kind: catalog.KindIO})
			return
		}
		writeJSONStatus(w, http.StatusOK, answer)
	}
}

// pipelinesSaveRoute answers PUT /api/pipelines (#78).
func (g *guard) pipelinesSaveRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		request, ok := readSaveRequest(w, r)
		if !ok {
			writePipelinesError(w, &catalog.Error{Kind: catalog.KindInvalid})
			return
		}
		if report := g.unparseableSource(r, request.Location); report != nil {
			g.logger.Debug("a pipeline save was blocked by a source that does not parse", "kind", string(conflicts.KindConflict))
			writeConflictBlocked(w, report)
			return
		}
		sum, err := g.pipelines.Save(request)
		if err != nil {
			g.logger.Debug("a pipeline was not saved", "kind", string(catalog.KindOf(err)))
			writePipelinesError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, PipelineSaved{
			Root: request.Root, Directory: directoryOf(request.Directory), Sha256: sum,
		})
	}
}

// unparseableSource is the save gate (#44): the conflicts report when a
// tracked source of the pipeline was read by its parser and refused, else
// nil. While a file does not parse the graph is its last good state, so a
// save of the graph is refused with the report, as an apply is; the source
// write stays open, because it is how the file is repaired. A standing
// conflict, a missing file, a warning or a parser that could not run blocks
// nothing here. The check runs Precheck, so it takes no update. Precheck
// visits every tracked file and answers its report beside the first file it
// could not read, so the save is refused when any file it read does not parse,
// error or not. A Precheck error with no report (the pipeline did not open, or
// its language has no parser) lets the save go on to Save, which gives its own
// answer for the location; a nil service gates nothing.
func (g *guard) unparseableSource(r *http.Request, location catalog.Location) *conflicts.Report {
	if g.conflicts == nil {
		return nil
	}
	report, err := g.conflicts.Precheck(r.Context(), location, g.stagedPaths(location))
	if err != nil {
		g.logger.Debug("a save's conflict pre-check did not run", "kind", string(conflicts.KindOf(err)))
	}
	if report == nil {
		return nil
	}
	for _, file := range report.Files {
		if file.Unparseable {
			return report
		}
	}
	return nil
}

// readOpenQuery reads the open route's query: root once, directory at most
// once, and nothing else but the token the guard reads. A directory that is
// present is a single name; catalog.Open refuses one that is not.
func readOpenQuery(r *http.Request) (catalog.Location, bool) {
	query := r.URL.Query()
	for name := range query {
		if name != rootParameter && name != directoryParameter && name != tokenParameter {
			return catalog.Location{}, false
		}
	}
	roots, directories := query[rootParameter], query[directoryParameter]
	if len(roots) != 1 || roots[0] == "" || len(directories) > 1 {
		return catalog.Location{}, false
	}
	location := catalog.Location{Root: roots[0]}
	if len(directories) == 1 {
		if directories[0] == "" {
			return catalog.Location{}, false
		}
		location.Directory = directories[0]
	}
	return location, true
}

// createFields are the create request's fields, each a string, each required
// exactly once and spelled exactly so.
var createFields = []string{"root", "name", "language", "sourceTopic", "destinationTopic", "networkMode"}

// createTextFields are the fields whose value is free text the user wrote and
// the create writes into the new pipeline.yaml, so they are the ones
// holdsControlCharacter is asked about (#106). The other three are not free
// text: root has to be a listed root, which projectfs resolves and which
// refuses a NUL in a path, and language and networkMode have to be values the
// pipeline schema's enumerations name.
var createTextFields = []string{"name", "sourceTopic", "destinationTopic"}

// readCreateRequest reads a CreatePipelineRequest body, or false for anything
// that is not exactly one: a Content-Type other than application/json, a body
// over the cap or not UTF-8, a lone surrogate escape anywhere in it, anything
// but one JSON object, a key that is not one of createFields exactly (a key
// that matches one only ignoring case is refused), a key given twice, a field
// missing or not a string, and a name, sourceTopic or destinationTopic
// holding a C0 control character. The object itself is read by
// readObjectFields, for the reason it gives; the surrogate scan stays here,
// on the body bytes, before it runs.
//
// Why the two Unicode rules are here and not in schema/pipeline.schema.json,
// which is where a rule about a name belongs (#106 offered the choice, and
// @CLAUDE.md says the schema is the source of truth): because half of the
// rule cannot be expressed there. By the time anything could validate the
// decoded request, "\ud800" is already U+FFFD -- encoding/json substitutes the
// replacement character for a lone surrogate escape without saying so -- and
// U+FFFD is text a name may legitimately hold, so a schema pattern would
// either miss the escape or refuse the character. Only the bytes the client
// sent can tell those apart, and this is the one place that has them. The
// other half, a NUL or another C0 control character, could have been a
// pattern on the schema's name; it is written beside this one instead so that
// the rule for a create's text is in one place and one place only.
func readCreateRequest(w http.ResponseWriter, r *http.Request) (catalog.CreateRequest, bool) {
	body, ok := readJSONBody(w, r, maxCreateRequestBytes)
	if !ok || holdsLoneSurrogateEscape(body) {
		return catalog.CreateRequest{}, false
	}
	known := map[string]bool{}
	for _, field := range createFields {
		known[field] = true
	}
	fields, ok := readObjectFields(body, known)
	if !ok {
		return catalog.CreateRequest{}, false
	}
	values := map[string]string{}
	for name, raw := range fieldsByName(fields) {
		text, isString := stringValue(raw)
		if !isString {
			return catalog.CreateRequest{}, false
		}
		values[name] = text
	}
	if len(values) != len(createFields) || values["root"] == "" {
		return catalog.CreateRequest{}, false
	}
	for _, field := range createTextFields {
		if holdsControlCharacter(values[field]) {
			return catalog.CreateRequest{}, false
		}
	}
	return catalog.CreateRequest{
		Root: values["root"], Name: values["name"], Language: values["language"],
		SourceTopic: values["sourceTopic"], DestinationTopic: values["destinationTopic"], NetworkMode: values["networkMode"],
	}, true
}

// holdsControlCharacter reports whether text holds a C0 control character:
// U+0000, the NUL that no name, topic or file on disk can carry, and the
// thirty-one others, none of which is text a user typed into a name. It is
// deliberately the C0 block and nothing more: U+007F and the C1 block are not
// refused, because #106 is about what a create writes into pipeline.yaml
// unprintably, not about which Unicode text is tasteful.
func holdsControlCharacter(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return r < 0x20 })
}

// holdsLoneSurrogateEscape reports whether a JSON body holds a \uD800-\uDFFF
// escape that is not one half of a surrogate pair, high or low, anywhere in
// it (#106).
//
// Anywhere, rather than in the three fields the rule is about, because for
// this body they are the same thing: a create is one flat object of strings,
// an escape outside a string is not JSON and is refused for that, and an
// escape inside a key leaves a key that is not one of createFields. Checking
// the bytes is also the only way to see one at all, since the decoder has
// replaced it by the time a value is read.
//
// A pair is not refused: "\ud83d\ude00" is how JSON spells an emoji
// outside the basic plane, and a name may hold one. The scan walks escape
// sequences rather than searching for "\u", so a backslash that is itself
// escaped -- "\\ud800", which is a backslash followed by the five
// characters "ud800" -- is not read as an escape.
func holdsLoneSurrogateEscape(body []byte) bool {
	for index := 0; index < len(body); {
		if body[index] != '\\' {
			index++
			continue
		}
		value, width, ok := unicodeEscapeAt(body, index)
		if !ok {
			// Any other escape, "\\" included, which is what keeps the
			// backslashes counted: both of its bytes are stepped over here.
			index += 2
			continue
		}
		switch {
		case value >= 0xD800 && value <= 0xDBFF:
			// A high surrogate, which has to be followed at once by a low one.
			next, nextWidth, nextOK := unicodeEscapeAt(body, index+width)
			if !nextOK || next < 0xDC00 || next > 0xDFFF {
				return true
			}
			index += width + nextWidth
		case value >= 0xDC00 && value <= 0xDFFF:
			// A low surrogate on its own: a pair's low half was stepped over
			// above, so reaching one here means there was no high half.
			return true
		default:
			index += width
		}
	}
	return false
}

// unicodeEscapeAt reads a \uXXXX escape at index and returns its value and
// the number of bytes it takes. It reports false for anything else, a \u that
// is not followed by four hexadecimal digits included.
func unicodeEscapeAt(body []byte, index int) (value int, width int, ok bool) {
	const escape = len(`\uXXXX`)
	if index+escape > len(body) || body[index] != '\\' || body[index+1] != 'u' {
		return 0, 0, false
	}
	for _, digit := range body[index+2 : index+escape] {
		nibble := 0
		switch {
		case digit >= '0' && digit <= '9':
			nibble = int(digit - '0')
		case digit >= 'a' && digit <= 'f':
			nibble = int(digit-'a') + 10
		case digit >= 'A' && digit <= 'F':
			nibble = int(digit-'A') + 10
		default:
			return 0, 0, false
		}
		value = value<<4 | nibble
	}
	return value, escape, true
}

// saveFields are the save request's fields, each given at most once and
// spelled exactly so. root, pipeline and expectedSha256 are required;
// directory is left out for a root that is itself the pipeline.
var saveFields = []string{"root", "directory", "pipeline", "expectedSha256"}

// readSaveRequest reads a SavePipelineRequest body (#78), or false for
// anything that is not exactly one: a Content-Type other than
// application/json, a body over maxSaveRequestBytes or not UTF-8, anything
// but one JSON object, a key that is not one of saveFields exactly (a key
// that matches one only ignoring case is refused), a key given twice, root,
// pipeline or expectedSha256 missing, a field of the wrong type, an empty
// root or directory, an expectedSha256 that is not a lowercase hex SHA-256,
// or a pipeline that is not one JSON object or holds a key twice anywhere
// inside it. The top level is read by readObjectFields; the pipeline is taken
// as the exact bytes it was sent as and handed to the catalog, which validates
// it against the pipeline schema.
func readSaveRequest(w http.ResponseWriter, r *http.Request) (catalog.SaveRequest, bool) {
	body, ok := readJSONBody(w, r, maxSaveRequestBytes)
	if !ok {
		return catalog.SaveRequest{}, false
	}
	known := map[string]bool{}
	for _, field := range saveFields {
		known[field] = true
	}
	fields, ok := readObjectFields(body, known)
	if !ok {
		return catalog.SaveRequest{}, false
	}
	values := map[string]string{}
	var document json.RawMessage
	for _, field := range fields {
		if field.name == "pipeline" {
			if !isJSONObject(field.raw) {
				return catalog.SaveRequest{}, false
			}
			document = field.raw
			continue
		}
		text, isString := stringValue(field.raw)
		if !isString {
			return catalog.SaveRequest{}, false
		}
		values[field.name] = text
	}
	root, hasRoot := values["root"]
	directory, hasDirectory := values["directory"]
	sum, hasSum := values["expectedSha256"]
	switch {
	case !hasRoot || root == "" || (hasDirectory && directory == "") || document == nil:
		return catalog.SaveRequest{}, false
	case !hasSum || !sha256Pattern.MatchString(sum):
		return catalog.SaveRequest{}, false
	}
	return catalog.SaveRequest{
		Location:       catalog.Location{Root: root, Directory: directory},
		Pipeline:       document,
		ExpectedSHA256: sum,
	}, true
}

// isJSONObject reports whether document is one JSON object with no key given
// twice, at any depth. encoding/json keeps the last of two keys, so a
// document with one would mean something different to a reader that keeps the
// first; the agent refuses it rather than choose for the sender, as the other
// bodies' token-by-token readers do for their own keys.
func isJSONObject(document []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(document))
	opening, err := decoder.Token()
	if err != nil || opening != json.Delim('{') {
		return false
	}
	// One set of keys per object still open, innermost last.
	levels := []map[string]bool{{}}
	for len(levels) > 0 {
		if !decoder.More() {
			if _, err := decoder.Token(); err != nil {
				return false
			}
			levels = levels[:len(levels)-1]
			continue
		}
		keys := levels[len(levels)-1]
		if keys != nil {
			key, err := decoder.Token()
			name, isString := key.(string)
			if err != nil || !isString || keys[name] {
				return false
			}
			keys[name] = true
		}
		value, err := decoder.Token()
		if err != nil {
			return false
		}
		switch value {
		case json.Delim('{'):
			levels = append(levels, map[string]bool{})
		case json.Delim('['):
			levels = append(levels, nil)
		}
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return false
	}
	return true
}

// writePipelinesError answers a failed pipeline request from the *catalog.Error
// err is: its kind's status and sentence, and the details the schema lets a
// PipelinesError carry.
func writePipelinesError(w http.ResponseWriter, err error) {
	var fault *catalog.Error
	if !errors.As(err, &fault) {
		fault = &catalog.Error{Kind: catalog.KindIO}
	}
	kind := PipelinesErrorKind(fault.Kind)
	failure, known := pipelinesFailures[kind]
	if !known {
		kind = PipelinesErrorKindIo
		failure = pipelinesFailures[kind]
	}
	answer := PipelinesError{Error: kind, Message: failure.message}
	switch kind {
	case PipelinesErrorKindRootUnavailable:
		reason := rootReasonOf(string(fault.Reason))
		answer.Reason = &reason
	case PipelinesErrorKindUnreadable:
		unreadable := unreadableOf(fault.Unreadable)
		answer.Unreadable = &unreadable
	case PipelinesErrorKindInvalid:
		if len(fault.Problems) > 0 {
			answer.Problems = pipelineProblemsOf(fault.Problems)
		}
	case PipelinesErrorKindChanged:
		// A save that found pipeline.yaml with another hash says which, so
		// the page can tell a changed file from a replaced directory; never
		// the file's bytes.
		if sha256Pattern.MatchString(fault.SHA256) {
			sum := fault.SHA256
			answer.Sha256 = &sum
		}
	}
	if fault.DirectoryLeftBehind != nil {
		left := *fault.DirectoryLeftBehind
		answer.DirectoryLeftBehind = &left
	}
	writeJSONStatus(w, failure.status, answer)
}

// pipelineListOf turns the catalog's list into the generated answer.
func pipelineListOf(list catalog.List) PipelineList {
	out := PipelineList{Roots: make([]PipelineRoot, 0, len(list.Roots))}
	for _, root := range list.Roots {
		converted := PipelineRoot{
			Path: root.Path, Available: root.Available, Truncated: root.Truncated,
			SkippedLinks: root.SkippedLinks, Pipelines: make([]PipelineEntry, 0, len(root.Pipelines)),
		}
		if !root.Available {
			reason := rootReasonOf(string(root.Reason))
			converted.Reason = &reason
		}
		for _, entry := range root.Pipelines {
			converted.Pipelines = append(converted.Pipelines, pipelineEntryOf(entry))
		}
		out.Roots = append(out.Roots, converted)
	}
	return out
}

func pipelineEntryOf(entry catalog.Entry) PipelineEntry {
	out := PipelineEntry{Root: entry.Root, Directory: directoryOf(entry.Directory), Readable: entry.Readable()}
	if !entry.Modified.IsZero() {
		modified := entry.Modified.UTC().Format(time.RFC3339Nano)
		out.Modified = &modified
	}
	if entry.Unreadable != nil {
		unreadable := unreadableOf(entry.Unreadable)
		out.Unreadable = &unreadable
	} else {
		id, language := entry.ID, entry.Language
		out.ID, out.Language = &id, &language
		if entry.Name != "" {
			name := entry.Name
			out.Name = &name
		}
	}
	for _, other := range entry.Duplicates {
		out.DuplicateID = append(out.DuplicateID, PipelineLocation{Root: other.Root, Directory: directoryOf(other.Directory)})
	}
	return out
}

// directoryOf is a location's directory as the schema has it: absent for a
// root that is itself the pipeline.
func directoryOf(directory string) *string {
	if directory == "" {
		return nil
	}
	return &directory
}

func unreadableOf(unreadable *catalog.Unreadable) UnreadablePipeline {
	if unreadable == nil {
		return UnreadablePipeline{Kind: UnreadableKindUnreadable, Problems: []PipelineProblem{}}
	}
	return UnreadablePipeline{Kind: UnreadableKind(unreadable.Kind), Problems: pipelineProblemsOf(unreadable.Problems)}
}

func pipelineProblemsOf(problems []catalog.Problem) []PipelineProblem {
	out := make([]PipelineProblem, 0, len(problems))
	for _, problem := range problems {
		converted := PipelineProblem{Pointer: problem.Pointer, Message: problem.Message}
		if converted.Message == "" {
			converted.Message = "this value is not valid"
		}
		if problem.Line > 0 {
			line := problem.Line
			converted.Line = &line
		}
		if problem.Column > 0 {
			column := problem.Column
			converted.Column = &column
		}
		out = append(out, converted)
	}
	return out
}

// rootReasonOf maps a root's reason onto the schema's, io for anything the
// schema does not name.
func rootReasonOf(kind string) PipelineRootReason {
	for _, known := range enumValues_PipelineRootReason {
		if kind == known {
			return PipelineRootReason(kind)
		}
	}
	return PipelineRootReasonIo
}

// documentOf is the generated answer for an opened or created pipeline. The
// JSON is decoded into the plain object the schema gives the pipeline, which
// is all this package knows of it.
func documentOf(document *catalog.Document) (PipelineDocument, bool) {
	var object map[string]interface{}
	if err := json.Unmarshal(document.JSON, &object); err != nil || object == nil {
		return PipelineDocument{}, false
	}
	return PipelineDocument{
		Root: document.Root, Directory: directoryOf(document.Directory),
		Pipeline: PipelineDocumentPipeline(object), Sha256: document.SHA256,
		EnvTracking: envTrackingOf(string(document.EnvTracking.State), string(document.EnvTracking.Reason)),
	}, true
}

// envTrackingOf is the catalog's answer for whether git tracks the
// pipeline's .env (#73) in the schema's shape: a reason exactly when the
// state is cannotTell. A state or reason the schema does not list, which the
// catalog never answers, is cannotTell with gitUnreadable rather than a
// value the page cannot parse.
func envTrackingOf(state, reason string) EnvTracking {
	switch EnvTrackingState(state) {
	case EnvTrackingStateTracked, EnvTrackingStateNotTracked, EnvTrackingStateNoRepository:
		return EnvTracking{State: EnvTrackingState(state)}
	}
	known := EnvTrackingReasonGitUnreadable
	for _, value := range enumValues_EnvTrackingReason {
		if value == reason {
			known = EnvTrackingReason(reason)
		}
	}
	return EnvTracking{State: EnvTrackingStateCannotTell, Reason: &known}
}
