# internal/replay

Local replay engine (#29): runs messages through a pipeline's processing
steps on this machine, custom code included, and captures what each step did.
The package doc in `replay.go` is the full statement; the request and answer
shapes are `schema/replay.schema.json`'s; the route is `POST
/api/pipelines/replay` in `internal/httpapi/replay.go`. What this package may
import is in `agent/CLAUDE.md` (`source_test.go`).

## Isolation

- Replay contacts no broker, produces nothing, joins no consumer group,
  commits no offset and writes no file itself. It starts processes only
  through `internal/process`, with `PythonCode` and `NodeCode` only
  (`source_test.go`). What the user's code does is its own ("Custom code"
  below).
- This package never constructs a Kafka client. `source_test.go` holds that
  line: no franz-go, Kafka or sarama name is reachable from it.
- Python and TypeScript custom code runs when `Options.RunCode` is set, which
  `cmd/agent` does. Go custom code never runs: it is compiled into the
  deployed binary. A step that did not run is `notRun`, with reason
  `customCodeNotRun` (Go, or no `RunCode`) or `toolchainMissing` (the
  interpreter is missing or did not start), and is named in the
  `customCodeNotRun` divergence. One that ran is named in
  `customCodeExecution`; so is one whose file was refused or did not load,
  which is `error`/`customCodeMissing`. A first
  custom-code step that an invalid payload never reached reports
  `error`/`invalidPayload` and is named in `customCodeNotRun` too, never in
  `customCodeExecution`.
- The `timestamps` divergence is present whenever a message carries a
  timestamp. An inline message always does (`internal/httpapi/replay.go`
  refuses an empty one); a message of a saved set never does, so a replay of
  a saved set lists no `timestamps` divergence. `recordMetadataMissing` is
  listed when custom code was given 0 for a missing timestamp, partition or
  offset, as it is for a message of a saved set.
- Its semaphore is separate from deploy's, so a long replay answers `busy`
  instead of starving a deploy.

## Custom code (`code.go`, `code.py`, `code.mjs`)

- One process runs per message and step, so module-level state resets for
  each message.
- The embedded script goes to the interpreter's stdin (`python3 -I -B -`,
  `node --input-type=module -`), then one line, `kpv_call("<base64>")`, with
  the request as JSON: the step, and the message. The answer is the last thing
  on stdout, after a random nonce, so what the code prints is not taken for
  it.
- The script changes to the pipeline directory before it loads the step's
  file. Python also has that directory first on `sys.path`.
- `PATH` is the only environment variable. The code sees no `KPV_` variable
  and none of the pipeline's other variables.
- The packages are this machine's, not the image's. Python runs isolated
  (`-I`), so it does not see packages installed for one user. Node finds a
  `node_modules` folder in or above the folder of the code file.
- Some files are refused before a process starts, as `customCodeMissing`: one
  that is missing, outside the pipeline directory, under `generated/`, behind
  a link, not a regular file, over 1 MiB, not UTF-8 text, or without the
  language's own extension (`.py`, `.ts`). This checks the step's own file
  only, not what it imports.
- A failure is logged by its kind and the step id only: never a value, a path
  or anything the code wrote.
- There is no sandbox. The code runs as the same user as the agent and can
  reach that user's files and the network.
- The scripts copy the behaviour of the generated runtimes
  (`internal/codegen/python` and `internal/codegen/typescript`), so a change
  to how those call custom code is a change here too.

## Bounds (builder-pinned, `replay.go`)

- At most `MaxMessages` (100) messages; more is refused `invalid`, never
  clamped. A request gives exactly one of `messages` and `setName`, else it is
  `invalid`. `internal/httpapi` reads the named saved set and hands its
  messages over; this package never reads the file.
- One payload at most `MaxPayloadBytes` (64 KiB decoded). It equals #26's
  sampled payload cap and #28's saved value cap, held by
  `TestReplayPayloadCapIsTheSampledMessageCap` and
  `TestMessagesTheValueCapEqualsTheReplayAndSamplerCaps` in httpapi, so a
  sampled message and a saved set are never too large to replay.
- The whole replay is bounded by `DefaultDeadline` (60 s): it still answers
  200, and every message that never started is outcome `timeout` with its
  stages `notRun`/`deadline`. The server's own write timeout is 30 s, so the
  route extends the connection's write deadline past the replay's
  (`replayWriteTimeout` in `internal/httpapi/replay.go`).
- A custom-code invocation is bounded by its `timeoutMs`, else
  `DefaultStageTimeout` (10 s), plus `DefaultStartupAllowance` (10 s) for
  starting the interpreter and loading the file. The script itself ends a
  call at the step's `timeoutMs`; code it cannot interrupt, such as a
  TypeScript loop that never yields, ends at `timeoutMs` plus the 10 s. The
  bound holds even against an executor that ignores its context: the call is
  abandoned and the stage is `timeout`.
- At the bound the interpreter's process group is killed. A process that left
  the group outlives it. The 90 s in `internal/process` is only a backstop.
- A custom-code result is at most 1 MiB of the script's stdout; more is
  `error`/`invalidResult`.
- At most `DefaultMaxConcurrent` (2) replays at once; the excess is `busy`.

## Tests

- `internal/httpapi/replay_code_test.go` runs real `python3` and `node`
  through the route, and `replay_criteria_test.go` there compares custom code
  with #89's cases. Both skip a language whose interpreter is missing.
- `TestLiveReplayLeavesThePipelinesGroupAndTopicsAlone`
  (`internal/httpapi/replay_live_test.go`) holds on a real broker that a
  replay with custom code moves neither the group's offset nor the end of
  either topic. It is skipped unless `KPV_TEST_DOCKER` and `KPV_TEST_KAFKA`
  are both set; the broker and the command are in
  `internal/sample/CLAUDE.md`.
