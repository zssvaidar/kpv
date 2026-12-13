// What the mapping writes for a pipeline's two sides, and what it refuses.
// Every test names variables through namesOf, never by spelling one, so #89's
// table stays the only place a name is written down.

package connectionenv

import (
	"sort"
	"strings"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/connections"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

func TestEachSideTakesItsOwnConnection(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("in-cluster", "in-1:9092", "in-2:9092"))
	p.create(t, plaintext("out-cluster", "out-1:9092"))
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "in-cluster"},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
	}); err != nil {
		t.Fatal(err)
	}
	env := p.env(t)
	source, destination := sourceNames(t), destinationNames(t)
	if env[source.bootstrapServers] != "in-1:9092,in-2:9092" {
		t.Errorf("the source bootstrap variable is %q", env[source.bootstrapServers])
	}
	if env[destination.bootstrapServers] != "out-1:9092" {
		t.Errorf("the destination bootstrap variable is %q", env[destination.bootstrapServers])
	}
	if env[source.securityProtocol] != connections.ProtocolPlaintext {
		t.Errorf("the source protocol variable is %q", env[source.securityProtocol])
	}
}

func TestBothSidesTakeTheSameConnectionWithTheSameValues(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, saslSSL(t, "one-cluster", knownPassword))
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "one-cluster"},
		Destination: Block{ID: "billing", Connection: "one-cluster"},
	}); err != nil {
		t.Fatal(err)
	}
	env := p.env(t)
	source, destination := sourceNames(t), destinationNames(t)
	for i, name := range source.all() {
		twin := destination.all()[i]
		if env[name] == "" {
			t.Errorf("%s was not written", name)
		}
		if env[name] != env[twin] {
			t.Errorf("%s and %s hold different values for one connection", name, twin)
		}
	}
	if env[source.saslPassword] != knownPassword {
		t.Error("the password did not reach the .env as it was stored")
	}
}

// An unset optional field is no variable, not an empty one: a PLAINTEXT
// connection has no SASL and no TLS, so six of the eight names are absent.
func TestAnUnsetOptionalFieldIsNoVariable(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("plain"))
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "plain"},
		Destination: Block{ID: "billing", Connection: "plain"},
	}); err != nil {
		t.Fatal(err)
	}
	env := p.env(t)
	for _, side := range []sideNames{sourceNames(t), destinationNames(t)} {
		for _, name := range side.all() {
			_, written := env[name]
			wanted := name == side.bootstrapServers || name == side.securityProtocol
			if written != wanted {
				t.Errorf("%s written=%v, want %v", name, written, wanted)
			}
		}
	}
	if strings.Contains(p.envText(t), `=""`) {
		t.Error("the .env holds an empty variable")
	}
}

// A block with no connection gets no tool-written variables for its side, and
// what the user set by hand for those names is kept and used.
func TestABlockWithNoConnectionKeepsWhatTheUserSetByHand(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	source := sourceNames(t)
	hand := source.bootstrapServers + "=hand-set:9092\n"
	p.writeEnvFile(t, "# the user's own file\n"+hand)
	p.create(t, plaintext("out-cluster", "out-1:9092"))
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders"},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
	}); err != nil {
		t.Fatal(err)
	}
	text := p.envText(t)
	if !strings.Contains(text, hand) {
		t.Errorf("the user's line was changed:\n%s", text)
	}
	env := p.env(t)
	if env[source.bootstrapServers] != "hand-set:9092" {
		t.Errorf("the hand-set value is %q", env[source.bootstrapServers])
	}
	block := text[strings.Index(text, secrets.StartMarker):]
	for _, name := range source.all() {
		if strings.Contains(block, name) {
			t.Errorf("%s was written for a block with no connection", name)
		}
	}
	if !strings.Contains(block, destinationNames(t).bootstrapServers) {
		t.Error("the destination's variables were not written")
	}
}

// No connection and no bootstrap variable for that side stops the mapping
// before any write, naming the block and the variable.
func TestABlockWithNoConnectionAndNoBootstrapVariableStops(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("out-cluster"))
	_, err := p.apply(t, Plan{
		Source:      Block{ID: "orders"},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
	})
	own := ownError(t, err)
	if own.Kind != KindBootstrapMissing {
		t.Fatalf("kind %q", own.Kind)
	}
	if !mentions(own.Error(), "orders", sourceNames(t).bootstrapServers) {
		t.Errorf("the message names neither the block nor the variable: %s", own)
	}
	if p.envText(t) != "" {
		t.Errorf("something was written:\n%s", p.envText(t))
	}
}

// Removing the connection a previous deploy wrote the tool block from, with
// nothing set by hand in its place, stops before writing: that block's own
// bootstrap entry is one this write removes again, so it is no bootstrap
// variable to count, and the failed apply leaves the .env exactly as it was.
func TestRemovingAConnectionWithNoHandSetBootstrapStopsAndLeavesTheEnvUnchanged(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("in-cluster"))
	p.create(t, plaintext("out-cluster", "out-1:9092"))
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "in-cluster"},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
	}); err != nil {
		t.Fatal(err)
	}
	before := p.envText(t)
	if !strings.Contains(before, sourceNames(t).bootstrapServers) {
		t.Fatalf("the first deploy wrote no source bootstrap variable:\n%s", before)
	}
	_, err := p.apply(t, Plan{
		Source:      Block{ID: "orders"},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
	})
	own := ownError(t, err)
	if own.Kind != KindBootstrapMissing {
		t.Fatalf("kind %q: %v", own.Kind, own)
	}
	if own.BlockID != "orders" || own.Variable != sourceNames(t).bootstrapServers {
		t.Errorf("the refusal names block %q variable %q", own.BlockID, own.Variable)
	}
	if !mentions(own.Error(), "orders", sourceNames(t).bootstrapServers) {
		t.Errorf("the message names neither the block nor the variable: %s", own)
	}
	if p.envText(t) != before {
		t.Errorf("the failed apply changed the .env:\n%s", p.envText(t))
	}
}

// A hand-set bootstrap line with an empty value is no bootstrap variable,
// even when a previous deploy's tool block still holds one for the side:
// the empty line is the one that survives the write, and an empty variable
// cannot connect.
func TestAnEmptyHandSetBootstrapDoesNotStandInWhenAConnectionIsRemoved(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("in-cluster"))
	p.create(t, plaintext("out-cluster", "out-1:9092"))
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "in-cluster"},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
	}); err != nil {
		t.Fatal(err)
	}
	source := sourceNames(t)
	p.writeEnvFile(t, source.bootstrapServers+"=\n"+p.envText(t))
	before := p.envText(t)
	_, err := p.apply(t, Plan{
		Source:      Block{ID: "orders"},
		Destination: Block{ID: "billing", Connection: "out-cluster"},
	})
	own := ownError(t, err)
	if own.Kind != KindBootstrapMissing {
		t.Fatalf("kind %q: %v", own.Kind, own)
	}
	if own.BlockID != "orders" || own.Variable != source.bootstrapServers {
		t.Errorf("the refusal names block %q variable %q", own.BlockID, own.Variable)
	}
	if p.envText(t) != before {
		t.Errorf("the failed apply changed the .env:\n%s", p.envText(t))
	}
}

// A connection the store does not have stops the mapping with nothing
// written for either side, and no hand-set value in its place.
func TestAConnectionTheStoreDoesNotHaveStopsAndWritesNothing(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	source, destination := sourceNames(t), destinationNames(t)
	p.writeEnvFile(t, source.bootstrapServers+"=hand-set:9092\n"+destination.bootstrapServers+"=hand-set:9092\n")
	before := p.envText(t)
	p.create(t, plaintext("in-cluster"))
	_, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "in-cluster"},
		Destination: Block{ID: "billing", Connection: "gone-cluster"},
	})
	own := ownError(t, err)
	if own.Kind != KindConnectionNotFound {
		t.Fatalf("kind %q", own.Kind)
	}
	if !mentions(own.Error(), "billing", "gone-cluster") {
		t.Errorf("the message names neither the block nor the connection: %s", own)
	}
	if p.envText(t) != before {
		t.Errorf("the .env changed:\n%s", p.envText(t))
	}
	if strings.Contains(p.envText(t), secrets.StartMarker) {
		t.Error("a marker block was written for a dangling reference")
	}
}

// Removing a connection, or switching to another, removes or replaces what
// the deploy before it wrote, and leaves user entries alone.
func TestRemovingOrSwitchingAConnectionRewritesOnlyTheToolsOwnVariables(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, saslSSL(t, "first", knownPassword))
	p.create(t, plaintext("second", "second-1:9092"))
	source := sourceNames(t)
	p.writeEnvFile(t, "MY_OWN=kept\n")

	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "first"},
		Destination: Block{ID: "billing", Connection: "first"},
	}); err != nil {
		t.Fatal(err)
	}
	if p.env(t)[source.saslPassword] == "" {
		t.Fatal("the first deploy wrote no password")
	}

	// Switching the source to a PLAINTEXT connection replaces its bootstrap
	// servers and takes its SASL and TLS variables away.
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "second"},
		Destination: Block{ID: "billing", Connection: "first"},
	}); err != nil {
		t.Fatal(err)
	}
	env := p.env(t)
	if env[source.bootstrapServers] != "second-1:9092" {
		t.Errorf("the source bootstrap variable is %q", env[source.bootstrapServers])
	}
	for _, name := range []string{source.saslMechanism, source.saslUsername, source.saslPassword,
		source.tlsCACertificate, source.tlsClientCertificate, source.tlsClientKey} {
		if _, written := env[name]; written {
			t.Errorf("%s was left behind by the deploy before it", name)
		}
	}
	if env[destinationNames(t).saslPassword] == "" {
		t.Error("the destination's password was taken away with the source's")
	}

	// Taking the source's connection away leaves none of its variables, and
	// the user's own entry is still there.
	p.writeEnvFile(t, source.bootstrapServers+"=hand-set:9092\n"+p.envText(t))
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders"},
		Destination: Block{ID: "billing", Connection: "first"},
	}); err != nil {
		t.Fatal(err)
	}
	text := p.envText(t)
	block := text[strings.Index(text, secrets.StartMarker):]
	for _, name := range source.all() {
		if strings.Contains(block, name) {
			t.Errorf("%s is still written for a block with no connection", name)
		}
	}
	if !strings.Contains(text, "MY_OWN=kept") || !strings.Contains(text, source.bootstrapServers+"=hand-set:9092") {
		t.Errorf("a user entry was lost:\n%s", text)
	}
}

// A user entry outside the marker block on one of the side's reserved names,
// while that side names a connection, stops the mapping by naming the
// variable, and the user's entry is not overwritten. The two cases are a name
// the mapping sets and one it only removes.
func TestAUserEntryOutsideTheBlockOnAReservedNameStops(t *testing.T) {
	t.Parallel()
	source := sourceNames(t)
	for _, reserved := range []struct {
		what string
		name string
	}{
		{"a name the mapping sets", source.bootstrapServers},
		{"a name the mapping only removes", source.saslPassword},
	} {
		t.Run(reserved.what, func(t *testing.T) {
			t.Parallel()
			p := newProject(t)
			p.create(t, plaintext("in-cluster"))
			line := reserved.name + "=mine\n"
			p.writeEnvFile(t, line)
			_, err := p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "in-cluster"},
				Destination: Block{ID: "billing", Connection: "in-cluster"},
			})
			own := ownError(t, err)
			if own.Kind != KindReservedName {
				t.Fatalf("kind %q: %v", own.Kind, own)
			}
			if own.Variable != reserved.name || !mentions(own.Error(), reserved.name, "orders") {
				t.Errorf("the message does not name the variable and the block: %s", own)
			}
			if !strings.Contains(p.envText(t), line) {
				t.Errorf("the user's entry was changed:\n%s", p.envText(t))
			}
		})
	}
}

// A pipeline that lists one of the table's names in
// runtimeConfiguration.environmentVariableNames is refused by the name, not
// resolved: the KPV_ prefix is the tool's.
func TestAPipelineMayNotReserveATableName(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("in-cluster"))
	_, err := p.apply(t, Plan{
		Source:                   Block{ID: "orders", Connection: "in-cluster"},
		Destination:              Block{ID: "billing", Connection: "in-cluster"},
		EnvironmentVariableNames: []string{"DATABASE_URL", destinationNames(t).saslUsername},
	})
	own := ownError(t, err)
	if own.Kind != KindReservedName || own.Variable != destinationNames(t).saslUsername {
		t.Fatalf("kind %q variable %q", own.Kind, own.Variable)
	}
	if p.envText(t) != "" {
		t.Errorf("something was written:\n%s", p.envText(t))
	}
}

// The same pipeline refusal for a block naming no connection: the message
// says the pipeline lists the name, not that the block names a connection.
func TestAPipelineMayNotReserveATableNameForABlockWithNoConnection(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, plaintext("out-cluster"))
	_, err := p.apply(t, Plan{
		Source:                   Block{ID: "orders"},
		Destination:              Block{ID: "billing", Connection: "out-cluster"},
		EnvironmentVariableNames: []string{sourceNames(t).bootstrapServers},
	})
	own := ownError(t, err)
	if own.Kind != KindReservedName || own.Variable != sourceNames(t).bootstrapServers {
		t.Fatalf("kind %q variable %q", own.Kind, own.Variable)
	}
	if !mentions(own.Error(), sourceNames(t).bootstrapServers, "orders") {
		t.Errorf("the message does not name the variable and the block: %s", own)
	}
	if strings.Contains(own.Error(), "names a connection") {
		t.Errorf("the message says the block names a connection it does not name: %s", own)
	}
	if p.envText(t) != "" {
		t.Errorf("something was written:\n%s", p.envText(t))
	}
}

// Every byte of a value survives the write and the read: the quoting is
// #23's, and this holds it for the characters that could end a line, open a
// comment or be expanded.
func TestAValueWithSpecialCharactersSurvivesByteForByte(t *testing.T) {
	t.Parallel()
	for _, password := range []string{
		`$HOME`, `a#b`, `a=b`, `"quoted"`, `'single'`, `with spaces`, `back\slash`,
		`${all}#of="it" \ together`,
	} {
		t.Run(password, func(t *testing.T) {
			t.Parallel()
			p := newProject(t)
			record := saslSSL(t, "cluster", password)
			p.create(t, record)
			if _, err := p.apply(t, Plan{
				Source:      Block{ID: "orders", Connection: "cluster"},
				Destination: Block{ID: "billing", Connection: "cluster"},
			}); err != nil {
				t.Fatal(err)
			}
			if got := p.env(t)[sourceNames(t).saslPassword]; got != password {
				t.Errorf("the value read back as %q, want %q", got, password)
			}
			// The file's own bytes, not only the read back: the line is
			// #23's one form, with a backslash, a quote and a dollar sign
			// escaped and every other byte as it was.
			escaped := password
			for _, special := range []string{`\`, `"`, `$`} {
				escaped = strings.ReplaceAll(escaped, special, `\`+special)
			}
			line := sourceNames(t).saslPassword + `="` + escaped + `"`
			if !strings.Contains(p.envText(t), line+"\n") {
				t.Errorf("the .env does not hold the line %s:\n%s", line, p.envText(t))
			}
		})
	}
}

// The fail-closed rule through the real store and the real write: the
// connection schema allows a line feed in a password, so this is the one
// refusal of that rule a caller can reach end to end today. The deploy stops,
// the variable is named, the value is not, and nothing is written.
func TestAStoredPasswordWithALineFeedStopsBeforeAnythingIsWritten(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, saslSSL(t, "cluster", knownPassword+"\n"+otherPassword))
	_, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "cluster"},
		Destination: Block{ID: "billing", Connection: "cluster"},
	})
	own := ownError(t, err)
	if own.Kind != KindInvalidValue || own.Variable != sourceNames(t).saslPassword {
		t.Fatalf("kind %q variable %q", own.Kind, own.Variable)
	}
	if mentions(own.Error(), knownPassword) || mentions(own.Error(), otherPassword) {
		t.Errorf("the message quotes the value: %s", own)
	}
	if p.envText(t) != "" {
		t.Errorf("something was written:\n%s", p.envText(t))
	}
}

// The PEM fields travel as the table's base64 over the exact text, which is
// what lets TLS material be a variable at all.
func TestAPEMFieldIsTheBase64OfItsExactText(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	material := testPEMs(t)
	p.create(t, saslSSL(t, "cluster", knownPassword))
	if _, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "cluster"},
		Destination: Block{ID: "billing", Connection: "cluster"},
	}); err != nil {
		t.Fatal(err)
	}
	env := p.env(t)
	source := sourceNames(t)
	if env[source.tlsCACertificate] != base64Text(material.certificate) {
		t.Error("the CA certificate is not the base64 of its text")
	}
	if env[source.tlsClientKey] != base64Text(material.key) {
		t.Error("the client key is not the base64 of its text")
	}
	for _, name := range []string{source.tlsCACertificate, source.tlsClientCertificate, source.tlsClientKey} {
		if strings.ContainsAny(env[name], "\n\r") {
			t.Errorf("%s holds a line break", name)
		}
	}
}

// One table-driven rule, fail-closed: a value that is empty, that cannot live
// in one variable, or that the connection schema would refuse, is refused by
// the name of the variable it came from, with a message that never holds the
// value. Nothing is stripped, escaped, quoted or truncated.
func TestAValueTheMappingWillNotWriteIsRefusedByItsVariable(t *testing.T) {
	t.Parallel()
	material := testPEMs(t)
	secretOf := func(value string) *secrets.Secret {
		out := secrets.NewSecret(value)
		return &out
	}
	source := sourceNames(t)
	cases := []struct {
		what     string
		record   connections.Connection
		variable string
	}{
		{
			what: "no bootstrap servers at all",
			record: connections.Connection{
				SecurityProtocol: connections.ProtocolPlaintext,
			},
			variable: source.bootstrapServers,
		},
		{
			what: "a password carrying a line feed",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSASLPlaintext,
				SASLMechanism: "PLAIN", SASLUsername: "u", SASLPassword: secretOf("one\ntwo"),
			},
			variable: source.saslPassword,
		},
		{
			what: "a username carrying a carriage return",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSASLPlaintext,
				SASLMechanism: "PLAIN", SASLUsername: "u\rv", SASLPassword: secretOf("p"),
			},
			variable: source.saslUsername,
		},
		{
			what: "a password carrying a NUL byte",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSASLPlaintext,
				SASLMechanism: "PLAIN", SASLUsername: "u", SASLPassword: secretOf("p\x00"),
			},
			variable: source.saslPassword,
		},
		{
			what: "a password that is present but empty",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSASLPlaintext,
				SASLMechanism: "PLAIN", SASLUsername: "u", SASLPassword: secretOf(""),
			},
			variable: source.saslPassword,
		},
		{
			what: "a password longer than the schema allows",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSASLPlaintext,
				SASLMechanism: "PLAIN", SASLUsername: "u",
				SASLPassword: secretOf(strings.Repeat("p", maxSASLFieldLength+1)),
			},
			variable: source.saslPassword,
		},
		{
			what: "a protocol outside the schema's enum",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: "SASL_SSL_MAYBE",
			},
			variable: source.securityProtocol,
		},
		{
			what: "a mechanism outside the schema's enum",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSASLPlaintext,
				SASLMechanism: "scram-sha-512", SASLUsername: "u", SASLPassword: secretOf("p"),
			},
			variable: source.saslMechanism,
		},
		{
			what: "a SASL field under PLAINTEXT",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolPlaintext,
				SASLMechanism: "PLAIN", SASLUsername: "u", SASLPassword: secretOf("p"),
			},
			variable: source.saslMechanism,
		},
		{
			what: "a TLS field under SASL_PLAINTEXT",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSASLPlaintext,
				SASLMechanism: "PLAIN", SASLUsername: "u", SASLPassword: secretOf("p"),
				TLSCACertificate: material.certificate,
			},
			variable: source.tlsCACertificate,
		},
		{
			what: "a bootstrap entry that is not host:port",
			record: connections.Connection{
				BootstrapServers: []string{"broker-1"}, SecurityProtocol: connections.ProtocolPlaintext,
			},
			variable: source.bootstrapServers,
		},
		{
			what: "a bootstrap entry with a space",
			record: connections.Connection{
				BootstrapServers: []string{"broker 1:9092"}, SecurityProtocol: connections.ProtocolPlaintext,
			},
			variable: source.bootstrapServers,
		},
		{
			what: "a bootstrap entry carrying a line feed",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092\nc:9092"}, SecurityProtocol: connections.ProtocolPlaintext,
			},
			variable: source.bootstrapServers,
		},
		{
			what: "a bootstrap entry named twice",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092", "B:9092"}, SecurityProtocol: connections.ProtocolPlaintext,
			},
			variable: source.bootstrapServers,
		},
		{
			what: "more bootstrap entries than the schema allows",
			record: connections.Connection{
				BootstrapServers: tooManyServers(), SecurityProtocol: connections.ProtocolPlaintext,
			},
			variable: source.bootstrapServers,
		},
		{
			what: "a client certificate with no key",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSSL,
				TLSClientCertificate: material.certificate,
			},
			variable: source.tlsClientKey,
		},
		{
			what: "a client key with no certificate",
			record: connections.Connection{
				BootstrapServers: []string{"b:9092"}, SecurityProtocol: connections.ProtocolSSL,
				TLSClientKey: secretOf(material.key),
			},
			variable: source.tlsClientCertificate,
		},
	}
	for _, one := range cases {
		t.Run(one.what, func(t *testing.T) {
			t.Parallel()
			set, err := Variables(runtimecontract.Source, one.record)
			own := ownError(t, err)
			if own.Kind != KindInvalidValue {
				t.Fatalf("kind %q", own.Kind)
			}
			if own.Variable != one.variable {
				t.Errorf("the refusal names %q, want %q", own.Variable, one.variable)
			}
			if !strings.Contains(own.Error(), one.variable) {
				t.Errorf("the message does not name the variable: %s", own)
			}
			if set != nil {
				t.Error("a refusal still answered variables")
			}
		})
	}
}

// The same rule through Apply: nothing is written and the deploy stops.
func TestAValueTheMappingWillNotWriteStopsTheWrite(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	refusing := &oneConnection{connection: connections.Connection{
		Name: "broken", BootstrapServers: []string{"b:9092"},
		SecurityProtocol: connections.ProtocolSASLPlaintext, SASLMechanism: "PLAIN",
		SASLUsername: "orders", SASLPassword: secretPointer(knownPassword + "\n" + otherPassword),
	}}
	p.mapping = New(refusing, p.files)
	_, err := p.apply(t, Plan{
		Source:      Block{ID: "orders", Connection: "broken"},
		Destination: Block{ID: "billing", Connection: "broken"},
	})
	own := ownError(t, err)
	if own.Kind != KindInvalidValue || own.Variable != sourceNames(t).saslPassword {
		t.Fatalf("kind %q variable %q", own.Kind, own.Variable)
	}
	if own.BlockID != "orders" || own.Connection != "broken" {
		t.Errorf("the refusal names block %q connection %q", own.BlockID, own.Connection)
	}
	if p.envText(t) != "" {
		t.Errorf("something was written:\n%s", p.envText(t))
	}
}

// The names are #89's table, in its order, and nothing else.
func TestTheNamesAreTheContractsTableInItsOrder(t *testing.T) {
	t.Parallel()
	for _, which := range []runtimecontract.Side{runtimecontract.Source, runtimecontract.Destination} {
		names, ok := namesOf(which)
		if !ok {
			t.Fatalf("%s is not a side", which)
		}
		table := runtimecontract.Names(which)
		mine := names.all()
		if len(mine) != len(table) {
			t.Fatalf("%s: %d names, the table has %d", which, len(mine), len(table))
		}
		for i := range table {
			if mine[i] != table[i] {
				t.Errorf("%s name %d is %s, the table's is %s", which, i, mine[i], table[i])
			}
		}
		if got := Reserved(which); strings.Join(got, ",") != strings.Join(table, ",") {
			t.Errorf("Reserved(%s) is not the table", which)
		}
	}
	if Reserved("SIDECAR") != nil {
		t.Error("there is a third side")
	}
	if _, err := Variables("SIDECAR", connections.Connection{}); KindOf(err) != KindUnknownSide {
		t.Errorf("a third side answered %v", err)
	}
	// No two sides share a name.
	seen := map[string]bool{}
	for _, which := range []runtimecontract.Side{runtimecontract.Source, runtimecontract.Destination} {
		for _, name := range Reserved(which) {
			if seen[name] {
				t.Errorf("%s belongs to both sides", name)
			}
			seen[name] = true
			if !strings.HasPrefix(name, runtimecontract.ReservedPrefix) {
				t.Errorf("%s does not start with the reserved prefix", name)
			}
		}
	}
}

// Each value rule is the connection schema's, read from the schema itself.
func TestTheValueRulesAreTheConnectionSchemas(t *testing.T) {
	t.Parallel()
	schema := connectionSchema(t)
	defs, _ := schema["$defs"].(map[string]any)
	stringRule := func(name string) map[string]any {
		out, ok := defs[name].(map[string]any)
		if !ok {
			t.Fatalf("the schema has no $defs/%s", name)
		}
		return out
	}
	if pattern, _ := stringRule("bootstrapServer")["pattern"].(string); pattern != bootstrapServerPattern {
		t.Errorf("the bootstrap pattern is not the schema's:\n%s\n%s", pattern, bootstrapServerPattern)
	}
	if limit, _ := stringRule("bootstrapServers")["maxItems"].(float64); int(limit) != maxBootstrapServers {
		t.Errorf("maxBootstrapServers is %d, the schema's is %v", maxBootstrapServers, limit)
	}
	for _, field := range []string{"saslUsername", "saslPassword"} {
		if limit, _ := stringRule(field)["maxLength"].(float64); int(limit) != maxSASLFieldLength {
			t.Errorf("maxSASLFieldLength is %d, the schema's %s is %v", maxSASLFieldLength, field, limit)
		}
	}
	for _, field := range []string{"certificatePem", "privateKeyPem"} {
		if limit, _ := stringRule(field)["maxLength"].(float64); int(limit) != maxPEMLength {
			t.Errorf("maxPEMLength is %d, the schema's %s is %v", maxPEMLength, field, limit)
		}
	}
	for _, pair := range []struct {
		definition string
		mine       []string
	}{
		{"saslMechanism", saslMechanisms},
		{"securityProtocol", securityProtocols},
	} {
		var want []string
		for _, value := range stringRule(pair.definition)["enum"].([]any) {
			want = append(want, value.(string))
		}
		got := append([]string{}, pair.mine...)
		sort.Strings(got)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: %v, the schema's is %v", pair.definition, got, want)
		}
	}
}

func tooManyServers() []string {
	out := make([]string, 0, maxBootstrapServers+1)
	for i := 0; i <= maxBootstrapServers; i++ {
		out = append(out, "broker-"+strings.Repeat("x", i%3+1)+itoa(i)+":9092")
	}
	return out
}
