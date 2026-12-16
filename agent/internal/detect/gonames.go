package detect

import (
	"runtime"
	"strings"
)

// goBuildKnownOS and goBuildKnownArch are the OS and architecture names
// Go's build rules recognise in file names, copied from Go's
// internal/syslist (KnownOS and KnownArch), which go/build's
// Context.MatchFile consults. gonames_test.go holds both tables equal to
// the toolchain's own and holds goBuildExcluded against go/build on every
// combination of them. The table is here rather than imported from
// go/build because internal/projectfs's boundary scans refuse go/build in
// non-test files (it can run the go command).
var goBuildKnownOS = map[string]bool{
	"aix":       true,
	"android":   true,
	"darwin":    true,
	"dragonfly": true,
	"freebsd":   true,
	"hurd":      true,
	"illumos":   true,
	"ios":       true,
	"js":        true,
	"linux":     true,
	"nacl":      true,
	"netbsd":    true,
	"openbsd":   true,
	"plan9":     true,
	"solaris":   true,
	"wasip1":    true,
	"windows":   true,
	"zos":       true,
}

var goBuildKnownArch = map[string]bool{
	"386":         true,
	"amd64":       true,
	"amd64p32":    true,
	"arm":         true,
	"armbe":       true,
	"arm64":       true,
	"arm64be":     true,
	"loong64":     true,
	"mips":        true,
	"mipsle":      true,
	"mips64":      true,
	"mips64le":    true,
	"mips64p32":   true,
	"mips64p32le": true,
	"ppc":         true,
	"ppc64":       true,
	"ppc64le":     true,
	"riscv":       true,
	"riscv64":     true,
	"s390":        true,
	"s390x":       true,
	"sparc":       true,
	"sparc64":     true,
	"wasm":        true,
}

// goBuildExcluded reports whether Go's build rules exclude a .go file by
// name on this host: *_test.go, a name starting with "." or "_", and
// *_GOOS.go, *_GOARCH.go or *_GOOS_GOARCH.go for values other than this
// host's. It reproduces go/build's Context.MatchFile name rules (and its
// goodOSArchFile and matchTag for OS and architecture tags), without
// reading the file or looking at //go:build lines, which are goparser's.
func goBuildExcluded(name string) bool {
	if strings.HasSuffix(name, "_test.go") {
		return true
	}
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	stem, _, _ := strings.Cut(name, ".")
	i := strings.Index(stem, "_")
	if i < 0 {
		// Like Go, only a name with a non-empty prefix before "_" is
		// constrained: "windows.go" is not "thing_windows.go".
		return false
	}
	parts := strings.Split(stem[i:], "_")
	if n := len(parts); n > 0 && parts[n-1] == "test" {
		parts = parts[:n-1]
	}
	n := len(parts)
	if n >= 2 && goBuildKnownOS[parts[n-2]] && goBuildKnownArch[parts[n-1]] {
		return !goBuildHostTag(parts[n-2]) || !goBuildHostTag(parts[n-1])
	}
	if n >= 1 && (goBuildKnownOS[parts[n-1]] || goBuildKnownArch[parts[n-1]]) {
		return !goBuildHostTag(parts[n-1])
	}
	return false
}

// goBuildHostTag is go/build's Context.matchTag for an OS or architecture
// name in a file name: the host's own GOOS or GOARCH, plus Go's aliases.
func goBuildHostTag(tag string) bool {
	if tag == runtime.GOOS || tag == runtime.GOARCH {
		return true
	}
	switch runtime.GOOS {
	case "android":
		return tag == "linux"
	case "illumos":
		return tag == "solaris"
	case "ios":
		return tag == "darwin"
	}
	return false
}
