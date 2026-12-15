package sample

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The texts are franz-go v1.22.3's (the kerr messages it wraps, and the
// dial and TLS errors net surfaces through it) and the standard library's,
// pinned here so a client upgrade that rewords one fails this test rather
// than quietly reclassifying it. sample/CLAUDE.md records which were also
// captured live against a broker during the recorded run.
func TestClassifyMapsFailureTextsToKinds(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want ErrorKind
	}{
		"sasl authentication failed": {
			err: recordedFailure("SASL Authentication failed."), want: KindAuth,
		},
		"dial dns": {
			err: errors.New("dial tcp: lookup kpv-nonexistent.invalid on 127.0.0.53:53: no such host"), want: KindDNS,
		},
		"tls handshake to plaintext": {
			err: errors.New("tls: first record does not look like a TLS handshake"), want: KindTLS,
		},
		"franz tls-to-plaintext, captured live": {
			err: errors.New("broker closed the connection immediately after a dial, which often happens if the client is using TLS when the broker is not expecting it: is TLS misconfigured on the client or the broker?"), want: KindTLS,
		},
		"x509 verify": {
			err: errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"), want: KindTLS,
		},
		"unknown topic": {
			err: recordedFailure("UNKNOWN_TOPIC_OR_PARTITION: This server does not host this topic-partition."), want: KindTopicMissing,
		},
		"advertised listener": {
			err: errors.New("broker advertised listener could not be dialled"), want: KindAdvertisedListener,
		},
		"context deadline": {
			err: fmt.Errorf("request: %w", context.DeadlineExceeded), want: KindTimeout,
		},
		"connection refused": {
			err: errors.New("dial tcp 127.0.0.1:1: connect: connection refused"), want: KindTimeout,
		},
		"unrelated": {
			err: errors.New("some failure nobody classified"), want: KindIO,
		},
		"nil": {
			err: nil, want: KindIO,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := classify(tc.err); got != tc.want {
				t.Errorf("classify(%v) = %s, want %s", tc.err, got, tc.want)
			}
		})
	}
}

// The classification reads only the kind out of the text: nothing a failure
// says about the broker, a username or a credential can come back in an
// Error's string.
func TestClassifyErrorsCarryNoFailureText(t *testing.T) {
	t.Parallel()
	err := &Error{Kind: classify(recordedFailure("SASL Authentication failed for user svc with password canary"))}
	if strings.Contains(err.Error(), "canary") || strings.Contains(fmt.Sprint(err), "svc") {
		t.Errorf("error text %q carries the failure's words", err.Error())
	}
}
