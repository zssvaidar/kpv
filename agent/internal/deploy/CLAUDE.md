# internal/deploy

The deploy operation (#32): prerequisites, the connection
environment, generation, and one `docker compose up -d --build`, with
a best-effort compose down cleanup when the up fails, answered as one
final report. Since slice 2 the run also streams: step events and the
compose runs' redacted, coalesced output are published as they happen
through the `Publisher` seam `httpapi` backs with the channel hub, one
deploy per location at a time answers `busy` to a concurrent POST, and
the status query and cancel route below read and steer the same
in-memory state. Stop/recreate as a user operation is #33; this
package's internal cleanup down is not it.

What it may import is in `agent/CLAUDE.md` (`source_test.go`):
`internal/catalog`, `internal/codegen` (framework only),
`internal/connectionenv`, `internal/pipeline`, `internal/prereq`,
`internal/process`, `internal/projectfs`, and nothing else in the agent,
nor `os` or `path/filepath`. No lower package imports it;
`internal/httpapi` holds a `*Store` in `Options.Deploy` and imports only
this package of the pieces here. `cmd/agent` wires it like
`internal/generated`'s store, over the same catalog and guard.

Streaming goes through `Publisher`/`Event` (`stream.go`), this
package's own seam: deploy never spells the channel envelope.
`httpapi.New` calls `SetPublisher` with an adapter over the one hub
its server serves, so the hub delivering subscriptions is the hub a
deploy publishes on, and the adapter converts the report with the one
`deployReportOf` the POST answer uses. A store nobody wired (a test's)
publishes nothing; its status query still answers from the same state.

## Selection

The constructor takes the catalog, the guard, the runtime-by-language
pairs, an always-on `GeneratorFactory`, a `ProjectNamer`, the
`connectionenv.Mapping` and a logger — everything generator-shaped
arrives as a value, so this package imports no generator package.
`cmd/agent` wires three pairs, `{LanguagePython, python.New()}`,
`{LanguageTypescript, typescript.New()}` and `{LanguageGo,
golang.New()}` (#17–#19), a factory returning
`[]codegen.Generator{compose.NewFor(loc.Root, loc.Directory),
image.New()}` (#21, #20 — the same list `internal/generated`'s factory
returns, so selection is `[runtime, compose, image]` on both
services), and `compose.ProjectName` as the namer. The project name is
`compose.ProjectName(root, directory, model.ID)` from #21, passed in as
the namer: deploy never re-derives or sanitizes it.

Rechecked at build time and again at push (2026-12-13): #20 landed as
#156 during this build, so the real image generator is wired exactly
as its selection integration requires; this slice was built
fixture-first against `[runtime, compose]` and rebased onto the
landing. Test-only fixture image generators remain where a deliberate
tiny or failing Dockerfile is the point (the un-gated feature tests
and the small docker tests); the broker e2e uses the real generator.
No shipped code fabricates a Dockerfile builder.

A language with no wired pair is `unavailable` before the factory is
called or anything is written, as the generated service answers. The
consumer group needs no deploy work: the generated runtimes default it
via `runtimecontract.DefaultConsumerGroup` (#89), and the broker e2e
asserts the committed offset lands under it.

## The steps, in order

Each is named in the report, in this order, always all five:

1. **prerequisites** — `prereq.Check`: the Docker and Compose entries
   must be `available` (python3 and node are the image's to carry, not
   deploy's to require). Else the deploy **never runs**: kind
   `prerequisites` carrying each failing entry's own sentence, and
   nothing is generated or written, `.env` included. This check and
   the location below are the only pre-report failures besides the
   location kinds (`invalid`, `notAuthorized`, `rootUnavailable` with
   its reason, `notFound`, `unreadable`, `unavailable`, `io`).
2. **environment** — `connectionenv.Apply` over the model (both Kafka
   blocks' ids and connections, the pipeline's
   `runtimeConfiguration.environmentVariableNames`). A refusal stops
   the deploy here with problem `environmentRefused` naming the
   variable, block and connection when the refusal has them, never a
   value; nothing is generated and no docker invocation beyond the
   probes has happened. A successful write stands even when a later
   step stops the deploy — the order is locked: env refusal stops
   before generation, conflicts stop before up.
3. **generate** — `codegen.Run` with `[runtime, always-on...]`. A
   conflict (a hand-edited or otherwise unoverwritable generated file)
   stops the deploy with problem `conflicts` listing the paths Run
   reported, orphans included; a generator error is `generatorFailed`
   naming the generator; every other generation failure (refused
   paths, a manifest problem, a guard refusal, a partial write, an
   interruption) is `generateFailed` with its reported paths when it
   has any. Nothing is built or started over any of them.
4. **up** — `process.RunComposeStreaming(DockerComposeUp, project, dir,
sink)`: one call, `docker compose -f generated/compose.yaml -p
<project> up -d --build` in the pipeline directory, which builds
   through the compose file's build section (#21's `image:`/`build:`)
   then starts, its stdout and stderr delivered linewise to the sink
   (stream.go) as they arrive. There is no separate build step.
   Re-deploy while running is this call again — compose recreates the
   changed service, never a second container, which is the documented
   already-running behaviour; the docker test deploys twice and asserts
   exactly one container.
5. **cleanup** — only when the up failed:
   `RunComposeStreaming(DockerComposeDown, …)` with the same project,
   best-effort, under a **fresh bounded context**
   (`context.Background()` plus 3 minutes — the request's context may be
   the cancel that failed the up, and the cleanup must not inherit it).
   Skipped whenever the up succeeded or was never reached. Its failure
   is the step's `failed` status only; the up's problem stays the
   answer's reason.

A deploy that ran answers its report at 200 whatever the steps say,
including a canceled up (the request context drives the steps, the
process group is killed, then the cleanup down runs fresh — a canceled
deploy leaves no container or network from its partial up, asserted in
the docker tests). Log lines carry step names and kinds only, never
output and never a value.

## Streaming, single flight, status and cancel (slice 2)

One deploy per location (root + directory) at a time: `Deploy` claims
the flight before the prerequisites check and derives the run's
context from the caller's; a concurrent POST answers kind `busy`
(409) and touches nothing. The claim is released when the deploy
returns, whatever path it took.

Events, in seq order per deploy (monotonic from 1, gaps only where a
publisher is absent): `started`, then per step `step` events
(`running`, then `ok`/`failed`, or `skipped` for steps never reached),
`output` events during the up and cleanup runs, and `finished`
carrying the final report — the same report the POST answers.
Streaming begins once prerequisites and the location are settled
(slice 1's order, unchanged): a pre-report failure publishes nothing
and answers the POST as an error, as before.

Builder-pinned bounds (`stream.go`, held by the burst/tail tests):

- **Coalescing**: output lines flush as one `output` event per
  **100 ms** or per **20 lines**, so a fast build log cannot fill the
  hub's 64-message client queue and disconnect a reading page.
  Consecutive lines from one step and stream ride in one event.
- **Tail bound 200 lines**: the status query's tail and each step's
  report `output` keep the last 200 lines of a run (the deploy-wide
  tail across up + cleanup; each step's output its own run's last 200).
- **Line cap 1024 bytes**, truncated after redaction with a
  `…[truncated]` marker.
- The **sink never blocks**: redact, truncate, append under a mutex,
  publish through the hub's non-blocking `Publish`. Process's line
  writers call it under their own locks; a page that cannot keep up is
  disconnected by the hub, never waited for.

`Status(location)` opens the pipeline (so wrong/unauthorized/
unavailable roots map as a deploy's do) and answers from memory:
running with deploy id, current step and tail; else the last finished
report with its tail; else idle with an empty tail. The channel has
no replay — this query is the late subscriber's reconcile.
`Cancel(location)` cancels the running deploy's context through the
stored cancel func and answers that status as it stood; the run's own
cleanup path then downs the partial project and its `finished` event
carries the cancelled report — cancel itself claims nothing. With
nothing running it is kind `notFound` (a wrong root still answers its
own kind first) and does nothing. No channel command starts or
cancels anything; commands stay subscribe/unsubscribe.

## The process extension it stands on

`internal/process` gained exactly two table entries and one entry
point for this slice (`process/CLAUDE.md`, "RunCompose" there is the
full rule): `DockerComposeUp` / `DockerComposeDown`, executable
`docker`, `dockerEnv` passthrough, timeouts **10 minutes** (up: pulls
and builds legitimately take minutes) and **2 minutes** (down),
stdout cap **8 MiB** each. The argument lists are templates with the
one `{project}` slot; `process` validates the project against
`^[a-z0-9][a-z0-9_-]*$` (64-byte cap) and the working directory
(absolute, exists, is a directory) inside `process` before anything
starts, substitutes, sets the child's directory, and otherwise behaves
exactly as `Run` — the shared `execute` core. Slice 2's
`RunComposeStreaming` is the same entry point with a line sink
(`process/CLAUDE.md`): same validation, caps and group kill, lines
delivered as they complete. `Run`'s own contract is unchanged, byte
for byte. No caller-chosen flag, executable, environment or further
argument exists anywhere on this path.

## Honest limits of the streamed tail

- **The report's output is a tail, not a capture.** Slice 2 replaced
  slice 1's capture-until-end: each step's `output` is its run's last
  200 redacted lines (the bound above). The full live stream exists
  only for subscribers at the time; a failure whose text scrolled out
  of the tail is in the channel stream, not the report.
- **Bounds.** Stdout is still capped at 8 MiB counted inside
  `process` before any redaction: one byte more kills the run as
  `outputTooLarge`, mapped to problem `upFailed` with
  `processKind: outputTooLarge`. Lines already streamed stay streamed
  (the tail holds them); the non-streaming capture that slice 1
  discarded on overflow is gone with the capture itself. Stderr is no
  longer first-64-KiB retention for these entries: streaming delivers
  every stderr line to the sink (which tail-bounds it), and `process`
  still retains its first `MaxStderr` bytes in the returned `Output`,
  which deploy ignores on the streaming path.
- **Redaction, at the sink.** The sink redacts each line through
  `connectionenv.Mapping.Redact(plan, …)` — every resolved credential
  value (SASL username and password, each TLS variable's base64 value,
  and the PEM and client-key texts behind them, longest first)
  replaced with `[redacted]` — before coalescing, publishing, tail
  retention or any logging (output is never logged). Truncation to
  1024 bytes happens after redaction, so a secret straddling the cut
  is matched whole first. `Redact` is line-aware for the multi-line
  values behind the single-line ones it writes (passwords hold no
  line feed and TLS material travels as single-line base64, but a
  build can decode that base64 and echo the PEM text itself): each
  line of a PEM text — header, body and footer — is a redactable
  value, so a PEM echoed line by line at the sink is replaced line
  by line before anything downstream retains it, and an end-of-line
  fragment (8 bytes or more) of such a line is stripped from a
  line's end. Slice 1's retained-stderr-cut prefix hazard (B1)
  cannot arise: there is no byte cut before redaction any more, only
  the line cap after it. A
  hand-set user value is not one the mapping resolved and is not
  redacted. Deploy never runs `docker compose config`, which would
  expand the environment into output.
- **The HTTP write deadline.** The handler extends the connection's
  write deadline to 15 minutes for this route alone
  (`internal/httpapi/CLAUDE.md`); the bounds above are what fit inside
  it.

## Route

`POST /api/pipelines/deploy` (strict `{root, directory?}` body, 8192-byte
cap) is in `internal/httpapi` (`deploy.go` there): a nil service is the
uniform rejection, failures are `DeployError` kinds with fixed
sentences (`prerequisites` also carries the entries' sentences, a
second concurrent deploy `busy` at 409), and a ran deploy answers
`DeployReport` at 200. Beside it, slice 2's `GET
/api/pipelines/deploy?root=&directory=` answers `DeployStatus`, and
`POST /api/pipelines/deploy/cancel` (the same strict body) cancels the
running deploy and answers its status as it stood. The schema is
`schema/deploy.schema.json`; error kinds, pairings (steps in order,
output only on up/cleanup, problem exactly when a step failed, each
problem field with exactly its kind; a status's step exactly while
running, no report while running) are held by the shared fixtures in
both toolchains.

## Tests

Feature first, through the real surfaces:

- `deploy_test.go` — orchestration with a fake docker on PATH (the
  real prereq probes, the real `RunCompose` argv and directory, real
  `connectionenv.Apply`, real `codegen.Run`, real compose) beside
  fixture runtime and image generators: the happy path (env block and
  user line, generated files, exact up argv, steps ok), a build
  failure's report and cleanup down, missing docker by PATH (tree
  snapshot unchanged, no `.env`), env refusal, conflicts (env stands,
  no up), credential redaction asserted in the report and the captured
  log, a credential straddling the retained-stderr cut asserted absent
  (whole value and 10-byte prefix) from the report and log on both the
  up and the cleanup-down paths, a cleanup down that itself fails
  asserted against the up's unmasked problem, cancel mid-up with
  cleanup recorded, unavailable language, and `New`'s wiring refusals.
  `internal/process/compose_test.go` holds the slot and directory
  validation at `process`'s own surface (a planted `../x`,
  leading-dash, uppercase and over-length project and a missing/file
  directory are refused before the fake docker records anything, and
  `Run` refuses the two template entries outright);
  `internal/connectionenv/redact_test.go` holds every redacted form
  against the `.env` the mapping itself wrote, trailing prefixes
  included.
- `streaming_test.go` (slice 2) — the same harness with a recording
  publisher and, for the burst, a real channel hub with real socket
  clients: exact `started → step… → output… → finished` sequence with
  monotonic seq, redaction absent from events, status tail, report
  and logs alike (a multi-line PEM echoed line by line included:
  `TestDeployStreamingRedactsMultiLinePEMLines`; and the pre-report
  window's step pairing:
  `TestDeployStatusNamesPrerequisitesInThePreReportWindow`), a
  500-line burst coalesced to near one event per
  20 lines with the 200-line tail bound in report and status, a long
  line truncated marked after redaction, busy single-flight, cancel →
  cleanup-down → finished (with status reconcile mid-run and the
  finished report after), and status before any deploy. The straddle
  cases above now pass through the line cap instead of the retained
  cut; their assertions (no whole value, no 10-byte prefix) stand
  unchanged. `internal/process/stream_test.go` holds the streaming
  variant at `process`'s surface; `internal/httpapi`'s
  `deploy_streaming_test.go` holds the status/cancel routes and the
  publisher adapter over the real channel.
- `docker_test.go` (**gated `KPV_TEST_DOCKER`**, skips naming it
  unset): real build+up of a fixture service (no Kafka), a deliberate
  build failure (`RUN echo planted-build-boom && exit 1`) reporting
  the marker in its retained output with no container or network
  left, double-deploy asserting exactly one running container, and a
  cancel mid-build (`RUN sleep 45`, canceled at 3 s) leaving no
  container or network, cleanup down included. Checked 2026-12-13:
  Docker 29.1.3 (client and server), Docker Compose v5.5.0, BuildKit
  v0.26.2 (buildx v0.23.0). Run them with:

  ```sh
  cd agent && KPV_TEST_DOCKER=1 go test ./internal/deploy/ -count=1 -v -run '^TestDeployDocker'
  ```

- `e2e_test.go` (**gated `KPV_TEST_DOCKER` + `KPV_TEST_KAFKA`**): the
  two-broker deploy — the real Python runtime generator, real compose
  and #20's real image generator, two PLAINTEXT brokers as separate
  connections (the
  `KPV_TEST_KAFKA` broker, started as `internal/runtimecontract`'s
  broker section describes, plus a second container the test starts
  itself), a message moving source→destination through
  filter+transform+custom code, asserted keyed with its produced and
  added headers, the transformed and enriched value, its murmur2
  partition (1 for `order-1` over 3 partitions, #89's vector), and its
  offset committed under the default consumer group `kpv-orders` —
  expected relative to the partition's log-end offset read before
  producing (before+1), so the test re-runs against a reused broker
  whose topic and group already hold an earlier run's record. A
  hand-set `.env` line holding a value with `$`, `#`, `=`, quotes and
  spaces is asserted byte-for-byte from inside the deployed container
  (compared, never printed). Then compose down, clean. Checked
  2026-12-13 with the versions above and
  `apache/kafka:4.4.0@sha256:833b867a…` brokers:

  ```sh
  docker run -d --rm --name kpv-test-kafka -p 127.0.0.1:9092:9092 \
    apache/kafka:4.4.0@sha256:833b867a9585a141da455dc2b57431c65cbccb27f11c91f694444cca9f777e0f
  export KPV_TEST_KAFKA=localhost:9092
  cd agent && KPV_TEST_DOCKER=1 KPV_TEST_KAFKA=localhost:9092 \
    go test ./internal/deploy/ -count=1 -v -run '^TestDeployTwoBrokerEndToEnd'
  docker stop kpv-test-kafka
  ```

  The deployed container sits on compose's bridge network while the
  brokers publish on the host loopback and advertise `localhost:9092`,
  so the test bridges the gap test-side only: a host-network forwarder
  bound to the docker bridge gateway into the loopback source broker,
  a sidecar in the deployed container's network namespace listening
  where its metadata answer sends it, and its own destination broker
  started with a full KRaft env set advertising the gateway address.
  None of that is shipped behaviour.

Harness limits, named: the docker tests need a daemon and registry
pulls (alpine, python slim, the kafka image) — network and disk; the
missing-docker cases need PATH control (the un-gated feature tests
hold those); the cancel timing uses a fixture build that sleeps; the
broker e2e needs both variables and, on a fresh machine, several
minutes of pulls and a pip install. CI wiring of docker tests is
#93's, not re-added here.

**Deferred:** the TLS-connection deploy e2e. No TLS-enabled broker
fixture exists in #89's harness today; it stays with #68 slice 2 /
#32-later, named there. The byte-for-byte and redaction criteria it
would exercise are held here for PLAINTEXT and hand-set values, and
in `internal/connectionenv` for resolved credentials.
