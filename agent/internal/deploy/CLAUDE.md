# internal/deploy

The deploy operation (#32, slice 1): prerequisites, the connection
environment, generation, and one synchronous `docker compose up -d
--build`, with a best-effort compose down cleanup when the up fails,
answered as one final report. No live streaming and no web control in
this slice — slice 2 owns the channel progress and the deploy control.
Stop/recreate as a user operation is #33; this package's internal
cleanup down is not it.

What it may import is in `agent/CLAUDE.md` (`source_test.go`):
`internal/catalog`, `internal/codegen` (framework only),
`internal/connectionenv`, `internal/pipeline`, `internal/prereq`,
`internal/process`, `internal/projectfs`, and nothing else in the agent,
nor `os` or `path/filepath`. No lower package imports it;
`internal/httpapi` holds a `*Store` in `Options.Deploy` and imports only
this package of the pieces here. `cmd/agent` wires it like
`internal/generated`'s store, over the same catalog and guard.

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
4. **up** — `process.RunCompose(DockerComposeUp, project, dir)`: one
   call, `docker compose -f generated/compose.yaml -p <project> up -d
--build` in the pipeline directory, which builds through the
   compose file's build section (#21's `image:`/`build:`) then starts.
   There is no separate build step. Re-deploy while running is this
   call again — compose recreates the changed service, never a second
   container, which is the documented already-running behaviour; the
   docker test deploys twice and asserts exactly one container.
5. **cleanup** — only when the up failed: `RunCompose(DockerComposeDown,
…)` with the same project, best-effort, under a **fresh bounded
   context** (`context.Background()` plus 3 minutes — the request's
   context may be the cancel that failed the up, and the cleanup must
   not inherit it). Skipped whenever the up succeeded or was never
   reached. Its failure is the step's `failed` status only; the up's
   problem stays the answer's reason.

A deploy that ran answers its report at 200 whatever the steps say,
including a canceled up (the request context drives the steps, the
process group is killed, then the cleanup down runs fresh — a canceled
deploy leaves no container or network from its partial up, asserted in
the docker tests). Log lines carry step names and kinds only, never
output and never a value.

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
exactly as `Run` — the shared `execute` core. `Run`'s own contract is
unchanged. No caller-chosen flag, executable, environment or further
argument exists anywhere on this path.

## Honest limits of the synchronous report

- **Capture-until-end, no live tail.** The up step's `output` is what
  the finished run wrote, returned when the deploy returns. Slice 2
  replaces this with streamed output.
- **Bounds.** Stdout is capped at 8 MiB: one byte more kills the run
  as `outputTooLarge`, mapped to problem `upFailed` with
  `processKind: outputTooLarge`, and the stdout captured so far is
  discarded by the cap (the retained stderr still reports). Stderr is
  `process.MaxStderr` — the **first 64 KiB retained**, the rest read
  and dropped inside `process`, never blocking the child; when it was
  truncated, the retained text's trailing partial line is dropped
  before redaction (see Redaction). A failure whose text lies past
  those bounds is not in the report.
- **Redaction.** Deploy collects no credential itself: after a
  successful env step it runs the up/cleanup output through
  `connectionenv.Mapping.Redact(plan, …)`, which replaces every
  resolved credential value (SASL username and password, each TLS
  variable's base64 value, and the PEM and client-key texts behind
  them, longest first) with `[redacted]` before the output is returned
  or logged — output is never logged at all. The retained-stderr cut
  is the one place a whole value can be missing: a value straddling
  byte 64 KiB leaves its leading bytes at the end of the retained
  text, which whole-value replacement cannot match — so when the
  stderr was truncated, deploy drops its trailing partial line before
  redacting, and `Redact` additionally strips any trailing fragment
  that is a prefix of a resolved value (a multi-line value cut
  mid-text), so no credential value or prefix of one reaches the
  report on either the up or the cleanup path. A hand-set user value is
  not one the mapping resolved and is not redacted. Deploy never runs
  `docker compose config`, which would expand the environment into
  output.
- **The HTTP write deadline.** The handler extends the connection's
  write deadline to 15 minutes for this route alone
  (`internal/httpapi/CLAUDE.md`); the bounds above are what fit inside
  it.

## Route

`POST /api/pipelines/deploy` (strict `{root, directory?}` body, 8192-byte
cap) is in `internal/httpapi` (`deploy.go` there): a nil service is the
uniform rejection, failures are `DeployError` kinds with fixed
sentences (`prerequisites` also carries the entries' sentences), and a
ran deploy answers `DeployReport` at 200. The schema is
`schema/deploy.schema.json`; error kinds, pairings (steps in order,
output only on up/cleanup, problem exactly when a step failed, each
problem field with exactly its kind) are held by the shared fixtures in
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
