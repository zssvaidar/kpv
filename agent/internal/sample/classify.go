package sample

import (
	"context"
	"errors"
	"strings"
)

// classify maps a Kafka client failure during the connect or metadata phase
// (or a stream failure while consuming) onto the sample error kinds, by the
// failure's text, because franz-go reports broker and dial failures as error
// strings rather than typed kinds. The texts it matches are franz-go
// v1.22.3's and the standard library's, each pinned by a case in
// classify_test.go; sample/CLAUDE.md records which of them were captured
// live against a broker and which are recorded-only. The underlying text
// itself never leaves classify: an *Error carries only the kind.
func classify(err error) ErrorKind {
	if err == nil {
		return KindIO
	}
	// The specific kinds are matched before the deadline below: a dial
	// failure the client retried until its context ended still names its
	// cause in the text, and that cause is the honest kind.
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "unknown_topic_or_partition"),
		strings.Contains(text, "does not host this topic-partition"),
		strings.Contains(text, "unknown topic"):
		return KindTopicMissing
	case strings.Contains(text, "advertised"):
		return KindAdvertisedListener
	case isAuthText(text):
		return KindAuth
	case isTLSText(text):
		return KindTLS
	case isDNSText(text):
		return KindDNS
	case errors.Is(err, context.DeadlineExceeded),
		strings.Contains(text, "context deadline exceeded"),
		strings.Contains(text, "i/o timeout"),
		strings.Contains(text, "timed out"),
		strings.Contains(text, "deadline exceeded"),
		strings.Contains(text, "connection refused"):
		// A refused or unreachable broker during the connect phase is
		// reported as this phase's timeout, there being no closer kind in
		// the schema: the sampler waited for a broker and none answered
		// within the deadline the phase allows.
		return KindTimeout
	default:
		return KindIO
	}
}

func isAuthText(text string) bool {
	return strings.Contains(text, "sasl") && strings.Contains(text, "auth") ||
		strings.Contains(text, "authentication failed") ||
		strings.Contains(text, "invalid username") ||
		strings.Contains(text, "invalid password") ||
		strings.Contains(text, "unable to authenticate")
}

func isTLSText(text string) bool {
	return strings.Contains(text, "tls:") ||
		strings.Contains(text, "x509:") ||
		strings.Contains(text, "certificate") ||
		strings.Contains(text, "tls handshake") ||
		strings.Contains(text, "handshake failure") ||
		strings.Contains(text, "first record does not look like a tls handshake") ||
		// franz-go's own words, captured live against the harness's
		// PLAINTEXT listener (sample/CLAUDE.md): a TLS dial to a broker
		// that expected plaintext closes exactly like this.
		strings.Contains(text, "using tls when the broker is not expecting it") ||
		strings.Contains(text, "is tls misconfigured")
}

func isDNSText(text string) bool {
	return strings.Contains(text, "no such host") ||
		strings.Contains(text, "server misbehaving") ||
		strings.Contains(text, "name resolution") ||
		strings.Contains(text, "dns")
}
