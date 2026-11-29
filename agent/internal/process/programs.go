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
)

// dockerEnv is what the docker entries pass through: where its
// configuration lives and which daemon it talks to.
var dockerEnv = []string{"HOME", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT"}

// programs is every program the agent may start. Each entry fixes a bare
// executable name looked up on PATH, its whole argument list, the environment
// variable names passed through from the agent, a timeout and a stdout cap.
// Nothing in a request can add to or change an entry.
//
// #38, #39 and #51 each add their own entries here, as a reviewed edit to
// this one file, with a Name constant above it. The four #51 entries are
// internal/prereq's probes; PythonParser is internal/pythonparser's (#38),
// NodeParser internal/tsparser's (#39).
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
