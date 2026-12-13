//go:build solaris

package projectfs

// openNoFollow is O_NOFOLLOW on this platform. See nofollow_linux.go.
const openNoFollow = 0x20000
