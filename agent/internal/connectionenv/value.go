package connectionenv

import (
	"encoding/base64"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/secrets"
)

// The two functions below are the only callers of secrets.Reveal in this
// package (source_test.go holds that). Each takes a credential apart only as
// far as it must -- to see whether it fits in one variable, and to encode it
// -- and returns a Kind or another Secret, never the value itself. Everything
// else here carries a credential as a secrets.Secret, which the .env write
// is the next and last reader of.

// secretValue is oneVariableValue and the schema's length limit for a
// credential. It answers the reason it may not be written, which names no
// value, or "".
func secretValue(secret secrets.Secret, limit int) string {
	value := secret.Reveal()
	if problem := oneVariableValue(value); problem != "" {
		return problem
	}
	if limit > 0 && utf8.RuneCountInString(value) > limit {
		return "the value is longer than the schema allows"
	}
	return ""
}

// secretPEM is pemValue for a credential: the PEM text of a client key, whose
// own line feeds are what the base64 below is for.
func secretPEM(secret secrets.Secret, limit int) string {
	return pemValue(secret.Reveal(), limit)
}

// base64Secret is the credential's PEM text as the table's base64: standard
// alphabet, padded, over the exact text, line feeds included. That is why a
// PEM field travels as a variable at all, since the .env write refuses a
// value holding a line feed.
func base64Secret(secret secrets.Secret) secrets.Secret {
	return secrets.NewSecret(base64Text(secret.Reveal()))
}

// credentialValues is every value of pick that set holds, revealed for
// redaction (redact.go): the caller replaces occurrences of these in text
// that must not carry a credential, and holds nothing else of them. A
// value absent from set contributes nothing, and an empty one never
// reaches a replacer.
func credentialValues(set map[string]secrets.Secret, pick []string) []string {
	out := make([]string, 0, len(pick))
	for _, name := range pick {
		if value, written := set[name]; written {
			if revealed := value.Reveal(); revealed != "" {
				out = append(out, revealed)
			}
		}
	}
	return out
}

// rawCredential is a credential secret's exact text, for redaction: a PEM
// key travels in a variable as base64, but its text is a credential beside
// the encoding wherever both could be echoed.
func rawCredential(secret *secrets.Secret) string {
	if secret == nil {
		return ""
	}
	return secret.Reveal()
}

// secretIsEmpty reports whether a value holds nothing, without the caller
// taking the value apart itself.
func secretIsEmpty(secret secrets.Secret) bool {
	return secret.Reveal() == ""
}

// base64Text is the same encoding for a PEM field that is not a credential.
func base64Text(text string) string {
	return base64.StdEncoding.EncodeToString([]byte(text))
}
