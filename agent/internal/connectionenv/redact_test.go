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
