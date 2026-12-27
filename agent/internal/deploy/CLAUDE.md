# internal/deploy

The deploy operation (#32), and the stop and the recreate beside it (#33,
their own section below). A deploy is prerequisites, the pre-deploy
validation (#36), the connection environment, generation, and one `docker
compose up -d --build`, with a best-effort compose down cleanup when the up
fails, answered as one final report. Since slice 2 the run also streams:
step events and the compose runs' redacted, coalesced output are published
as they happen through the `Publisher` seam `httpapi` backs with the channel
hub, one operation per location at a time answers `busy` to a concurrent
POST of any of the three, and the status query and cancel route below read
and steer the same in-memory state. Since #35 slice 1 this package also
derives each pipeline's runtime status (running, stopped, failed, unknown,
…) from compose ps and this service's operation records, pushes changes over
the channel `status` kind and carries the derived fields on the status
query. Container log streaming (#34, slice 1) adds one follower per pipeline
location, owned here, feeding a bounded redacted in-memory ring and channel
log events; its snapshot route is below.

What it may import is in `agent/CLAUDE.md` (`source_test.go`):
`internal/catalog`, `internal/codegen` (framework only),
`internal/connectionenv`, `internal/parser` (the harness only),
`internal/pipeline`, `internal/predeploy`, `internal/prereq`,
`internal/process`, `internal/projectfs`, and nothing else in the agent,
nor `os` or `path/filepath`, nor a parser package. No lower package imports
it; `internal/httpapi` holds a `*Store` in `Options.Deploy` and imports
only this package of the pieces here. `cmd/agent` wires it like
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
pairs, the parser-by-language pairs (`[]LanguageParser`, shaped like
`conflicts.LanguageParser`), an always-on `GeneratorFactory`, a
`ProjectNamer`, the `connectionenv.Mapping` and a logger — everything
generator- and parser-shaped arrives as a value, so this package imports
no generator or parser package. `New` answers `invalid` for an empty
language, a nil parser, a duplicate parser language, and a wired
generator language with no parser, so a deploy can never skip its custom
code without saying so; a parser for a language with no generator is
allowed. `cmd/agent` wires `pythonparser.New`, `tsparser.New` and
`goparser.New` with `parser.Options{}`, as the conflict store builds its
own.

For generation, `cmd/agent` wires three pairs, `{LanguagePython, python.New()}`,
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

A deploy's, each named in its report, in this order, always all six (a
stop and a recreate have their own lists, under "Stop and recreate"):

1. **prerequisites** — `prereq.Check`: the Docker and Compose entries
   must be `available` (python3 and node are the image's to carry, not
   deploy's to require). Else the deploy **never runs**: kind
   `prerequisites` carrying each failing entry's own sentence, and
   nothing is generated or written, `.env` included. This check and
   the location below are the only pre-report failures besides the
   location kinds (`invalid`, `notAuthorized`, `rootUnavailable` with
   its reason, `notFound`, `unreadable`, `unavailable`, `io`); a
   host-mode pipeline off Linux is also refused before any report
   (`unsupported`, see Network modes).
2. **validation** (#36) — `predeploy.Check(runCtx, predeploy.Input{…})`
   after the location is settled and before the environment write and
   generation, for a deploy and a recreate (a stop validates nothing).
   The input is the opened document's `JSON`, `ConnectionProblems` from
   `s.environment.Check(found.plan)` (the connection refusals, answered
   without reading or writing the `.env`), `ReadSource` over
   `s.catalog.ReadSource` at the document's location, and the wired
   `Parsers`. Custom code is read and parsed, never run. Its findings go
   into the report's `Findings` (always present, empty when clean;
   `internal/predeploy` holds every kind, sentence and order). An
   error-level finding fails this step: the report carries problem
   `validationFailed` and the findings, nothing is written, generated or
   built (no `.env`, no `generated/`, and no compose call beyond the
   prerequisite probes), and every later step is skipped; the
   single-flight slot is released on the normal return like any other
   report. A `syntaxUnchecked` warning (no parser program, a parser that
   crashed, timed out or failed on the file itself) rides along and the
   deploy proceeds. A schema-invalid `pipeline.yaml` is refused by
   `catalog.Open` before deploy runs, so `schema` findings are tested at
   `Check`; an empty custom-code `entrypoint` is schema-invalid too.
3. **environment** — `connectionenv.Apply` over the model (both Kafka
   blocks' ids and connections, the pipeline's
   `runtimeConfiguration.environmentVariableNames` and its
   `runtimeConfiguration.networkMode`; in docker mode loopback bootstrap
   addresses are written as `host.docker.internal` and returned as
   translations, carried in the report — see Network modes). What is left
   for it after validation is what needs the `.env` — a missing bootstrap
   variable, a user line outside the marker block on a reserved name, a
   refused `.env` read or write — and a connection changed in the store
   between validation and the write. A refusal stops the deploy here
   with problem `environmentRefused` naming the variable, block and
   connection when the refusal has them, never a value; nothing is
   generated and no docker invocation beyond the probes has happened. A
   successful write stands even when a later step stops the deploy — the
   order is locked: env refusal stops before generation, conflicts stop
   before up.

   **The cancel rule.** Before `Apply`, the step looks at the run's
   context. A run canceled by then (during validation, whose unparsed
   files are then `syntaxUnchecked` warnings, so validation is ok) fails
   this step with problem `environmentRefused` and no other field, emits
   the same step events as any environment failure, skips every later
   step, writes nothing and calls no compose. That is how a cancel
   inside `Apply` is reported already, so there is no new problem kind.

4. **generate** — `codegen.Run` with `[runtime, always-on...]`. A
   conflict (a hand-edited or otherwise unoverwritable generated file)
   stops the deploy with problem `conflicts` listing the paths Run
   reported, orphans included; a generator error is `generatorFailed`
   naming the generator; every other generation failure (refused
   paths, a manifest problem, a guard refusal, a partial write, an
   interruption) is `generateFailed` with its reported paths when it
   has any. Nothing is built or started over any of them.
5. **up** — `process.RunComposeStreaming(DockerComposeUp, project, dir,
sink)`: one call, `docker compose -f generated/compose.yaml -p
<project> up -d --build` in the pipeline directory, which builds
   through the compose file's build section (#21's `image:`/`build:`)
   then starts, its stdout and stderr delivered linewise to the sink
   (stream.go) as they arrive. There is no separate build step.
   Re-deploy while running is this call again — compose recreates the
   changed service, never a second container, which is the documented
   already-running behaviour; the docker test deploys twice and asserts
   exactly one container.
6. **cleanup** — only when the up failed:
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

## Network modes

A pipeline runs its container in the mode `runtimeConfiguration.networkMode`
names, `docker` or `host`; the schema requires the field and allows no
other value. Docker is the normal choice: the container gets its own
Compose bridge network `<project>-net` and the name `host.docker.internal`
for the host, and loopback bootstrap addresses are translated for it. Host
is a local-development escape hatch: the container shares the computer's
network, needs Linux, and translates nothing. The value is read once from
the model a run opens (`planOf`) and reaches both `connectionenv.Apply` /
`Check` (through `Plan.NetworkMode`) and the compose generator (#21), so
the `.env` and `compose.yaml` cannot disagree.

**When a switch takes effect.** Editing `pipeline.yaml` changes nothing by
itself: no file is rewritten, no docker command runs, and the last report
still names the mode the container was started in. The new mode takes
effect at the next `Deploy` or `Recreate`: the generated compose file's
service definition changes, so Compose recreates the container in the new
mode and the environment step rewrites `.env` for it. Until then the
running container keeps its mode, its network and its `.env`.

**The report.** Every deploy and recreate report has `Networking`
(`networking` in the JSON schema, `$defs/deployNetworking`) from its first
step on: `{mode, translations}`. `mode` is the mode the run opened;
`translations` is the source's then the destination's, each in the
connection's order, empty (`[]`, never null) when nothing was translated,
always empty in host mode, and filled only when the environment step wrote
the `.env` — a report that stopped at validation has the mode and no
translations. A report that stopped after `Apply` wrote and then refused
keeps the translations it wrote. Addresses are not logged, only their
count. A stop's report has no `Networking` (and no `networking` key).

**Host mode away from Linux.** A `host` pipeline on an agent that does not
run on Linux is refused with `*Error{Kind: KindUnsupported}` — error kind
`unsupported`, HTTP 422 with the fixed sentence "host networking works only
on Linux: choose Docker (bridge) networking for this pipeline" — for a
deploy and a recreate alike. The refusal is settled after prerequisites and
the location and before the first write, the environment, generation, any
compose call and the started event: no file changes, no event is published,
and the claim is released so a second call is not `busy`. It never falls
back to docker mode. Docker mode still deploys there and a stop is never
refused. The platform checked is the computer the agent process runs on,
not the Docker daemon: a daemon reached through `DOCKER_HOST`, or Docker
Desktop running Linux containers on another machine, is not noticed.

**The old bridge network.** Switching from docker to host leaves
`<project>-net` behind: Compose's `up` with the host-mode file recreates
the container on the host's network and keeps the network, and its `down`
with that file does not name it. In host mode only, `removeOldNetwork`
therefore runs `process.RemoveProjectNetwork(project)` (`docker network rm
-f <project>-net`, `process/CLAUDE.md`) after a successful up, and after
the cleanup down of a failed one. It runs after the up, never before,
because Docker refuses to remove a network a container still uses, so it
cannot cut off a running pipeline. Its failure is not the operation's: the
pipeline runs, the report stays clean, a warning with only the process kind
is logged (no output and no network name), and the next host-mode deploy or
recreate tries again. Docker answers 0 when the network is absent, so
repeated runs are harmless. Docker mode removes nothing — a switch back to
docker recreates the network.

Limits:

- the platform check is about the computer the agent runs on, so a Docker
  daemon elsewhere (`DOCKER_HOST`, or Docker Desktop on Linux) is not
  noticed
- only `localhost` in any letter case, `127.0.0.1` and `[::1]` are
  translated, and only in docker mode; every other host is written exactly
  as stored, and host mode translates nothing
- the connectivity check (`internal/probe`) answers for docker mode only;
  it does not test host mode
- docker mode's bridge needs the broker to advertise an address the
  container can reach (usually `host.docker.internal`, see below); host mode
  shares the computer's network and gives the pipeline no network isolation
  there

### Worked example: one broker on the computer, two modes

Both setups are the ones the gated tests in `network_docker_test.go` and
`probe/live_test.go` start. The `INT` listener on the broker container's
own loopback (`127.0.0.1:9094`) is only for the tests' `docker exec` tools.

**Docker (bridge), the default.** Start one single-node KRaft broker
published on all interfaces and advertising `host.docker.internal:9092`:

```sh
docker run -d --rm --name kpv-45-broker -p 9092:9092 \
  -e KAFKA_NODE_ID=1 \
  -e KAFKA_PROCESS_ROLES=broker,controller \
  -e KAFKA_LISTENERS=PLAINTEXT://:9092,CONTROLLER://:9093,INT://127.0.0.1:9094 \
  -e KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://host.docker.internal:9092,INT://127.0.0.1:9094 \
  -e KAFKA_INTER_BROKER_LISTENER_NAME=INT \
  -e KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER \
  -e KAFKA_LISTENER_SECURITY_PROTOCOL_MAP=CONTROLLER:PLAINTEXT,INT:PLAINTEXT,PLAINTEXT:PLAINTEXT \
  -e KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9093 \
  -e KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1 \
  apache/kafka:4.0.0@sha256:3f7b939115cd4872e9cee9369d80bd69712fde55f9902f46d793f64848dedc75
```

The connection says `localhost:9092` and the pipeline says
`networkMode: docker`. The deploy writes `host.docker.internal:9092` into
`.env` for the connection and reports the translation
`{blockId: source, from: localhost:9092, to: host.docker.internal:9092}`
(one per block that uses the loopback connection; the test connects both
and reports two). A container on `<project>-net` resolves the host gateway
name and reaches the broker.

Publishing on all interfaces (`-p 9092:9092`, without a host address)
means other computers on the network can reach the broker. The broker
advertises `host.docker.internal:9092` to every client, so other clients on
this computer have to know that name (the test's host-network producer and
consumer are given `--add-host host.docker.internal:127.0.0.1`), or the
broker needs a second listener advertised for them.

**Host.** Start the same broker published on `127.0.0.1` only and
advertising `localhost:9092`:

```sh
docker run -d --rm --name kpv-45-broker -p 127.0.0.1:9092:9092 \
  -e KAFKA_NODE_ID=1 \
  -e KAFKA_PROCESS_ROLES=broker,controller \
  -e KAFKA_LISTENERS=PLAINTEXT://:9092,CONTROLLER://:9093,INT://127.0.0.1:9094 \
  -e KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://localhost:9092,INT://127.0.0.1:9094 \
  -e KAFKA_INTER_BROKER_LISTENER_NAME=INT \
  -e KAFKA_CONTROLLER_LISTENER_NAMES=CONTROLLER \
  -e KAFKA_LISTENER_SECURITY_PROTOCOL_MAP=CONTROLLER:PLAINTEXT,INT:PLAINTEXT,PLAINTEXT:PLAINTEXT \
  -e KAFKA_CONTROLLER_QUORUM_VOTERS=1@localhost:9093 \
  -e KAFKA_OFFSETS_TOPIC_REPLICATION_FACTOR=1 \
  apache/kafka:4.0.0@sha256:3f7b939115cd4872e9cee9369d80bd69712fde55f9902f46d793f64848dedc75
```

The same connection `localhost:9092`, with `networkMode: host`. Nothing is
translated; `.env` keeps `localhost:9092`, the report is
`{mode: host, translations: []}`, the container's `NetworkMode` is `host`,
and it reaches the loopback listener because it shares the computer's
network. Host mode works only on Linux, and the container has no network
isolation.

**What goes wrong.** A broker that advertises `localhost:9092` with docker
mode: the deploy translates the connection to `host.docker.internal:9092`,
so the first connection works, and then the broker's metadata sends the
client to `localhost:9092` — the container itself. The connectivity check
answers `advertisedListener` with `advertised: ["localhost:9092"]`,
reachable and not authenticated, naming that address
(`TestLiveTheCheckReachesAHostBrokerAsDockerModeDoes`). Use host mode, or
change what the broker advertises (for example
`KAFKA_ADVERTISED_LISTENERS=PLAINTEXT://host.docker.internal:9092`) or give
it a listener the container can reach.

## Stop and recreate (#33)

`Down(ctx, location)` and `Recreate(ctx, location)` stand beside `Deploy`
and answer the same `*Report`. Their steps, always all of them, in order:

- **stop**: down
- **recreate**: prerequisites, validation, environment, generate, down,
  up, cleanup

`Deploy` and `Recreate` are one unexported `run` over a step list; the
list is data (`deploySteps`, `recreateSteps`), and a deploy's events,
report and log text are what they were before #33. Both downs are
`docker compose -f generated/compose.yaml -p <project> down`, which
removes this project's container and, when the generated compose file is
the docker-mode one, its bridge network and nothing else; a host-mode down
names no network (a leftover bridge network is removed by the next
host-mode deploy or recreate, see Network modes). The generated files,
`.env` and the image stay.

**A stop needs only the project name.** `open` is the catalog, the guard,
the plan and the namer; `locate` is `open` plus the language and the
generators, for the other two. So a stop validates, writes and generates
nothing, never answers `unavailable` or `prerequisites`, and works on a
pipeline that could not be deployed as it stands. A missing Docker is the
failed down's process kind.

**Nothing to stop.** A stop answers ok with no output, starts no docker
and records nothing when `generated/compose.yaml` is certainly absent
**and** this agent has recorded no operation for the location or its last
record is a successful down. A never-deployed pipeline therefore still
reads `neverDeployed` afterwards. In every other case the down runs and
the report says what it said. The reason is a compose file deleted while
its container runs: Compose cannot read the project, the down fails, and
the answer must be that the container may still run, not that it is
stopped. Compose itself exits 0 when the file is there and nothing runs,
so a second stop is ok without a rule.

**What each failure leaves running:**

| Failure                                            | Report                                         | What is left                                            |
| -------------------------------------------------- | ---------------------------------------------- | ------------------------------------------------------- |
| a stop's down                                      | `downFailed`                                   | the container may still run                             |
| a recreate's validation, environment or generation | that step's problem, down to cleanup `skipped` | the old container, running, its log still followed      |
| a recreate's down                                  | `downFailed`, up and cleanup `skipped`         | the old container may still run; nothing was built      |
| a recreate's up                                    | `upFailed`, then its cleanup                   | nothing: the pipeline is stopped                        |
| a recreate's up and then its cleanup               | `upFailed`, cleanup `failed`                   | the old container is gone; part of the new one may stay |

The order down, then up is what leaves a failed build stopped.
`--force-recreate` is never used.

**One claim.** The three operations share the one claim, the one status
and the one cancel route. The claim starts at the operation's first step,
so a status during a stop is at `down` from its first moment; a status
names the step and never the operation. A cancel, and a request whose
client goes away, ends the run's down or up as `canceled`; only the
cleanup after a failed up has its own context.

**The log.** A stop ends the follower as `stopped` before its down. A
recreate ends it as `replaced` before its down, and its good up starts a
new generation.

**Records.** A down is recorded as `down` when it succeeds, whichever
operation ran it. A failed one is recorded as the operation that failed,
and a recreate's up as `recreate`.

Limits:

- a `pipeline.yaml` that cannot be read, or whose `id` was changed since
  the deploy, cannot be used to stop the old container from here: the
  project name comes from it
- a container whose compose file was deleted before the agent restarted
  reads as nothing to stop, because the record is in memory only
- after a failed down the log is no longer followed, although the
  container may still run, until the next good deploy or recreate
- a closed page cancels its own request, and so its own stop or recreate

## What a restart means for messages

A recreate and a stop end the running container; a recreate then starts a
new one. The rules a runtime stops by are in
`internal/runtimecontract/CLAUDE.md`, "Failure and stopping".

- **Downtime** runs from the down until the new container has joined its
  consumer group. It includes the image build, because the down comes
  first.
- **The message in flight** either finishes and is committed, or is left
  uncommitted and read again. The contract gives it up to 5 seconds and
  the whole stop 10. The Python runtime does not abandon a message at 5
  seconds: it finishes, or its step's `timeoutMs` ends it. Docker kills a
  container that has not stopped after 10 seconds.
- **A message can be processed twice.** One that was already produced to
  the destination but not yet committed when the container ended is read
  again by the new one.
- **Reading resumes at the committed offset**, because the consumer group
  stays the same. A group with no committed offset starts where
  `autoOffsetReset` says, so with `latest` the messages of the downtime
  can be skipped.

This is not exactly-once.

## Streaming, single flight, status and cancel (slice 2)

One operation per location (root + directory) at a time: `Deploy`, `Down`
and `Recreate` make the same claim (`acquire`) before anything else and
derive the run's context from the caller's; a concurrent POST of any of
the three answers kind `busy` (409) and touches nothing. The claim is
released when the operation returns, whatever path it took.

Events, in seq order per run (monotonic from 1, gaps only where a
publisher is absent): `started`, then per step `step` events
(`running`, then `ok`/`failed`, or `skipped` for steps never reached),
`output` events during the down, up and cleanup runs, and `finished`
carrying the final report — the same report the POST answers.
Streaming begins once prerequisites and the location are settled
(slice 1's order, unchanged): a pre-report failure publishes nothing
and answers the POST as an error, as before.

Builder-pinned bounds (`stream.go`, held by the burst/tail tests):

- **Coalescing**: output lines flush as one `output` event per
  **100 ms** or per **20 lines**, so a fast build log cannot fill the
  hub's 64-message client queue and disconnect a reading page.
  Consecutive lines from one step and stream ride in one event.
- **Tail bound 200 lines**: the status query's tail and each step's report
  `output` keep the last 200 lines of a run (the run-wide tail across down,
  up and cleanup; each step's output its own run's last 200).
- **Line cap 1024 bytes**, truncated after redaction with a
  `…[truncated]` marker.
- The **sink never blocks**: redact, truncate, append under a mutex,
  publish through the hub's non-blocking `Publish`. Process's line
  writers call it under their own locks; a page that cannot keep up is
  disconnected by the hub, never waited for.

`Status(ctx, location)` opens the pipeline (so wrong/unauthorized/
unavailable roots map as a deploy's do), derives runtime status on demand
under the caller's `ctx` and notes it, and answers from memory: running with
deploy id, current step and tail; else the last finished report with its
tail; else idle with an empty tail. `Runtime` carries the derived fields
below on every answer. The channel has no replay — this query is the late
subscriber's reconcile. `Cancel(ctx, location)` cancels the running
operation's context through the stored cancel func first, whatever `ctx`
says (`ctx` only bounds the runtime derivation that follows, which is not
noted or published), and answers that status as it stood; after a cancelled
up the run's own cleanup path then downs the partial project, and its
`finished` event carries the cancelled report — cancel itself claims
nothing. With nothing running it is kind `notFound` (a wrong root still
answers its own kind first) and does nothing. No channel command starts or
cancels anything; commands stay subscribe/unsubscribe.

## Runtime status (#35)

The runtime state has six values (`RuntimeState`, copied from
`channel.schema.json`): `running`, `restarting`, `failed`, `stopped`,
`neverDeployed` and `unknown`. The exact rules live in
`runtime_status.go`: a container whose `State` is `running` or
`restarting` gives that state; an exited container with `ExitCode != 0`
or `OOMKilled` true is `failed`, an exited container with code 0 is
`stopped`, both carrying `exitCode`; any other container state
(`created`, `paused`, `removing`, `dead`, an unknown word), disagreeing
containers, unparseable ps JSON and derivation failures other than
Docker unreachable are `unknown` with no reason, never coerced to
running or stopped. A container's `OOMKilled` is accepted from canned
ps JSON, but Docker Compose v5's `ps --format json` output does not
carry that field (an OOM kill surfaces as an exited container with a
non-zero code, which is already `failed`); that is the stated limit of
the real-daemon path.

**Precedence**, in order: (1) container truth from
`process.RunCompose(DockerComposePs, project, dir)` — `docker compose -f
generated/compose.yaml -p <project> ps -a --format json` (NDJSON one object
per line as Compose emits, or a JSON array; the deploy code parses stdout
and maps entries); (2) the service's last-operation record for the location
(`RecordOperation(location, operation, succeeded)`), written by `Deploy` and
`Recreate` for their up outcome and their cleanup down outcome, and by
`Down` and `Recreate` for their down outcome; any recorded operation,
including a failed recreate, makes a no-container location `stopped`; (3)
the presence of `generated/compose.yaml` in the guard-rooted pipeline
directory, the cross-restart witness that a deploy once generated files.
When `compose ps` with Docker reachable fails only because
`generated/compose.yaml` is absent (real Compose exits before listing when
the `-f` file does not exist), the derivation treats that as no containers
and falls through to the record and compose-presence precedence; a ps
failure while Docker is reachable and the compose file is present is
`unknown` without a reason. Docker unreachable maps to `unknown` **with**
`reason`, never `stopped`: ps `notFound` is `notInstalled`; a daemon or
permission stderr is `daemonUnreachable` or `permissionDenied`
(`prereq.DockerFailure` shares the probe's classifier); a timed-out/canceled
ps is `timedOut`; a generic ps failure consults `prereq.Check`, taking
Docker's kind when it is not `available` (`daemonUnreachable`, `failed`, …)
and otherwise staying `unknown` without a reason. The `statusReason` values
mirror prereq's Docker kinds: `notInstalled`, `daemonUnreachable`,
`permissionDenied`, `failed`, `timedOut`, `unsupported`.

A limit follows from that: if `generated/compose.yaml` is deleted by
hand while its container still runs, Compose cannot list the project,
so the answer is `stopped` with an operation record and
`neverDeployed` without one, although the container runs. Deploying
again writes the file and corrects it.

**Cadence and transport.** A derivation loop ticks every
**statusInterval = 2 s** over the locations the service has a record
for (a deploy, stop, recreate or status query adds one) whose pipeline has a
subscriber: right before each derivation the tick asks
`Publisher.Subscribed(pipelineID)` and skips the location when nobody
receives that pipeline, or when its pipeline id is not known yet; with
no publisher it derives nothing. The publisher and the records are
copied under the store's lock, and the publisher is never called with
it held. Records are kept for the store's lifetime whether anyone
watches or not, because they tell `stopped` from `neverDeployed` when
no container exists. Every tick starts one short-lived `docker compose
ps` child per watched pipeline, so the spawn cost is one bounded
Docker CLI process per watched pipeline every 2 seconds (10 s timeout,
8 MiB stdout cap; a generic ps failure may additionally run
`prereq.Check`'s probes), and a pipeline nobody watches costs no
process. Its last published status may then be stale; the next status
request brings it up to date (the page subscribes first and then
queries, so that request is noted and publishes any change).
`httpapi.New` calls `Start` for the server's lifetime and
`Shutdown`/`Close` call the store's one `Close` (the lifecycle bullet
under "Container log streaming" below): the store is marked closed
first, the in-flight tick is cancelled and waited for, and no tick
starts afterwards; `Start` is idempotent. The status query also
derives on demand, under its caller's context: a request whose caller
has gone away by the end of the derivation answers kind `io` and is
neither recorded nor published, so a ps its cancel cut short
(`unknown`, `timedOut`) never becomes the published state. Derivation
writes nothing, runs no compose mutation (ps is read-only), and logs
kinds only; a tick over a location whose root can no longer be opened
is `unknown` without a reason. A derived status is handed to
`Publisher.PublishStatus(pipelineID, status)` only when `state`,
`reason` or `exitCode` differs from the last published one for that
pipeline (`derivedAt` alone never republishes), so a steady `running`
does not heartbeat-spam the hub's 64-message queue. `httpapi` adapts
that call to one `status` channel message with payload `{state,
reason?, exitCode?, derivedAt}` (RFC3339); `reason` is present exactly
when `state == unknown` and Docker could not be reached, `exitCode`
exactly when a container exited. The hub gained one method for this,
`Subscribed(pipeline)`, which `httpapi`'s `deployPublisher` answers
`Publisher.Subscribed` from. The web subscribes then queries the
status route, which carries the same derived fields (`state`,
`reason?`, `exitCode?`, `derivedAt`) through `deployStatusOf`, with
`derivedAt` always the derivation's own time.

## Container log streaming (#34, slice 1)

One follower per pipeline location, owned by this service
(`logs.go`), independent of the deploy single flight and running even
with no viewers:

- **Lifecycle.** A successful up starts a follower (`startFollower`)
  with a new generation id (`log-` plus 16 lowercase hex from
  `crypto/rand`) and a fresh ring. The next `Deploy` stops the previous
  follower as `replaced` just before its own up; if that up fails no
  new follower starts and the old ring stays queryable with `ended:
replaced`. A deploy blocked earlier (by validation, an environment
  refusal, a cancel before the write or a generation failure) never reaches that stop, so the
  running follower keeps its generation and keeps following. A
  recreate stops it as `replaced` just before its down, a stop as
  `stopped` just before its own, and cleanup-down as `stopped` before
  down.
  The follower's own process exit is `stopped` on exit 0 and `failed`
  on an error (non-zero exit, signal, timeout); each follower ends
  once, publishing one `ended` event and retaining its ring. One
  follower per location; a live record is never replaced by a second.
  `Store.Close()` is the one close for everything the store runs in
  the background, the runtime status tick and every follower: it
  marks the store closed first, so no tick and no follower starts
  afterwards (`startFollower` checks under the same lock that adds a
  follower), requests reason `stopped` before cancelling anything,
  cancels the tick and every follower, waits for the tick to return
  and then for the followers within **5 s** in total, counted from
  when the tick has returned, and is safe before `Start` and more
  than once. `httpapi.Server.Close` and `Shutdown`
  call it before closing the channel, so an `ended` event still has a
  hub.
- **Ring.** At most **1,000 lines** and **1 MiB of redacted line text**,
  whichever binds first; the oldest line is evicted from the front and
  `droppedBefore` counts evictions. Each line gets `seq` from 1 in
  arrival order under the ring's mutex; lines are retained contiguously
  oldest-first (`firstSeq` is the first retained line's seq, `lastSeq`
  the last assigned seq, 0 before any line). Each line is capped at
  **4,096 bytes** after redaction on a rune boundary with
  `…[truncated]` appended. A snapshot copies its slice, isolated from
  later appends or evictions. Nothing is written to disk.
- **Redaction at source.** The sink redacts each line before truncation,
  ring append or publishing with a frozen redactor closure
  `connectionenv.Redactor(plan)` resolved once at follower start from
  the pipeline's source and destination connection credential values,
  replacing them with `[redacted]`. The claim is limited to those
  resolved credential values — a value the user sets in their own code
  is not redacted. The agent's own log carries kinds, counts and ended
  reasons only, never a line and never a credential value.
- **Channel log events.** Published through the separate one-method
  `LogPublisher` seam (`PublishLog`), which `httpapi`'s
  `deployPublisher` implements alongside `Publisher`: `{event:
"lines", generation, lines: [{seq, stream, text}]}` and `{event:
"ended", generation, seq, reason}`, routed by the envelope's
  `pipelineId`. `lines` has no top-level seq; `ended`'s seq is the
  generation's last seq; neither carries a token. Pending lines flush
  every **100 ms** or at **50 lines**, and at most **200 lines** are
  published per 100 ms window; lines past that cap stay in the ring but
  are not published, so a reader sees an explicit seq gap (the snapshot
  has them). The sink never blocks; `Publish` is the hub's non-blocking
  call.
- **Snapshot and reconcile.** `GET /api/pipelines/logs?root=&directory=`
  answers `DeployLogs` (`{generation?, following, ended?, lastSeq,
firstSeq?, droppedBefore, lines}`). Before any follower has run it
  answers `{following: false, lastSeq: 0, droppedBefore: 0, lines:
[]}` with no generation. A viewer subscribes first and then reads
  the snapshot, deduplicating by `(generation, seq)`. `following` is
  false after a stop or a cleanup-down and `ended` keeps the reason.

Probe verdicts (Docker 29.1.3 client/server, Docker Compose v5.5.0):

- `--tail=0` is accepted and starts at the current end of each
  container's logs: everything the container wrote before the follower
  attached is **lost** to the new generation. It is a live tail, not a
  history or replay API.
- Compose merges the containers' stdout and stderr onto its own stdout
  (its stderr file descriptor is empty), so every delivered line in
  practice has stream `out`; the process's `err` label stays for
  stderr delivery (represented by the fake-docker failure test) and no
  UI may claim stdio separation.
- The follower exits 0 when its service stops; it stays alive across
  `docker restart` and captures the restarted container's new lines;
  with no project it exits 0 with empty output. Compose can also emit
  its own control lines (such as an exit notice for a stopped
  container) as ordinary out lines.

Honest limits: lines emitted before the follower attaches are lost by
`--tail=0`; container stdout and stderr cannot be told apart; the ring
and snapshot are memory-only (no persistence across agent restart),
and runtime state is the Runtime status section's, not derived from
log lines; build logs are not streamed here and no
structured stage events exist; the web viewer is slice 2.

## The process extension it stands on

`internal/process` gained four compose table entries, one network-removal
entry and four entry points for this package (`process/CLAUDE.md`,
"RunCompose" there is the full rule): `DockerComposeUp` /
`DockerComposeDown` (#32), #35's `DockerComposePs`, #34's
`DockerComposeLogs` and #45's `DockerRemoveNetwork`, executable `docker`,
`dockerEnv` passthrough, timeouts **10 minutes** (up: pulls and builds
legitimately take minutes), **2 minutes** (down), **10 seconds** (ps),
**24 hours** (logs, a lifetime safety bound; deploy's cancel is the normal
end) and **30 seconds** (network removal), stdout cap **8 MiB** each (logs
runs in follow mode, so its stdout is delivered and discarded, never
capped). `RunCompose` takes up, down and ps, `RunComposeStreaming` up and
down only, and `RunComposeFollowing` logs only. `RemoveProjectNetwork(ctx,
project)` is `DockerRemoveNetwork`'s one entry point: it validates the
project as the compose entries do and runs `docker network rm -f
<project>-net` from `/` (`ProjectNetworkSuffix`, the network name the
template spells out), otherwise as `Run`. The compose argument lists are
templates with the one `{project}` slot; `process` validates the project
against `^[a-z0-9][a-z0-9_-]*$` (64-byte cap) and the working directory
(absolute, exists, is a directory) inside `process` before anything
starts, substitutes, sets the child's directory, and otherwise behaves
exactly as `Run` — the shared `execute` core. Slice 2's
`RunComposeStreaming` is the same entry point with a line sink
(`process/CLAUDE.md`): same validation, caps and group kill, lines
delivered as they complete; ps is captured-stdout only, not streamed.
`Run`'s own contract is unchanged, byte for byte. No caller-chosen
flag, executable, environment or further argument exists anywhere on
this path.

## Honest limits of the streamed tail

- **The report's output is a tail, not a capture.** Slice 2 replaced
  slice 1's capture-until-end: each step's `output` is its run's last
  200 redacted lines (the bound above). The full live stream exists
  only for subscribers at the time; a failure whose text scrolled out
  of the tail is in the channel stream, not the report.
- **Bounds.** Stdout is still capped at 8 MiB counted inside `process`
  before any redaction: one byte more kills the run as `outputTooLarge`,
  mapped to problem `upFailed` (`downFailed` for the down step) with
  `processKind: outputTooLarge`. Lines already streamed stay streamed (the
  tail holds them); the non-streaming capture that slice 1 discarded on
  overflow is gone with the capture itself. Stderr is no longer first-64-KiB
  retention for these entries: streaming delivers every stderr line to the
  sink (which tail-bounds it), and `process` still retains its first
  `MaxStderr` bytes in the returned `Output`, which deploy ignores on the
  streaming path.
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
- **The HTTP write deadline.** The deploy, down and recreate handlers
  extend the connection's write deadline to 20 minutes
  (`internal/httpapi/CLAUDE.md`); the bounds above are what fit inside
  it.

## Route

`POST /api/pipelines/deploy` (strict `{root, directory?}` body, 8192-byte
cap) is in `internal/httpapi` (`deploy.go` there): a nil service is the
uniform rejection, failures are `DeployError` kinds with fixed sentences
(`prerequisites` also carries the entries' sentences, a second concurrent
operation `busy` at 409, host mode off Linux `unsupported` at 422), and a
ran deploy answers `DeployReport` at 200.
`POST /api/pipelines/down` and `POST /api/pipelines/recreate` (#33) take the
same body and answer the same report or errors. Beside them, slice 2's `GET
/api/pipelines/deploy?root=&directory=` answers `DeployStatus`, and `POST
/api/pipelines/deploy/cancel` (the same strict body) cancels the running
operation and answers its status as it stood. #34 slice 1 adds `GET
/api/pipelines/logs?root=&directory=` answering `DeployLogs` from the
follower's ring, with the same location `DeployError` kinds as the status
query and a nil service answering the uniform rejection. The schema is
`schema/deploy.schema.json`; error kinds, pairings (one operation's steps in
order, output only on down/up/cleanup, `downFailed` exactly when the down
step failed, findings always present and empty when clean, `blockId` absent
only on a schema finding about the pipeline and on the reserved-name
connection finding, `syntaxUnchecked` only as a warning and
the other five kinds only as errors, the validation step failed exactly when
an error-level finding is reported, problem exactly when a step failed with
`validationFailed` only on the failed validation step, each other problem
field with exactly its kind; a status's step exactly while running, no
report while running, and #35's derived state/reason/exitCode/derivedAt
pairings; a logs snapshot's generation/following/ended, firstSeq/lines,
contiguous seqs, lastSeq and droppedBefore) are held by the shared fixtures
in both toolchains. The status route carries the derived runtime fields on
every answer; changed runtime status is pushed as a channel `status` message
by `httpapi`'s publisher adapter.

## Tests

Feature first, through the real surfaces:

- `deploy_test.go` — orchestration with a fake docker on PATH (the
  real prereq probes, the real `RunCompose` argv and directory, real
  `connectionenv.Apply`, real `codegen.Run`, real compose) beside
  fixture runtime and image generators: the happy path (env block and
  user line, generated files, exact up argv, six steps ok and empty
  findings), a build
  failure's report and cleanup down, missing docker by PATH (tree
  snapshot unchanged, no `.env`), env refusal, conflicts (env stands,
  no up), credential redaction asserted in the report and the captured
  log, a credential straddling the retained-stderr cut asserted absent
  (whole value and 10-byte prefix) from the report and log on both the
  up and the cleanup-down paths, a cleanup down that itself fails
  asserted against the up's unmasked problem, cancel mid-up with
  cleanup recorded, unavailable language, `New`'s wiring refusals (the
  parser cases among them: a nil parser, an empty or duplicate parser
  language, a generator without a parser), and validation failure
  blocking before the environment write (custom-code step without
  `customCode`: byte-identical tree snapshot, no `.env` or `generated/`,
  no compose call beyond probes, problem `validationFailed` with the
  error finding on the step, slot released so the second deploy is
  blocked again rather than `busy`). The env refusal case keeps the
  stored connections and plants a user line
  `KPV_SOURCE_BOOTSTRAP_SERVERS=mine` outside the kpv block, which only
  `Apply` can see. `TestACancelDuringValidationStopsBeforeTheEnvironment`
  (deploy and recreate) wires a `parser.InProcess` parser that signals it
  has started and waits for its context, cancels, and holds the
  syntaxUnchecked warning, the failed environment step with a bare
  `environmentRefused`, an unchanged tree and no compose call, with no
  sleep. `TestDeployReportsEveryFindingInOrder` holds two errors and a
  warning from two steps and a connection in `Check`'s order. The trees
  wire the real Python parser (`newStore`); `newStoreParsing` and
  `newDeployTreeParsing` take another.
  `internal/process/compose_test.go` holds the slot and directory
  validation at `process`'s own surface (a planted `../x`,
  leading-dash, uppercase and over-length project and a missing/file
  directory are refused before the fake docker records anything, and
  `Run` refuses the four compose template entries outright);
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
  publisher adapter over the real channel. `internal/httpapi`'s
  `deploy_test.go` also covers the validation block through the route
  (including a `validate` step with `deadLetter` and no
  `deadLetterTopic`), the slot release, and the finished stream event's
  report equal to the POST report with the validation step and empty
  findings; `TestDeployValidationFindingsThroughTheRoute` takes one
  finding each through the POST (an unknown connection, a SASL password
  with a line feed that is nowhere in the answer, a reserved `KPV_` name
  with no `blockId` in the JSON, a Python syntax error, a missing file,
  a filter expression that does not parse); valid Python custom code
  deploys with its top-level code never run; a `PATH` of only the fake
  docker's directory gives one `syntaxUnchecked` warning and the deploy
  goes on through its up; and a recreate with an unknown connection runs
  neither down nor up. Harness limits: a schema-invalid document cannot
  be opened through the catalog, so schema findings are `Check`-only;
  the empty-entrypoint required-config case is schema-invalid too and
  `Check`-only; the fake-docker trees' `PATH` holds a `node` too old for
  the TypeScript parser here, so TypeScript and Go syntax are held at
  `Check` and the deploy tests use Python; no Docker daemon or broker is
  needed for these tests (the fake docker on PATH covers probes and
  absence of compose calls).
- `stop_test.go` (#33) — the same fake docker, with the modes
  `sleepdown` and `echoenvdown` beside the older ones: a stop's exact
  one docker call, report, events, unchanged files and log end reason;
  the nothing-to-stop rule from both sides (second stop, never deployed,
  no docker on PATH, a deleted compose file with and without a
  successful down on record); a stop of a pipeline that could not be
  deployed; a failed down; a recreate's order, events and log
  generations, on a deployed and a never-deployed pipeline; a recreate
  that fails before, in and after its down; `busy` for every pair of
  operations; cancel in a stop's down and in a recreate's down and up,
  with the claim free afterwards; the status step during a stop; and a
  credential echoed by the down absent from every surface.
  `internal/httpapi/deploy_down_test.go` holds the two routes. Harness
  limits: the fake docker says what a down did, so that Compose really
  removes one project and not its sibling is the gated tests' to hold,
  and that a real down fails without its compose file and succeeds with
  nothing running was checked by hand on Compose v5.5.0.
- `runtime_status_test.go` (#35) — the same fake docker with canned
  compose ps JSON through the real derivation surface: the state
  matrix (running, restarting, exited-0 → stopped+exitCode 0,
  exited-nonzero → failed+code, OOMKilled → failed,
  paused/created/dead → unknown, agreeing/disagreeing containers,
  array output, malformed JSON → unknown, neverDeployed, stopped from
  a down record, stopped from a failed-recreate record, stopped from a
  generated compose file without a record, Docker missing →
  unknown+notInstalled, daemon/ permission/failed/timeout reasons,
  Docker reachable ps failure with compose present → unknown no
  reason, and that a record never coerces Docker unreachable to
  stopped), guard-refusal derivation → unknown no reason, dedup
  publish-on-change via `Status` and via the real tick loop with
  `Close` stopping it, the derivation writes-nothing/no- mutation
  snapshot assert (with a subscribed publisher, asserting the tick
  itself ran a ps), and Deploy's up/cleanup-down operation records.
  The watched check and the caller's cancel:
  `TestRuntimeStatusTickSkipsAPipelineNobodyWatches` (no docker call
  until `Subscribed` is true, then one ps and the changed state
  published), `TestRuntimeStatusTickDerivesOnlyTheWatchedPipeline`,
  `TestAStatusRequestAfterUnwatchedTicksStillTellsStoppedFromNeverDeployed`,
  `TestStatusRequestsWhileNobodyWatchesAreEachNoted` (the last
  published equals the last answer),
  `TestACancelledStatusRequestRecordsAndPublishesNothing`,
  `TestCancelWithACancelledContextStillCancelsTheRunningDeploy` and
  `TestStatusAndCancelAnswersAlwaysCarryDerivedAt`. The test
  publishers answer `Subscribed` true unless a test says otherwise.
  The tick test shortens the unexported interval to 15 ms; shipped
  default stays `statusInterval = 2 s`. Harness limits: `OOMKilled` is
  not in real Compose v5 ps output (fixture-only); `unsupported`
  mapping is unit-checked because `process` is only unsupported off
  unix; timeout is driven with a canceled derivation context rather
  than waiting 10 s. The real-Docker missing-compose path is exercised
  by the gated test below
- `logs_test.go` (#34, slice 1) — ring bounds and eviction, snapshot
  isolation, generation format, redaction/truncation/order and no
  credential or line in the agent log, follower lifecycle (start after
  up, replaced on the next deploy even when its up fails, fresh
  generation and ring on successful re-deploy, cleanup stopped, Close
  stopped and idempotent), ended stopped/failed, stderr as `err`,
  failed first up starting no follower, coalescing batch/cap and seq
  gaps, and the exact follower argv. The one `Close` is held by
  `TestCloseStopsTheStatusTickAndTheFollowerTogether` (tick and
  follower end together, one ended event, no status after Close),
  `TestNoFollowerStartsAfterClose` (a deploy after Close still runs
  its up but starts no follower), and
  `TestADeployBlockedByValidationLeavesTheFollowerRunning` (same
  generation, still following, no ended event).
  `internal/httpapi/logs_test.go`
  holds the snapshot route, its empty and failure answers, server
  shutdown stopping the follower, and the channel `log` payloads over
  a real client; `internal/process/compose_test.go` and
  `stream_test.go` hold the follower entry and follow mode; shared
  schema fixtures add the `logs` shape and its pairing violations.
  `docker_test.go` also has a real-follower case (below).
- `network_test.go` (#45) — the same fake docker: a docker deploy with a
  loopback source and remote destination writes `host.docker.internal` in
  `.env`, reports `docker` with its one translation, and runs only the up;
  a host deploy writes the address as stored, reports `host` with no
  translation, and runs `network rm -f <project>-net` once after the up; a
  switch by editing the mode and recreating both ways and by a plain deploy
  reports the new mode each time in down/up/network order (network only to
  host); editing only `pipeline.yaml` runs no docker call and leaves the
  last report's old mode; a failed host up runs cleanup then the network; a
  failed network removal leaves the report clean and logs only the kind, not
  the output or network name; host mode off Linux is `unsupported` for
  deploy and recreate with an unchanged tree, no compose call, no event and
  the slot free on a second call while docker mode deploys and a stop works;
  a validation-stopped report names the mode with no translations, an
  `Apply` refusal keeps the translations it wrote, and a stop's report has no
  networking. `internal/httpapi/deploy_networking_test.go` holds the field in
  the POST answer, the finished event and the status report, empty arrays not
  null in host mode, no key on a stop, and the 422 `unsupported` answer and
  sentence. `internal/process/compose_test.go` and `probe_test.go` hold
  `RemoveProjectNetwork`'s exact argument list and refusals and the probe
  run's fixed `--add-host` pair.
- `docker_test.go` (**gated `KPV_TEST_DOCKER`**, skips naming it unset):
  real build+up of a fixture service (no Kafka), a deliberate build failure
  (`RUN echo planted-build-boom && exit 1`) reporting the marker in its
  retained output with no container or network left, double-deploy asserting
  exactly one running container,
  `TestDeployDockerLogFollowerCapturesRestartsAndEndsOnDown` (real compose
  logs capture the container's post-attach lines as `out`, survive `docker
restart`, and end `stopped` with the ring retained on compose down), a
  cancel mid-build (`RUN sleep 45`, canceled at 3 s) leaving no container or
  network, cleanup down included, the runtime-status transition
  running→down→stopped (neverDeployed before deploy, running after up,
  stopped after a real `Down`, and stopped on a fresh store from the
  generated compose file alone), and #33's three:
  `TestDeployDockerStopLeavesASiblingPipelineRunning` (the container and
  network of one are gone, its sibling in the same root still runs, a second
  stop and a stop of a never-deployed one are ok),
  `TestDeployDockerRecreateGivesANewContainer` and
  `TestDeployDockerRecreateWithAFailingBuildEndsStopped`.
  `network_docker_test.go` (#45, same gate) adds
  `TestDeployDockerBridgeModeReachesAHostBroker` (broker published on all
  interfaces and advertising `host.docker.internal:<port>`, stored
  `localhost:<port>`; the report has `docker` and two translations, the
  container's environment holds `host.docker.internal:<port>`, and one
  message moves from the source topic to the destination),
  `TestDeployDockerHostModeReachesALocalhostBroker` (broker published on
  `127.0.0.1` and advertising `localhost:<port>`, same stored connection,
  mode host; no translation, `localhost:<port>` in the container,
  `NetworkMode` host, one message through; skips off Linux) and
  `TestDeployDockerASwitchLeavesNoNetwork` (small alpine fixture, no Kafka:
  `<project>-net` exists after a docker deploy, is gone after a recreate to
  host, is there again after a recreate back to docker, is gone after a
  plain deploy to host and after stop). The two broker cases need the pinned
  `apache/kafka:4.0.0` image and skip by name when it is absent; nothing
  pulls it. The `-run '^TestDeployDocker'` command runs these three beside
  the older cases. The ones before #33 were checked 2026-12-13: Docker
  29.1.3 (client and server), Docker Compose v5.5.0, BuildKit v0.26.2
  (buildx v0.23.0). Run them with:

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
  (compared, never printed). Then a `Recreate` gives a new container,
  one more record with the same key is produced, and the group's offset
  reaches before+2 in the same `kpv-orders`; that nothing is processed
  twice is not asserted, because it is not promised. Then `Down`, clean.
  The deploy part was checked
  2026-12-13 with the versions above and
  `apache/kafka:4.4.0@sha256:833b867a…` brokers:

  ```sh
  docker run -d --rm --name kpv-test-kafka -p 9092:9092 \
    apache/kafka:4.4.0@sha256:833b867a9585a141da455dc2b57431c65cbccb27f11c91f694444cca9f777e0f
  export KPV_TEST_KAFKA=localhost:9092
  cd agent && KPV_TEST_DOCKER=1 KPV_TEST_KAFKA=localhost:9092 \
    go test ./internal/deploy/ -count=1 -v -run '^TestDeployTwoBrokerEndToEnd'
  docker stop kpv-test-kafka
  ```

  The pipeline is in docker mode, so the stored `localhost:9092` source
  connection is translated to `host.docker.internal:9092`; the source
  broker is therefore published on all interfaces (`-p 9092:9092`, not
  `-p 127.0.0.1:9092:9092`) so the container reaches it at Docker's host
  gateway. Its image still advertises `localhost:9092`, so a sidecar in
  the deployed container's network namespace listens at that advertised
  address and forwards to the broker at the gateway; the second broker is
  started by the test with a full KRaft env set advertising the gateway
  address. None of that is shipped behaviour.

Harness limits, named: the docker tests need a daemon and registry
pulls (alpine, python slim, the kafka image) — network and disk; the
missing-docker cases need PATH control (the un-gated feature tests
hold those); the cancel timing uses a fixture build that sleeps; the
real log follower case needs Docker and `alpine:3.22`; the broker e2e
needs both variables and, on a fresh machine, several
minutes of pulls and a pip install. CI wiring of docker tests is
#93's, not re-added here. `--tail=0`'s lost boot lines are a probe
verdict and are deliberately not a timing-sensitive assertion in the
real-docker test.

**Deferred:** the TLS-connection deploy e2e. No TLS-enabled broker
fixture exists in #89's harness today; it stays with #68 slice 2 /
#32-later, named there. The byte-for-byte and redaction criteria it
would exercise are held here for PLAINTEXT and hand-set values, and
in `internal/connectionenv` for resolved credentials.
