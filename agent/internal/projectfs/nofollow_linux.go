//go:build linux && (386 || amd64 || loong64 || mips || mipsle || mips64 || mips64le || riscv64 || s390x)

package projectfs

// openNoFollow is O_NOFOLLOW on this platform. See nofollow_linuxgeneric.go
// for the architectures whose kernel numbers it by a different value, and
// Path.OpenForRead for why the flag is wanted at all. nofollow_test.go holds
// it to syscall.O_NOFOLLOW on every platform the tests run on.
const openNoFollow = 0x20000
