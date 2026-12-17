# internal/probe

The containerized Kafka connectivity check (#25, slice 1): the engine behind
`POST /api/connections/probe`, not the route. It builds one small image from
#20's pinned Python base, runs one short-lived container per check, and
answers the fixed result `connection.schema.json` describes. Read the package
comment in `probe.go` first; this page holds the rules the tests and fixtures
hold.

## The canonical client and its limit

`Dockerfile` starts from #20's pinned Python base
(`python:3.10.22-slim-bookworm@sha256:5be5aaecb962a41567bc8041f1e9e3432cb085b037fe057f9a562630b2e4b370`)
and installs `confluent-kafka==2.16.2` (librdkafka 2.16.0) with
`--no-cache-dir`. That is the same librdkafka the TypeScript runtime carries;
the Go runtime uses franz-go, a different stack. Every result says so in
`checkedWith` ("confluent-kafka 2.16.2 (librdkafka 2.16.0), Python; the Go
runtime uses franz-go, which this check does not predict"): the check reports
what the canonical client saw, never a promise about a Go deploy.
`source_test.go` pins the base, the client version and the two script imports.

## Image cache and naming

- `ImageTag()` is `kpv-probe:<12 lowercase hex>`, the first 12 hex digits of
  SHA-256 over the embedded `Dockerfile` and `probe.py` bytes (with a NUL
  between them). Changing either gives a new tag and misses the cache.
- `ensureImage` holds a build mutex, runs `docker image inspect` through
  `process.DockerInspectProbe`, and builds only when that does not exit 0. A
  failed inspect is logged by kind and treated as a miss: a check never trusts
  a tag it could not confirm. The build context is written by
  `projectfs.PrivateScratch.MakeDirectory` (0700 directory, 0600 files, exactly
  the two embedded files) and removed on every path. There is no per-run pip
  install: the image is built once per tag.
- A container name is `kpv-probe-<12 hex>` from six bytes of `crypto/rand`.
  `reserveContainer` keeps the names in flight and draws again if one is
  already there, so even a repeating random source cannot make two concurrent
  checks share a name. No byte of user input enters a container name, image
  tag, context path or env-file name.

## Credentials and the env file

- The stored connection's variables come only from
  `connectionenv.Variables(runtimecontract.Source, connection)`; the probe
  never builds a Kafka client configuration itself.
- `envBytes` is the one place this package calls `Reveal`
  (`source_test.go` holds that). It writes one `KEY=value` line per variable
  in name order to `<scratch>/probe-<12 hex>.env`, a 0600 file in the private
  scratch directory (`projectfs.PrivateScratch`, beside the roots store and
  outside every root). The optional topic is written as `KPV_PROBE_TOPIC`
  after the variables; both `connectionenv` and `plainTopic` refuse line
  feeds and NULs, so a value cannot become a second line.
- The env file path reaches `docker run` only as the validated `{envfile}`
  slot of `process.DockerRunProbe`; the file is removed by a deferred call on
  every path after it was written, including failures, timeouts and canceled
  requests. A removal failure is logged by kind only.
- No credential reaches argv, an image layer, a result, a relayed log line or
  the agent's log: the script on stdin reads the variables from the container
  environment (put there by `--env-file`), and the agent logs only kinds, never
  stderr, stdout or slot values. `probe_test.go` plants a marker and greps the
  result, relayed stderr, agent log, the build context and env-file reads;
  `live_test.go` (gated on `KPV_TEST_DOCKER`) adds `docker inspect` of the
  running container and `docker save` over the image layers.

## The run and its bounds

`probe.py` is handed to `docker run` on stdin (`python3 -`), so the script is
not baked into an argument list or a per-request file. The whole run, build
excluded, is put under `RunTimeout` (30 s). `DockerRunProbe`'s table timeout
(45 s) is the backstop behind it. On timeout, cancellation or any failed run
the engine still calls `docker rm -f` through `process.DockerRemoveProbe`
under its own `RemovalTimeout` (30 s) against a background context — a timed
out or canceled request cannot leave the container behind. The probe's own
cleanup is `--rm` plus the forced removal; a container name is released after
the removal call returns.

The check is read-only: the script fetches metadata, probes TCP
reachability to the seed and the advertised broker hosts, and never produces,
consumes, commits, creates a topic or joins a consumer group.

## Outcome table and fixed sentences

The script's JSON answer is only `{outcome, topic?}`; any broker text stays
inside the container and is never relayed. `resultFromScript` refuses an
unknown outcome, an outcome the request did not allow, a missing topic state
for a requested topic, and anything that does not parse as `io` (the script is
ours, so a malformed answer is a bug, not a connection's failure). The
mapping is the `connection.schema.json` enum and `failures.go`:

| Outcome / kind       | Reachable | Authenticated | Meaning                                                                     |
| -------------------- | --------- | ------------- | --------------------------------------------------------------------------- |
| `ok`                 | true      | true          | metadata fetched; with a topic it was present                               |
| `topicMissing`       | true      | true          | metadata fetched and the topic is absent (only with a requested topic)      |
| `tls`                | true      | false         | reached the broker; TLS handshake or certificate check failed               |
| `auth`               | true      | false         | reached the broker; SASL credentials were rejected                          |
| `advertisedListener` | true      | false         | a seed answered, but a host it advertised could not be reached              |
| `dns`                | false     | false         | a bootstrap host name did not resolve                                       |
| `timeout`            | false     | false         | no broker answered within the bound                                         |
| `connectionValues`   | false     | false         | the stored record could not be mapped to client values; no container starts |

`advertisedListener` is never reported as `timeout` (the script TCP-probes the
advertised hosts after metadata success), and `topicMissing` is never `auth`:
a missing topic is a reachable, authenticated answer with a `missing` topic
state. Both halves of the mapping are held against
`testdata/recorded-outcomes.json`, captured
on 2026-12-14 inside a lab image with the same pinned Python and
confluent-kafka versions against local Redpanda and failure fixtures (the
`$comment` there records each setup). That fixture is evidence of the
classification, not a test that starts a container; `tls` and
`advertisedListener` both have recorded entries.

## Route-level refusals and wiring

`Runner.Probe` returns a `Result` for a check that ran (even a failed one) and
an `*Error` with one of `invalid`, `notFound`, `prerequisites` or `io` for a
check that never ran. `prerequisites` carries the unavailable Docker entry's
fixed sentence; a nil scratch or unreachable store is `io`. The HTTP route
`POST /api/connections/probe` is thin (`internal/httpapi/connections.go`):
strict body, narrow `Prober` interface, generated `ProbeResult` conversion and
fixed error sentences in `probeFailures`. `cmd/agent/main.go` opens
`projectfs.OpenPrivateScratch(roots, probe.ScratchDirectoryName)` and wires
`probe.New` into `httpapi.Options.Probe`.

## Docker only through process

This package imports `internal/process` and calls only `process.RunProbe`
(for `DockerBuildProbe`, `DockerInspectProbe`, `DockerRunProbe`,
`DockerRemoveProbe`) and `process.KindOf`; `source_test.go` fails any other
`process.` call, and `internal/probe` is on `processImporters` in
`internal/projectfs/boundary_test.go` for `RunProbe` alone. No `os`, `net`,
`path/filepath`, `os/exec` or `syscall` import: files are reached through
`projectfs.PrivateScratch` and processes through `process`. The four
templates and slot validation are in `internal/process/probe.go`, documented
in `internal/process/CLAUDE.md`.

## Tests

- `probe_test.go`: unit tests over a fake Docker (`fakeDocker`) — the fixed
  mapping from every recorded outcome, `probe.py`'s own metadata classifier run
  against the recorded librdkafka code and stderr text (with a stand-in
  `confluent_kafka` module, so no client is installed on the host), topic
  present/missing/invalid, build
  cache and concurrent first builds, removal on failure, timeout, interruption
  and cancellation, container-name collision under concurrent checks, env-file
  contents/removal on every path, credential-leak greps over result, logs,
  relayed stderr and what was written to scratch, and tag/name/topic shapes.
- `source_test.go`: import allowlist, the one `Reveal` call site, the one
  `process.RunProbe` entry point, and the pinned Dockerfile/script versions.
- `live_test.go` (gated): needs `KPV_TEST_DOCKER=1` and the built probe image
  (or `KPV_TEST_PROBE_BUILD=1` to let the first check build it), plus a Docker
  daemon. It runs a real container to prove forced removal on timeout, the
  scratch directory empty afterwards, `docker save` layers free of the planted
  password, and `docker inspect` of a running probe carrying the value only in
  `Config.Env`. It does not pull images or start Kafka; with no built image it
  skips, and the disk-constrained harness may skip it. `recorded-outcomes.json`
  is the evidence for the librdkafka classifications in the meantime.
