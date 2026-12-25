# internal/channel

One WebSocket per client (`github.com/coder/websocket`), the envelope
generated from `schema/channel.schema.json` on it, and a subscription per
pipeline. The package comment in `channel.go` gives the reasons for each rule
below. The `log` kind (#34, slice 1) carries container log events for the
pipeline the message is routed to: `{event: "lines", generation, lines:
[{seq, stream, text}]}` with no top-level seq, or `{event: "ended",
generation, seq, reason}` where seq is the generation's last seq and reason
is stopped, replaced or failed; the payload is redacted and length-capped
at source by `internal/deploy`, and never carries a token. The `status`
payload (#35, slice 1) is `{state, reason?, exitCode?, derivedAt}` per
`channel.schema.json`'s `statusPayload`, published by the deploy
service on change only; the `deploy` kind (#32, slice 2) carries one
deploy run's events:
`{event, deployId, seq, step?, status?, stream?, lines?, report?}` with
`event` in started/step/output/finished, `seq` monotonic per deploy
from 1, output lines redacted and coalesced by the publisher
(`internal/deploy`). The channel has no replay: a client that
subscribes late or reconnects reconciles from
`GET /api/pipelines/deploy` (the deploy status query) or
`GET /api/pipelines/logs` (the log snapshot), never from a
backlog here. Deploy, status and log messages publish per pipeline
only, like every kind; no command a client sends can start or cancel anything.

- no authorization here: the token and origin are checked by `httpapi` before
  the upgrade. This package is never given a credential, cannot import
  `httpapi`, and may not name one (`source_test.go`, `agent/CLAUDE.md`)
- every frame, message or ping, is written by the connection's write loop and
  nothing else; `TestTheWriteLoopIsTheOnlyThingThatWritesToASocket`
  (`serialization_test.go`) reads the syntax tree and fails on a write anywhere
  else. A behavioural test would not catch a second writer
- `Publish` (`hub.go`) never blocks: a full client queue disconnects that
  client. Every write is bounded by `WriteTimeout`, and a dead peer is closed
  within `DefaultPingInterval + DefaultPongTimeout` (25s). The intervals are
  `Options`, so tests inject milliseconds (`limits_test.go`)
- closing closes the socket; no close frame is written, since it would be a
  second writer
- a message that will not serialize is logged and dropped once, in `Publish`.
  A client that subscribed to nothing receives nothing
- `Subscribed(pipeline)` (`hub.go`, #35) reports whether at least one
  connection is subscribed to the pipeline, walking the same snapshot
  `Publish` delivers to and never waiting on a client. The deploy service
  asks it, through `httpapi`'s `deployPublisher`, right before each runtime
  status check, so a pipeline nobody watches costs no process. It is only
  true for the moment it is asked: a client can subscribe, unsubscribe or go
  away right after. `channel_test.go` holds it before and after a subscribe,
  while a second client still holds the subscription, and after the last
  unsubscribe and a disconnect
