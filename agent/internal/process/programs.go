package process

import "time"

// Name names one entry of the program table.
type Name string

// The entries of the program table.
const (
	// DockerInfo asks the Docker daemon for its server version (#51).
	DockerInfo Name = "dockerInfo"
	// DockerComposeVersion asks the Docker CLI for Compose v2's version (#51).
	DockerComposeVersion Name = "dockerComposeVersion"
	// Python3Version asks python3 for its version (#51).
	Python3Version Name = "python3Version"
	// NodeVersion asks node for its version (#51).
	NodeVersion Name = "nodeVersion"
	// PythonParser runs #38's Python parser sidecar: python3 in isolated
	// mode reading its program from stdin, where internal/parser's
	// SidecarScript writes internal/pythonparser's embedded script and then
	// the call carrying the source. Its value is not "pythonParser", the
	// name TestLookupAnswersOnlyTableEntries holds absent.
	PythonParser Name = "python3Parser"
	// NodeParser runs #39's TypeScript parser sidecar: node reading an ES
	// module from stdin, where internal/parser's SidecarScript writes
	// internal/tsparser's embedded script (acorn, then the sidecar) and then
	// the call carrying the source.
	NodeParser Name = "nodeParser"
	// DockerComposeUp brings a pipeline's Compose project up (#32): docker
	// compose with the generated file and the validated {project} slot
	// (compose.go). One call builds (the compose file's build section)
	// then starts detached.
	DockerComposeUp Name = "dockerComposeUp"
	// DockerComposeDown takes the same project down: compose down with the
	// same validated slot. Deploy's cleanup after a failed up, never a
	// user operation of its own (#33 owns that).
	DockerComposeDown Name = "dockerComposeDown"
	// DockerComposePs reads the project's container states (#35): compose
	// ps -a --format json with the same validated slot. Deploy's runtime
	// status derivation runs it; it reads only.
	DockerComposePs Name = "dockerComposePs"
)

// dockerEnv is what the docker entries pass through: where its
// configuration lives and which daemon it talks to.
var dockerEnv = []string{"HOME", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT"}

// programs is every program the agent may start. Each entry fixes a bare
// executable name looked up on PATH, its whole argument list, the environment
// variable names passed through from the agent, a timeout and a stdout cap.
// Nothing in a request can add to or change an entry.
//
// #38, #39, #51 and #32 each add their own entries here, as a reviewed edit
// to this one file, with a Name constant above it. The four #51 entries are
// internal/prereq's probes; PythonParser is internal/pythonparser's (#38),
// NodeParser internal/tsparser's (#39); the DockerCompose entries are
// internal/deploy's (#32, #35), the only entries with a {project} slot,
// run only through RunCompose (compose.go), never through Run.
// TestEveryProgramInTheTableIsWellFormed (programs_test.go) refuses an entry
// whose executable is empty, holds a / or a \, or names a shell, and one whose
// timeout or stdout cap is not positive.
var programs = map[Name]Program{
	DockerInfo: newProgram("docker", []string{"info", "--format", "{{.ServerVersion}}"}, dockerEnv,
		Limits{Timeout: 5 * time.Second, MaxStdout: 4 << 10}),
	DockerComposeVersion: newProgram("docker", []string{"compose", "version"}, dockerEnv,
		Limits{Timeout: 5 * time.Second, MaxStdout: 4 << 10}),
	Python3Version: newProgram("python3", []string{"--version"}, nil,
		Limits{Timeout: 3 * time.Second, MaxStdout: 4 << 10}),
	NodeVersion: newProgram("node", []string{"--version"}, nil,
		Limits{Timeout: 3 * time.Second, MaxStdout: 4 << 10}),
	PythonParser: newProgram("python3", []string{"-I", "-"}, nil,
		Limits{Timeout: 10 * time.Second, MaxStdout: 8 << 20}),
	NodeParser: newProgram("node", []string{"--input-type=module", "-"}, nil,
		Limits{Timeout: 10 * time.Second, MaxStdout: 8 << 20}),
	// #32's bounds (builder-pinned, deploy/CLAUDE.md): an up builds images
	// and may pull bases, which legitimately take minutes, so 10 minutes;
	// a down stops and removes, so 2 minutes. Both keep the parser-scale
	// 8 MiB stdout cap: one byte more kills the run as outputTooLarge,
	// exactly as Run's other entries behave.
	DockerComposeUp: newProgram("docker",
		[]string{"compose", "-f", "generated/compose.yaml", "-p", "{project}", "up", "-d", "--build"}, dockerEnv,
		Limits{Timeout: 10 * time.Minute, MaxStdout: 8 << 20}),
	DockerComposeDown: newProgram("docker",
		[]string{"compose", "-f", "generated/compose.yaml", "-p", "{project}", "down"}, dockerEnv,
		Limits{Timeout: 2 * time.Minute, MaxStdout: 8 << 20}),
	// #35's status read: a short read of container state, 10 s (the same
	// bound as the parser sidecars) and the same 8 MiB stdout cap.
	DockerComposePs: newProgram("docker",
		[]string{"compose", "-f", "generated/compose.yaml", "-p", "{project}", "ps", "-a", "--format", "json"}, dockerEnv,
		Limits{Timeout: 10 * time.Second, MaxStdout: 8 << 20}),
}

// Lookup answers the table's entry for name.
func Lookup(name Name) (Program, bool) {
	program, found := programs[name]
	return program, found
}

// newProgram is the one place a Program is built, for the table above and for
// ForTest. It keeps copies, so a caller's later change to a slice it passed
// changes nothing.
func newProgram(executable string, args []string, env []string, limits Limits) Program {
	return Program{
		executable: executable,
		args:       append([]string(nil), args...),
		env:        append([]string(nil), env...),
		limits:     limits,
	}
}
