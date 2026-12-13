//go:build aix

package projectfs

// openNoFollow is O_NOFOLLOW on this platform. See nofollow_linux.go.
const openNoFollow = 0x1000000
