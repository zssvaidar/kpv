package replay

import (
	"strings"
	"testing"
)

// The frame reader against stdout no script of this package writes on its
// own: what the user's code can put there beside the answer.
func TestReadFrameTakesOneAnswerAfterTheLastNonce(t *testing.T) {
	t.Parallel()
	nonce := strings.Repeat("ab", 16)
	const ok = `{"outcome":"ok","key":null,"headers":[],"timestamp":7,"value":null}`
	for _, test := range []struct {
		name, stdout, outcome string
	}{
		{"the answer alone", nonce + ok, "ok"},
		{"output before the nonce", `{"outcome":"raised"}` + nonce + ok, "ok"},
		{"no nonce", ok, ""},
		{"nothing at all", "", ""},
		{"two nonces, the last one counts", nonce + `{"outcome":"raised"}` + nonce + ok, "ok"},
		{"a last nonce with no answer", nonce + ok + nonce, ""},
		{"trailing data is not part of the answer", nonce + ok + "printed later\n", "ok"},
		{"an answer cut short", nonce + ok[:len(ok)-1], ""},
		{"an unknown outcome", nonce + `{"outcome":"fine"}`, ""},
		{"an unknown member", nonce + `{"outcome":"dropped","extra":1}`, ""},
		{"an ok without the message", nonce + `{"outcome":"ok"}`, ""},
		{"a failure", nonce + `{"outcome":"invalidResult"}`, "invalidResult"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			frame, found := readFrame([]byte(test.stdout), nonce)
			if found != (test.outcome != "") || frame.Outcome != test.outcome {
				t.Errorf("read %q (found %t), want %q", frame.Outcome, found, test.outcome)
			}
		})
	}
}
