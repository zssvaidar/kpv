# internal/sample

Live-message sampling (#26): a bounded set of messages pulled from a topic
through a stored connection, agent-side with franz-go. What it may import is
in `agent/CLAUDE.md` (`source_test.go`). The shapes are
`schema/connection.schema.json`'s `sampleRequest`, `sampleResult`,
`sampledMessage` and `sampleError`; the route is `POST
/api/connections/sample` in `internal/httpapi/sample.go`.

## The client, and why there is no consumer group

- `github.com/twmb/franz-go` v1.22.3 (`pkg/kgo`), the version #89 pins for
  the generated Go runtime, added as a direct agent dependency in this change
  (it was absent from `agent/go.mod` before; the generator is Go templates
  and never imported it). Settings mapping parity for Go pipelines is exact;
  for Python and TypeScript pipelines the wire behaviour is the same protocol
  under a different stack. That is the stated limit, as #25's probe states
  its Python-canonical choice. #25's probe stays a containerized Python
  client; this package shares its failure vocabulary only where the kinds
  genuinely overlap (`dns`, `tls`, `auth`, `advertisedListener`, `timeout`)
  and no code with it.
- No consumer group at all. The pinned API consumes directly:
  `AddConsumePartitions` at each partition's `NewOffset().AtEnd()` creates no
  group on the broker, commits nothing and cannot disturb a pipeline's group
  (`runtimecontract.DefaultConsumerGroup(pipelineID)` is never named here).
  No ephemeral-group fallback was needed, which this paragraph is the
  evidence for. `TestLiveSampleLeavesControlGroupOffsetsUnchanged` asserts a
  control group's committed offset is identical before and after a sample.
- Start position is latest-end, fixed, with no request parameter. An empty
  idle result means no message arrived during the idle window, not that the
  topic is empty. Earliest-offset (historical) sampling is a different
  feature and out of scope.

## Bounds (builder-pinned, server-side)

`sample.go`'s constants, each replaceable through `Options` so tests pin
short values instead of huge fixtures:

| Bound                    | Value                              | Rule                                                                                                            |
| ------------------------ | ---------------------------------- | --------------------------------------------------------------------------------------------------------------- |
| `DefaultCount`           | 10                                 | An absent count waits for this many.                                                                            |
| `MaxCount`               | 100                                | Above is `invalid` with the cap in the sentence, never clamped. Below 1 likewise.                               |
| `DefaultMaxPayloadBytes` | 64 KiB                             | A longer payload returns its first 64 KiB, `truncated: true`, original length in `valueBytes` (always present). |
| `DefaultDeadline`        | 15 s                               | The whole sample, metadata included. On expiry the collected messages return with outcome `timeout`.            |
| `DefaultIdleWindow`      | 3 s                                | No message for this long (from the last one, or the start) ends the wait as `idle`.                             |
| `DefaultMaxConcurrent`   | 4                                  | A fifth concurrent sample answers `busy` rather than queueing.                                                  |
| fetch window             | 16 MiB total / 4 MiB per partition | franz-go fetch buffering while a sample drains it; transient, independent of count.                             |

Outcomes are answers, not HTTP errors, once the sample ran: `count`, `idle`,
`timeout` in `sampleResult`. The count, payload and deadline bounds are what
make the response size bounded: at most `MaxCount` messages of at most the
payload cap each. A key or a header value larger than the cap is returned
whole rather than silently shortened, because the schema carries no
truncation marker for them; each is still bounded by the broker's own maximum
message size and by the fetch window above, which is the honest limit of
that claim.

## Message fidelity (`message.go`)

- `MapRecord` is pure and broker-free; it is the data contract #30/#31 will
  consume. Key, headers in order (repeated names included), timestamp
  (RFC 3339 UTC, milliseconds), partition and offset pass through.
- Encoding, identical for key, value and header values: valid UTF-8 with no
  NUL renders as text; anything else renders standard base64 with
  `base64` on that field's marker (`keyEncoding`, `valueEncoding`). It
  round-trips byte-for-byte and is never lossy-decoded. Absent marker means
  text.
- Null is not empty: a nil franz key or header value (Kafka's absent) maps
  to JSON null; a present empty byte string maps to `""`. A payload is never
  null: a tombstone's empty value is `""` with `valueBytes: 0`.
- Truncation keeps the payload's first cap-many bytes and spells those bytes
  by the same rule, so a cap that splits a character yields a base64 field
  whose decoded bytes are exactly the kept prefix.

## Credentials, and what is never written

- The stored record is read in-process through `connections.Store.Get` (the
  `Getter` interface), as deploy's `connectionenv` reads it. httpapi never
  calls `Get` and never holds a credential (`TestNoHandlerHoldsACredentialAsAString`
  still holds); the sampler is the one that reads them.
- Resolved values exist only inside the client options built by
  `tlsConfigFor` (the client key, into `tls.X509KeyPair`) and `saslFor` (the
  password, into the mechanism) — the only two `Reveal` callers
  (`source_test.go`), besides the store file's own `encodeStore`. Errors
  carry a kind and fixed sentences only; logs carry the kind and the
  connection name only. `classify` reads the kind out of a failure's text
  and discards the text.
- The settings mapping (`clientOptions` in `franz.go`) follows #89's Go
  column for every `securityProtocol` and `saslMechanism` the schema allows:
  `SeedBrokers`, `DialTLSConfig` with a pool from the record's CA PEM text
  (the system pool when it carries none) and the client pair when it carries
  both halves, `sasl/plain` and `sasl/scram` (`AsSha256Mechanism`,
  `AsSha512Mechanism`). `client_test.go` holds the whole matrix broker-free.
- A message payload that echoes a secret is user data and is returned
  as-is. That is sampling's point, stated plainly: the hygiene claim covers
  connection credentials, never message contents.
- Sampling writes no file at all: no `.env`, no temp file, no retention
  beyond the response. The package imports no filesystem or process package
  (`source_test.go`), and `TestTheSampleEndpointWritesNoFile` snapshots the
  scratch tree around samples.

## Failure kinds (`classify.go`, `franz.go`)

Pre-sample failures answer `sampleError` (statuses in httpapi's table):
`invalid` (problems name the field; a count over the cap names the cap),
`notFound` (no such connection), `topicMissing`, `dns`, `tls`, `auth`,
`advertisedListener`, `timeout`, `busy`, `io`.

- Metadata comes first, for the named topic alone with auto-creation off, so
  a missing topic is `topicMissing` — distinct from `auth` and from every
  connect failure — instead of being created empty and answering `idle`.
  An unseen topic is re-asked for `metadataTopicGrace` (1 s) first: a topic
  created moments earlier can answer `UNKNOWN_TOPIC_OR_PARTITION` until the
  broker's metadata converges, and the empty-topic live test caught exactly
  that.
- `classify` maps franz-go's failure texts (it reports dial and broker
  failures as strings, not typed kinds) onto the kinds, specific before
  deadline: a dial failure retried until its context ended still names its
  cause. A refused or unreachable broker in the connect phase answers
  `timeout`, there being no closer kind in the schema: the sampler waited
  for a broker and none answered within the phase's deadline.
- Provenance, from the recorded run below: `tls` and `dns` were captured
  live (`broker closed the connection immediately after a dial, which often
happens if the client is using TLS when the broker is not expecting it:
is TLS misconfigured...`; `unable to dial: dial tcp: lookup
kpv-nonexistent.invalid ...: no such host`), as was `auth` against the
  SASL broker (the broker logged `Authentication failed: Invalid username or
password`; the client-side text pinned in `classify_test.go` is kerr's
  `SASL Authentication failed.`). `advertisedListener` is recorded-only:
  no harness broker here advertises an unusable listener, so its row is
  pinned against the recorded text shape in `classify_test.go` and flagged
  as such. A client upgrade that rewords any of these texts fails
  `classify_test.go` rather than reclassifying quietly.

## Running the live tests

Gated on both `KPV_TEST_DOCKER` and `KPV_TEST_KAFKA`; unset, each skip names
both. The mapping layer, bounds, outcomes and classification are covered
broker-free, so a skip never masks a logic regression; QA still needs one
non-skip run:

```sh
docker run -d --rm --name kpv-test-kafka -p 127.0.0.1:9092:9092 \
  apache/kafka:4.4.0@sha256:833b867a9585a141da455dc2b57431c65cbccb27f11c91f694444cca9f777e0f
until docker exec kpv-test-kafka /opt/kafka/bin/kafka-topics.sh \
  --bootstrap-server localhost:9092 --list >/dev/null 2>&1; do sleep 1; done
export KPV_TEST_DOCKER=1 KPV_TEST_KAFKA=localhost:9092
(cd agent && go test ./internal/sample/ -run Live -count=1)
(cd agent && go test ./internal/httpapi/ -run TestLiveSampleEndpointOverHTTP -count=1)
(cd agent && go test ./internal/httpapi/ -run TestLiveReplayLeavesThePipelinesGroupAndTopicsAlone -count=1)
docker stop kpv-test-kafka
```

The wrong-password check also needs a SASL_PLAINTEXT broker
(`KPV_TEST_KAFKA_SASL`), which the default harness does not run (#107's).
The recorded run used a second container of the same image with a
`PlainLoginModule` JAAS file for user `svc` mounted in and
`KAFKA_LISTENERS=SASL_PLAINTEXT://:9092,CONTROLLER://:9093,INTERNAL://:9094`
with `INTERNAL` (PLAINTEXT) as the inter-broker listener, published on
`127.0.0.1:9094`. Without the JAAS file the broker cannot start SASL; with
it, `TestLiveSampleWrongPasswordIsAuth` answers `auth`.

Recorded run, 2026-12-13: Docker server 29.1.3, broker
`apache/kafka:4.4.0@sha256:833b867a9585a141da455dc2b57431c65cbccb27f11c91f694444cca9f777e0f`,
Go 1.27.3, franz-go v1.22.3. All of `go test ./internal/sample/ -run Live`
passed (latest-end fidelity, empty→idle, missing→topicMissing,
timeout-partial, oversize truncation, control-group offsets unchanged,
tls, dns, and auth against the SASL broker), as did
`TestLiveSampleEndpointOverHTTP` in `internal/httpapi`. The image was
already present on the host; no pull was needed and no disk cleanup arose
beyond stopping the two test containers.
