# internal/process

The one package in the agent that may start a process (#37). The package
comment in `process.go` gives the reasons; these are the rules, and
`internal/projectfs/boundary_test.go` holds the module-wide half of them.

## Adding a program (#38, #39, #51)

What a later issue may change, and nothing else:

- `programs.go`: a `Name` constant and its entry in `programs`, built with
  `newProgram`. `TestEveryProgramInTheTableIsWellFormed` (`programs_test.go`)
  refuses an empty name, a `/` or `\`, a shell name or `-c` from the boundary
  test's `bannedLiterals` (read from that file, so the lists cannot drift),
  and a timeout or stdout cap of zero or less. The value may not be
  `pythonParser`: `TestLookupAnswersOnlyTableEntries` looks it up as the name
  the table lacks, which is why #38's is `python3Parser`
- `processImporters` in `internal/projectfs/boundary_test.go`: the package
  that calls `Run` with that `Name`, and the reason. `internal/httpapi` is
  never on it (`internal/httpapi/source_test.go` bans the import beside
  `os/exec`)

Leave `Run` (`process.go`), `group_*.go` and the allowlists in
`boundary_test.go` (`processAllowance`, `processImportAllowlist`,
`processObjectAllowlist`, `cmdSelections`) alone. #37 took four QA rounds to
close every route around them; a program needs none of them changed. A cap on
concurrent children is #94, job objects on Windows #95. (#32 is the one
landed exception, reviewed as a security change: `RunCompose` beside
`Run`, both over the shared `execute` core, with the boundary updates
its reasons state in `boundary_test.go`.)

## What the scans do not see

These are held by review, not by a test, so a change here must not rely on
them:

- the meaning of `Run`'s own body. An edit there that reads the executable
  from `ctx.Value` or `os.Getenv` passes every scan; the property "nothing is
  taken from the caller" is true of the shipped `Run` only
- `go.mod`: a `require` or `replace` onto code outside `agent/` is not
  scanned (vendored code and a nested module inside `agent/` are). No test
  pins `go.mod`
- a string built at run time (`string([]byte{'s','h'})`) is not a literal, so
  the literal ban misses it; a child's arguments come only from the table
- the non-unix file set is type checked against the standard library of the
  platform the test runs on, not Windows'; `GOOS=windows go vet` covers the
  rest

## The rules the boundary test holds

- only this package's non-test files may import `os/exec` or `syscall`,
  through the one `processAllowance` entry, which fails as stale if this
  package stops importing `os/exec`. `exec.Command`, `os.StartProcess`,
  `syscall.Exec`, `ForkExec`, `StartProcess`, `CreateProcess`, every
  `golang.org/x/sys` import and every shell or `-c` string stay banned here
  too
- names are resolved through each file's imports, and `os`, `os/exec`,
  `syscall`, `path/filepath`, `io/ioutil` and `io/fs` may not be imported
  under another name (renamed, `.` or `_`) anywhere in the module. A
  reference is banned, called or not (`var f = os.StartProcess`). A string is
  compared unquoted (`"\x2dc"` is `-c`) and folded through `+` and string
  constants. `TestTheCommandScanCatchesEveryPlantedViolation` plants each
- a file here carries no build constraint, `//go:build unix` or
  `//go:build !unix`, and nothing else (no other tag, no `// +build`, no
  `_<GOOS>` or `_<GOARCH>` file name). Both file sets are type checked
  (`processTypeViolations`) against allowlists rather than bans:
  - imports: only `processImportAllowlist`, so `reflect`, `unsafe`, `plugin`
    and `"C"` fail by being absent. No type parameter, generic type or
    instantiation
  - names of `os`, `os/exec` and `syscall`: only `processObjectAllowlist`
  - `exec.CommandContext` appears once, as the callee of a call, in
    `execute` (process.go), the one core `Run` and `RunCompose` share
    since #32 — `runnerFunction` in the boundary test names it now, with
    the reason there. Every `*exec.Cmd` and every use of `exec.Cmd` is
    inside `execute`; no expression has type `exec.Cmd` (no literal,
    copy, dereference or `new(exec.Cmd)`). Of the command it selects only
    `cmdSelections`, `Start` and `Wait` only as a callee, `Cancel` only as
    an assignment's target. `os.Stat` is on `processObjectAllowlist` for
    `RunCompose`'s directory validation alone (shared by
    `RunComposeFollowing`), and `internal/process` is
    on the filesystem scan's allowed map for that one Stat; both state
    their reason in `boundary_test.go`
  - nothing made in `execute` leaves it: the package's one function literal is
    the command's `Cancel`. No package-level variable can hold a function
    (func, chan, pointer or non-`error` interface), is written after its
    declaration, or has its address taken
  - a file that does not type check fails.
    `TestTheTypedProcessScanCatchesEveryPlantedRoute` and
    `TestTheTypedProcessScanCatchesEveryRoundFourRoute` plant each route QA
    found
- module-wide, `TestNoFileInTheModuleReachesAProcessAnotherWay` refuses, in
  every file test files included, `import "C"`, `net/http/cgi` and `plugin`;
  in non-test files `go/build` and `go/importer`; and any non-Go source the
  go command would build (`.s`, `.c`, `.h`, `.syso`, ...; the list is in the
  test). The syntax scans read every `.go` file whatever its constraint
- `TestEveryPackageTheGoCommandBuildsIsScanned` refuses a `testdata` or
  `.`-prefixed directory holding a `.go` file and any symlink to a directory,
  which the walks skip, then cross-checks `go list -deps -test ./...` against
  what they read. `TestTheWalkRefusesEveryPlantedHidingPlace` plants each
- this package imports no other agent package (`source_test.go`)

## Programs and `Run`

- `Run(ctx, program, stdin)` runs only a `Program`, whose fields are
  unexported. A `Program` is built only in `newProgram`: a literal (typed, or
  with the type left out, `programs_types_test.go`), `new(Program)`, a
  `Program` variable or a field assignment anywhere else fails
  `TestOnlyProgramsGoBuildsAProgram` (`source_test.go`). The zero `Program`,
  the only one another package can write, is `invalidProgram` and starts
  nothing. #51's four entries, for `internal/prereq`, each
  with fixed arguments, a stdout cap of 4 KiB and a timeout:
  - `DockerInfo`: `docker info --format {{.ServerVersion}}`, 5 s
  - `DockerComposeVersion`: `docker compose version`, 5 s
  - `Python3Version`: `python3 --version`, 3 s
  - `NodeVersion`: `node --version`, 3 s

  The two docker entries pass through `HOME`, `DOCKER_HOST`, `DOCKER_CONFIG`
  and `DOCKER_CONTEXT`; the other two pass through nothing but `PATH`

  #38 adds `PythonParser` (value `python3Parser`): `python3 -I -`, nothing
  but `PATH`, 10 s and 8 MiB of stdout, for `internal/pythonparser`, which
  hands it to `parser.SidecarScript`; the script and the source arrive on
  stdin

  #39 adds `NodeParser` (value `nodeParser`): `node --input-type=module -`
  (an ES module read from stdin), nothing but `PATH`, 10 s and 8 MiB of
  stdout, for `internal/tsparser`, the same way. No flag evaluates a string or
  loads a file (`-e`, `--eval`, `-p`, `--print`, `-r`, `--require`,
  `--import`)

  #29 adds `PythonCode` (value `pythonCustomCode`): `python3 -I -B -`, and
  `NodeCode` (value `nodeCustomCode`): `node --input-type=module -`, both for
  `internal/replay`, which runs a custom-code step's own file with them.
  Nothing but `PATH`, 90 s and 1 MiB of stdout. The 90 s is a backstop: the
  replay's own 60 s deadline ends first. `-B` is there because this entry,
  unlike the parser's, imports the user's files: without it Python would write
  `__pycache__` into the user's project

  #32 adds `DockerComposeUp` and `DockerComposeDown`, for
  `internal/deploy`; #35 adds `DockerComposePs` beside them. They hold
  the `{project}` template slot, and `Run` refuses any template holder:
  handed one, `Run` answers `invalidProgram` before anything starts (it
  tells by the slot in the entry's arguments), so the `{project}` slot
  can be filled only by the compose entry points (see below) — never executed
  literally. All three are `docker` with `dockerEnv` passthrough and an
  8 MiB stdout cap: up is
  `compose -f generated/compose.yaml -p {project} up -d --build` with a
  10-minute timeout (a build that pulls bases legitimately takes
  minutes; builder-pinned, `deploy/CLAUDE.md`), down is the same prefix
  with `down` and 2 minutes, and ps is the same prefix with
  `ps -a --format json` and a 10-second timeout (the parser sidecar
  scale; its captured stdout is the runtime-status derivation's input,
  `deploy/CLAUDE.md`)

  #25 adds `DockerBuildProbe`, `DockerInspectProbe`, `DockerRunProbe` and
  `DockerRemoveProbe`, for `internal/probe` (the connectivity probe), through
  `RunProbe` alone. They are `docker` with `dockerEnv` passthrough and the
  `{tag}`, `{context}`, `{container}` and `{envfile}` template slots; `Run`
  refuses them like the compose entries. Build is
  `build -t {tag} {context}` at 5 minutes (builder-pinned, a base pull can
  take minutes), inspect `image inspect --format {{.Id}} {tag}` at 30 s
  (cache check), run
  `run --rm -i --name {container} --env-file {envfile} --add-host host.docker.internal:host-gateway {tag} python3 -`
  at 45 s (a backstop behind the engine's own 30 s bound), remove
  `rm -f {container}` at 30 s. The two fixed `--add-host` arguments give the
  container the host gateway name `host.docker.internal`, as the compose file
  gives a docker-mode pipeline (#45), so the check reaches a loopback broker
  the way docker mode does. Stdout caps are 8 MiB for build and 4 KiB for
  the other three. Every slot is validated inside this package before
  anything starts: `{tag}` is exactly `kpv-probe:<12 lowercase hex>`,
  `{container}` exactly `kpv-probe-<12 lowercase hex>`, `{context}` is an
  absolute, clean, existing directory and `{envfile}` an absolute, clean,
  existing regular file, each capped at 4096 bytes; a missing, extra or
  repeated slot is `invalidArgument`, and no other argument, executable or
  environment value can enter. The run's script arrives on stdin. Like
  `RunCompose`, it answers captured stdout and retained stderr on failure too,
  because the probe's own answer is that JSON and its diagnosis is retained
  stderr; `probeArgs` and `substituteProbe` (`probe.go`) do the validation and
  substitution here, and nothing is filled by the caller

  #34 adds `DockerComposeLogs`, the fourth compose entry, for deploy's
  container log follower: `compose -f generated/compose.yaml -p
{project} logs --follow --no-color --no-log-prefix --tail=0`, the
  same `docker` and `dockerEnv` passthrough, a **24-hour** timeout as a
  lifetime safety bound, `Limits.Follow` true and an 8 MiB `MaxStdout`
  kept positive only because the table check requires one. Follow mode
  makes stdout a discard writer that is never capped and never triggers
  `outputTooLarge`; lines reach the sink through the `lineWriter` and
  stderr keeps its usual `retainedBuffer` first 64 KiB. Compose merges
  the containers' stdout and stderr onto its own stdout, so every
  delivered line is `StreamStdout` (probed; `deploy/CLAUDE.md`). `Run`
  refuses it like the other template entries, and `RunCompose` /
  `RunComposeStreaming` refuse it by name before anything starts

  #45 adds `DockerRemoveNetwork` (value `dockerRemoveNetwork`):
  `docker network rm -f {network}` with `dockerEnv` passthrough, a 30 s
  timeout and a 4 KiB stdout cap, for `internal/deploy`. Its one entry point
  is `RemoveProjectNetwork(ctx, project)` (compose.go): it validates
  `project` as `composeArgs` does and fills the one `{network}` slot with
  `<project>-net` (`ProjectNetworkSuffix`, the network name the compose
  template's docker mode spells out), runs from `/` and otherwise behaves as
  `Run`. A bad project, a missing entry or a wrong slot count is
  `invalidArgument` before anything starts. Docker answers 0 when the network
  is absent or was removed and refuses, removing nothing, while a container
  still uses it. `internal/deploy` is on `processImporters` for
  `RemoveProjectNetwork` too

- `ForTest(executable, args, env, limits)` (`fortest.go`) is the only way to
  build an arbitrary `Program`; the boundary test fails if any non-test file
  but `fortest.go` names it. Tests run the test binary again through it:
  `TestMain` hands a run whose first argument is the fake's marker to the
  fake (`fake_test.go` here, `internal/parser/fake_test.go`)
- `RunCompose(ctx, name, project, dir)` (compose.go, #32) is one of the
  three compose entry points besides `Run` (`RunProbe` and
  `RemoveProjectNetwork` are their own entry points), and only
  `DockerComposeUp`, `DockerComposeDown` or `DockerComposePs` may name it —
  any other name, `DockerComposeLogs` included, is `invalidArgument` before
  anything starts. It validates
  inside this
  package, before starting anything: `project` against
  `^[a-z0-9][a-z0-9_-]*$` capped at 64 bytes (the leading-dash and
  separator shapes a flag injection or a path would need are refused by
  the first-byte rule), and `dir` absolute, existing and a directory
  (the one `os.Stat`). It substitutes the template's one `{project}`
  whole argument — a template with no slot or two is refused — sets
  `cmd.Dir` to `dir` (where `Run` sets `/`), writes no stdin, and then
  behaves exactly as `Run` through the shared `execute` core: same
  timeout, caps, group kill and kinds. The one declared difference
  besides the directory: it answers the captured stdout and retained
  stderr on failure too (`execute` captures them either way; `Run`
  discards them on failure, as it always has), because deploy's report
  is built from a failed build's output. No caller-chosen flag,
  executable, environment value or further argument reaches the child:
  the project is the only substitution, validated here. `Run`'s own
  contract is unchanged; `internal/deploy` is on `processImporters`
  for this entry point, `RunComposeStreaming` and `RunComposeFollowing`
- `RunComposeStreaming(ctx, name, project, dir, sink)` (compose.go +
  stream.go, #32 slice 2) is `RunCompose` with a line sink: up and
  down only (ps is `invalidArgument` here, captured through
  `RunCompose` and never streamed), the same `composeArgs` validation (a nil sink is
  `invalidArgument` before anything starts), and the same shared
  `execute` core — still the one `exec.CommandContext` in the package,
  so no boundary allowlist gained an entry. What streaming adds is
  only delivery: `execute` wraps its two existing writers (the capped
  stdout buffer, the retained stderr buffer) in `lineWriter`s that
  forward every byte to them unchanged and additionally hand each
  completed line to `sink(stream, line)` — no newline, a trailing
  carriage return dropped with it, a partial final line flushed when
  the run ends, one line's held bytes capped at 1 MiB inside the
  writer (the rest is counted by the underlying writers and dropped).
  The stdout byte cap is counted in the underlying `cappedBuffer`
  before the sink sees anything, and its overflow stops delivery with
  the partial line dropped, exactly as the capture is discarded;
  timeouts, group kill and error kinds are the core's, shared. The
  sink contract is on `LineSink`: concurrent across streams, never
  blocking — a blocked sink is pipe backpressure on the child.
  `RunCompose` passing a nil sink takes the pre-existing path
  untouched, and `Run` byte for byte is unchanged
- `RunComposeFollowing(ctx, project, dir, sink)` (compose.go, #34) is
  the `DockerComposeLogs` entry's only entry point: the same project and
  directory validation and shared `execute` core, a nil sink is
  `invalidArgument` before anything starts, stdout is delivered linewise
  and discarded (follow mode, no cap kill), stderr is retained as
  usual, and the run ends on process exit, the 24-hour timeout or the
  context (deploy cancels it). Compose merges the containers' stdout and
  stderr onto its own stdout, so delivered lines are `StreamStdout`;
  the fake-docker tests also exercise stderr delivery for the error path.
  The sink contract is `LineSink`'s: concurrent across streams, never
  blocking
- `RunProbe(ctx, name, slots, stdin)` (probe.go, #25) is its own
  entry point besides `Run` and the three compose ones: only the four probe entries may name it, any
  other name is `invalidArgument` before anything starts. It validates every
  slot the entry holds (and refuses a slot an entry does not hold, or an
  unfilled one) inside this package, substitutes the template's whole
  arguments, runs in `/` with `Run`'s timeout, caps, environment passthrough,
  group kill and kinds, and writes `stdin` (the probe script) then closes it.
  `internal/probe` is on `processImporters` for this entry point alone; it
  accepts `RunProbe`'s four entries (and `process.KindOf`), never `Run`,
  `RunCompose`, `RunComposeStreaming`, `RunComposeFollowing` or `ForTest`
- `Run` takes nothing else from its caller. Input reaches the child only as
  `stdin`, written and then closed; a child that exits 0 without reading it
  succeeds
- the executable is looked up on `PATH` on every call. A name found only
  through a relative `PATH` entry (the current directory included), or a
  relative path, is `notFound` and nothing is started
- the child's environment is exactly `PATH` plus the program's listed names
  that the agent has set; its working directory is `/`
- every run is bounded: the program's timeout or the context's deadline,
  whichever is first (`timedOut`; canceled before its deadline is
  `canceled`), the stdout cap (one byte more kills the child:
  `outputTooLarge`, no stdout returned), and `MaxStderr` (64 KiB) of stderr
  kept with `StderrTruncated`; more is read and dropped, never blocking the
  child
- the child leads its own process group (`group_unix.go`), killed when the
  context ends and again after every `Run`, so a grandchild in it never
  outlives the run. `WaitDelay` (250 ms) bounds the wait for pipes an escaped
  grandchild holds
- off unix (`group_other.go`) `Run` answers `unsupported` and starts nothing.
  Only `run_test.go` and `fake_test.go` are unix-only; `GOOS=windows go vet`
  and `GOOS=darwin go vet` pass
- every error is a `*process.Error` with a `Kind`: `invalidProgram`,
  `notFound`, `exited` (with `ExitCode`), `signaled` (with `Signal`, the OS's
  description such as `terminated`, not `SIGTERM`), `timedOut`, `canceled`,
  `outputTooLarge`, `unsupported`, `startFailed`, and `invalidArgument`
  (RunCompose's project/ directory refusal and RunProbe's slot refusal, both
  before anything starts; `Run` never answers it). `Stderr` holds what was kept wherever a child ran
- `Run` is safe to call concurrently (`TestRunsInParallelDoNotMix` under
  `-race`)
