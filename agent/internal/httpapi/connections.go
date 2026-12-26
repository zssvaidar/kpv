package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/probe"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// The connection endpoints (#24): list the stored Kafka connections without
// their credentials, list their names, create, update and delete one. They
// are registered by newHandler beside the pipeline endpoints, inside the same
// wrap, for the reason directoriesPattern gives. Every shape they take and
// answer is generated from schema/connection.schema.json, but the request
// bodies are read token by token into a connections.Draft, never into the
// generated Connection or ConnectionUpdate, which hold credentials as strings
// (source_test.go). A credential is a secrets.Secret from the moment its
// token is read, and no answer carries one: a summary says only whether each
// is set.
//
// POST, PUT and DELETE change state, so #58's relaxation does not reach them,
// as for rootsAuthorizePattern.
const (
	connectionsListPattern   = "GET /api/connections"
	connectionsNamesPattern  = "GET /api/connections/names"
	connectionsProbePattern  = "POST /api/connections/probe"
	connectionsCreatePattern = "POST /api/connections"
	connectionsUpdatePattern = "PUT /api/connections"
	connectionsDeletePattern = "DELETE /api/connections"
)

// maxConnectionRequestBytes caps a create, update or delete body: three PEM
// fields of at most 65536 characters each, the bootstrap servers and a few
// short values fit well inside 256 KiB.
const maxConnectionRequestBytes = 256 << 10

// maxProbeRequestBytes caps a probe body: one connection name and one optional
// topic, both short schema strings. 8 KiB is far more than either allows.
const maxProbeRequestBytes = 8 << 10

// probeWriteTimeout extends the connection's write deadline for the probe
// route alone, as deployWriteTimeout does for deploy: the server's 30-second
// write timeout would otherwise expire under a healthy first check and drop
// its answer. The engine builds one image at a time, so a first check may
// wait for another check's build (5 minutes in internal/process's table) and
// then build itself (5 minutes more); the prerequisite probes, the inspects,
// the run and the forced removal are bounded at under 2 minutes together. 15
// minutes covers all of it with margin. Setting it fails quietly where the
// writer cannot (a test recorder), which changes nothing there.
const probeWriteTimeout = 15 * time.Minute

// connectionNameShape and connectionTopicShape are the two schema rules a
// probe body is checked against before anything looks a connection up. They
// are the same rules connection.schema.json holds; a body that names neither
// shape is invalid, not a notFound.
var (
	connectionNameShape  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	connectionTopicShape = regexp.MustCompile(`^[A-Za-z0-9._-]{1,249}$`)
)

// Prober is what the probe route runs through: the engine in
// internal/probe. The route depends on this narrow interface so its tests can
// answer without a Docker daemon.
type Prober interface {
	Probe(ctx context.Context, name, topic string) (probe.Result, error)
}

// connectionsFailure is the whole of a failed connection request's answer: a
// status, a kind and a fixed sentence.
type connectionsFailure struct {
	status  int
	message string
}

// connectionsFailures is what each kind answers. Nothing from an underlying
// error is passed on and no credential ever is; the additions are an invalid
// request's problems, each a field pointer and a sentence that quotes no
// value, and a referenced refusal's report of the pipelines it concerns.
var connectionsFailures = map[ConnectionsErrorKind]connectionsFailure{
	ConnectionsErrorKindInvalid: {http.StatusBadRequest,
		"send one JSON object as application/json, at most 262144 bytes, each field once and spelled exactly, describing a valid connection"},
	ConnectionsErrorKindNotFound: {http.StatusNotFound,
		"there is no connection with this name"},
	ConnectionsErrorKindDuplicateName: {http.StatusConflict,
		"another connection already has this name, ignoring letter case"},
	ConnectionsErrorKindReferenced: {http.StatusConflict,
		"pipelines name this connection, or could not all be checked; nothing was changed, and sending the request again with confirm goes ahead"},
	ConnectionsErrorKindIo: {http.StatusInternalServerError,
		"the connections could not be stored"},
	ConnectionsErrorKindPrerequisites: {http.StatusServiceUnavailable,
		"the connectivity check could not run because a prerequisite is unavailable; sentences says which"},
}

// probeFailures is the probe route's own answer for the same kinds, because
// its body and its work differ from a connection write's.
var probeFailures = map[ConnectionsErrorKind]connectionsFailure{
	ConnectionsErrorKindInvalid: {http.StatusBadRequest,
		"send one JSON object as application/json, at most 8192 bytes, with name and optionally topic, each field once and spelled exactly"},
	ConnectionsErrorKindNotFound: {http.StatusNotFound,
		"there is no connection with this name"},
	ConnectionsErrorKindPrerequisites: {http.StatusServiceUnavailable,
		"the connectivity check could not run because a prerequisite is unavailable; sentences says which"},
	ConnectionsErrorKindIo: {http.StatusInternalServerError,
		"the connectivity check could not run"},
}

// The fields each body may carry.
var (
	connectionRecordFields = map[string]bool{
		connections.FieldName: true, connections.FieldBootstrapServers: true, connections.FieldSecurityProtocol: true,
		connections.FieldSASLMechanism: true, connections.FieldSASLUsername: true, connections.FieldSASLPassword: true,
		connections.FieldTLSCACertificate: true, connections.FieldTLSClientCertificate: true, connections.FieldTLSClientKey: true,
	}
	connectionUpdateFields = withFields(connectionRecordFields, "current", "remove", "confirm")
	connectionDeleteFields = map[string]bool{connections.FieldName: true, "confirm": true}
)

func withFields(base map[string]bool, more ...string) map[string]bool {
	out := make(map[string]bool, len(base)+len(more))
	for field := range base {
		out[field] = true
	}
	for _, field := range more {
		out[field] = true
	}
	return out
}

// connectionsListRoute answers GET /api/connections.
func (g *guard) connectionsListRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if g.connections == nil {
			reject(w)
			return
		}
		writeJSONStatus(w, http.StatusOK, connectionListOf(g.connections.List()))
	}
}

// connectionsNamesRoute answers GET /api/connections/names, which #12's
// select is filled from.
func (g *guard) connectionsNamesRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if g.connections == nil {
			reject(w)
			return
		}
		names := g.connections.Names()
		answer := ConnectionNameList{Names: make([]ConnectionName, 0, len(names))}
		for _, name := range names {
			answer.Names = append(answer.Names, ConnectionName(name))
		}
		writeJSONStatus(w, http.StatusOK, answer)
	}
}

// connectionsCreateRoute answers POST /api/connections.
func (g *guard) connectionsCreateRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.connections == nil {
			reject(w)
			return
		}
		draft, ok := readConnectionRequest(w, r, connectionRecordFields)
		if !ok {
			writeConnectionsError(w, &connections.Error{Kind: connections.KindInvalid})
			return
		}
		summary, err := g.connections.Create(draft)
		if err != nil {
			writeConnectionsError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, summaryOf(summary))
	}
}

// connectionsUpdateRoute answers PUT /api/connections.
func (g *guard) connectionsUpdateRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.connections == nil {
			reject(w)
			return
		}
		draft, ok := readConnectionRequest(w, r, connectionUpdateFields)
		if !ok {
			writeConnectionsError(w, &connections.Error{Kind: connections.KindInvalid})
			return
		}
		summary, err := g.connections.Update(draft)
		if err != nil {
			writeConnectionsError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, summaryOf(summary))
	}
}

// connectionsDeleteRoute answers DELETE /api/connections with what is left.
func (g *guard) connectionsDeleteRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.connections == nil {
			reject(w)
			return
		}
		draft, ok := readConnectionRequest(w, r, connectionDeleteFields)
		if !ok {
			writeConnectionsError(w, &connections.Error{Kind: connections.KindInvalid})
			return
		}
		remaining, err := g.connections.Delete(draft)
		if err != nil {
			writeConnectionsError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, connectionListOf(remaining))
	}
}

// connectionsProbeRoute answers POST /api/connections/probe. It reads the
// strict body, looks the connection up through the probe engine and answers
// the result of a check that ran, or the connections error vocabulary when no
// check could run.
func (g *guard) connectionsProbeRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.prober == nil {
			reject(w)
			return
		}
		name, topic, ok := readProbeRequest(w, r)
		if !ok {
			writeProbeError(w, &probe.Error{Kind: probe.KindInvalid})
			return
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(probeWriteTimeout))
		result, err := g.prober.Probe(r.Context(), name, topic)
		if err != nil {
			writeProbeError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, probeResultOf(result))
	}
}

// readProbeRequest reads the probe body: exactly name, once, and topic at
// most once, both schema strings. Nothing else is accepted.
func readProbeRequest(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	body, ok := readJSONBody(w, r, maxProbeRequestBytes)
	if !ok {
		return "", "", false
	}
	fields, ok := readObjectFields(body, map[string]bool{"name": true, "topic": true})
	if !ok {
		return "", "", false
	}
	name, topic := "", ""
	haveName := false
	for _, field := range fields {
		text, isText := stringValue(field.raw)
		if !isText {
			return "", "", false
		}
		switch field.name {
		case "name":
			if !connectionNameShape.MatchString(text) {
				return "", "", false
			}
			name, haveName = text, true
		case "topic":
			if !connectionTopicShape.MatchString(text) {
				return "", "", false
			}
			topic = text
		}
	}
	return name, topic, haveName
}

// writeProbeError answers a probe that never ran with the probe route's
// fixed sentence for its kind, and for prerequisites the sentences of the
// unavailable tools. Nothing from the engine's own error is passed on.
func writeProbeError(w http.ResponseWriter, err error) {
	kind := ConnectionsErrorKind(probe.KindOf(err))
	failure, known := probeFailures[kind]
	if !known {
		kind = ConnectionsErrorKindIo
		failure = probeFailures[kind]
	}
	answer := ConnectionsError{Error: kind, Message: failure.message}
	if kind == ConnectionsErrorKindPrerequisites {
		var refused *probe.Error
		if errors.As(err, &refused) && len(refused.Sentences) > 0 {
			answer.Sentences = append([]string(nil), refused.Sentences...)
		}
	}
	writeJSONStatus(w, failure.status, answer)
}

// probeResultOf turns the engine's result into the generated answer.
func probeResultOf(result probe.Result) ProbeResult {
	out := ProbeResult{
		Reachable:     result.Reachable,
		Authenticated: result.Authenticated,
		CheckedWith:   result.CheckedWith,
	}
	if result.Topic != "" {
		topic := ProbeTopicState(result.Topic)
		out.Topic = &topic
	}
	if result.Failure != nil {
		out.Failure = &ProbeFailure{
			Kind: ProbeFailureKind(result.Failure.Kind), Message: result.Failure.Message,
		}
	}
	for _, address := range result.Advertised {
		out.Advertised = append(out.Advertised, AdvertisedAddress(address))
	}
	if result.ReachableFromHost != nil {
		reached := *result.ReachableFromHost
		out.ReachableFromHost = &reached
	}
	return out
}

// writeConnectionsError answers a failed connection request with its kind's
// status and sentence, plus an invalid request's problems or a referenced
// refusal's report. Anything that is not a connections.Error is io.
func writeConnectionsError(w http.ResponseWriter, err error) {
	kind := ConnectionsErrorKind(connections.KindOf(err))
	failure, known := connectionsFailures[kind]
	if !known {
		kind = ConnectionsErrorKindIo
		failure = connectionsFailures[kind]
	}
	answer := ConnectionsError{Error: kind, Message: failure.message}
	var refused *connections.Error
	if errors.As(err, &refused) {
		if kind == ConnectionsErrorKindInvalid {
			answer.Problems = make([]ConnectionProblem, 0, len(refused.Problems))
			for _, problem := range refused.Problems {
				answer.Problems = append(answer.Problems, ConnectionProblem{Pointer: problem.Pointer, Message: problem.Message})
			}
		}
		if kind == ConnectionsErrorKindReferenced && refused.Report != nil {
			answer.References = make([]ConnectionReference, 0, len(refused.Report.References))
			for _, reference := range refused.Report.References {
				answer.References = append(answer.References, ConnectionReference{
					Root: reference.Root, Directory: optional(reference.Directory),
					PipelineID: reference.PipelineID, Block: ConnectionBlock(reference.Block),
				})
			}
			answer.Unchecked = make([]UncheckedPlace, 0, len(refused.Report.Unchecked))
			for _, place := range refused.Report.Unchecked {
				answer.Unchecked = append(answer.Unchecked, UncheckedPlace{
					Root: place.Root, Directory: optional(place.Directory), Reason: UncheckedReason(place.Reason),
				})
			}
		}
	}
	writeJSONStatus(w, failure.status, answer)
}

func optional(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

func connectionListOf(summaries []connections.Summary) ConnectionList {
	out := ConnectionList{Connections: make([]ConnectionSummary, 0, len(summaries))}
	for _, summary := range summaries {
		out.Connections = append(out.Connections, summaryOf(summary))
	}
	return out
}

// summaryOf turns a stored connection's summary into the generated answer.
// It has no credential to carry: connections.Summary holds only whether each
// is set.
func summaryOf(summary connections.Summary) ConnectionSummary {
	out := ConnectionSummary{
		Name:             ConnectionName(summary.Name),
		SecurityProtocol: SecurityProtocol(summary.SecurityProtocol),
		BootstrapServers: make(BootstrapServers, 0, len(summary.BootstrapServers)),
		SaslPasswordSet:  summary.SASLPasswordSet,
		TlsClientKeySet:  summary.TLSClientKeySet,
	}
	for _, server := range summary.BootstrapServers {
		out.BootstrapServers = append(out.BootstrapServers, BootstrapServer(server))
	}
	if summary.SASLMechanism != "" {
		mechanism := SaslMechanism(summary.SASLMechanism)
		out.SaslMechanism = &mechanism
	}
	if summary.SASLUsername != "" {
		username := SaslUsername(summary.SASLUsername)
		out.SaslUsername = &username
	}
	if summary.TLSCACertificate != "" {
		certificate := CertificatePem(summary.TLSCACertificate)
		out.TlsCaCertificate = &certificate
	}
	if summary.TLSClientCertificate != "" {
		certificate := CertificatePem(summary.TLSClientCertificate)
		out.TlsClientCertificate = &certificate
	}
	return out
}

// readConnectionRequest reads a create, update or delete body into a draft,
// or false for anything that is not one JSON object of the allowed fields:
// a Content-Type other than application/json (with at most a UTF-8 charset),
// a body over the cap or not UTF-8, a field not allowed, spelled in another
// case or given twice, an object anywhere inside, or anything after the
// object. A body over the cap is refused without being read further or
// echoed. Whether the values make a valid connection is the store's to say.
//
// The object is read by readObjectFields, for the reason it gives. Its
// fields are then read here in the order they were sent, and a credential's
// text is wrapped in a secrets.Secret (connections.Credential) at once, so
// it never sits in a decoded document: Document holds only the other fields,
// and a credential's bytes stay raw until Credential takes them.
func readConnectionRequest(w http.ResponseWriter, r *http.Request, allowed map[string]bool) (connections.Draft, bool) {
	draft := connections.Draft{Document: map[string]any{}, Credentials: map[string]secrets.Secret{}}
	body, ok := readJSONBody(w, r, maxConnectionRequestBytes)
	if !ok {
		return draft, false
	}
	fields, ok := readObjectFields(body, allowed)
	if !ok {
		return draft, false
	}
	for _, field := range fields {
		if connections.IsCredential(field.name) {
			text, isText := stringValue(field.raw)
			if !isText {
				return draft, false
			}
			secret, problems := connections.Credential(field.name, text)
			draft.Credentials[field.name] = secret
			draft.Problems = append(draft.Problems, problems...)
			continue
		}
		decoder := json.NewDecoder(bytes.NewReader(field.raw))
		decoder.UseNumber()
		value, ok := readFlatValue(decoder)
		if !ok {
			return draft, false
		}
		draft.Document[field.name] = value
	}
	return draft, true
}

// readFlatValue reads one value that is a scalar or an array of scalars,
// which is every non-credential field's shape and a little more, so the
// schema can say what is wrong with a mistyped one. An object, or an array
// inside an array, is refused here: none is ever valid, and reading one
// would decode keys this reader has not checked.
func readFlatValue(decoder *json.Decoder) (any, bool) {
	token, err := decoder.Token()
	if err != nil {
		return nil, false
	}
	switch token {
	case json.Delim('{'):
		return nil, false
	case json.Delim('['):
		items := []any{}
		for decoder.More() {
			item, err := decoder.Token()
			if err != nil {
				return nil, false
			}
			if _, isDelimiter := item.(json.Delim); isDelimiter {
				return nil, false
			}
			items = append(items, item)
		}
		if closing, err := decoder.Token(); err != nil || closing != json.Delim(']') {
			return nil, false
		}
		return items, true
	}
	if _, isDelimiter := token.(json.Delim); isDelimiter {
		return nil, false
	}
	return token, true
}
