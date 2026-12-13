package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// The project root endpoints (#63): list the authorized roots, authorize a
// directory the user picked while browsing, and revoke one. They are
// registered by newHandler beside the directory browsing endpoint, inside the
// same wrap, for the same reason that endpoint is (see directoriesPattern):
// they need state the guard carries and answer structured errors. Every shape
// they take and answer is generated from schema/roots.schema.json.
//
// POST and DELETE change state, so #58's relaxation does not reach them: it is
// GET and HEAD only, and a browser sends Origin on any other method, so these
// two need an allowed Origin like a WebSocket handshake does.
const (
	rootsListPattern      = "GET /api/roots"
	rootsAuthorizePattern = "POST /api/roots"
	rootsRevokePattern    = "DELETE /api/roots"
)

// maxRootRequestBytes caps a POST or DELETE body. A request carries one path,
// and 4096 bytes is the longest path Linux accepts, so a real request never
// comes near it.
const maxRootRequestBytes = 4096

// rootsFailure is the whole of a failed root request's answer: a status, a
// kind and a fixed sentence.
type rootsFailure struct {
	status  int
	message string
}

// rootsFailures is what each kind answers. As with directoryFailures, nothing
// from the underlying error is passed on: projectfs's errors can carry the
// path resolution reached outside the home directory, so the kind is all that
// is taken from one, and two refusals of a kind are byte-identical. The one
// addition is the stored root an overlaps refusal names, which is the user's
// own and listed by GET /api/roots anyway.
var rootsFailures = map[RootsErrorKind]rootsFailure{
	RootsErrorKindInvalid: {http.StatusBadRequest,
		"send one JSON object with one absolute path in it, as application/json and at most 4096 bytes"},
	RootsErrorKindForbidden: {http.StatusForbidden,
		"only a directory inside the home directory can be a project directory"},
	RootsErrorKindTooBroad: {http.StatusForbidden,
		"the home directory, the directories above it and the filesystem root are too broad to be a project directory"},
	RootsErrorKindNotFound: {http.StatusNotFound,
		"this directory does not exist"},
	RootsErrorKindNotDirectory: {http.StatusConflict,
		"a project directory must be a directory"},
	RootsErrorKindUnreadable: {http.StatusForbidden,
		"the agent is not permitted to read and search this directory"},
	RootsErrorKindOverlaps: {http.StatusConflict,
		"this directory is inside, or contains, a project directory that is already authorized"},
	RootsErrorKindIo: {http.StatusInternalServerError,
		"the project directories could not be changed"},
}

// revokeNotFound is DELETE's notFound: the path is not a stored root, which is
// the answer whether or not a directory is there.
var revokeNotFound = rootsFailure{http.StatusNotFound, "this path is not an authorized project directory"}

// rootsErrorKindOf maps a projectfs failure onto the kind the API reports.
// Anything that is not one of projectfs's own refusals is io.
func rootsErrorKindOf(err error) RootsErrorKind {
	switch projectfs.KindOf(err) {
	case projectfs.KindInvalid:
		return RootsErrorKindInvalid
	case projectfs.KindForbidden:
		return RootsErrorKindForbidden
	case projectfs.KindTooBroad:
		return RootsErrorKindTooBroad
	case projectfs.KindNotFound:
		return RootsErrorKindNotFound
	case projectfs.KindNotDirectory:
		return RootsErrorKindNotDirectory
	case projectfs.KindUnreadable:
		return RootsErrorKindUnreadable
	case projectfs.KindOverlaps:
		return RootsErrorKindOverlaps
	default:
		return RootsErrorKindIo
	}
}

// rootsListRoute answers GET /api/roots.
func (g *guard) rootsListRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if g.roots == nil {
			reject(w)
			return
		}
		writeJSONStatus(w, http.StatusOK, rootListOf(g.roots.List()))
	}
}

// rootsAuthorizeRoute answers POST /api/roots.
func (g *guard) rootsAuthorizeRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.roots == nil {
			reject(w)
			return
		}
		path, ok := readRootRequest(w, r)
		if !ok {
			writeRootsError(w, RootsErrorKindInvalid, "")
			return
		}
		authorized, err := g.roots.Authorize(path)
		if err != nil {
			kind := rootsErrorKindOf(err)
			g.logger.Debug("a project directory was not authorized", "kind", string(kind))
			writeRootsError(w, kind, projectfs.OverlappedRoot(err))
			return
		}
		writeJSONStatus(w, http.StatusOK, AuthorizedRoot{Path: authorized})
	}
}

// rootsRevokeRoute answers DELETE /api/roots.
func (g *guard) rootsRevokeRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.roots == nil {
			reject(w)
			return
		}
		path, ok := readRootRequest(w, r)
		if !ok {
			writeRootsError(w, RootsErrorKindInvalid, "")
			return
		}
		remaining, err := g.roots.Revoke(path)
		if err != nil {
			kind := rootsErrorKindOf(err)
			g.logger.Debug("a project directory was not revoked", "kind", string(kind))
			if kind == RootsErrorKindNotFound {
				writeJSONStatus(w, revokeNotFound.status, RootsError{Error: kind, Message: revokeNotFound.message})
				return
			}
			writeRootsError(w, kind, "")
			return
		}
		writeJSONStatus(w, http.StatusOK, rootListOf(remaining))
	}
}

// writeRootsError answers a failed root request. root is sent only with an
// overlaps refusal.
func writeRootsError(w http.ResponseWriter, kind RootsErrorKind, root string) {
	failure, known := rootsFailures[kind]
	if !known {
		kind = RootsErrorKindIo
		failure = rootsFailures[kind]
	}
	answer := RootsError{Error: kind, Message: failure.message}
	if kind == RootsErrorKindOverlaps && root != "" {
		answer.Root = &root
	}
	writeJSONStatus(w, failure.status, answer)
}

// rootListOf turns the stored roots into the generated answer.
func rootListOf(roots []projectfs.RootStatus) RootList {
	out := RootList{Roots: make([]ProjectRoot, 0, len(roots))}
	for _, root := range roots {
		converted := ProjectRoot{Path: root.Path, Available: root.Available}
		if !root.Available {
			reason := RootUnavailableReason(root.Reason)
			converted.Reason = &reason
		}
		out.Roots = append(out.Roots, converted)
	}
	return out
}

// readRootRequest reads a RootRequest body and returns its path, or false for
// anything that is not exactly one: the shared prologue and object rules
// (readJSONBody, readObjectFields), path missing, empty or not a string.
// Whether the path is absolute is projectfs's to say, and it says invalid too.
func readRootRequest(w http.ResponseWriter, r *http.Request) (string, bool) {
	body, ok := readJSONBody(w, r, maxRootRequestBytes)
	if !ok {
		return "", false
	}
	fields, ok := readObjectFields(body, map[string]bool{"path": true})
	if !ok {
		return "", false
	}
	raw, seen := fieldsByName(fields)["path"]
	if !seen {
		return "", false
	}
	path, isString := stringValue(raw)
	if !isString || path == "" {
		return "", false
	}
	return path, true
}

// readRequestBody reads a request body of at most limit bytes, and is how
// every body-taking route reads one. It answers false for a body over the
// limit, a body that could not be read, and a body that is not UTF-8, and it
// answers no bytes of it: the caller refuses the request without looking at
// what it holds.
//
// The body goes through http.MaxBytesReader rather than io.LimitReader, and
// that is the whole of #104. With a limit reader the handler stops reading at
// the cap and answers, and net/http then discards up to 256 KiB
// (maxPostHandlerReadBytes) of the body the handler left unread before it
// writes that answer out. For a cap under 256 KiB -- 4096 for a root, 8192
// for a create or a working-copy request -- that means a client sending a
// chunked body that never ends got no answer until about 256 KiB more had
// arrived, and #46 requires the answer, or the connection closing, before the
// client has sent twice the cap.
//
// http.MaxBytesReader tells the server the limit was hit (it calls
// requestTooLarge on the ResponseWriter), so the unread rest is never
// discarded, the connection is marked to close and the answer goes out at
// once. It needs the ResponseWriter to do that, which is why every read
// function below takes one.
//
// The limit is the cap itself: a body of exactly the cap reads cleanly and
// one byte more is refused, which is the same boundary io.LimitReader drew,
// and every body over it now also marks the connection to close. What the
// route answers is unchanged -- its own invalid, with its own fixed sentence
// -- because the error says only that the body is too long, which is what the
// length said before.
func readRequestBody(w http.ResponseWriter, r *http.Request, limit int) ([]byte, bool) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(limit)))
	if err != nil || len(body) > limit || !utf8.Valid(body) {
		return nil, false
	}
	return body, true
}

// isJSONContentType accepts exactly one Content-Type, application/json, with
// no parameter but a UTF-8 charset.
func isJSONContentType(values []string) bool {
	if len(values) != 1 {
		return false
	}
	media, parameters, err := mime.ParseMediaType(values[0])
	if err != nil || media != "application/json" {
		return false
	}
	for name, value := range parameters {
		if name != "charset" || !strings.EqualFold(value, "utf-8") {
			return false
		}
	}
	return true
}

// readJSONBody is the prologue every body-taking route shares: an
// application/json Content-Type (with at most a UTF-8 charset) and the capped
// UTF-8 read of readRequestBody, whose #104 behaviour it inherits. False
// refuses the request without a byte of the body being reasoned about; the
// route answers its own invalid.
func readJSONBody(w http.ResponseWriter, r *http.Request, limit int) ([]byte, bool) {
	if !isJSONContentType(r.Header.Values("Content-Type")) {
		return nil, false
	}
	return readRequestBody(w, r, limit)
}

// objectField is one field of a request object as it was sent: its name and
// the exact bytes of its value. Values stay on the wire until the route that
// owns the field reads them (stringValue, readFlatValue), so a credential's
// bytes are never turned into a string anywhere but the moment
// connections.Credential wraps them.
type objectField struct {
	name string
	raw  json.RawMessage
}

// readObjectFields reads body as exactly one JSON object and returns its
// fields in the order they were sent, or false for anything that is not one:
// a body that is not one object, a key that is not in allowed exactly (a key
// that matches one only ignoring case is refused), a key given twice, or
// anything after the closing brace.
//
// The object is read token by token rather than unmarshalled, because
// encoding/json keeps the last of two duplicate keys and matches a key
// case-insensitively, and neither is a request to work out the intent of.
// Each value is taken as the raw JSON it was sent as (decoder.Decode into a
// json.RawMessage) rather than decoded here, because what a value may be is
// each route's to say: a string on most routes, a flat value or a credential
// on connections, the pipeline document itself on save.
func readObjectFields(body []byte, allowed map[string]bool) ([]objectField, bool) {
	decoder := json.NewDecoder(bytes.NewReader(body))
	if opening, err := decoder.Token(); err != nil || opening != json.Delim('{') {
		return nil, false
	}
	fields := []objectField{}
	seen := map[string]bool{}
	for decoder.More() {
		token, err := decoder.Token()
		name, isString := token.(string)
		if err != nil || !isString || !allowed[name] || seen[name] {
			return nil, false
		}
		seen[name] = true
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return nil, false
		}
		fields = append(fields, objectField{name: name, raw: raw})
	}
	if closing, err := decoder.Token(); err != nil || closing != json.Delim('}') {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return fields, true
}

// fieldsByName indexes fields by name, for a route that reads its fields by
// name rather than in the order they were sent. readObjectFields has already
// refused a name twice, so no field is lost.
func fieldsByName(fields []objectField) map[string]json.RawMessage {
	byName := make(map[string]json.RawMessage, len(fields))
	for _, field := range fields {
		byName[field.name] = field.raw
	}
	return byName
}

// stringValue is a field's value as a string: its one token, read exactly as
// the token-by-token readers read it, or false for any other JSON value.
func stringValue(raw json.RawMessage) (string, bool) {
	value, err := json.NewDecoder(bytes.NewReader(raw)).Token()
	text, isString := value.(string)
	if err != nil || !isString {
		return "", false
	}
	return text, true
}
