package connectionenv

import (
	"encoding/base64"
	"strings"
	"testing"
)

// Redact (#32): every credential value a plan resolves — password,
// username, the TLS variables' base64 and the PEM texts behind them —
// is replaced, and nothing a block did not resolve through a connection
// is: a hand-set user value is not this package's to redact. Planted in
// one text built from the .env the mapping itself wrote, so the forms
// are the forms a build could echo.
func TestRedactReplacesEveryResolvedCredentialValue(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, saslSSL(t, "src-conn", knownPassword))
	p.create(t, plaintext("dst-conn", "broker-2:9092"))
	plan := Plan{
		Source:      Block{ID: "in", Connection: "src-conn"},
		Destination: Block{ID: "out", Connection: "dst-conn"},
	}
	if _, err := p.apply(t, plan); err != nil {
		t.Fatal(err)
	}
	env := p.env(t)
	material := testPEMs(t)
	text := strings.Join([]string{
		"password=" + knownPassword,
		"username=" + env[sourceNames(t).saslUsername],
		"ca-var=" + env[sourceNames(t).tlsCACertificate],
		"cert-var=" + env[sourceNames(t).tlsClientCertificate],
		"key-var=" + env[sourceNames(t).tlsClientKey],
		"ca-pem=" + material.certificate,
		"key-pem=" + material.key,
		"password-base64-is-not-the-variable=" + base64.StdEncoding.EncodeToString([]byte(knownPassword)),
		"plain-value=broker-2:9092",
		"hand-set=user-line-value",
	}, "\n")
	redacted := p.mapping.Redact(plan, text)
	for _, leak := range []string{
		knownPassword, env[sourceNames(t).saslUsername],
		env[sourceNames(t).tlsCACertificate], env[sourceNames(t).tlsClientCertificate],
		env[sourceNames(t).tlsClientKey], material.certificate, material.key,
	} {
		if strings.Contains(redacted, leak) {
			t.Errorf("Redact left a credential in %q", redacted[:min(len(redacted), 200)])
			break
		}
	}
	if !strings.Contains(redacted, "password=[redacted]") {
		t.Errorf("the password was not replaced with [redacted]: %q", redacted[:min(len(redacted), 200)])
	}
	// What no connection resolved stays: the destination's bootstrap
	// value and a hand-set line are not credentials this mapping holds.
	if !strings.Contains(redacted, "plain-value=broker-2:9092") || !strings.Contains(redacted, "hand-set=user-line-value") {
		t.Errorf("Redact replaced values no connection resolved:\n%s", redacted)
	}
}

// A multi-line credential (a PEM text) echoed line by line — the
// shape deploy's streaming sink sees, one line at a time — has every
// line replaced: header, body and footer alike, alone or riding
// behind a prefix on the same output line. Whole-value replacement
// alone cannot see a body line, which is neither the whole PEM nor a
// prefix of it.
func TestRedactReplacesEachLineOfAMultiLineValue(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, saslSSL(t, "src-conn", knownPassword))
	p.create(t, plaintext("dst-conn", "broker-2:9092"))
	plan := Plan{
		Source:      Block{ID: "in", Connection: "src-conn"},
		Destination: Block{ID: "out", Connection: "dst-conn"},
	}
	if _, err := p.apply(t, plan); err != nil {
		t.Fatal(err)
	}
	material := testPEMs(t)
	for _, pemText := range []string{material.certificate, material.key} {
		for _, line := range strings.Split(pemText, "\n") {
			if line == "" {
				continue
			}
			if got := p.mapping.Redact(plan, line); got != "[redacted]" {
				t.Errorf("a lone PEM line was not replaced whole: got %q, want [redacted]", got[:min(len(got), 80)])
			}
			if got := p.mapping.Redact(plan, "echoed: "+line); strings.Contains(got, line) {
				t.Errorf("a PEM line behind a prefix survived: %q", got[:min(len(got), 120)])
			}
		}
	}
}

// A credential prefix at the very end of the text — what a truncated
// capture leaves when a value straddles the cut (B1, deploy's retained
// stderr) — is stripped even though no whole value remains to match:
// single-line (the password's first 10 bytes) and multi-line (the
// first half of a PEM text) alike. A prefix in the middle of the text
// is not at a cut and stays.
func TestRedactStripsTrailingCredentialPrefixes(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, saslSSL(t, "src-conn", knownPassword))
	p.create(t, plaintext("dst-conn", "broker-2:9092"))
	plan := Plan{
		Source:      Block{ID: "in", Connection: "src-conn"},
		Destination: Block{ID: "out", Connection: "dst-conn"},
	}
	if _, err := p.apply(t, plan); err != nil {
		t.Fatal(err)
	}
	material := testPEMs(t)

	passwordPrefix := "padding\n" + knownPassword[:10]
	if got := p.mapping.Redact(plan, passwordPrefix); got != "padding\n" {
		t.Errorf("a trailing password prefix survived: got %q, want the padding alone", got)
	}
	pemFragment := "start\n" + material.certificate[:len(material.certificate)/2]
	if got := p.mapping.Redact(plan, pemFragment); got != "start\n" {
		t.Errorf("a trailing PEM fragment survived: got %q, want the lead-in alone", got[:min(len(got), 120)])
	}
	middle := knownPassword[:10] + "-not-at-the-end\nplain tail"
	if got := p.mapping.Redact(plan, middle); !strings.Contains(got, knownPassword[:10]) {
		t.Errorf("Redact stripped a mid-text prefix that no cut left there: %q", got)
	}
}

// Redactor resolves the plan's credential set once: the function it
// answers keeps redacting the values that were resolved when it was built,
// even after the store no longer holds the connection, and it agrees with
// Redact on the same text while the store still does. A follower holds one
// redactor for its whole life (#34).
func TestRedactorResolvesTheCredentialSetOnce(t *testing.T) {
	t.Parallel()
	p := newProject(t)
	p.create(t, saslSSL(t, "src-conn", knownPassword))
	p.create(t, plaintext("dst-conn", "broker-2:9092"))
	plan := Plan{
		Source:      Block{ID: "in", Connection: "src-conn"},
		Destination: Block{ID: "out", Connection: "dst-conn"},
	}
	if _, err := p.apply(t, plan); err != nil {
		t.Fatal(err)
	}
	material := testPEMs(t)
	pemBody := strings.Split(material.certificate, "\n")[1]
	text := strings.Join([]string{
		"password=" + knownPassword,
		"pem-line=" + pemBody,
		"plain=kept",
	}, "\n")
	redactor := p.mapping.Redactor(plan)
	expected := p.mapping.Redact(plan, text)
	// Drop the store's record: a fresh Redact resolves nothing now, but the
	// redactor already built still holds the resolved values.
	p.mapping.store = &oneConnection{}
	if got := redactor(text); got != expected {
		t.Errorf("Redactor differs from Redact on the same text:\ngot  %q\nwant %q", got, expected)
	}
	if got := redactor(text); strings.Contains(got, knownPassword) || strings.Contains(got, pemBody) {
		t.Errorf("the redactor built before the store changed left a credential: %q", got)
	}
	if !strings.Contains(redactor(text), "plain=kept") {
		t.Errorf("the redactor dropped ordinary text: %q", redactor(text))
	}
	if got := p.mapping.Redact(plan, knownPassword); got != knownPassword {
		t.Errorf("a fresh Redact after the store changed still redacted: %q", got)
	}
	// A trailing prefix is still stripped by the frozen redactor.
	if got := redactor("padding\n" + knownPassword[:10]); got != "padding\n" {
		t.Errorf("the frozen redactor left a trailing credential prefix: %q", got)
	}
}
