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
  `connectionenv.VariablesIn(connectionenv.NetworkDocker, runtimecontract.Source, connection)`;
  the probe never builds a Kafka client configuration itself.
  The check answers for docker mode, the default: a stored loopback bootstrap
  host (`localhost` in any case, `127.0.0.1`, `[::1]`) is written as
  `host.docker.internal` with its port, as a docker-mode deploy writes it,
  and `process.DockerRunProbe` gives the container the fixed
  `--add-host host.docker.internal:host-gateway` pair. A connection belongs
  to no pipeline, so it has no mode of its own and host mode is not checked
  separately; the translations do not appear in the result. The host-side
  attempt below keeps the stored addresses, where `localhost` means this
  computer.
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
- The PEM values (CA certificate, client certificate and key) arrive base64
  encoded and reach the client as text (`decoded` in `probe.py`):
  confluent-kafka reads bytes in `ssl.ca.pem` and the other PEM settings as
  no certificate at all. A value that is not base64 of UTF-8 text answers
  `connectionValues` (`TestTheScriptPassesPEMValuesAsText`,
  `TestACertificateThatIsNotUTF8IsAConnectionValue`).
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

Inside the container the script runs three phases, all inside `RunTimeout`:
every seed is tried over TCP at the same time (5 s per socket, 10 s
overall), then one metadata request (15 s), then every address the brokers
advertised at the same time (3 s overall; a seed that already answered is
not tried again, and at most 64 advertised addresses are tried in broker id
order, `MAX_TRIED`; a seed that answered uses up none of those places). Name
resolution ignores the socket timeout, so the overall bound of a phase is
what bounds it, and an address with no answer by then counts as `timeout`.
The host attempt (`reachableFromHost` below) comes after the container is
gone and has its own `HostReachTimeout` (3 s).

The check is read-only: the script fetches metadata, probes TCP
reachability to the seed and the advertised broker hosts, and never produces,
consumes, commits, creates a topic or joins a consumer group.

## Outcome table and fixed sentences

The script's JSON answer is only `{outcome, topic?, advertised?}`; any other
broker text stays inside the container and is never relayed.

- `advertised` is the only value a broker supplied that leaves the
  container: the addresses the brokers advertised that the container could
  not reach, written only with `advertisedListener`. Each is `host:port`
  (an IPv6 host in brackets) and must match `ADVERTISED_ADDRESS`, the
  schema's `$defs/advertisedAddress`, at most 261 characters; a value outside
  the pattern is left out, never changed. At most eight (`MAX_ADVERTISED`,
  `MaxAdvertised`), in broker id order, one per broker id and no address
  twice; only the first 64 unreachable advertised addresses are tried
  (`MAX_TRIED`), so a broker advertising more cannot extend the run. Go
  checks the list again (`advertisedOf`) and answers `io` for an empty, null
  or longer list, an entry outside the pattern, or a list beside any other
  outcome.
- The client's `debug` setting is exactly `"metadata"`: it logs the brokers
  the seed advertised, also when the request then fails. `"all"`, `"conf"`
  or `"security"` would log the configuration, credentials included
  (`TestTheScriptAsksForMetadataDebugOnly`).
- `run()` points fd 2 at a file inside the container until the process ends,
  because librdkafka's threads go on logging after `list_topics` returns.
  Only the fixed `probe: <code>` line from `say()` reaches the real stderr,
  and the agent does not relay that either (`TestNoBrokerTextLeavesTheScript`).

When the metadata request fails, the script decides in this order:

1. The error code: the auth, TLS and configuration codes answer `auth`,
   `tls` and `connectionValues` directly.
2. An unreachable endpoint learned from the METADATA debug lines, the ones
   that name each advertised broker with its `NodeId`: if one of those
   addresses does not answer within the advertised bound, the answer is
   `advertisedListener` with those addresses.
3. The words of the error and the log: the metadata debug lines are removed
   from the log, and thread names (`[thrd:...]`) and broker names
   (`sasl_ssl://...` and the like) are removed from both the log
   (`for_classify`) and the error text (`classify`): "ssl", "certificate" or
   "tls" is `tls`, then "authentication", "sasl" or "invalid credentials" is
   `auth`, and anything else is `advertisedListener`. The names are removed
   because on every SASL or TLS connection each log line's thread and broker
   names hold "sasl" or "ssl", the error text can carry a broker name too,
   and the debug lines can hold any of the words, so with them a wrong
   password on SASL_SSL read as a TLS failure. Only what librdkafka says
   happened may decide.

`resultFromScript` refuses an unknown outcome, an outcome the request did not
allow, a missing topic state for a requested topic, and anything that does
not parse as `io` (the script is ours, so a malformed answer is a bug, not a
connection's failure). The mapping is the `connection.schema.json` enum and
`failures.go`:

| Outcome / kind       | Reachable | Authenticated | Meaning                                                                                                                                                     | May carry           |
| -------------------- | --------- | ------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------- |
| `ok`                 | true      | true          | metadata fetched; with a topic it was present                                                                                                               |                     |
| `topicMissing`       | true      | true          | metadata fetched and the topic is absent (only with a requested topic)                                                                                      |                     |
| `tls`                | true      | false         | reached the broker; TLS handshake or certificate check failed                                                                                               |                     |
| `auth`               | true      | false         | reached the broker; SASL credentials were rejected                                                                                                          |                     |
| `advertisedListener` | true      | false         | a seed answered TCP, but an address the brokers advertised did not answer, or metadata failed for a reason the log does not name                            | `advertised`        |
| `dns`                | false     | false         | no seed answered and every bootstrap host name failed to resolve                                                                                            | `reachableFromHost` |
| `timeout`            | false     | false         | no seed answered within the seed bound, or the whole run hit `RunTimeout` or was canceled (then without `reachableFromHost`)                                | `reachableFromHost` |
| `connectionValues`   | false     | false         | the stored record could not be mapped to client values; no container starts when `connectionenv` refuses the record, and the script answers it for the rest |                     |

The script's `connectionValues` covers a missing bootstrap list or SASL
value, a bootstrap address it cannot split, a PEM value that is not base64
of UTF-8 text, and the client's own configuration error codes.

`advertisedListener` is never reported as `timeout`: every seed already
answered TCP before the metadata request, and the script tries the
advertised addresses both after metadata succeeded and, when the debug lines
named brokers, after it failed. `topicMissing` is never `auth`: a missing
topic is a reachable, authenticated answer with a `missing` topic state.
Both halves of the mapping are held against
`testdata/recorded-outcomes.json`. Its first seven entries were captured on
2026-12-14 inside a lab image with the same pinned Python and confluent-kafka
versions against local Redpanda and failure fixtures (the `$comment` there
records each setup). The four entries with a `log` were captured on
2026-12-25 in the probe image against `apache/kafka:4.0.0`, with the
metadata debug log on: `log` is the one line that decided, and an
`advertised` list is the addresses the script should read from it. That
fixture is evidence of the classification, not a test that starts a
container.

## reachableFromHost

`reachableFromHost` (`hostreach.go`) is asked only when the script itself
answered `dns` or `timeout`, so no seed answered inside the container; never
after a run that hit `RunTimeout` or was canceled, which may have reached
one, and the answer is dropped if the request is canceled while it runs. It
tries only the connection's stored bootstrap addresses, never an address a
broker sent, all at the same time under `HostReachTimeout` (3 s), and stops
at the first that connects. It writes no byte to a connection it opens,
closes each one, and logs nothing, so no address reaches the agent's log
(`TestTheAgentLogHoldsNoAddress`). `true` means something listens there for
this computer but not for Docker's network, the usual case being a listener
on the host's own loopback; it does not mean that the listener is Kafka.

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
`internal/projectfs/boundary_test.go` for `RunProbe` alone. No `os`,
`path/filepath`, `os/exec` or `syscall` import: files are reached through
`projectfs.PrivateScratch` and processes through `process`. `net` is imported
in `hostreach.go` alone and only `net.Dialer` is used there, for the host
attempt above (`TestOnlyHostReachUsesTheNetworkAndOnlyItsDialer`); no other
file may import it, and `net/http` nowhere. The four templates and slot
validation are in `internal/process/probe.go`, documented
in `internal/process/CLAUDE.md`.

## Known limits

- A client without TLS on a TLS listener sees only closed connections, and
  nothing in its log names the cause, so the check answers
  `advertisedListener` with no `advertised` list (the recorded
  `tls-listener-without-tls` entry). This is accepted.
- A check that ends in `advertisedListener`, `auth` or `tls` can take 16 to
  19 s, because the metadata request uses its whole 15 s before it fails.
- The page does not show `advertised` or `reachableFromHost` yet; that is a
  later part of #45.

## Tests

- `probe_test.go`: unit tests over a fake Docker (`fakeDocker`) — the fixed
  mapping from every recorded outcome, `probe.py`'s own metadata classifier run
  against the recorded librdkafka code and stderr text (with a stand-in
  `confluent_kafka` module, so no client is installed on the host),
  `TestTheRecordedLogsGiveTheRecordedAnswer` running `probe.py`'s log readers
  and classifier over each recorded `log` line without a connection, topic
  present/missing/invalid, build cache and concurrent first builds, removal on failure, timeout, interruption
  and cancellation, container-name collision under concurrent checks, env-file
  contents/removal on every path, credential-leak greps over result, logs,
  relayed stderr and what was written to scratch, and tag/name/topic shapes.
- `script_test.go`: `probe.py` itself, run by the host's `python3` against
  the stand-in module and a 127.0.0.1 seed: the advertised addresses it
  reports (id order, the pattern, the cut at eight, the cut at 64 tried
  advertised addresses, a seed left out and not using up an attempt, one
  advertised bound for several dead brokers), auth and tls told apart from
  thread and broker names and debug lines (in the log and in the error
  text), the bounds, the metadata-only debug setting, PEM values as text,
  and that no broker text leaves it.
- `hostreach_test.go`: the host attempt against a live listener (which
  receives no byte), a closed port, one dead and one live address, and a
  canceled request that returns at once; when the engine asks it
  (only after the script's own `dns` or `timeout`, never after a timed out or
  canceled run), the agent log free of every address, and the agent's check
  of the script's `advertised` list. The env file the container reads names
  `host.docker.internal` for a stored `localhost` bootstrap and leaves a
  remote broker unchanged, while the host attempt still receives the stored
  addresses.
- `source_test.go`: import allowlist, `net` in `hostreach.go` alone for
  `net.Dialer`, the one `Reveal` call site, the one `process.RunProbe` entry
  point, and the pinned Dockerfile/script versions.
- `live_test.go` (gated): needs `KPV_TEST_DOCKER=1` and the built probe image
  (or `KPV_TEST_PROBE_BUILD=1` to let the first check build it), plus a Docker
  daemon. It runs a real container to prove forced removal on timeout, the
  scratch directory empty afterwards, `docker save` layers free of the planted
  password, and `docker inspect` of a running probe carrying the value only in
  `Config.Env`. The advertised-address, SASL_SSL and docker-mode cases start
  their own `apache/kafka:4.0.0` brokers, named `kpv-probe-test-<12 hex>` or
  `kpv45-test-probe-kafka-<12 hex>` and removed afterwards; they skip when
  that image is not on the machine and never pull it.
  `TestLiveTheCheckNamesTheAdvertisedAddress` reads the advertised address
  after metadata answered and after it failed, and a healthy broker;
  `TestLiveTheCheckReachesAHostBrokerAsDockerModeDoes` starts one broker
  advertising `host.docker.internal` and one advertising `localhost`, both
  published on all interfaces, and holds that a stored `localhost` bootstrap
  is `ok` against the first and `advertisedListener` with exactly
  `localhost:<port>` against the second;
  `TestLiveTheCheckSaysWhenOnlyTheHostReachesTheBootstrap` a listener on the
  host's 127.0.0.1, a closed port and a name that does not resolve;
  `TestLiveTheCheckTellsAWrongPasswordFromATLSFailure` a SASL_SSL broker with
  the right password, a wrong one, and no CA certificate. CI does not run
  them. From `agent/`:

  ```sh
  KPV_TEST_DOCKER=1 KPV_TEST_PROBE_BUILD=1 go test -count=1 -v -run '^TestLive' ./internal/probe
  ```
