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
// the longer one's remainder behind. The lines of a multi-line value
// are replaced too, longest first, after the whole values: when the
// text reaches here one line at a time (deploy's streaming sink), a
// PEM body or footer line is neither the whole PEM text nor a prefix
// of it, so whole-value replacement alone would publish every line
// but the first reconstructibly — each line of a multi-line value is
// therefore a redactable value in its own right, so a line echoed
// alone or behind a prefix on the same output line is replaced as
// well. A trailing fragment is then stripped as well: when the text
// reaching here was cut (deploy's retained stderr, first
// process.MaxStderr bytes), a value straddling the cut leaves its
// leading bytes as the text's suffix — a proper prefix of some value,
// whole-value replacement cannot see (B1). The longest such suffix is
// removed, repeatedly, so no value or prefix of one remains at the
// end of the text; a prefix anywhere else is not at a cut and is left
// alone. A whole-value trailing strip whose fragment itself spans
// lines runs before any replacement — a truncated multi-line
// value's complete lines are a prefix of the whole text, and
// replacing them first would break the contiguity the strip matches
// — and the strip runs again afterwards with line fragments of at
// least 8 bytes: an end-of-line fragment of a PEM line, cut or
// wrapped where the whole line no longer stands on the line, is
// stripped from the end of the text it ends. The 8-byte floor keeps
// an ordinary text
// tail that merely ends in a letter some body line happens to start
// with from being eaten a character at a time.
func (m *Mapping) Redact(plan Plan, text string) string {
	if text == "" {
		return text
	}
	return m.Redactor(plan)(text)
}

// Redactor resolves plan's credential value set once and answers the
// text redactor Redact applies. Deploy resolves one redactor when it starts
// a log follower (#34) and calls it for every line: the set is the one the
// mapping wrote at Apply time, not re-read from the store on each line, so
// changing or deleting a connection does not change what an already running
// follower redacts. The snapshot has the same limits as Redact: it covers
// the resolved credential values of the plan's source and destination
// connections (whole values, each line of a multi-line value, and a
// trailing proper prefix left by a cut), never arbitrary user-code secrets,
// and the trailing strip can remove an ordinary text suffix that happens to
// be a prefix of a credential value. The answered function is safe for
// concurrent use: it reads only the immutable slices built here.
func (m *Mapping) Redactor(plan Plan) func(string) string {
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
	// A truncated multi-line value's leading lines are a prefix of
	// the whole value, which the trailing strip below matches only
	// while they stand contiguously: strip a cut value's fragment
	// before line replacement can break it into markers. Only a
	// fragment spanning lines takes this early strip — a fragment
	// within one line (a lone BEGIN or END line reaching the sink)
	// is the line replacement's to mark [redacted], and the
	// whole-value trailing strip after replacement still removes a
	// single-line fragment left at the text's end.
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	// Each line of a multi-line value is a redactable value of its own
	// (the comment on Redact): a PEM echoed line by line reaches here a
	// body or footer line at a time, which no whole value matches.
	seen := map[string]bool{}
	var lines []string
	for _, value := range values {
		if !strings.Contains(value, "\n") {
			continue
		}
		for _, line := range strings.Split(value, "\n") {
			line = strings.TrimSpace(strings.TrimRight(line, "\r"))
			if line == "" || seen[line] {
				continue
			}
			seen[line] = true
			lines = append(lines, line)
		}
	}
	sort.Slice(lines, func(i, j int) bool { return len(lines[i]) > len(lines[j]) })
	return func(text string) string {
		if text == "" {
			return text
		}
		text = stripTrailingMultiLinePrefixes(text, values)
		for _, value := range values {
			text = strings.ReplaceAll(text, value, "[redacted]")
		}
		for _, line := range lines {
			text = strings.ReplaceAll(text, line, "[redacted]")
		}
		text = stripTrailingPrefixes(text, values, 1)
		text = stripTrailingPrefixes(text, lines, minLineFragmentBytes)
		return text
	}
}

// minLineFragmentBytes is the shortest end-of-line fragment of a
// multi-line value's line that the trailing strip removes: below it
// a text tail is likelier an ordinary word ending in a letter a body
// line starts with than a cut credential, and the fragment itself
// carries too little of the line to reconstruct anything.
const minLineFragmentBytes = 8

// stripTrailingMultiLinePrefixes repeatedly removes the longest
// suffix of text that is a proper prefix of some value and itself
// spans lines, stopping at the first longest suffix that does not.
func stripTrailingMultiLinePrefixes(text string, values []string) string {
	for {
		longest := 0
		for _, value := range values {
			if k := trailingPrefixLength(text, value); k > longest {
				longest = k
			}
		}
		if longest == 0 || !strings.Contains(text[len(text)-longest:], "\n") {
			return text
		}
		text = text[:len(text)-longest]
	}
}

// stripTrailingPrefixes repeatedly removes the longest suffix of
// text that is a proper prefix of some value of at least
// minFragment bytes, so no value or such a prefix remains at the end
// of the text.
func stripTrailingPrefixes(text string, values []string, minFragment int) string {
	for {
		longest := 0
		for _, value := range values {
			if k := trailingPrefixLength(text, value); k > longest {
				longest = k
			}
		}
		if longest < minFragment {
			return text
		}
		text = text[:len(text)-longest]
	}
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
