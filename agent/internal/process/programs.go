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
	// DockerBuildProbe builds the connectivity probe's image once per agent
	// session (#25): docker build with the validated {tag} and {context}
	// slots (probe.go). The context is a directory of two files the agent
	// itself wrote in its private scratch directory.
	DockerBuildProbe Name = "dockerBuildProbe"
	// DockerInspectProbe asks whether the connectivity probe's image is
	// already present (#25): docker image inspect with the validated {tag}
	// slot. An exit of 0 is a cache hit, so the build is skipped.
	DockerInspectProbe Name = "dockerInspectProbe"
	// DockerRunProbe runs one connectivity probe (#25): docker run --rm -i
	// with the validated {container}, {envfile} and {tag} slots, the
	// probe's Python program arriving on stdin as the parser sidecars'
	// scripts do. The two fixed --add-host arguments give the container the
	// name host.docker.internal for Docker's host gateway, as the generated
	// compose.yaml gives a docker-mode pipeline (#45): the check reaches a
	// loopback broker the way docker mode does. Nothing from a request
	// reaches them.
	DockerRunProbe Name = "dockerRunProbe"
	// DockerRemoveProbe forces a probe container away (#25): docker rm -f
	// with the same validated {container} slot. It is the probe's
	// best-effort guarantee that no container outlives a run that timed
	// out or was interrupted, never a user operation of its own.
	DockerRemoveProbe Name = "dockerRemoveProbe"
	// DockerComposeLogs follows a project's container logs (#34): docker
	// compose logs with the generated file, the validated {project} slot
	// and --follow. Deploy owns one follower per pipeline location for
	// the life of a successful up.
	DockerComposeLogs Name = "dockerComposeLogs"
	// DockerRemoveNetwork removes the bridge network a docker-mode deploy
	// of a pipeline left behind once it runs in host mode (#45): docker
	// network rm -f with the {network} slot, filled only by
	// RemoveProjectNetwork (compose.go) with <project>-net. Docker refuses
	// while a container still uses the network, so it never cuts one off.
	DockerRemoveNetwork Name = "dockerRemoveNetwork"
	// PythonCode runs a custom-code step's Python file for one message of a
	// local replay (#29): python3 in isolated mode reading its program from
	// stdin, where internal/replay writes its embedded script and then the
	// call carrying the message.
	PythonCode Name = "pythonCustomCode"
	// NodeCode runs a custom-code step's TypeScript file the same way (#29):
	// node reading an ES module from stdin.
	NodeCode Name = "nodeCustomCode"
)

// dockerEnv is what the docker entries pass through: where its
// configuration lives and which daemon it talks to.
var dockerEnv = []string{"HOME", "DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CONTEXT"}

// programs is every program the agent may start. Each entry fixes a bare
// executable name looked up on PATH, its whole argument list, the environment
// variable names passed through from the agent, a timeout and a stdout cap.
// Nothing in a request can add to or change an entry.
//
// #38, #39, #51, #32, #35, #34, #25, #29 and #45 each add their own entries here, as
// a reviewed edit to this one file, with a Name constant above it. The four
// #51 entries are internal/prereq's probes; PythonParser is
// internal/pythonparser's (#38), NodeParser internal/tsparser's (#39); the
// four DockerCompose entries are internal/deploy's (#32, #35, #34), the
// only entries with a {project} slot: up, down and ps run only through
// RunCompose (up and down also through RunComposeStreaming) and logs only
// through RunComposeFollowing (compose.go); the four DockerProbe entries are internal/probe's (#25), with the {tag},
// {context}, {container} and {envfile} slots, run only through RunProbe
// (probe.go); PythonCode and NodeCode are internal/replay's (#29);
// DockerRemoveNetwork is internal/deploy's (#45), with the {network} slot,
// run only through RemoveProjectNetwork (compose.go). Run refuses
// every entry holding a slot, so a slot is never executed literally.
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
	// #25's bounds (builder-pinned, probe/CLAUDE.md): the probe image is
	// built once per agent session and pulls a Python base and installs
	// one wheel, which legitimately takes minutes, so 5 minutes; an image
	// inspect is the cache check and a daemon call, so 30 s; a probe
	// run is bounded at the whole-run timeout the probe package pins
	// (30 s) and this 45-second entry bound is its backstop, never the
	// bound a caller relies on; a forced removal is a daemon call, so
	// 30 s. The build keeps the 8 MiB stdout cap the compose entries
	// have, and the inspect, run and removal the 4 KiB of the probe
	// entries: a probe answers one small JSON document, an inspect one
	// image id, and a removal one container id.
	DockerBuildProbe: newProgram("docker",
		[]string{"build", "-t", "{tag}", "{context}"}, dockerEnv,
		Limits{Timeout: 5 * time.Minute, MaxStdout: 8 << 20}),
	DockerInspectProbe: newProgram("docker",
		[]string{"image", "inspect", "--format", "{{.Id}}", "{tag}"}, dockerEnv,
		Limits{Timeout: 30 * time.Second, MaxStdout: 4 << 10}),
	DockerRunProbe: newProgram("docker",
		[]string{"run", "--rm", "-i", "--name", "{container}", "--env-file", "{envfile}", "--add-host", "host.docker.internal:host-gateway", "{tag}", "python3", "-"}, dockerEnv,
		Limits{Timeout: 45 * time.Second, MaxStdout: 4 << 10}),
	DockerRemoveProbe: newProgram("docker",
		[]string{"rm", "-f", "{container}"}, dockerEnv,
		Limits{Timeout: 30 * time.Second, MaxStdout: 4 << 10}),
	// #34's follower: --tail=0 starts at the current end of each
	// container's logs (no replay into the new generation), and Compose
	// v5.5.0 accepts it (probe recorded in deploy/CLAUDE.md). Follow mode
	// (Limits.Follow) discards stdout instead of retaining or capping it,
	// so MaxStdout is kept positive only because the table check requires
	// one; the 24-hour timeout is the follower's lifetime safety bound,
	// and cancellation by deploy is the normal end.
	DockerComposeLogs: newProgram("docker",
		[]string{"compose", "-f", "generated/compose.yaml", "-p", "{project}", "logs", "--follow", "--no-color", "--no-log-prefix", "--tail=0"}, dockerEnv,
		Limits{Timeout: 24 * time.Hour, MaxStdout: 8 << 20, Follow: true}),
	// #45's network removal: a daemon call, 30 s, and 4 KiB of stdout,
	// which holds the network's name at most.
	DockerRemoveNetwork: newProgram("docker",
		[]string{"network", "rm", "-f", "{network}"}, dockerEnv,
		Limits{Timeout: 30 * time.Second, MaxStdout: 4 << 10}),
	// #29's custom code: the replay's own 60 s deadline always ends first, so
	// the 90 s is a backstop and never the bound a caller relies on; 1 MiB
	// bounds what one step can hand back. -B keeps the interpreter from
	// writing __pycache__ into the user's project.
	PythonCode: newProgram("python3", []string{"-I", "-B", "-"}, nil,
		Limits{Timeout: 90 * time.Second, MaxStdout: 1 << 20}),
	NodeCode: newProgram("node", []string{"--input-type=module", "-"}, nil,
		Limits{Timeout: 90 * time.Second, MaxStdout: 1 << 20}),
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
