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
  `notRun` with `customCodeNotRun`, and the divergence says so.
- Its semaphore is separate from deploy's, so a long replay answers `busy`
  instead of starving a deploy.
