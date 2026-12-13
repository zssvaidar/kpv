//go:build linux && (arm || arm64 || ppc64 || ppc64le)

package projectfs

// openNoFollow is O_NOFOLLOW on this platform: the architectures whose
// kernels number it from asm-generic rather than in the older style
// nofollow_linux.go holds. See that file.
const openNoFollow = 0x8000
