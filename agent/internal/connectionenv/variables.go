package connectionenv

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// The schema's own rules for the values this package writes, so a record the
// mapping cannot put into one variable is refused here rather than written
// and found by the runtime at startup. The names are #89's
// (internal/runtimecontract); these are schema/connection.schema.json's
// values, and TestTheValueRulesAreTheConnectionSchemas holds each against
// that file.
const (
	maxBootstrapServers = 64
	maxSASLFieldLength  = 1024
	maxPEMLength        = 65536
)

// bootstrapServerPattern is $defs/bootstrapServer's pattern.
const bootstrapServerPattern = `^(?:\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)*):(?:[1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])$`

var bootstrapServer = regexp.MustCompile(bootstrapServerPattern)

// saslMechanisms is $defs/saslMechanism's enum. The protocols are
// internal/connections' own constants.
var saslMechanisms = []string{"PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512"}

var securityProtocols = []string{
	connections.ProtocolPlaintext, connections.ProtocolSSL,
	connections.ProtocolSASLPlaintext, connections.ProtocolSASLSSL,
}

// Variables answers the entries of side for connection, in the table's
// terms: every field that is set becomes its variable, an unset optional
// field becomes no variable rather than an empty one, and each PEM field is
// the base64 of its exact text (#89's table, which is why TLS material
// travels as a variable and never as a file).
//
// It fails closed: the first value in table order that the mapping cannot put
// in one environment variable, or that the connection schema would refuse, is
// an *Error of KindInvalidValue naming the variable and never the value. The
// returned map holds secrets.Secret, so nothing here prints a value either.
func Variables(side runtimecontract.Side, connection connections.Connection) (map[string]secrets.Secret, error) {
	names, ok := namesOf(side)
	if !ok {
		return nil, &Error{Kind: KindUnknownSide}
	}
	protocol := connection.SecurityProtocol
	set := map[string]secrets.Secret{}
	add := func(name, value string) { set[name] = secrets.NewSecret(value) }
	refuse := func(name, reason string) error {
		return &Error{Kind: KindInvalidValue, Variable: name, Reason: reason}
	}

	// KPV_<SIDE>_BOOTSTRAP_SERVERS: every entry exactly, joined by a comma.
	// The schema requires at least one (minItems 1), so a record with none
	// is refused here rather than written as no variable at all.
	if len(connection.BootstrapServers) == 0 {
		return nil, refuse(names.bootstrapServers, "the connection names no bootstrap servers and the schema requires at least one")
	}
	if len(connection.BootstrapServers) > maxBootstrapServers {
		return nil, refuse(names.bootstrapServers, "the connection names more bootstrap servers than the schema allows")
	}
	seen := map[string]bool{}
	for _, server := range connection.BootstrapServers {
		if problem := oneVariableValue(server); problem != "" {
			return nil, refuse(names.bootstrapServers, problem)
		}
		if !bootstrapServer.MatchString(server) {
			return nil, refuse(names.bootstrapServers, "one bootstrap server is not the host:port the schema allows")
		}
		lower := strings.ToLower(server)
		if seen[lower] {
			return nil, refuse(names.bootstrapServers, "one bootstrap server is named twice")
		}
		seen[lower] = true
	}
	add(names.bootstrapServers, strings.Join(connection.BootstrapServers, ","))

	// KPV_<SIDE>_SECURITY_PROTOCOL: absent means PLAINTEXT, so an unset
	// protocol is no variable.
	if protocol != "" {
		if problem := textValue(protocol, securityProtocols, 0); problem != "" {
			return nil, refuse(names.securityProtocol, problem)
		}
		add(names.securityProtocol, protocol)
	}

	// The SASL variables, which only a SASL protocol allows.
	sasl := []struct {
		name    string
		value   string
		secret  *secrets.Secret
		allowed []string
	}{
		{name: names.saslMechanism, value: connection.SASLMechanism, allowed: saslMechanisms},
		{name: names.saslUsername, value: connection.SASLUsername},
		{name: names.saslPassword, secret: connection.SASLPassword},
	}
	for _, field := range sasl {
		if field.value == "" && field.secret == nil {
			continue
		}
		if !connections.AllowsSASL(protocol) {
			return nil, refuse(field.name, "the connection's security protocol does not carry SASL")
		}
		if field.secret != nil {
			if problem := secretValue(*field.secret, maxSASLFieldLength); problem != "" {
				return nil, refuse(field.name, problem)
			}
			set[field.name] = *field.secret
			continue
		}
		if problem := textValue(field.value, field.allowed, maxSASLFieldLength); problem != "" {
			return nil, refuse(field.name, problem)
		}
		add(field.name, field.value)
	}

	// A client certificate and its key go together, and the absent one is
	// what a refusal names, as the runtime's missing check does.
	if (connection.TLSClientCertificate == "") != (connection.TLSClientKey == nil) {
		absent, present := names.tlsClientKey, names.tlsClientCertificate
		if connection.TLSClientCertificate == "" {
			absent, present = present, absent
		}
		return nil, refuse(absent, "the connection sets "+present+" without it, and the two go together")
	}

	// The TLS variables: base64 of the PEM text, which only a TLS protocol
	// allows. The PEM text holds the line feeds of its own blocks, which is
	// why the table carries it encoded; the value the variable gets is the
	// base64, and the sweep below holds every value to the one-line rule.
	tls := []struct {
		name   string
		value  string
		secret *secrets.Secret
	}{
		{name: names.tlsCACertificate, value: connection.TLSCACertificate},
		{name: names.tlsClientCertificate, value: connection.TLSClientCertificate},
		{name: names.tlsClientKey, secret: connection.TLSClientKey},
	}
	for _, field := range tls {
		if field.value == "" && field.secret == nil {
			continue
		}
		if !connections.AllowsTLS(protocol) {
			return nil, refuse(field.name, "the connection's security protocol does not use TLS")
		}
		if field.secret != nil {
			if problem := secretPEM(*field.secret, maxPEMLength); problem != "" {
				return nil, refuse(field.name, problem)
			}
			set[field.name] = base64Secret(*field.secret)
			continue
		}
		if problem := pemValue(field.value, maxPEMLength); problem != "" {
			return nil, refuse(field.name, problem)
		}
		add(field.name, base64Text(field.value))
	}

	// The fail-closed sweep: whatever a field's own rule allowed, no value
	// this mapping writes may be empty or break out of one variable.
	for _, name := range names.all() {
		value, written := set[name]
		if !written {
			continue
		}
		if problem := secretValue(value, 0); problem != "" {
			return nil, refuse(name, problem)
		}
	}
	return set, nil
}

// textValue checks one value that is not a credential: the same rules, with
// the wording a refusal carries. An empty answer means it may be written.
func textValue(value string, allowed []string, limit int) string {
	if problem := oneVariableValue(value); problem != "" {
		return problem
	}
	if limit > 0 && utf8.RuneCountInString(value) > limit {
		return "the value is longer than the schema allows"
	}
	if len(allowed) > 0 {
		for _, candidate := range allowed {
			if value == candidate {
				return ""
			}
		}
		return "the value is not one the schema allows for this field"
	}
	return ""
}

// pemValue is textValue for a PEM field, whose text holds the line feeds of
// its own blocks: everything but the line-break part of the rule, since the
// variable gets the base64 of the text and not the text.
func pemValue(value string, limit int) string {
	switch {
	case value == "":
		return "the connection holds an empty value, and an empty variable is a configuration error"
	case strings.ContainsRune(value, 0):
		return "the value holds a NUL byte, which one environment variable cannot carry"
	case limit > 0 && utf8.RuneCountInString(value) > limit:
		return "the value is longer than the schema allows"
	}
	return ""
}

// oneVariableValue is the fail-closed rule every value takes, credential or
// not: a value must be there and must fit in one environment variable. A
// line feed, a carriage return or a NUL byte would end or break the .env
// line, so it is refused rather than stripped, escaped or truncated. It
// returns the reason, which names no value.
func oneVariableValue(value string) string {
	switch {
	case value == "":
		return "the connection holds an empty value, and an empty variable is a configuration error"
	case strings.ContainsAny(value, "\n\r\x00"):
		return "the value holds a line feed, a carriage return or a NUL byte, which one environment variable cannot carry"
	}
	return ""
}
