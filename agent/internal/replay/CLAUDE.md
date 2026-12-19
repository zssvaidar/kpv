# internal/replay

Local replay engine (#29, slice 1): runs messages through a pipeline's
built-in processing steps on this machine and captures what each step did.
The package doc in `replay.go` is the full statement; the request and answer
shapes are `schema/replay.schema.json`'s; the route is `POST
/api/pipelines/replay` in `internal/httpapi/replay.go`. What this package may
import is in `agent/CLAUDE.md` (`source_test.go`).

## Isolation

- Replay never contacts a broker, produces, joins a consumer group, commits an
  offset, or writes a file. It reaches no file, process or network itself.
- This package never constructs a Kafka client. `source_test.go` holds that
  line: no franz-go, Kafka or sarama name is reachable from it.
- Custom code is not executed in slice 1: every custom-code step reports
  `notRun` with `customCodeNotRun`, and the divergence says so. A first
  custom-code step that an invalid payload never reached reports
  `error`/`invalidPayload` and is named in `customCodeNotRun` too, never in
  `customCodeExecution`.
- The `timestamps` divergence is present whenever a message carries a
  timestamp, which the request requires (`internal/httpapi/replay.go` refuses
  an empty one), so every replay that ran lists it.
- Its semaphore is separate from deploy's, so a long replay answers `busy`
  instead of starving a deploy.

## Bounds (builder-pinned, `replay.go`)

- At most `MaxMessages` (100) messages; more is refused `invalid`, never
  clamped. Messages are required; a saved-set `setName` is not part of slice 1
  and is refused `invalid` as an unknown field.
- One payload at most `MaxPayloadBytes` (64 KiB decoded), the stored-message
  cap: #28's saved sets have not landed, so it is #26's sampled payload cap,
  held equal by `TestReplayPayloadCapIsTheSampledMessageCap` in httpapi.
- The whole replay is bounded by `DefaultDeadline` (60 s): it still answers
  200, and every message that never started is outcome `timeout` with its
  stages `notRun`/`deadline`.
- A custom-code invocation is bounded by its `timeoutMs`, else
  `DefaultStageTimeout` (10 s). The bound holds even against an executor that
  ignores its context: the call is abandoned and the stage is `timeout`.
- At most `DefaultMaxConcurrent` (2) replays at once; the excess is `busy`.
