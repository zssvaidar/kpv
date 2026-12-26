# The Go agent

Module `github.com/zssvaidar/kpv/agent`; run `go` from this directory. Each
package under `internal/` has its own `CLAUDE.md`.

## Which package may use which

These rules are tests that read the non-test source, so breaking one fails
`go test ./...` rather than review. `cmd/agent` wires `httpapi`, `catalog`,
`connections`, `connectionenv`, `deploy`, `probe`, `workcopy`, `generated`,
`importer`, `conflicts`, `importedit` and `projectfs` together, with the
parsers as values.

- `internal/httpapi` may not import `os`, `io/fs`, `io/ioutil`,
  `path/filepath`, `embed`, `os/exec` or `internal/pipeline`, and uses only the
  `projectfs` names listed in
  `TestThisPackageUsesOnlyTheReadOnlyAndAuthorizationPartsOfProjectfs`
  (`internal/httpapi/source_test.go`)
- `internal/channel` may not import `os`, `io/fs`, `io/ioutil`, `path`,
  `path/filepath`, `os/exec`, `internal/pipeline` or `internal/httpapi`, and no
  identifier or string in it may contain token, secret, password, credential,
  authorization or bearer (`internal/channel/source_test.go`)
- `internal/codegen` imports `internal/projectfs` and `internal/pipeline` and
  nothing else in the agent, nor `os` or `path/filepath`; `internal/httpapi`,
  `internal/channel`, `internal/projectfs` and `internal/pipeline` do not
  import it (`internal/codegen/source_test.go`)
- `internal/codegen/python` (#17) imports `internal/codegen`,
  `internal/pipeline`, `internal/runtimecontract` and `internal/expression`
  and nothing else in the agent, nor `os`, `path/filepath` or
  `internal/projectfs` (`internal/codegen/python/source_test.go`): a pure
  generator, `codegen.Run` writes
- `internal/codegen/typescript` (#18) imports `internal/codegen`,
  `internal/pipeline`, `internal/runtimecontract` and `internal/expression`
  and nothing else in the agent, nor `os`, `path/filepath` or
  `internal/projectfs` (`internal/codegen/typescript/source_test.go`): a pure
  generator, `codegen.Run` writes
- `internal/codegen/golang` (#19) imports `internal/codegen`,
  `internal/pipeline`, `internal/runtimecontract` and `internal/expression`
  and nothing else in the agent, nor `os`, `path/filepath` or
  `internal/projectfs` (`internal/codegen/golang/source_test.go`): a pure
  generator, `codegen.Run` writes
- `internal/codegen/image` (#20) imports `internal/codegen`,
  `internal/pipeline` and `internal/runtimecontract` and nothing else in
  the agent, nor `os`, `path/filepath` or `internal/projectfs`
  (`internal/codegen/image/source_test.go`): a pure generator,
  `codegen.Run` writes, emitting `Dockerfile` and
  `Dockerfile.dockerignore` as a function of the model's language only
- `internal/codegen/compose` (#21) imports `internal/codegen` and
  `internal/pipeline` and nothing else in the agent, nor `os`,
  `path/filepath` or `internal/projectfs`
  (`internal/codegen/compose/source_test.go`): a pure per-instance generator,
  location-bound by `NewFor(root, directory)`, `codegen.Run` writes; its
  exported `ProjectName` is the naming helper deploy (#32) consumes and
  never re-derives
- `internal/codegen/casetest` (#17, shared with #18 and #19) imports at most
  `internal/pipeline`, `internal/runtimecontract`, `internal/expression` and
  `internal/codegen` from the agent, nor `os`, `os/exec` or `path/filepath`,
  and only `_test.go` files import it
  (`internal/codegen/casetest/source_test.go`)
- `internal/secrets` imports `internal/projectfs` and nothing else in the
  agent, nor `os` or `path/filepath`; `internal/projectfs`, `internal/pipeline`,
  `internal/codegen` and `internal/channel` do not import it
  (`internal/secrets/source_test.go`)
- `internal/gittrack` (#73) imports `internal/projectfs` and nothing else in
  the agent, nor `os`, `path/filepath`, `os/exec` or `syscall`: it reads a
  repository's index in process, never running git; `internal/projectfs`,
  `internal/pipeline`, `internal/secrets`, `internal/codegen` and
  `internal/channel` do not import it (`internal/gittrack/source_test.go`)
- `internal/manifests` (#22) imports `internal/projectfs` and nothing else in
  the agent, nor `os`, `path/filepath`, `os/exec`, `syscall` or
  `internal/process`, and logs nothing; `internal/projectfs`,
  `internal/pipeline`, `internal/codegen` and `internal/channel` do not
  import it (`internal/manifests/source_test.go`); `internal/detect`
  carries its report into #96's import service, which is its only reader
  besides its own tests
- `internal/detect` (#41) imports `internal/projectfs` and
  `internal/manifests` and nothing else in the agent, nor `os`,
  `path/filepath`, `os/exec`, `syscall` or `internal/process`, and logs
  nothing; `internal/projectfs`, `internal/manifests`, `internal/pipeline`,
  `internal/codegen`, `internal/channel` and `internal/httpapi` do not import
  it (`internal/detect/source_test.go`); #96's `internal/importer`
  serves its report over HTTP and parses the chosen candidate
- `internal/catalog` imports `internal/projectfs`, `internal/pipeline`,
  `internal/gittrack` (whose answer open and create carry) and
  `internal/secrets` (create writes the `.gitignore` block after
  `pipeline.yaml`, #74; a refusal is logged and does not fail the create) and
  nothing else in the agent, nor `os` or `path/filepath`; `internal/projectfs`,
  `internal/pipeline`, `internal/codegen`, `internal/secrets`,
  `internal/gittrack` and `internal/channel` do not import it
  (`internal/catalog/source_test.go`).
  `internal/httpapi` holds a `*catalog.Catalog` and never touches the parsed
  model it carries
- `internal/connections` imports `internal/projectfs`, `internal/secrets` and
  `internal/catalog` and nothing else in the agent, nor `os` or
  `path/filepath`; `internal/projectfs`, `internal/pipeline`,
  `internal/catalog`, `internal/codegen`, `internal/secrets` and
  `internal/channel` do not import it, and only `encodeStore` calls `Reveal`
  in this package (`internal/connections/source_test.go`; the sampler's two
  builders below are the other callers). `internal/httpapi` holds a
  `*connections.Store`
- `internal/sample` (#26) imports `internal/connections` and nothing else in
  the agent, nor `os` or `path/filepath`; no lower package imports it, and
  `internal/httpapi` holds a `*sample.Sampler` (`internal/sample/source_test.go`):
  an agent-side franz-go sampler for live messages — direct partition
  consume at latest-end, no consumer group, no commits, no file written.
  Resolved credentials are revealed only by its two client-option builders
  (`tlsConfigFor`, `saslFor`), which is the sample package's own rule, beside
  the connections store file write's
- `internal/replay` (#29) imports `internal/catalog`, `internal/expression`,
  `internal/pipeline`, `internal/process` and `internal/projectfs` and
  nothing else in the agent, nor `os`, `io/fs`, `path/filepath`, `os/exec`,
  `syscall`, `net` or `net/http`; `embed` is used only for its two
  custom-code scripts, and only `code.go` starts a process, with `PythonCode`
  and `NodeCode` only. No lower package imports it, and
  `internal/httpapi` holds the replay service (`internal/replay/source_test.go`).
  It never constructs a Kafka client, and no franz-go, Kafka or sarama name is
  reachable from it (`TestNoKafkaClientOrConsumerGroupIsReachableFromThisPackage`)
- `internal/conflicts` (#44, slice 1) imports `internal/catalog`,
  `internal/mapping`, `internal/parser`, `internal/pipeline` and
  `internal/projectfs` (the root's reason kind only) and nothing else in the
  agent, nor `os`, `io/fs`, `path/filepath`, `embed`, `os/exec`, `syscall`,
  `net` or `net/http`; no lower package imports it, `internal/workcopy`
  included, and `internal/httpapi` holds the `*conflicts.Store` and gates the
  apply with it (`internal/conflicts/source_test.go`). It writes nothing
- `internal/workcopy` (#43) imports `internal/catalog` and
  `internal/projectfs` and nothing else in the agent, nor `os` or
  `path/filepath`; no lower package imports it, and `internal/httpapi`, which
  holds a `*workcopy.Store`, names no staging method: staging is in process,
  and `internal/importedit` is the only other package that names
  `StageImported` (`internal/workcopy/source_test.go`,
  `internal/importedit/source_test.go`)
- `internal/writeback` (#97) imports `internal/mapping`, `internal/parser`
  and `internal/pipeline` and nothing else in the agent, nor `os`, `io/fs`,
  `path/filepath`, `embed`, `os/exec`, `syscall`, `net`, `plugin`,
  `go/build` or `go/importer` (`internal/writeback/source_test.go`): a pure
  transform that writes one graph edit back into a source text, running
  only the parser it is handed and never the user's code
- `internal/importedit` (#97) imports `internal/catalog`,
  `internal/conflicts`, `internal/importer`, `internal/parser`,
  `internal/pipeline`, `internal/workcopy`, `internal/writeback` and
  `internal/projectfs` (the root's reason kind only) and nothing else in the
  agent, no package outside the standard library, nor `os`, `io/fs`,
  `path/filepath`, `embed`, `os/exec`, `syscall`, `net` or `net/http`; only
  `internal/httpapi` and `cmd/agent` import it
  (`internal/importedit/source_test.go`). It edits an imported graph into
  staged source text; its parsers arrive as values from `cmd/agent`
- `internal/generated` (#70) imports `internal/catalog`, `internal/codegen`,
  `internal/pipeline` and `internal/projectfs` and nothing else in the agent,
  nor `os` or `path/filepath`; no lower package imports it, and
  `internal/httpapi`, which holds a `*generated.Store`, imports neither
  `internal/codegen` nor `internal/pipeline`
  (`internal/generated/source_test.go`, `internal/httpapi/source_test.go`).
  Selection is the runtime generator its language wires plus the always-on
  generators `cmd/agent`'s factory builds for the location — compose (#21)
  and the image generator (#20) — so no generator package is imported here
  and httpapi still imports only the generated service
- `internal/deploy` (#32) imports `internal/catalog`, `internal/codegen`
  (the framework only), `internal/connectionenv`, `internal/parser` (the
  harness only), `internal/pipeline`, `internal/predeploy`,
  `internal/prereq`, `internal/process` and `internal/projectfs` and
  nothing else in the agent, nor `os` or `path/filepath`, nor
  `internal/pythonparser`, `internal/tsparser` or `internal/goparser`; no
  lower package imports it, and `internal/httpapi`, which holds a
  `*deploy.Store`, imports neither `internal/codegen` nor
  `internal/pipeline` nor `internal/predeploy` nor `internal/process`
  (`internal/deploy/source_test.go`, `internal/httpapi/source_test.go`).
  `internal/deploy` is `internal/predeploy`'s only importer. Selection is the generated
  service's: the runtime generator its language wires plus the always-on
  generators `cmd/agent`'s factory builds for the location — compose
  (#21) and the image generator (#20) — and compose's `ProjectName`
  arrives as a `ProjectNamer` func, so no generator package is imported
  here either. The parsers its validation runs arrive as values from
  `cmd/agent` (`pythonparser.New`, `tsparser.New`, `goparser.New` paired
  by pipeline language), so no parser package is imported here. It is on
  `processImporters` for `process.RunCompose`,
  `process.RunComposeStreaming`, `process.RunComposeFollowing` and
  `process.RemoveProjectNetwork`.
  Slice 2's streaming publishes through deploy's own `Publisher` seam
  (`stream.go`), and container logs (#34, slice 1) through the separate
  one-method `LogPublisher` seam (`logs.go`): `httpapi.New` backs both
  with an adapter over the hub it serves, so deploy imports no channel
  package either and the report conversion stays the one in `httpapi`
  — the one hub instance serves subscriptions, deploy events, status
  messages and log events alike
- `internal/probe` (#25, slice 1) imports `internal/connectionenv`,
  `internal/connections`, `internal/prereq`, `internal/process`,
  `internal/projectfs`, `internal/runtimecontract` and `internal/secrets` and
  nothing else in the agent, nor `os`, `os/exec`, `io/fs`, `io/ioutil`,
  `path/filepath` or `syscall`; `net` only in `hostreach.go`, for
  `net.Dialer` alone (`TestOnlyHostReachUsesTheNetworkAndOnlyItsDialer`), and
  `embed` only for its own two build inputs. No lower package imports it, and
  only `envBytes` calls `Reveal` (`internal/probe/source_test.go`). It is on `processImporters` for
  `process.RunProbe` alone, with its four validated docker templates
  (`internal/probe/CLAUDE.md`). `internal/httpapi` holds the narrow `Prober`
  interface in `Options.Probe` and imports probe only for its result/error
  kinds and fixed sentences; `cmd/agent` wires the real `probe.New` with
  `projectfs.OpenPrivateScratch`
- `internal/predeploy` (#36) imports `internal/catalog` (read-error kinds
  only), `internal/connectionenv` (its refusal type only),
  `internal/expression`, `internal/parser` and `internal/pipeline` and
  nothing else in the agent, and only the standard library, nor `os`,
  `path/filepath`, `os/exec`, `syscall`, `embed`, `net`,
  `internal/process`, `internal/pythonparser`, `internal/tsparser` or
  `internal/goparser`; only `internal/deploy` imports it, and
  `internal/httpapi` never does (`internal/predeploy/source_test.go`,
  `internal/httpapi/source_test.go`). It is the pre-deploy validation
  check over an opened pipeline document: it opens no file and starts no
  process itself, reading custom code through the reader and parsing it
  through the parsers deploy hands it, and writes nothing
- `internal/importer` (#96, slice B) imports `internal/catalog`,
  `internal/detect`, `internal/mapping`, `internal/parser`,
  `internal/pipeline`, `internal/prereq` and `internal/projectfs` and
  nothing else in the agent, nor `os`, `path/filepath` or `embed`; no
  lower package imports it, and `internal/httpapi`, which holds a
  `*importer.Store`, imports neither `internal/parser` nor
  `internal/detect` nor `internal/mapping` nor `internal/pipeline`
  (`internal/importer/source_test.go`, `internal/httpapi/source_test.go`).
  The parsers arrive as values from `cmd/agent` (`pythonparser.New`,
  `tsparser.New`, `goparser.New` paired by detected language), so no
  parser package is imported here either; it writes nothing and keeps
  nothing between requests
- `internal/mapping` (#42) imports `internal/parser` and `internal/pipeline`
  and nothing else in the agent, and no file, process or HTTP package: it is a
  pure transform (`internal/mapping/source_test.go`)
- `internal/connectionenv` (#68) imports `internal/connections`,
  `internal/secrets` and `internal/runtimecontract` and nothing else in the
  agent, nor `os`, `path/filepath`, `os/exec`, `syscall`, `embed` or `net`:
  every file it reaches is the secrets package's `.env` write, through the
  guard. No lower package imports it, `internal/httpapi` does not either, and
  `Reveal` is called from `value.go` only
  (`internal/connectionenv/source_test.go`): it maps a block's connection
  onto the `KPV_` variables, and deploy (#32) is its caller. `Redactor`
  (#34) resolves the same credential value set once into one closure a
  log follower reuses per line, while `Redact` keeps its per-call
  behaviour; both are held to the `.env` the mapping wrote
- `internal/runtimecontract` (#89) imports nothing from the agent and only
  the standard library, and no file, process or network package
  (`internal/runtimecontract/source_test.go`): it is the leaf every generator
  (#17-#20) and #68's mapping take the `KPV_` variable names and exit codes
  from, so any package may import it
- `internal/expression` (#90) imports nothing from the agent and only the
  standard library, and no file, process or network package
  (`internal/expression/source_test.go`): it parses step expressions and field
  paths into the tree #17-#19's generators render, so any package may import
  it
- `internal/projectfs` and `internal/pipeline` import no other agent package.
  No test holds this; it is true today (`go list -f '{{.Imports}}' ./...`)
- `internal/process` imports no other agent package
  (`internal/process/source_test.go`). Only the packages on
  `processImporters` in `internal/projectfs/boundary_test.go` may import it:
  `internal/parser`, `internal/prereq`, `internal/pythonparser`,
  `internal/tsparser`, `internal/deploy`, `internal/probe` and
  `internal/replay`
- `internal/parser` imports `internal/process` and nothing else in the agent,
  nor `os` or `path/filepath` (`internal/parser/source_test.go`): it is handed
  source bytes, never a path
- `internal/pythonparser` (#38) and `internal/tsparser` (#39) each import
  `internal/parser` and `internal/process` and nothing else in the agent, nor
  `os` or `path/filepath`, export only `New`, and `internal/httpapi` neither
  imports them nor embeds anything (each package's `source_test.go`): they
  embed a sidecar script and hand it to `python3` or `node` on stdin; #96's
  import service serves them, wired as values in `cmd/agent` so httpapi
  still imports neither. A new language parser takes the same rule
  ("Writing a language parser", `internal/parser/CLAUDE.md`)
- `internal/goparser` (#40) imports `internal/parser` and nothing else in the
  agent, nor `os`, `path/filepath`, `embed`, `os/exec`, `syscall`,
  `internal/process`, `go/build`, `go/importer` or `go/types`, exports only
  `New`, and `internal/httpapi` neither imports it nor embeds anything
  (`internal/goparser/source_test.go`): it reads one Go file's bytes with
  `go/parser` and `go/ast` in process, so it has no `programs.go` entry and no
  `processImporters` row, needs no Go toolchain, and never builds or downloads
  anything; #96's import service serves it, wired as a value in `cmd/agent`
- `internal/prereq` (#51) imports `internal/process` and nothing else in the
  agent, nor `os` or `path/filepath`, and `internal/httpapi` and
  `internal/channel` do not import it (`internal/prereq/source_test.go`): no
  route serves its report until #111
- `internal/sourcetest` is test-only: it holds the directory and file readers
  the `source_test.go` files above share (`Imports`, `Files`,
  `FilesIncludingTests`, `File`, `ImportPaths`), the whole-tree `Snapshot`
  the unchanged-tree assertions compare and the `LockedBuffer` tests log
  to, and only `_test.go` files import it (`internal/sourcetest/source_test.go`),
  so no package's allowed list above names it and no production file reaches
  a file through it; `internal/projectfs`'s boundary test allows it to read
  directories for the source tests and snapshot trees for them. Its
  `CLAUDE.md` says why it cannot live in `_test.go` files

Module-wide, in `internal/projectfs/boundary_test.go`:

- no filesystem call (`os.Open`, `os.Stat`, `filepath.Abs`, ...) outside
  `internal/projectfs`, the test-only `internal/sourcetest` excepted
- one package may start a process, `internal/process` (#37), and only a
  program from its fixed table (`internal/process/programs.go`), with no
  shell and nothing taken from a request but stdin bytes. Every other package
  keeps every ban: no `os/exec`, `syscall`, `golang.org/x/sys`, no spawning
  call, no shell or `-c` literal. `os`, `os/exec`, `syscall`,
  `path/filepath`, `io/ioutil` and `io/fs` may not be imported under another
  name anywhere, and no file may import `"C"`, `net/http/cgi` or `plugin`.
  What exactly is checked, what a later issue that needs a program may
  change (an entry in `programs.go` and a row in `processImporters`, never
  `Run`), and what the scans do not see are in `internal/process/CLAUDE.md`

## Tests that run git

The scans above read only non-test files (the walk in `boundary_test.go`
skips `_test.go`), so a test may run the real `git` with `os/exec`, as
`internal/gittrack`, `internal/secrets` and `internal/catalog` do
(`helpers_test.go`, `gitignore_test.go`, `tracking_test.go`). Each gives git
no user or system config and no repository above its scratch directory:
`HOME` and `XDG_CONFIG_HOME` set to a `t.TempDir()`,
`GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`,
`GIT_CEILING_DIRECTORIES` set above the scratch directory; it skips when
`exec.LookPath("git")` fails. A test that commits also needs
`GIT_AUTHOR_*`/`GIT_COMMITTER_*`: copy `gitResult` in
`internal/gittrack/helpers_test.go`. QA building repositories by hand uses
the same variables.

## Startup lines

`cmd/agent/main.go` prints three lines to stdout: `kpv agent <version>`,
`listening on <addr>`, `open <url with token>`. The URL is the only place the
token is written. `packages/web/dev/agent-process.ts` parses the `open` line
(`/^open (\S+)$/`), so a change here breaks `pnpm dev`, caught by
`packages/web/dev/dev.test.ts`.

The agent reads the real `HOME` and `os.UserConfigDir()` (the roots store,
`internal/projectfs/CLAUDE.md`, the connection store beside it,
`internal/connections/CLAUDE.md`, and the working copies in `workcopies/`
beside them, `internal/workcopy/CLAUDE.md`). `cmd/agent/main_test.go` points `HOME` and
`XDG_CONFIG_HOME` at scratch directories. `pnpm dev` and
`packages/web/dev/dev.test.ts` start the agent with the environment they were
given (`spawn` in `packages/web/dev/agent-process.ts`), so unless `HOME` and
`XDG_CONFIG_HOME` are set to scratch directories they read, and an authorize,
a connection save or a corrupt store moved aside writes, the developer's real
`~/.config/kpv/roots.json` and `connections.json`. A root must be strictly
inside `HOME` (`internal/projectfs/CLAUDE.md`), so a manual check that keeps
the real `HOME` needs its project directories under `~`. Calling the agent
with `curl` is under "Calling the agent by hand" in
`internal/httpapi/CLAUDE.md`.

## The security boundary suite (#46)

`cmd/agent/security_*_test.go` builds `cmd/agent` and runs the binary as a
child with scratch `HOME`, `XDG_CONFIG_HOME` (inside that home) and `PATH`,
reads the token from the `open` line and takes stderr as the log. It attacks
the agent as a hostile local client: `TestSecurityBoundary` runs every corpus
against one run, then restarts the binary and searches again. Run it alone
with `go test ./cmd/agent -run '^TestSecurity' -count=1 -v`. CI also runs it
as the `Security boundary suite` step.

- what it covers: the token, origin, CSRF, `Sec-Fetch-Site` and DNS
  rebinding shapes on every route and as channel handshakes, against the
  uniform `404`. Paths no route registers. One path corpus on every path
  input, with links, a cycle, a FIFO and a swap planted in a root. Probing
  outside the roots. The settings directory, `roots.json`, `connections.json`
  and `workcopies/`. `.env` and `.gitignore`. One body corpus on every
  body-taking route. The header cap, a slow header and a body that never
  ends. Injection strings on every string input against recording stand-ins
  on `PATH`. Canary credentials, the `.env` canary and the token, searched in
  every answer, channel frame, log line and file. Disk snapshots around each
  corpus
- the routes come from `newHandler` in `internal/httpapi/routes.go`
  (`discoverRoutes`, `security_routes_test.go`), never from a list in the
  suite; each needs a row in `routeTable`, and a row for a route no longer
  registered fails too. What a new route needs is under "Adding a route" in
  `internal/httpapi/CLAUDE.md`
- a case that fails against the shipped controls is filed and skipped with
  `skipForIssue(t, <issue>, ...)`. `TestSecuritySkipsEachNameAnIssue` fails
  any other skip. Today there are none: #101 to #106 are closed, with the Host
  check, the refusal of `Origin: http://localhost:<port>` as the agent's own,
  the token kept out of a redirect's `Location`, a body over its cap answered
  without overreading, `431` for headers over the cap at any size, and a create
  refusing a NUL or a lone surrogate in its text fields
- the static process scans are #37's (`internal/projectfs/boundary_test.go`,
  `internal/process/*_test.go`). This suite only checks at run time that no
  request starts anything. It reads `internal/process/programs.go` for the
  executables to put on `PATH`, and no other source but `routes.go` and the
  pattern constants
- what it does not reach: attacks that need write access to the user's files
  as the user, such as a hard link to `connections.json` planted in a root or a
  file planted in `workcopies/`
