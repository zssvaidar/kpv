package process

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// The second bounded extension of the fixed table (#25): the connectivity
// probe's four docker runs. Their argument lists are templates with named
// slots, and this file is the only place those slots may be filled. The
// caller supplies a table name and the slot values — nothing else: no flag,
// no executable, no environment value and no other argument can reach the
// child, and only the probe script arrives on stdin. RunProbe validates
// every slot here, inside process, before anything starts: the image tag
// and the container name against their exact patterns, the build context
// and the env file as absolute, clean, existing paths of the right kind.
// Then it substitutes and runs exactly as Run does, through the same
// execute core (group kill on ctx end, caps, kinds), in "/" as Run does.
// Like RunCompose it answers the captured stdout and retained stderr on
// failure too, because the probe's own answer is the JSON its container
// wrote and its diagnosis is what the container said on stderr.

// The probe entries' template slots. Each must appear as a whole argument
// at most once in an entry's argument list, and the entry's own slots are
// exactly the ones it needs: substituteProbe refuses any other shape rather
// than guess.
const (
	tagSlot       = "{tag}"
	contextSlot   = "{context}"
	containerSlot = "{container}"
	envFileSlot   = "{envfile}"
)

// probeSlots is every slot a probe entry may hold, so Run can refuse a
// template before anything starts and substituteProbe can refuse an
// unfilled one.
var probeSlots = []string{tagSlot, contextSlot, containerSlot, envFileSlot}

// maxProbePathLength caps a path before it reaches an argument list. The
// probe's own paths are a plain name in the agent's private scratch
// directory, far inside this; the cap is what keeps an unbounded value from
// reaching a child even if a later caller builds the path differently.
// Builder-pinned (#25, probe/CLAUDE.md).
const maxProbePathLength = 4096

// probeTagPrefix and probeContainerPrefix are the fixed starts of the two
// names, and probeHexDigits how many lowercase hex digits follow. The tag
// is the probe image's content hash, the container name twelve bytes of
// crypto/rand from internal/probe: neither carries a single byte of user
// input, and this package checks that rather than trusting it.
const (
	probeTagPrefix       = "kpv-probe:"
	probeContainerPrefix = "kpv-probe-"
	probeHexDigits       = 12
)

// ProbeSlots are the values the probe entries' slots take. A field an entry
// does not have a slot for is ignored; a slot with no value, or a value that
// is not exactly its shape, is KindInvalidArgument before anything starts.
type ProbeSlots struct {
	// Tag is the probe image's tag, kpv-probe:<12 lowercase hex>.
	Tag string
	// Context is the build context: an absolute, clean, existing directory.
	Context string
	// Container is the probe container's name, kpv-probe-<12 lowercase hex>.
	Container string
	// EnvFile is the credential env file: an absolute, clean, existing
	// regular file.
	EnvFile string
}

// RunProbe runs name — DockerBuildProbe, DockerInspectProbe,
// DockerRunProbe or DockerRemoveProbe and no other table entry — with its
// slots filled from slots, with the table entry's timeout, stdout cap,
// retained stderr (MaxStderr) and dockerEnv passthrough, in "/" as Run
// runs. stdin is written to the child and closed, as Run does: for
// DockerRunProbe it is the probe script the container's python3 reads, and
// the other entries take none. A refusal is KindInvalidArgument before
// anything starts. On failure the returned Output still holds what was
// captured (stdout is empty when the cap killed the run), and the error is
// the same *Error Run answers.
func RunProbe(ctx context.Context, name Name, slots ProbeSlots, stdin []byte) (Output, error) {
	args, err := probeArgs(name, slots)
	if err != nil {
		return Output{}, err
	}
	program, _ := Lookup(name)
	return execute(ctx, program, args, "/", stdin, nil)
}

// probeArgs is the validation: only the four probe entries, every slot the
// entry holds filled with a value of exactly its shape, each slot at most
// once, and no slot left unfilled. It answers the argument list only; the
// caller re-looks-up its entry, found whenever this answers a nil error, so
// no Program is built here.
func probeArgs(name Name, slots ProbeSlots) ([]string, error) {
	if name != DockerBuildProbe && name != DockerInspectProbe && name != DockerRunProbe && name != DockerRemoveProbe {
		return nil, &Error{Kind: KindInvalidArgument}
	}
	program, found := Lookup(name)
	if !found {
		return nil, &Error{Kind: KindInvalidArgument}
	}
	values := map[string]string{}
	for _, slot := range probeSlots {
		if !holdsSlot(program.args, slot) {
			continue
		}
		switch slot {
		case tagSlot:
			if !validProbeName(slots.Tag, probeTagPrefix) {
				return nil, refusedProbe(program)
			}
			values[slot] = slots.Tag
		case contextSlot:
			if !validProbePath(slots.Context, true) {
				return nil, refusedProbe(program)
			}
			values[slot] = slots.Context
		case containerSlot:
			if !validProbeName(slots.Container, probeContainerPrefix) {
				return nil, refusedProbe(program)
			}
			values[slot] = slots.Container
		case envFileSlot:
			if !validProbePath(slots.EnvFile, false) {
				return nil, refusedProbe(program)
			}
			values[slot] = slots.EnvFile
		}
	}
	args, ok := substituteProbe(program.args, values)
	if !ok {
		return nil, refusedProbe(program)
	}
	return args, nil
}

// refusedProbe is the one refusal probeArgs answers, naming the executable
// the table gives and never a slot value.
func refusedProbe(program Program) error {
	return &Error{Kind: KindInvalidArgument, Program: program.executable}
}

// holdsSlot reports whether the template holds slot as a whole argument.
func holdsSlot(template []string, slot string) bool {
	for _, arg := range template {
		if arg == slot {
			return true
		}
	}
	return false
}

// validProbeName is prefix followed by exactly probeHexDigits lowercase hex
// digits, written out so no pattern engine decides what reaches an
// argument. The fixed prefix is what refuses a leading dash (a flag-shaped
// value) and every separator a path or another image would need.
func validProbeName(value, prefix string) bool {
	if len(value) != len(prefix)+probeHexDigits || !strings.HasPrefix(value, prefix) {
		return false
	}
	for i := len(prefix); i < len(value); i++ {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// validProbePath is the rule for the two paths that become arguments:
// absolute, clean (so no "." or ".." segment is left to resolve), within the
// length cap, holding no NUL, and on disk as the kind of file the entry
// needs — a directory for a build context, a regular file for an env file.
// It is this package's os.Stat, the one RunCompose's directory check
// already uses (the boundary allowlist in
// internal/projectfs/boundary_test.go, with the reason there): it reads a
// description only and opens nothing.
func validProbePath(path string, directory bool) bool {
	if path == "" || len(path) > maxProbePathLength || strings.ContainsRune(path, 0) {
		return false
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	if directory {
		return info.IsDir()
	}
	return info.Mode().IsRegular()
}

// substituteProbe replaces each slot argument of the template with its
// value. A slot the caller has no value for, a slot that appears twice and
// a slot left in the list are all refused: an entry point may fill the
// slots the table declares, never invent one, and never hand a child a
// literal slot.
func substituteProbe(template []string, values map[string]string) ([]string, bool) {
	args := make([]string, len(template))
	filled := 0
	for i, arg := range template {
		value, isSlot := values[arg]
		switch {
		case isSlot:
			args[i] = value
			filled++
		case templateSlot(arg):
			return nil, false
		default:
			args[i] = arg
		}
	}
	return args, filled == len(values)
}

// templateSlot reports whether an argument is one of the table's template
// slots, which only this file and compose.go may fill. Run refuses an entry
// holding one, so no slot is ever executed literally.
func templateSlot(arg string) bool {
	if arg == projectSlot || arg == networkSlot {
		return true
	}
	for _, slot := range probeSlots {
		if arg == slot {
			return true
		}
	}
	return false
}
