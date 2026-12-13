package connectionenv

import (
	"sort"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

// Redact replaces every resolved credential value of plan's connections
// in text with [redacted] (#32): deploy runs it over captured build
// output before that output is returned or logged, so no credential the
// mapping resolved can appear in either. The values are the ones this
// package already resolved for the pipeline's .env, taken a second time
// from the same store and the same Variables rule, so what was written
// is exactly what is redacted:
//
//   - the SASL password and username values themselves;
//   - each TLS variable's value (the base64 the runtime reads), and the
//     PEM texts behind them — a CA or client certificate text and the
//     client key's text beside its base64.
//
// A block naming no connection contributes nothing: a value the user set
// by hand in .env is not one this package resolved. A connection the
// store no longer has, or a record Variables refuses, contributes
// nothing either — Apply has already refused such a plan before deploy
// builds anything, and Redact is only called on output from a step that
// ran after a successful Apply. Values are replaced longest first, so a
// shorter value that happens to occur inside a longer one cannot leave
// the longer one's remainder behind. A trailing fragment is then
// stripped as well: when the text reaching here was cut (deploy's
// retained stderr, first process.MaxStderr bytes), a value straddling
// the cut leaves its leading bytes as the text's suffix — a proper
// prefix of some value, whole-value replacement cannot see (B1). The
// longest such suffix is removed, repeatedly, so no value or prefix of
// one remains at the end of the text; a prefix anywhere else is not at
// a cut and is left alone.
func (m *Mapping) Redact(plan Plan, text string) string {
	if text == "" {
		return text
	}
	var values []string
	for _, pair := range []struct {
		which runtimecontract.Side
		block Block
	}{
		{runtimecontract.Source, plan.Source},
		{runtimecontract.Destination, plan.Destination},
	} {
		if pair.block.Connection == "" {
			continue
		}
		connection, found := m.store.Get(pair.block.Connection)
		if !found {
			continue
		}
		set, err := Variables(pair.which, connection)
		if err != nil {
			continue
		}
		names, ok := namesOf(pair.which)
		if !ok {
			continue
		}
		values = append(values, credentialValues(set, []string{
			names.saslUsername, names.saslPassword,
			names.tlsCACertificate, names.tlsClientCertificate, names.tlsClientKey,
		})...)
		for _, pemText := range []string{
			connection.TLSCACertificate, connection.TLSClientCertificate, rawCredential(connection.TLSClientKey),
		} {
			if pemText != "" {
				values = append(values, pemText)
			}
		}
	}
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	for _, value := range values {
		text = strings.ReplaceAll(text, value, "[redacted]")
	}
	for {
		longest := 0
		for _, value := range values {
			if k := trailingPrefixLength(text, value); k > longest {
				longest = k
			}
		}
		if longest == 0 {
			break
		}
		text = text[:len(text)-longest]
	}
	return text
}

// trailingPrefixLength is the length of the longest proper prefix of
// value that is a suffix of text, or 0 when there is none. A whole
// value (k == len(value)) is excluded: those were replaced above.
func trailingPrefixLength(text, value string) int {
	limit := min(len(value)-1, len(text))
	for k := limit; k >= 1; k-- {
		if strings.HasSuffix(text, value[:k]) {
			return k
		}
	}
	return 0
}
