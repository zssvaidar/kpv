# internal/runtimecontract

The contract the generated Python, TypeScript and Go runtimes (#17, #18, #19),
their images (#20) and the deploy-time environment mapping (#68) share (#89).
This page is the contract: a rule that is not here, with the case that holds
it, is not part of it. The cases are `testdata/cases.json`. Expressions and
field paths are #90's (`internal/expression`), and only referred to here.

What code spells is in `contract.go`: the variable table (`Names(side)` and
one constant per name), the exit codes, `DefaultConsumerGroup`, the
dead-letter header names and `LowestPython`. A variable name is spelled there
and nowhere else; #17-#19's generators and #68's mapping use the constants.
The package imports nothing from the agent and nothing but the standard
library (`source_test.go`).

## The environment variable table

For `<SIDE>` each of `SOURCE` and `DESTINATION`, in table order, which is the
order a runtime checks them in (source side first):

| Variable                            | Value                                                                     | Absent means                     |
| ----------------------------------- | ------------------------------------------------------------------------- | -------------------------------- |
| `KPV_<SIDE>_BOOTSTRAP_SERVERS`      | the record's `bootstrapServers` joined by `,` in their order, no spaces   | a configuration error, `missing` |
| `KPV_<SIDE>_SECURITY_PROTOCOL`      | `PLAINTEXT`, `SSL`, `SASL_PLAINTEXT` or `SASL_SSL`, the schema's spelling | `PLAINTEXT`                      |
| `KPV_<SIDE>_SASL_MECHANISM`         | `PLAIN`, `SCRAM-SHA-256` or `SCRAM-SHA-512`                               | no SASL                          |
| `KPV_<SIDE>_SASL_USERNAME`          | the username as written, 1 to 1024 characters                             | no SASL                          |
| `KPV_<SIDE>_SASL_PASSWORD`          | the password as written, 1 to 1024 characters                             | no SASL                          |
| `KPV_<SIDE>_TLS_CA_CERTIFICATE`     | base64 of the PEM text                                                    | the system's trusted CAs         |
| `KPV_<SIDE>_TLS_CLIENT_CERTIFICATE` | base64 of the PEM text                                                    | no client certificate            |
| `KPV_<SIDE>_TLS_CLIENT_KEY`         | base64 of the PEM text                                                    | no client key                    |

- the table covers every field of `connection.schema.json` `$defs/connection`
  but `name`, which a runtime never sees. No name is shared between the sides,
  and there is no third side: a validate step's dead-letter topic is produced
  to through the `DESTINATION` variables, on the destination's connection
- a bootstrap value keeps each entry exactly, so `[::1]:9092` survives
  (`env-bootstrap-list-and-ipv6`)
- each PEM field is the base64, standard alphabet and padded
  (`^(?:[A-Za-z0-9+/]{4})*(?:[A-Za-z0-9+/]{2}==|[A-Za-z0-9+/]{3}=)?$`), of the
  field's exact text, line feeds included, because the `.env` write refuses a
  value holding a line feed (`internal/secrets/CLAUDE.md`). A runtime matches
  that pattern before decoding, since Go's and Node's decoders accept more.
  The decoded text is handed to the Kafka client as text, never written to a
  file
- an unset optional field has no variable (#68 writes it so); an absent
  `KPV_<SIDE>_SECURITY_PROTOCOL` means `PLAINTEXT`
- every name starts with `KPV_`, and that prefix is reserved for the tool. A
  pipeline whose `runtimeConfiguration.environmentVariableNames` lists a
  `KPV_` name is a finding for #36, not something a runtime resolves. A
  runtime ignores a `KPV_` variable the table does not have, and so does
  `KPV_TEST_KAFKA` below, which only tests read

A runtime checks every variable before it connects. The first problem in table
order stops it with exit code 78 and one `configurationError` line naming the
variable, never its value. The kinds, checked in this order for each
variable:

- `missing`: a bootstrap variable is absent; with a `SASL_` protocol, the
  mechanism, username or password is absent; with `SSL` or `SASL_SSL`, a
  client certificate is set without its key or a key without its certificate
  (the absent one is named)
- `empty`: the variable is present but empty, optional ones included
- `notAllowed`: a SASL variable with a protocol other than `SASL_PLAINTEXT`
  and `SASL_SSL`, or a TLS variable with one other than `SSL` and `SASL_SSL`
- `invalid`: a value the connection schema would refuse. A protocol or
  mechanism outside its enum (case-sensitive); a bootstrap entry that does not
  match `$defs/bootstrapServer`'s pattern (an empty entry, a space, no port), a
  duplicate entry compared ignoring letter case, more than 64 entries; a
  username or password over 1024 characters; base64 that does not match the
  pattern or decode, or decodes to over 65536 bytes or to text with no
  `-----BEGIN CERTIFICATE-----` ... `-----END CERTIFICATE-----` block (for a
  certificate) or no `PRIVATE KEY`, `RSA PRIVATE KEY` or `EC PRIVATE KEY` block
  (for the key). Whether the PEM parses is the client's to find out when it
  connects, a `connectFailed`

Cases: `env-bootstrap-only`, `env-bootstrap-list-and-ipv6`, `env-every-variable-valid`, `env-sasl-plaintext-plain`, `env-source-bootstrap-missing`, `env-destination-bootstrap-missing`, `env-nothing-set`, `env-present-but-empty`, `env-unknown-protocol`, `env-unknown-mechanism`, `env-sasl-field-with-plaintext`, `env-tls-field-with-sasl-plaintext`, `env-sasl-password-missing`, `env-client-key-without-certificate`, `env-client-certificate-without-key`, `env-bootstrap-not-host-port`, `env-bootstrap-empty-entry`, `env-bootstrap-space`, `env-bootstrap-duplicate`, `env-pem-not-base64`, `env-pem-unpadded-base64`, `env-pem-not-a-certificate`

## Starting

A runtime starts in this order: write the startup line; load the user's code
(Python and TypeScript; Go's is compiled in); check the variables; connect.
So a configuration error is always the line after the startup line, and a
missing custom-code file is found with no variable set (#20 relies on that).

- consumer group: a source with no `consumerGroupId` joins `kpv-<pipeline id>`
  exactly (`DefaultConsumerGroup`, which #32 uses too); a given one is used as
  written. Cases: `consumer-group-default`, `consumer-group-given`
- defaults are the schema's and only the schema's: `autoOffsetReset` `latest`,
  `acks` `all`, `preserveKey` true, `messageFormat` `json` on both blocks,
  `keepOnMatch` true, `dropUnmappedFields` false, a validation rule's
  `required` true, `logLevel` `info`. A custom-code step with no `timeoutMs`
  has no time limit. The startup line reports the source and destination
  values in effect. Cases: `defaults-overridden`, `filter-keep-on-match`,
  `transform-merges`, `validate-required-drop`, `pass-through-keeps-the-record`

## Delivery

- at least once: a message's offset is committed only after its output is
  acknowledged by the broker (or handed to the client and flushed with `acks`
  `0`), its dead letter is acknowledged, or its drop is decided. A runtime
  that stops before that re-reads it on its next start. Commits are Kafka's:
  the offset after the last final message of each partition
- one message at a time, in the order the consumer delivers them; the
  destination records are in that order
- a case's `commits` is what is committed when the run ends: every final
  message before a failure is committed before the runtime exits, and the
  failing message and everything after it are not. Cases:
  `pass-through-keeps-the-record`, `json-value-does-not-parse`,
  `validate-fail`, `produce-refused`

## The message

What a step sees and returns:

| Part                            | Python                                     | TypeScript                                               | Go (`kpv.local/runtime/kpv`)                 |
| ------------------------------- | ------------------------------------------ | -------------------------------------------------------- | -------------------------------------------- |
| key, bytes or absent            | `key: bytes \| None`                       | `key: Uint8Array \| null`                                | `Key []byte`, `nil` absent                   |
| value                           | `value`                                    | `value: unknown`                                         | `Value any`                                  |
| headers, in order               | `headers: list[tuple[str, bytes \| None]]` | `headers: { name: string; value: Uint8Array \| null }[]` | `Headers []kpv.Header{Name, Value}`          |
| timestamp, ms since the epoch   | `timestamp: int`                           | `timestamp: number`                                      | `Timestamp time.Time`                        |
| source topic, partition, offset | read-only `topic`, `partition`, `offset`   | `readonly topic`, `partition`, `offset` (numbers)        | methods `Topic()`, `Partition()`, `Offset()` |

- the value of a `json` payload is the parsed JSON in the language's own
  terms (Python's `json` types; JavaScript's; Go's `map[string]any`, `[]any`,
  `string`, `float64`, `bool`, `nil`), and of a `text` payload a string
- headers keep their order, repeated names and binary values; a header may
  have no value (`None`, `null`, a `nil` `Value`). An empty key is a key
- the destination record has the source key when `preserveKey` is true and no
  key when it is false, unless custom code set a different key, which is kept
  either way (a key equal to the source key counts as the source key). It
  carries the headers and the source timestamp unless custom code replaced
  them
- keyed records land on the partition Kafka's Java client would choose:
  `(murmur2(key) & 0x7fffffff) % partitions`, the same in all three runtimes.
  `partitioning` in the cases holds vectors read back from a real broker fed
  by Kafka's Java console producer (all but the binary key, which the console
  producer cannot send); `cases_test.go` holds them against a reference
  murmur2. A record with no key goes where the client puts it
- Cases: `pass-through-keeps-the-record`, `preserve-key-false`,
  `custom-code-key-survives-preserve-key-false`,
  `custom-code-replaces-headers-and-timestamp`

## Payload formats

- `json`: the value is parsed as JSON before the first step and serialized
  after the last, as compact UTF-8 JSON. Member order and number spelling are
  not part of the contract; the cases compare a `json` value by value, numbers
  as doubles (#90). A value that does not parse fails the source block: a
  `stepFailure` with the source block's id and `invalidPayload`, exit 70,
  nothing more read
- `text`: the value is passed as a string and produced as its UTF-8 bytes. A
  value that is not UTF-8, and a pipeline whose two blocks have different
  formats, are #107's
- a record with no value (a tombstone) runs no step, in either format, and is
  produced with no value, its key (by `preserveKey`), headers and timestamp
  kept
- Cases: `json-value-is-reserialized`, `json-value-does-not-parse`,
  `text-value-passes-as-a-string`, `tombstone-skips-the-steps`,
  `tombstone-in-text`

## Steps

The steps run in `processingSteps` order; a dropped message runs no later
step and is committed.

- filter: the expression is evaluated against the payload; only a result of
  exactly `true` is a match. `keepOnMatch` true keeps a match and drops the
  rest; false drops a match and keeps the rest. Cases: `filter-keep-on-match`,
  `filter-drop-on-match`, `filter-only-true-matches`
- transform: every mapping's expression reads the payload as it entered the
  step; the mappings are then written in order, a later one to the same field
  winning. `dropUnmappedFields` false writes them into a copy of the payload,
  true into an empty object. A nested `targetField` (`customer.name`) creates
  the objects on its path and keeps the other members of one that exists; a
  path through a value that is not an object is #107's. Cases:
  `transform-merges`, `transform-drops-unmapped`, `transform-nested-target`,
  `transform-nested-target-drops-unmapped`, `transform-reads-the-input`
- validate: the rules are checked in order and the first that fails makes
  the message invalid. A field is present when its path resolves to a member,
  whatever the member holds; a `text` payload has no fields. `required` (true
  when left out) fails an absent field; an absent field that is not required
  passes. `fieldType`, when given, fails a present field whose JSON type
  differs: `string`, `number` (an integer is one), `boolean`, `object`,
  `array`. `null` is present but has no `fieldType`, so it satisfies
  `required` and fails any `fieldType`. `onInvalid`:
  - `drop` drops it
  - `deadLetter` produces the message as it entered the step to
    `deadLetterTopic` through the destination side: its key whatever
    `preserveKey` says, its value serialized in the destination's format, its
    headers followed by `kpv-dead-letter-step` (the step id) and
    `kpv-dead-letter-field` (the failing rule's `field`), its timestamp. A
    `deadLettered` line is written. A refused dead letter is a
    `kafkaFailure` named by the validate step
  - `fail` is a `stepFailure` with `validationFailed`
  - Cases: `validate-required-drop`, `validate-not-required`,
    `validate-field-types`, `validate-null-field`, `validate-dead-letter`,
    `validate-fail`, `dead-letter-refused`
- an expression that fails to evaluate (the errors #90 lists) is a
  `stepFailure` with `expression`

## Custom code

A custom-code step calls the function named `configuration.entrypoint` in the
file `customCode.path` names, resolved against the pipeline directory (the one
holding `pipeline.yaml`, and the parent of `generated/`; not the working
directory). `customCode.symbol` is where an editor opens the file; the
runtime never reads or calls it, so when it differs from `entrypoint`,
`entrypoint` is called.

- Python: `def <entrypoint>(message)`, a module-level function of the file,
  which is loaded once by its path at startup with the pipeline directory
  first on `sys.path`. It returns the message it was given, changed in place
  or not, or `None` to drop it
- TypeScript: an exported `function <entrypoint>(message: Message)` of the
  file, an ES module imported once at startup and run by Node's type
  stripping, so it uses erasable syntax only (no `enum`, `namespace` or
  parameter properties). `import type { Message } from
"<relative>/generated/kpv.ts"` gives the type. It returns the message it was
  given, or `undefined` or `null` to drop it, or a promise of one, which is
  awaited
- Go: `func <Entrypoint>(ctx context.Context, m *kpv.Message) (*kpv.Message,
error)` in the file's package, compiled into the runtime. `entrypoint` must
  start with an upper-case letter, or generation refuses. It returns a message
  (`m` or another), or `nil, nil` to drop it; `ctx` is cancelled at
  `timeoutMs`
- what a step returns is checked before the next step: a key that is not
  bytes, a header that is not a name and bytes or no value, a timestamp that
  is not a non-negative integer, a `json` value that does not serialize (a
  non-finite number included), a `text` value that is not a string, or (Python,
  TypeScript) an object other than the message given, is a `stepFailure` with
  `invalidResult` naming the step
- a step that raises, throws, rejects, returns an error or panics is a
  `stepFailure` with `raised`; one still running at `timeoutMs` is one with
  `timeout`, and the runtime exits without waiting for it. The line never
  holds the error's text, which may quote the message
- Python and TypeScript: a file that is not there, or that fails to load, is
  a `configurationError` with `customCodeMissing`; a file with no function
  named `entrypoint` (case-sensitive) is one with `entrypointMissing`; each
  names the step (`blockId`). In Go both are build failures of the start
  command, with the compiler's message and exit code
- a `customCode` reference on a filter, transform or validate step is not
  loaded or called: the step runs from its configuration, and the file need
  not exist. The path rules below still hold for it
- Cases: `custom-code-changes-the-message`, `custom-code-returns-nothing`,
  `custom-code-raises`, `custom-code-timeout`,
  `custom-code-entrypoint-not-symbol`,
  `custom-code-key-survives-preserve-key-false`,
  `custom-code-replaces-headers-and-timestamp`, `custom-code-invalid-result`,
  `custom-code-reference-on-a-filter`, `custom-code-file-missing`,
  `custom-code-entrypoint-missing`

## Generation refusals

A generator refuses, with an error naming the step id, and `codegen.Run`
writes nothing when a generator errs:

- a custom-code step with no `customCode`
- a `customCode.path`, on any step type, whose first segment is `generated`
  or that is `pipeline.yaml`, both ignoring case
- a `customCode.path` whose extension is not exactly the pipeline language's:
  `.py`, `.ts`, `.go`
- a validate step with `onInvalid: deadLetter` and no `deadLetterTopic`,
  which the schema allows
- Go only: an `entrypoint` that does not start with an upper-case letter

Cases: `refuse-custom-code-step-without-reference`, `refuse-path-under-generated`, `refuse-path-under-generated-any-case`, `refuse-path-pipeline-yaml`, `refuse-extension-other`, `refuse-extension-case`, `refuse-reference-on-a-filter-under-generated`, `refuse-dead-letter-without-topic`, `refuse-go-entrypoint-not-exported`

## Failure and stopping

A step that raises, throws, returns an error or exceeds `timeoutMs`, a validate
`fail`, a source value that does not parse, and a produce the broker refuses
each stop the pipeline: one line naming the step or block id and the kind,
nothing committed for that message (everything final before it is), the
producer flushed and the consumer closed, and an exit code from this table:

| Exit code | Constant            | When                                                                                                    |
| --------- | ------------------- | ------------------------------------------------------------------------------------------------------- |
| 0         | `ExitStopped`       | a clean stop on SIGTERM or SIGINT                                                                       |
| 69        | `ExitKafkaFailure`  | `kafkaFailure`: `connectFailed`, `consumeFailed`, `produceRefused`, `commitFailed`                      |
| 70        | `ExitStepFailure`   | `stepFailure`: `raised`, `timeout`, `invalidResult`, `validationFailed`, `invalidPayload`, `expression` |
| 78        | `ExitConfiguration` | `configurationError`: a variable, or the user's Python or TypeScript code; nothing was consumed         |

Any other code is a crash outside the contract (1 and 2 are what Python, Node
and a Go panic give).

On SIGTERM (or SIGINT) a runtime writes `stopping`, stops taking messages,
lets the message in flight finish for up to 5 seconds (it is then final and
committed) or abandons it uncommitted, flushes the producer, commits, closes
the consumer and exits 0, all within 10 seconds of the signal (Docker's
default stop timeout). A produce refused while flushing is a `kafkaFailure`.
Every case ends this way after its last input record, unless it failed first.
Cases: `produce-refused`, `dead-letter-refused`, `custom-code-raises`,
`validate-fail`, `json-value-does-not-parse`

## Logging

One JSON object per line on stdout, nothing on stdout that is not one. Every
line has `time` (RFC 3339, UTC, milliseconds, `Z`), `level` (`debug`, `info`,
`warn`, `error`), `event` and `pipelineId`, and exactly the fields below for
its event, no others. `startup`, `stopping` and `stopped` are written at every
`logLevel`; every other line only at or above it.

| Event                | Level   | Fields                                                                                                                                       |
| -------------------- | ------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| `startup`            | `info`  | `language`, `sourceBlockId`, `sourceTopic`, `destinationBlockId`, `destinationTopic`, `consumerGroup`, `autoOffsetReset`, `acks`, `logLevel` |
| `configurationError` | `error` | `failure`, and `variable` or `blockId`                                                                                                       |
| `stepFailure`        | `error` | `blockId`, `failure`, `topic`, `partition`, `offset`                                                                                         |
| `kafkaFailure`       | `error` | `blockId`, `failure`, and `topic`, `partition`, `offset` when it is about one message                                                        |
| `deadLettered`       | `warn`  | `blockId`, `topic`, `partition`, `offset`, `deadLetterTopic`                                                                                 |
| `dropped`            | `debug` | `blockId`, `topic`, `partition`, `offset`                                                                                                    |
| `produced`           | `debug` | `topic`, `partition`, `offset`                                                                                                               |
| `stopping`           | `info`  | `signal`                                                                                                                                     |
| `stopped`            | `info`  | `exitCode`                                                                                                                                   |

- the first line of every run is `startup` and the last is `stopped`;
  `topic`, `partition` and `offset` are always the source record's
- no line at any level carries a credential, a message key, a value or a
  header value, or an error's text. A case's `logs` lists every line but
  `time`, exactly; its `startup` lines leave out `language`, which the runner
  adds as its own
- Cases: `custom-code-raises`, `env-every-variable-valid`, `log-level-debug`,
  `validate-dead-letter`, `defaults-overridden`

## Each runtime

The language versions: Python 3.10 (the lowest supported, the `python3` of
the development machines today; upstream ended its support in October 2026,
and raising it is `LowestPython` plus #20's tag), Node 24 (the major of
`.nvmrc`), Go 1.27.3 (the `go` directive of `agent/go.mod`). #20's images use
these. Every start command is run from the pipeline directory:

| Language   | Start command            | Generated manifests (the tool's)                                                      | The user's code and manifest (never written by the tool)                                                                     |
| ---------- | ------------------------ | ------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------- |
| Python     | `python3 -m generated`   | `generated/requirements.txt` (`generated/__init__.py`, `__main__.py`)                 | `requirements.txt` at the pipeline root                                                                                      |
| TypeScript | `node generated/main.ts` | `generated/package.json`, `generated/package-lock.json` (`npm ci --prefix generated`) | `package.json` with `"type": "module"` and its lockfile at the pipeline root; its `node_modules` resolves the user's imports |
| Go         | `go run -C generated .`  | `generated/go.mod`, `generated/go.sum`, `generated/go.work`                           | `go.mod` declaring `module kpv.local/user` and its `go.sum` at the pipeline root                                             |

- Go: `generated/go.work` uses `.` and, when a step has Go custom code, `..`,
  so the runtime module `kpv.local/runtime` and the user's module
  `kpv.local/user` build together; a file `src/a/f.go` is the package
  `kpv.local/user/src/a`. Go tools run at the pipeline root need
  `GOWORK=generated/go.work`. An image may build the same package with
  `go build -C generated -o <binary> .` and run the binary instead
- #20 installs from both manifests of a language, the user's when it exists

The Kafka client of each runtime, which #22 starts its recognized list from.
Each supports every `securityProtocol` and `saslMechanism`
`connection.schema.json` allows, PEM material as text, headers, timestamps,
murmur2 partitioning and manual commits:

| Runtime    | Client                                                      | Settings the contract needs                                                                                                                                                                                                |
| ---------- | ----------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Python     | `confluent-kafka` 2.16.2 (librdkafka 2.16.0)                | `partitioner=murmur2_random`, `enable.auto.commit=false`, `enable.auto.offset.store=false`, `ssl.ca.pem`, `ssl.certificate.pem`, `ssl.key.pem`                                                                             |
| TypeScript | `@confluentinc/kafka-javascript` 1.11.0 (librdkafka 2.16.0) | the same librdkafka settings                                                                                                                                                                                               |
| Go         | `github.com/twmb/franz-go` v1.22.3 (`pkg/kgo`)              | the default `kgo.StickyKeyPartitioner(nil)` (murmur2 for a key), `kgo.DisableAutoCommit()`, a `tls.Config` built from the PEM text, `pkg/sasl/plain` and `pkg/sasl/scram`; `acks` `0` needs `kgo.DisableIdempotentWrite()` |

librdkafka's default partitioner is not murmur2, so `murmur2_random` is
required, not a choice.

## Running the cases

`testdata/cases.json`:

- `cases`: each a `pipeline` (valid by `pipeline.schema.json`), optional
  `environment` (the whole `KPV_` environment; `defaultEnvironment` when left
  out), optional `files` (the user's files by language, paths relative to the
  pipeline directory), `input` records and `expect`: `destination` records,
  `deadLetters`, `commits`, `exitCode` and `logs`. `languages`, when given,
  lists the only runtimes the case is for
- the pipelines are written for Python. The runtime for another language
  sets `language` to its own and changes a `customCode.path` ending in `.py`
  to its own extension. `generationRefusals` follow the same rule, except one
  with `languages`, which is written for its language
- bytes (keys, values, header values) are `{"text": ...}` (UTF-8),
  `{"base64": ...}` or, for a value in a `json` pipeline, `{"json": ...}`:
  serialized compactly as input, compared by value as output. `null` is no
  key, no value or no header value
- an input record with `produceRefused` has the produce of its output (its
  destination record or its dead letter) refused by the broker
- after the last input record, the runtime is stopped as by SIGTERM
- the broker-free core of each runtime (the step chain and configuration
  parsing, importing no Kafka client) runs every case for its language: #17,
  #18 and #19's tests drive it with this file and fail on a case they do not
  run

`cases_test.go` validates every case's pipeline with `internal/pipeline` in
each language, checks every record, commit and log line against this page
(a test-only reference of the variable rules gives each configuration case's
expected line, and a reference murmur2 each partitioning vector), and checks
that every case this page cites exists.

## The broker

End-to-end tests read `KPV_TEST_KAFKA` (`host:port`) to find a broker and
skip, naming the variable, when it is unset. The broker is
`apache/kafka:4.4.0@sha256:833b867a9585a141da455dc2b57431c65cbccb27f11c91f694444cca9f777e0f`
(KRaft, one node), with its default `PLAINTEXT` listener:

```sh
docker run -d --rm --name kpv-test-kafka -p 127.0.0.1:9092:9092 \
  apache/kafka:4.4.0@sha256:833b867a9585a141da455dc2b57431c65cbccb27f11c91f694444cca9f777e0f
until docker exec kpv-test-kafka /opt/kafka/bin/kafka-topics.sh \
  --bootstrap-server localhost:9092 --list >/dev/null 2>&1; do sleep 1; done
export KPV_TEST_KAFKA=localhost:9092
# ...
docker stop kpv-test-kafka
```

Checked with Docker 29.9.1 (#89, which also read the `partitioning` vectors
back from it). The `SASL_PLAINTEXT` `SCRAM-SHA-512` listener is #107's.
