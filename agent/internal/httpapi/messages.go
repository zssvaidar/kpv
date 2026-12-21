package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
)

// The saved message set endpoints (#28): list a pipeline's saved sets, read
// one, save one (replace or create) and delete one, by the pipeline's root
// and directory as the open route takes them and the set's name. They are
// registered by newHandler beside the source endpoints, inside the same
// wrap, for the reason directoriesPattern gives, and go through the same
// *catalog.Catalog, which reads and writes kpv-messages.json as bytes; what
// the bytes mean is messages_set.go's. Every shape they take and answer is
// generated from schema/messages.schema.json.
//
// PUT and DELETE change state, so #58's relaxation does not reach them, as
// for sourceWritePattern.
const (
	messagesListPattern      = "GET /api/pipelines/messages"
	messagesSetReadPattern   = "GET /api/pipelines/messages/set"
	messagesSetWritePattern  = "PUT /api/pipelines/messages/set"
	messagesSetDeletePattern = "DELETE /api/pipelines/messages/set"
)

// maxMessagesRequestBytes caps a save or delete body: a whole-file set of
// catalog.MaxFileSize bytes, which JSON escaping can make at most six times
// longer (\u00XX), and 16384 bytes for the root, directory, name, hash and
// the keys. A set that fits the body and would make the file over
// catalog.MaxFileSize is tooLarge.
const maxMessagesRequestBytes = 6*catalog.MaxFileSize + 16384

// messagesFailure is the status and fixed sentence a kind answers.
type messagesFailure struct {
	status  int
	message string
}

// messagesFailures is what each kind answers. Nothing from an underlying
// error is passed on, no path, and never a name, key, value or header. An
// invalid answer for a rule a set breaks carries that rule's sentence
// instead (messagesInvalidSentence).
var messagesFailures = map[MessagesErrorKind]messagesFailure{
	MessagesErrorKindInvalid: {http.StatusBadRequest, messagesRequestSentence},
	MessagesErrorKindNotAuthorized: {http.StatusForbidden,
		"the root is not an authorized project directory"},
	MessagesErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable"},
	MessagesErrorKindNotFound: {http.StatusNotFound,
		"there is no such pipeline, no messages file in it, or no saved set of that name"},
	MessagesErrorKindUnreadable: {http.StatusUnprocessableEntity,
		"the saved messages file cannot be read as message sets, so it is left as it is and nothing is written to it"},
	MessagesErrorKindChanged: {http.StatusConflict,
		"the saved messages file changed since it was read, so nothing was written"},
	MessagesErrorKindExists: {http.StatusConflict,
		"a saved messages file already exists, so nothing was written"},
	MessagesErrorKindTooLarge: {http.StatusRequestEntityTooLarge,
		"the saved messages file is over 1 MiB, or would be after this write, so nothing was written"},
	MessagesErrorKindIo: {http.StatusInternalServerError,
		"the saved messages file could not be read or written"},
}

// messagesKindOf maps a catalog kind onto the messages schema's: the kinds
// both name are themselves, a file that is not text, a link or not a
// regular file is unreadable (the schema's "never followed"), and anything
// else, which a messages read or write does not answer, is io.
func messagesKindOf(kind catalog.ErrorKind) MessagesErrorKind {
	switch kind {
	case catalog.KindInvalid:
		return MessagesErrorKindInvalid
	case catalog.KindNotAuthorized:
		return MessagesErrorKindNotAuthorized
	case catalog.KindRootUnavailable:
		return MessagesErrorKindRootUnavailable
	case catalog.KindNotFound:
		return MessagesErrorKindNotFound
	case catalog.KindChanged:
		return MessagesErrorKindChanged
	case catalog.KindExists:
		return MessagesErrorKindExists
	case catalog.KindTooLarge:
		return MessagesErrorKindTooLarge
	case catalog.KindIO:
		return MessagesErrorKindIo
	case catalog.KindUnreadable, catalog.KindNotText, catalog.KindLink, catalog.KindNotRegularFile:
		return MessagesErrorKindUnreadable
	}
	return MessagesErrorKindIo
}

// messagesListRoute answers GET /api/pipelines/messages?root=...&directory=...
func (g *guard) messagesListRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		const refused = "a message set was not read"
		location, _, ok := readMessagesQuery(r, false)
		if !ok {
			g.refuseMessages(w, refused, invalidMessages(ruleRequest))
			return
		}
		read, file, err := g.readMessagesFile(location)
		if err != nil {
			g.refuseMessages(w, refused, err)
			return
		}
		if !read.Present {
			writeJSONStatus(w, http.StatusOK, MessagesList{Present: false, Sets: []MessagesSetSummary{}})
			return
		}
		sum := MessagesSha256(read.SHA256)
		writeJSONStatus(w, http.StatusOK, MessagesList{Present: true, Sha256: &sum, Sets: summariesOf(file)})
	}
}

// messagesSetReadRoute answers
// GET /api/pipelines/messages/set?root=...&directory=...&name=...
func (g *guard) messagesSetReadRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		const refused = "a message set was not read"
		location, name, ok := readMessagesQuery(r, true)
		if !ok {
			g.refuseMessages(w, refused, invalidMessages(ruleRequest))
			return
		}
		read, file, err := g.readMessagesFile(location)
		if err == nil && !read.Present {
			err = &catalog.Error{Kind: catalog.KindNotFound}
		}
		if err != nil {
			g.refuseMessages(w, refused, err)
			return
		}
		for _, set := range file.Sets {
			if string(set.Name) == name {
				writeJSONStatus(w, http.StatusOK, MessagesSet{Name: set.Name, Messages: set.Messages, Sha256: MessagesSha256(read.SHA256)})
				return
			}
		}
		g.refuseMessages(w, refused, &catalog.Error{Kind: catalog.KindNotFound})
	}
}

// messagesSetWriteRoute answers PUT /api/pipelines/messages/set.
func (g *guard) messagesSetWriteRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		const refused = "a message set was not written"
		put, ok := readMessagesWriteRequest(w, r)
		if !ok {
			g.refuseMessages(w, refused, invalidMessages(ruleRequest))
			return
		}
		messages, err := decodeStoredMessages(put.messages)
		if err != nil {
			g.refuseMessages(w, refused, err)
			return
		}
		sum, err := g.rewriteMessages(put.location, put.expectedSha256, put.expectedAbsent, func(file MessagesFile) (MessagesFile, error) {
			return putMessageSet(file, StoredMessageSet{Name: put.name, Messages: messages})
		})
		if err != nil {
			g.refuseMessages(w, refused, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, MessagesWritten{Sha256: MessagesSha256(sum)})
	}
}

// messagesSetDeleteRoute answers DELETE /api/pipelines/messages/set.
func (g *guard) messagesSetDeleteRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		const refused = "a message set was not deleted"
		request, ok := readMessagesDeleteRequest(w, r)
		if !ok {
			g.refuseMessages(w, refused, invalidMessages(ruleRequest))
			return
		}
		sum, err := g.rewriteMessages(request.location, request.expectedSha256, false, func(file MessagesFile) (MessagesFile, error) {
			left, found := deleteMessageSet(file, request.name)
			if !found {
				return MessagesFile{}, &catalog.Error{Kind: catalog.KindNotFound}
			}
			return left, nil
		})
		if err != nil {
			g.refuseMessages(w, refused, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, MessagesWritten{Sha256: MessagesSha256(sum)})
	}
}

// readMessagesFile reads the pipeline's messages file and, when there is
// one, parses it; a file parseMessagesFile refuses is unreadable.
func (g *guard) readMessagesFile(location catalog.Location) (*catalog.MessagesFile, MessagesFile, error) {
	read, err := g.pipelines.ReadMessages(location)
	if err != nil {
		return nil, MessagesFile{}, err
	}
	if !read.Present {
		return read, MessagesFile{Version: 1, Sets: []StoredMessageSet{}}, nil
	}
	file, err := parseMessagesFile(read.Data)
	if err != nil {
		return nil, MessagesFile{}, err
	}
	return read, file, nil
}

// rewriteMessages is a save or a delete: read the file, hold the guard the
// request sent against what was read (a file there for expectedAbsent is
// exists, none for expectedSha256 notFound, another hash changed with the
// current one), parse it (a file that does not parse is unreadable and is
// never overwritten, whatever the guard), apply change, render, refuse a
// rendering over the file cap (tooLarge), and write the bytes derived from
// exactly that read with the same guard. WriteMessages checks the guard
// again under the catalog's write lock, so a write that landed in between
// is changed and nothing is overwritten. It answers the new file's hash.
func (g *guard) rewriteMessages(location catalog.Location, expectedSHA256 string, expectedAbsent bool,
	change func(MessagesFile) (MessagesFile, error)) (string, error) {
	read, err := g.pipelines.ReadMessages(location)
	if err != nil {
		return "", err
	}
	switch {
	case expectedAbsent && read.Present:
		return "", &catalog.Error{Kind: catalog.KindExists}
	case !expectedAbsent && !read.Present:
		return "", &catalog.Error{Kind: catalog.KindNotFound}
	case !expectedAbsent && read.SHA256 != expectedSHA256:
		return "", &catalog.Error{Kind: catalog.KindChanged, SHA256: read.SHA256}
	}
	file := MessagesFile{Version: 1, Sets: []StoredMessageSet{}}
	if read.Present {
		if file, err = parseMessagesFile(read.Data); err != nil {
			return "", err
		}
	}
	changed, err := change(file)
	if err != nil {
		return "", err
	}
	data, err := renderMessagesFile(changed)
	if err != nil {
		return "", err
	}
	if len(data) > catalog.MaxFileSize {
		return "", &catalog.Error{Kind: catalog.KindTooLarge}
	}
	return g.pipelines.WriteMessages(catalog.MessagesWrite{
		Location: location, Data: data, ExpectedSHA256: expectedSHA256, ExpectedAbsent: expectedAbsent,
	})
}

// readMessagesQuery reads a read route's query: root once and not empty,
// directory at most once and not empty, name exactly once and a
// messageName when withName (and absent otherwise), and nothing else but
// the token the guard reads.
func readMessagesQuery(r *http.Request, withName bool) (catalog.Location, string, bool) {
	query := r.URL.Query()
	for name := range query {
		known := name == rootParameter || name == directoryParameter || name == tokenParameter || (withName && name == nameParameter)
		if !known {
			return catalog.Location{}, "", false
		}
	}
	roots, directories, names := query[rootParameter], query[directoryParameter], query[nameParameter]
	if len(roots) != 1 || roots[0] == "" || len(directories) > 1 {
		return catalog.Location{}, "", false
	}
	location := catalog.Location{Root: roots[0]}
	if len(directories) == 1 {
		if directories[0] == "" {
			return catalog.Location{}, "", false
		}
		location.Directory = directories[0]
	}
	if !withName {
		return location, "", true
	}
	if len(names) != 1 || !validMessageName(names[0]) {
		return catalog.Location{}, "", false
	}
	return location, names[0], true
}

// messagesPut is a save as the request said it; its messages stay raw until
// decodeStoredMessages reads them, so a cap they break can be named.
type messagesPut struct {
	location       catalog.Location
	name           MessageName
	messages       json.RawMessage
	expectedSha256 string
	expectedAbsent bool
}

// messagesDelete is a delete as the request said it.
type messagesDelete struct {
	location       catalog.Location
	name           MessageName
	expectedSha256 string
}

// readMessagesWriteRequest reads a MessagesSetWriteRequest body, or false
// for anything that is not exactly one: a Content-Type other than
// application/json, a body over maxMessagesRequestBytes (not read further)
// or not UTF-8, a lone surrogate escape anywhere in it, anything but one
// JSON object, a key that is not one of the six exactly, a key given twice
// at any depth, root, name or messages missing, a field of the wrong type,
// an empty root or directory, a name that is not a messageName, an
// expectedSha256 that is not a lowercase hex SHA-256, an expectedAbsent that
// is not true, or neither or both of those two. The object is read by
// readObjectFields, for the reason it gives; the messages are left raw.
func readMessagesWriteRequest(w http.ResponseWriter, r *http.Request) (messagesPut, bool) {
	body, ok := readJSONBody(w, r, maxMessagesRequestBytes)
	if !ok || holdsLoneSurrogateEscape(body) {
		return messagesPut{}, false
	}
	sent, ok := readObjectFields(body, map[string]bool{
		"root": true, "directory": true, "name": true, "messages": true,
		"expectedSha256": true, "expectedAbsent": true,
	})
	if !ok || !isJSONObject(body) {
		return messagesPut{}, false
	}
	fields := map[string]string{}
	var messages json.RawMessage
	absent := false
	for _, field := range sent {
		switch field.name {
		case "root", "directory", "name", "expectedSha256":
			text, isString := stringValue(field.raw)
			if !isString {
				return messagesPut{}, false
			}
			fields[field.name] = text
		case "expectedAbsent":
			value, err := json.NewDecoder(bytes.NewReader(field.raw)).Token()
			flag, isBool := value.(bool)
			if err != nil || !isBool || !flag {
				return messagesPut{}, false
			}
			absent = true
		case "messages":
			messages = field.raw
		}
	}
	location, name, sum, ok := messagesFieldsOf(fields)
	if !ok || messages == nil {
		return messagesPut{}, false
	}
	if hasSum := sum != ""; hasSum == absent {
		return messagesPut{}, false
	}
	return messagesPut{location: location, name: name, messages: messages, expectedSha256: sum, expectedAbsent: absent}, true
}

// readMessagesDeleteRequest reads a MessagesSetDeleteRequest body, or false
// for anything that is not exactly one, as readMessagesWriteRequest
// refuses: its fields are root, directory, name and expectedSha256, which is
// required, because deleting needs a file. expectedAbsent is an unknown key
// here.
func readMessagesDeleteRequest(w http.ResponseWriter, r *http.Request) (messagesDelete, bool) {
	body, ok := readJSONBody(w, r, maxMessagesRequestBytes)
	if !ok || holdsLoneSurrogateEscape(body) {
		return messagesDelete{}, false
	}
	sent, ok := readObjectFields(body, map[string]bool{"root": true, "directory": true, "name": true, "expectedSha256": true})
	if !ok {
		return messagesDelete{}, false
	}
	fields := map[string]string{}
	for _, field := range sent {
		text, isString := stringValue(field.raw)
		if !isString {
			return messagesDelete{}, false
		}
		fields[field.name] = text
	}
	location, name, sum, ok := messagesFieldsOf(fields)
	if !ok || sum == "" {
		return messagesDelete{}, false
	}
	return messagesDelete{location: location, name: name, expectedSha256: sum}, true
}

// messagesFieldsOf checks the string fields a save and a delete share: root
// present and not empty, directory not empty when present, name present
// and a messageName, expectedSha256 a lowercase hex SHA-256 when present
// ("" when absent).
func messagesFieldsOf(fields map[string]string) (catalog.Location, MessageName, string, bool) {
	root, hasRoot := fields["root"]
	directory, hasDirectory := fields["directory"]
	name, hasName := fields["name"]
	sum, hasSum := fields["expectedSha256"]
	switch {
	case !hasRoot || root == "" || (hasDirectory && directory == ""):
		return catalog.Location{}, "", "", false
	case !hasName || !validMessageName(name):
		return catalog.Location{}, "", "", false
	case hasSum && !sha256Pattern.MatchString(sum):
		return catalog.Location{}, "", "", false
	}
	return catalog.Location{Root: root, Directory: directory}, MessageName(name), sum, true
}

// refuseMessages logs a refusal by its kind alone, under what was not done,
// and answers it.
func (g *guard) refuseMessages(w http.ResponseWriter, what string, err error) {
	kind := writeMessagesError(w, err)
	g.logger.Debug(what, "kind", string(kind))
}

// writeMessagesError answers a failed messages request from err, a
// *messagesFault or a *catalog.Error (anything else is io): its kind's
// status and sentence (an invalid rule's own sentence), the root's reason
// for rootUnavailable, and the current hash for a changed file. It answers
// the kind it wrote.
func writeMessagesError(w http.ResponseWriter, err error) MessagesErrorKind {
	kind, rule := MessagesErrorKindIo, ruleRequest
	var reason, sum string
	var fault *messagesFault
	var catalogFault *catalog.Error
	switch {
	case errors.As(err, &fault):
		kind, rule = fault.kind, fault.rule
	case errors.As(err, &catalogFault):
		kind = messagesKindOf(catalogFault.Kind)
		reason, sum = string(catalogFault.Reason), catalogFault.SHA256
	}
	failure, known := messagesFailures[kind]
	if !known {
		kind = MessagesErrorKindIo
		failure = messagesFailures[kind]
	}
	answer := MessagesError{Error: kind, Message: failure.message}
	switch {
	case kind == MessagesErrorKindInvalid:
		answer.Message = messagesInvalidSentence(rule)
	case kind == MessagesErrorKindRootUnavailable:
		rootReason := MessagesRootReason(rootReasonOf(reason))
		answer.Reason = &rootReason
	case kind == MessagesErrorKindChanged && sha256Pattern.MatchString(sum):
		current := MessagesSha256(sum)
		answer.Sha256 = &current
	}
	writeJSONStatus(w, failure.status, answer)
	return kind
}
