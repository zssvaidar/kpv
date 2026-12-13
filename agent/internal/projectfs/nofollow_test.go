//go:build unix

package projectfs

import (
	"syscall"
	"testing"
)

// The flag is written down as a number in nofollow_*.go because the agent
// may not import syscall, so this is what keeps the number right: on every
// platform the suite runs on, it is the platform's own O_NOFOLLOW.
func TestTheNoFollowFlagIsThePlatformOne(t *testing.T) {
	t.Parallel()
	if openNoFollow != syscall.O_NOFOLLOW {
		t.Fatalf("openNoFollow is %#x, but O_NOFOLLOW here is %#x", openNoFollow, syscall.O_NOFOLLOW)
	}
}
