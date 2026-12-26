# internal/httpapi

The agent's HTTP server: `net/http` and `http.ServeMux`, no framework.
`agent/cmd/agent` binds it, prints the startup lines and serves. What this
package may import is in `agent/CLAUDE.md`.

Adding a route

- `newHandler` in `routes.go` is the only place a mux exists, and it returns
  it wrapped in the one `guard`. Request-and-answer routes that read nothing
  are rows in `apiRoutes()` (`/api/health`, `/api/version`); the channel,
  `/api/directories`, `/api/roots`, `/api/pipelines`,
  `/api/pipelines/source`, `/api/pipelines/messages`,
  `/api/pipelines/messages/set`, `/api/pipelines/files`,
  `/api/pipelines/generated`, `/api/pipelines/deploy`,
  `/api/pipelines/down`, `/api/pipelines/recreate`,
  `/api/pipelines/logs`, `/api/imports` (with `/api/imports/graph` and
  `/api/imports/edit`), `/api/connections` and `/api/workcopies` are
  registered in `newHandler` itself, because the row tests hold every row to
  answering `200` with a JSON object. Register one as the others are: a
  `mux.Handle` statement directly in `newHandler` with a pattern constant or
  literal that is a method and a literal path (no wildcard) and a
  `g.<name>Route()` handler. The security suite reads
  `newHandler` statement by statement and fails on any other shape (a
  helper handed the mux, a second loop, a method value, a built table)
  (`TestSecurityRouteDiscoveryResolvesEveryRegistrationShape`)
- every route needs a row in `routeTable` in
  `agent/cmd/agent/security_routes_test.go`: its inputs, body cap, path and
  string inputs, refusal kinds and a valid request.
  `TestSecurityTableHasARowForEveryRegisteredRoute` fails,
  naming the route, until it has one; the row then gets every attack corpus
  (`agent/CLAUDE.md`, the security boundary suite)
- `TestOnlyNewHandlerBuildsAMuxAndItWrapsIt`,
  `TestTheServedHandlerIsExactlyTheGuardedOne` (`source_test.go`) and
  `TestANewlyAddedRouteCannotSkipTheChecks` (`guard_test.go`) fail a route
  registered any other way; `channel_test.go` fails when something is
  registered that no test covers. A new endpoint gets its own rejection matrix
  test, as `directories_test.go`, `roots_test.go`, `pipelines_test.go`,
  `connections_test.go`, `sources_test.go`, `sourcefiles_test.go` and
  `workcopies_test.go` have
- an error answers a kind and a fixed sentence from the table in its handler
  file (`directories.go`, `roots.go`, `pipelines.go`, `connections.go`,
  `sources.go`, which also hold the status per kind), never text from the
  underlying error: a `projectfs` refusal can describe what is outside the
  roots. The pipeline errors' schema
  problems are the one exception: they describe the document, not the disk
- a request body is `application/json` and bounded; the five body routes
  share one strict object reader (`readObjectFields` in `roots.go`, over the
  `readJSONBody` prologue): one object, each key once and spelled exactly,
  nothing after the closing brace, because `encoding/json` keeps the last of
  two keys and matches keys case-insensitively. Values stay raw until each
  route reads its own fields — strings on most routes, flat values and
  credentials on connections, the pipeline document on save — at each route's
  own cap (`/api/roots` 4096 bytes with `path` and nothing else,
  `POST /api/pipelines` 8192 bytes with its six string fields, and so on)
- the connection bodies (`POST`, `PUT`, `DELETE /api/connections`) are read the
  same way, at most 262144 bytes (`maxConnectionRequestBytes`: three PEM
  fields of up to 65536 characters and the rest), each field once and spelled
  exactly, and no object anywhere inside. A body over the cap is refused
  `invalid` without being read further or echoed
- every body is read through `readJSONBody` (`roots.go`: the Content-Type and
  then `readRequestBody`), which goes through
  `http.MaxBytesReader` rather than `io.LimitReader` (#104): over the cap it
  marks the connection to close, so a body that never ends is answered
  `invalid` without `net/http` discarding up to 256 KiB of it first. Exactly at
  the cap still reads cleanly (`bodies_test.go`)

The connection endpoints (`connections.go`, #24)

- `GET /api/connections` lists summaries, `GET /api/connections/names` only
  the names (#12's select; empty store, empty list), `POST` creates, `PUT`
  updates the connection named `current`, `DELETE` deletes and answers what is
  left. They go through the `*connections.Store` in `Options.Connections`,
  wired in `cmd/agent/main.go` with the same catalog for its reference check
- a credential (`saslPassword`, `tlsClientKey`) is wrapped in a
  `secrets.Secret` as its field is read (`connections.Credential`): its bytes
  stay raw until then and never sit in a decoded document, never decoded into
  the generated `Connection` or `ConnectionUpdate`, which
  hold them as strings, and the store's in-process `Get` is never called here
  (`TestNoHandlerHoldsACredentialAsAString`). A summary says only
  `saslPasswordSet` and `tlsClientKeySet`
- `invalid` carries problems (a field pointer and a sentence that quotes no
  value); `referenced` carries the pipelines that name the connection and the
  places that could not be checked, and the request sent again with
  `confirm` goes ahead. `connections_test.go` has the leak test over every
  route and failure, response bodies and log lines
- `POST /api/connections/probe` (#25, slice 1) takes `{name, topic?}` in the
  strict body (`maxProbeRequestBytes`, 8192), validates both against the
  schema's `connectionName` and `connectionTopic` shapes here and again in the
  engine, and answers a `ProbeResult` at 200 for a check that ran, including a
  failed one (`reachable`, `authenticated`, `topic` only when requested and
  metadata was read, `failure` with a fixed kind and sentence, `checkedWith`,
  `advertised` only with `advertisedListener` when the script could read the
  addresses the broker sent and the container could not reach, and
  `reachableFromHost` only with `dns` or `timeout` answered by the script
  itself, whether a stored bootstrap address accepted a TCP connection from
  this computer).
  It goes through the narrow `Prober` interface in `Options.Probe`
  (`cmd/agent/main.go` wires `probe.New`); this package converts the result
  and error kinds, never builds Kafka config or touches Docker. Refusals that
  never ran answer the connections error vocabulary through `probeFailures`
  (`notFound`, `invalid`, `prerequisites` with the unavailable tools'
  sentences, `io`), statuses as there; no message carries an underlying error
  or credential. The route extends its own write deadline
  (`probeWriteTimeout`, 15 minutes, as deploy's) before the engine runs, since
  a first check may wait for another check's image build and then build itself.
  `connections_probe_test.go` has the rejection matrix and the
  route over a fake prober; `internal/probe` holds the engine rules. The
  route is also a row in the security suite's `routeTable`

The pipeline endpoints (`pipelines.go`, #48, #78)

- `GET /api/pipelines` lists, `GET /api/pipelines/open?root=&directory=` opens
  (`directory` left out for a root that is itself the pipeline; empty is
  `invalid`), `POST /api/pipelines` creates, `PUT /api/pipelines` saves. They
  go through the `*catalog.Catalog` in `Options.Pipelines`, wired in
  `cmd/agent/main.go`. This
  package only converts its answers; it never touches the parsed model, and a
  `catalog.Entry`'s real directory path is not sent: an answer carries no path
  but the listed root and directory
- a create's `name`, `sourceTopic` and `destinationTopic` holding a C0 control
  character (a NUL included), or a lone surrogate escape anywhere in the body,
  is `invalid` and creates nothing (#106). The surrogate half is refused from
  the bytes by `readCreateRequest`, not by the pipeline schema, because
  `encoding/json` has already replaced a lone `\ud800` with U+FFFD by the time
  anything could validate the decoded text; the choice is written beside it
- the save's body (#78) is read token by token like the others, at most
  `maxSaveRequestBytes` (six times 1 MiB plus 16384, the most JSON escaping
  makes of a 1 MiB document); over that is `invalid`. It carries `root`, an
  optional `directory`, `expectedSha256` (the hash the open answered) and
  `pipeline`, taken as raw JSON and handed to `catalog.Save`, which parses and
  validates it: this package still does not import `internal/pipeline`. The
  object is walked first (`isJSONObject`), because `encoding/json` keeps the
  last of two keys, so a duplicate key at any depth inside `pipeline` is
  `invalid` rather than a document the agent reads differently from the page.
  `changed` carries the current hash, never the file's bytes, and a rendering
  over 1 MiB is `tooLarge` (`413`)
- with `Options.Conflicts` wired, the save first runs `conflicts.Precheck`
  (`unparseableSource`): while a tracked source of the pipeline was read by
  its parser and refused, the save answers the `ConflictError` kind
  `conflict` (409) with the report (`writeConflictBlocked`) and writes
  nothing. Conflicts, missing files, warnings and a parser that could not run
  do not block it. `Precheck` visits every tracked file and answers its report
  beside the first file it could not read, so the save is refused when any
  file it read does not parse, error or not; a file it cannot read blocks
  nothing by itself, and a `Precheck` error with no report (a pipeline that
  does not open, no parser) lets `catalog.Save` answer

The source file endpoints (`sources.go`, #87)

- `GET /api/pipelines/source?root=&directory=&path=` reads one file of a
  listed pipeline (`root` and `directory` as the open route takes them, `path`
  inside the pipeline directory) and answers its exact text, its SHA-256 and
  whether it is under `generated/`. `PUT /api/pipelines/source` writes it,
  with exactly one of `expectedSha256` and `expectedAbsent: true`, and answers
  the new hash. Both call `ReadSource`/`WriteSource` on `Options.Pipelines`;
  `internal/catalog/CLAUDE.md` has the rules. `pipeline.yaml` and
  `kpv-messages.json` at the top, ignoring case, are `reserved` (`403`): the
  pipeline's own files, not source files
- the `PUT` body is read token by token like the others, at most
  `maxSourceRequestBytes` (six times 1 MiB, the most JSON escaping makes of
  a 1 MiB text, plus 16384); over that is `invalid`, and a decoded text over
  1 MiB is `tooLarge`. `changed` carries the current hash, never the text; no
  answer or log line carries a path or the text (`sources_test.go`)

Saved message sets (#28)

- four routes, registered in `newHandler` (`routes.go`): `GET
/api/pipelines/messages` (the list), `GET /api/pipelines/messages/set`,
  `PUT /api/pipelines/messages/set` and `DELETE /api/pipelines/messages/set`.
  `messages.go` holds the routes, the readers and the failure table
  `messagesFailures`; logs carry kinds only. `messages_set.go` is pure parse,
  validate and render. The catalog rules are `internal/catalog/CLAUDE.md`
- the file-level guard: `expectedSha256` or `expectedAbsent` guards the WHOLE
  FILE, not one set; `DELETE` takes `expectedSha256` only; a concurrent
  writer gets `changed`
- the order of refusals: shape, then read errors, then the guard, then an
  unreadable file is never overwritten, then the set operation, then render
  and size, then write
- nine kinds with their statuses; the catalog kinds `notText`, `link` and
  `notRegularFile` map to `unreadable`
- caps: 50 sets, 100 messages, 64 headers; a value is 64 KiB of decoded
  bytes (equal to `replay.MaxPayloadBytes` and `sample.DefaultMaxPayloadBytes`,
  held by a test); a key 4 KiB; a header name 256 bytes; a header value 4 KiB
  decoded; the file 1 MiB. The body cap is `maxMessagesRequestBytes` = six
  times `catalog.MaxFileSize` plus 16384
- an empty payload is permitted for either `valueType`, stored and read back
  as the empty string
- stricter than the schema, refused by Go alone: a lone surrogate escape, a
  NUL byte in a field not marked base64, an encoding given for a null field,
  and an object holding a key twice (on read the file is unreadable; on save
  it is invalid)
- rendering: two-space indent, trailing newline, NO HTML escaping; set order
  kept; a replace keeps the place; a create appends; deleting the last set
  writes `{"version":1,"sets":[]}`
- no content in any answer or log line: kinds only
- `POST /api/pipelines/replay` with `setName` reads a set through the same
  `readMessagesFile` (`savedReplayMessages` in `replay.go`). A missing file or
  name is `notFound`; every file that cannot be read, one over 1 MiB included,
  is `unreadable`, because the replay answer has no `tooLarge`. `valueType`
  does not change what is replayed: the pipeline's own message format decides,
  as in the deployed runtime (`replay_set_test.go`)
- registry edits: the `routes.go` block, the pattern list in `channel_test.go`
  (around line 760) and `messages_test.go` (`messagesPatterns`). There is no
  `security_routes_test.go` in this package; the route table is `apiRoutes()`

The pipeline files endpoint (`sourcefiles.go`, #91)

- `GET /api/pipelines/files?root=&directory=&path=` lists one directory
  inside a listed pipeline (`root` and `directory` as the open route takes
  them, `path` absent for the pipeline directory itself) through
  `ListSourceFiles` on `Options.Pipelines`, beside the source endpoints;
  `internal/catalog/CLAUDE.md` has the rules. It answers the entries sorted
  by name with each one's kind and a file's size, how many dot-led names
  were left out, and whether the directory was truncated at
  `projectfs.MaxListing` examined entries. `path` present and empty, given
  twice, or beside any parameter but `root`, `directory` and the token is
  `invalid` here; the path's own rules are the catalog's
- failures answer `SourceFilesError` kinds (`notDirectory` is this route's
  own) with fixed sentences from `sourceFilesFailures`, `reason` exactly
  when `rootUnavailable`, and no path; refusals are logged by kind only.
  `sourcefiles_test.go` has the rejection matrix

The generated-files endpoints (`generated.go`, #70, slice 2)

- `GET /api/pipelines/generated/preview?root=&directory=` (as the open
  route takes them) answers the conflicts a regeneration will not act on,
  each with the hash of its disk bytes and, when both sides are
  text-eligible, both exact texts; `POST /api/pipelines/generated/resolve`
  takes `pipelineSha256` and per-file `choices` and answers the report.
  Both go through the `*generated.Store` in `Options.Generated`
  (`internal/generated`); this package imports neither `internal/codegen`
  nor `internal/pipeline` (`source_test.go` bans both), and the locked
  examination that hashes the disk bytes is codegen's, behind the service
- the resolve body is read token by token like the others, at most
  `maxGeneratedResolveRequestBytes` (262144), each choice object exactly
  `path`, `action` and `expectedSha256`. Shape failures — a malformed or
  missing required hash, an action outside discard/delete/keep — are
  `invalid` and the request never runs; semantic failures (a stale hash,
  the wrong verb, an unknown or duplicated path) are not route errors and
  come back in the 200 report verbatim from codegen's `Resolve`. An empty
  `choices` with the current `pipelineSha256` is the plain regenerate; a
  stale one is `changed` (409) with nothing written. A nil service is the
  uniform rejection, like every other
- failures answer `GeneratedError` kinds with fixed sentences from
  `generatedFailures`, `reason` exactly when `rootUnavailable`, and no
  path or underlying text; refusals are logged by kind only.
  `generated_test.go` has the rejection matrix and the end-to-end route
  tests; `generated_fixtures_test.go` holds the shared fixtures

The deploy endpoints (`deploy.go`, #32, #33)

- `POST /api/pipelines/deploy` takes `{root, directory?}` (the strict
  reader, at most 8192 bytes) and answers a `DeployReport` at 200
  whenever the operation ran, or a `DeployError` for one that never ran
  — `busy` (409) when a deploy, stop or recreate is already running for
  the pipeline. It
  goes through the `*deploy.Store` in `Options.Deploy`
  (`internal/deploy`); this package imports only that service, never
  `internal/codegen`, `internal/pipeline` or `internal/process`
  (`source_test.go` bans all three), and the report's streamed tail
  arrives already redacted by the service. A nil service is the uniform
  rejection, like every other
- `POST /api/pipelines/down` and `POST /api/pipelines/recreate` (#33)
  stop and recreate one pipeline through the same store: the same body,
  the same `DeployReport` (a stop's has the one step down, a recreate's
  seven) or `DeployError`, the same write deadline. The three handlers
  are one body, `deployOperation`, given the service's method. A stop
  never answers `unavailable` or `prerequisites`. `deploy_down_test.go`
  has their rejection matrix, bodies, location kinds, end-to-end run and
  busy/cancel
- slice 2 adds `GET /api/pipelines/deploy?root=&directory=` (the open
  route's query reader) answering `DeployStatus` — the running operation,
  the last finished report, or idle, plus #35 slice 1's derived runtime
  fields `state`, `reason?`, `exitCode?`, `derivedAt` from the service's
  on-demand derivation — and `POST /api/pipelines/deploy/cancel` (the deploy
  body reader) cancelling the running operation's context and answering its
  status as it stood; with nothing running it answers `notFound`. Both pass
  the request's context (`r.Context()`) to `Status` and `Cancel`: a status
  request whose client has gone away answers `io` and nothing is recorded or
  published, and a cancel still cancels the running operation, the context
  bounding only the derivation after it. Both are answered with the same
  `DeployError` kinds and sentences; the status a late subscriber reconciles
  from goes through the one `deployReportOf` conversion, so it is the
  finished event's report by construction; the conversion copies the
  pre-deploy validation findings (block id included) with an empty list
  rendered as `[]` and never `null`, and `deployStatusOf` maps the derived
  runtime status with `unknown` as the empty-value fallback, and sends
  `derivedAt` as the derivation's own time: it never makes one up, because
  every `Status` and `Cancel` answer carries one
- #34 slice 1 adds `GET /api/pipelines/logs?root=&directory=`
  (`logs.go`, the open route's query reader) answering `DeployLogs` —
  the pipeline's current or last container log follower's bounded ring
  from the deploy service's memory; before any follower it answers
  `{following: false, lastSeq: 0, droppedBefore: 0, lines: []}`, and
  its location failures are the same `DeployError` kinds and sentences
  as the status query. `logs_test.go` holds the route, the empty and
  failure answers, shutdown stopping the follower, and the channel
  payloads over a real client
- deploy progress, runtime-status changes and container log events
  publish on the channel hub this server serves: `New`, which builds
  the hub, calls `Deploy.SetPublisher` with an adapter over it
  (`deployPublisher` in `deploy.go`), so the one hub instance delivers
  subscriptions and publishes deploy events, `status` messages and
  `log` messages. The adapter spells a deploy payload `{event,
deployId, seq, step?, status?, stream?, lines?, report?}` and
  converts the report once; a changed runtime status becomes one
  `status` message with payload `{state, reason?, exitCode?,
derivedAt}` (RFC3339), published by the service only on change; and
  it also implements deploy's separate `LogPublisher` (`PublishLog` in
  `logs.go`), publishing channel `log` payloads `{event: "lines",
generation, lines}` or `{event: "ended", generation, seq, reason}`
  with no top-level seq on lines and never a token. The adapter
  answers deploy's `Publisher.Subscribed` from the hub
  (`Hub.Subscribed`), which the service's status tick asks right
  before each derivation, so a pipeline no client is subscribed to is
  not checked; `deploy_streaming_test.go` holds it against the real
  server's hub and a real channel client. `New` also starts
  the service's derivation tick (`Deploy.Start`) when `Deploy` is
  wired, and `Shutdown` and `Close` call `Deploy.Close`, which stops
  the tick and the log followers and waits for them, before closing
  the hub. A nil `Deploy` wires nothing, as it serves no deploy route
- a build takes minutes, so the deploy, down and recreate handlers extend
  the connection's write deadline (`deployWriteTimeout`, 20 minutes: a
  recreate may use 2 for its down, 10 for its up and 3 for its cleanup,
  plus what comes before); the server's
  30-second write timeout would otherwise expire under a healthy
  build and drop the report. Setting it fails quietly where the writer
  cannot
- failures answer `DeployError` kinds with fixed sentences from
  `deployFailures`, `reason` exactly when `rootUnavailable`, and the
  failing prerequisites' sentences exactly when `prerequisites`; no
  path or underlying text, and refusals are logged by kind only. Two
  sentences serve all three operations: `busy` is "a deploy, stop or
  recreate is already running for this pipeline" and `io` is "this could
  not be done for the pipeline".
  `deploy_test.go` has the rejection matrix, the location kinds and the
  end-to-end route over a fake docker, `deploy_streaming_test.go` the
  status/cancel routes and the adapter over the real channel;
  `deploy_fixtures_test.go` holds the shared fixtures, including the
  step order of each operation and the finding level/kind/block-id pairings.
  The block id rule (`findingMayOmitBlock`, the same as `reportPaired`'s
  in `deploy-fixtures.test.ts`): a finding without `blockId` is allowed
  for kind `schema`, and for kind `connection` only when its message is
  exactly the reserved-name sentence, `^the pipeline lists KPV_[A-Z0-9_]+,
which is reserved for its connections, as an environment variable$`;
  every other finding needs one. `deploy_test.go` takes each validation
  finding kind but `schema` through the POST (Python only, under the fake
  docker's `PATH`)

The import endpoints (`importer.go`, #96, slice B)

- `GET /api/imports` lists the importable directories (the root itself
  and each directory inside a root holding no `pipeline.yaml`; a
  directory holding one is a listed pipeline, never imported),
  `GET /api/imports/detect?root=&directory=` (as the open route takes
  them) answers one directory's languages and ranked candidates with
  their reasons — a `message` exactly when the outcome is not `found` —
  and `POST /api/imports` takes `{root, directory?, entryPoint}` and
  answers the named entry point's mapped pipeline. All three go through
  the `*importer.Store` in `Options.Import` (`internal/importer`); this
  package imports only that service, never `internal/parser`,
  `internal/detect`, `internal/mapping` or `internal/pipeline`
  (`source_test.go` bans the last of those; the importer page has the
  service's rules). A nil service is the uniform rejection, like every
  other. Nothing is written by any of them, and nothing is kept between
  requests: each re-reads the directory as it now stands
- the POST body is read token by token like the others, at most
  `maxImportRequestBytes` (8192), each field once and spelled exactly;
  a lone surrogate escape anywhere or a C0 control character in the
  entry point is `invalid`, refused from the bytes as the deploy route
  refuses them. The entry point is never taken on trust: the service
  re-detects and refuses one detection did not offer, so no file is
  parsed that detection did not candidate
- failures answer `ImportError` kinds with fixed sentences from
  `importFailures`, `reason` exactly when `rootUnavailable`, and for
  `unavailable` the missing parser program's own sentence when the
  service carries one; no answer or log line carries a path beyond the
  location and entry point named, or file bytes. The answer's pipeline
  is a plain object in the schema (decoded from the service's JSON as
  the open route decodes its document), held against
  `$defs/mappedPipeline` by the fixture tests. `imports_test.go` has
  the rejection matrices and the end-to-end route tests over a real
  tree, whole root unchanged; `import_fixtures_test.go` holds the
  shared fixtures

The import graph and edit endpoints (`importedit.go`, #97)

- `POST /api/imports/graph` takes the import body (`{root, directory?,
entryPoint}`, read by `readImportRequest`) and answers an `ImportGraph`:
  the language, the entry point, the mapped pipeline, the SHA-256 of the text
  it was drawn from and `staged` (`none`, `staged`, or `outdated` when the
  staged text was derived from a project file that changed since). It is
  drawn from the staged text when one is ready, so a reloaded page edits on
  top of what is staged. `POST /api/imports/edit` takes an
  `ImportEditRequest` and answers the new `ImportGraph`, with a `note` after
  an insert. Nothing is written into the project before the working copy is
  applied (`POST /api/workcopies/apply`)
- both go through the `*importedit.Store` in `Options.ImportEdits`; this
  package calls only that service and names no staging method
  (`internal/workcopy/source_test.go`). A nil service is the uniform
  rejection on both. `cmd/agent` wires it over the same catalog, importer,
  working copies and conflict store
- the edit body is read token by token like the others, at most
  `maxImportEditRequestBytes` (65536), each field once and spelled exactly:
  `root`, `directory?`, `entryPoint`, `sha256` (the graph's), `action`
  (`edit`, `insert`, `delete`), and exactly `blockId` and `settings` for an
  edit, `type` and `settings` for an insert, `blockId` for a delete; anything
  else is `invalid`. `type` and every settings key match
  `^[A-Za-z][A-Za-z0-9]{0,62}$`, because a refusal's message can name them,
  and `settings` hold no key twice at any depth
- failures answer `ImportEditError` kinds with fixed sentences from
  `importEditFailures`: every import kind as `importFailures` has it, `changed`
  409 (the text the edit was made on is no longer the graph's), `refused` 422
  with `refusal` (the write-back's reason word, its own sentence, and the new
  text's `pipeline` when it did not read back), `tooMany` 422, and `link`,
  `generated`, `reserved`, `notRegularFile` and `unreadable` at the working
  copy's statuses; `reason` exactly with `rootUnavailable`. An edit the
  file's conflict report stops (the file does not parse, or has a conflict)
  answers the conflicts schema's `ConflictError` kind `conflict` 409 with the
  report, as a blocked apply does. Logs carry kinds only; no answer carries a
  path or file text beyond the mapped pipeline, whose opaque blocks hold
  their text by design. `importedit_test.go` has the routes end to end,
  the rejection matrix and the leak test; `import_fixtures_test.go` holds
  the new shapes' fixtures

The conflict endpoints and the apply gate (`conflicts.go`, #44, slice 1)

- `GET /api/pipelines/conflicts?root=&directory=&path=` with a `path` derives
  that file: the first time establishes its snapshot, later times reparse and
  compare. Without one it rechecks every tracked file. It watches nothing
- the query route, the apply gate and the save gate read the working copy's
  review first (`stagedPaths`, before the conflicts store takes its lock) and
  pass the staged paths to `Derive`, `Check` or `Precheck`: an edit under a
  staged change is a `stagedChange` conflict, never an auto-update. With no
  `Workcopies`, or one answering `unavailable`, nothing is staged; any other
  refusal counts every path as staged
- `POST /api/pipelines/conflicts/resolve` takes `{root, directory?,
resolutions}`, each resolution exactly `path`, `blockId` and `choice`
  (`keepGraph` or `keepSource`), read token by token, at most 262144 bytes.
  It applies all of them or none. It hands the conflict store
  `ImportEdits.Writer` (nil without the service), which stages the text a
  resolve in an imported file plans; `internal/conflicts/CLAUDE.md` has the
  model. For an import, `invalid` also covers a version that cannot be
  written into the source and `changed` a file that changed since the check
- after `workcopy.Apply` answers, the apply route calls
  `Conflicts.Applied` with every path the report says `written`, an
  incomplete report included, so an applied staged edit is the file's graph
  without waiting for a trigger
- the query's `path` form derives a pipeline's file; an import is rechecked
  by the form without a path
- `POST /api/workcopies/apply` runs `conflicts.Precheck` first
  (`workcopies.go`), which compares and takes no update: the next query
  reports and takes it. A blocked report answers the `ConflictError` kind
  `conflict` (409) with the report, and nothing is applied. A refused location
  keeps #43's `WorkcopyError` shape (`gateLocationRefusal`); any other failed
  check answers in the `ConflictError` shape, so a pipeline that does not
  open is `unreadable` (422) and never waved through. File-level drift stays
  #43's own `drift` kind
- failures answer `ConflictError` kinds with fixed sentences from
  `conflictFailures`. An opaque block's version is the hash of its text and
  never the text (`conflicts_test.go`, `conflicts_fixtures_test.go`)

The working-copy endpoints (`workcopies.go`, #43)

- `GET /api/workcopies` lists every working copy (an unavailable pipeline with
  its reason), `GET /api/workcopies/review?root=&directory=` (as the open route
  takes them) answers what is staged with each file's base and staged text
  when it is ready, and the snapshots; `POST /api/workcopies/apply` and
  `POST /api/workcopies/discard` take the review's `revision`,
  `POST /api/workcopies/restore` and `DELETE /api/workcopies/snapshot` a
  `snapshot` id. They go through the `*workcopy.Store` in
  `Options.Workcopies`, wired in `cmd/agent/main.go`. No route stages: only
  the tool does, in process (`internal/workcopy/source_test.go` fails when
  this package names `Stage`)
- bodies are read token by token, at most 8192 bytes, `root`, `directory`
  and the one other field each once, spelled exactly. `drift` carries every
  differing path and what it is now, never a text; no log line carries a
  path or a text (`workcopies_test.go`)

The checks every request gets (`guard.go`, `host.go`, `origin.go`,
`guard_test.go`, `host_test.go`, `origin_test.go`)

- `Host` must be exactly the agent's own address, `127.0.0.1:<port>` (#101):
  `localhost`, another name, the right name on another port, no port, an IPv6
  form, a trailing dot and no `Host` at all are all the uniform rejection. A
  `Host` naming an origin in `Options.AllowedOrigins` is not accepted either:
  the allowlist is about which page may call, this about which socket the
  caller thinks it is talking to, and the dev proxy already forwards with the
  agent's own `Host` (`packages/web/dev/agent-proxy.ts`). `hostMustBeTheOwnAddress`
  and `hostAllowed` are the rule, and `rule_test.go` holds them to their comment
- the token is presented as `Authorization: Bearer` or the `token` query
  parameter, which is how the startup URL carries it. Once the guard has read
  it, it strips the `token` parameter from `r.URL` (`stripToken`, #103), so no
  handler and no path-cleaning redirect's `Location` can carry it; every other
  byte of the query is left as it arrived
- `Origin` must be exactly the agent's own origin, `http://127.0.0.1:<port>`,
  or one in `Options.AllowedOrigins`. `http://localhost:<port>` is not the
  agent's own origin (#102, decided beside `newOriginPolicy`): localhost
  resolves to whatever the host says, and no page the agent hands out has that
  origin; a configured `http://localhost:<port>` is still allowed. A request
  with no `Origin` is rejected, except (#58) a `GET`/`HEAD` with no `Upgrade`
  whose single `Sec-Fetch-Site` is `same-origin` or `none`; the token is still
  required. So `POST`, `DELETE` and the WebSocket handshake always need an
  allowed `Origin`. `originRequired` and `fetchSiteVouches` are the rule, and
  `rule_test.go` fails when their code and the comment beside them disagree, so
  change both
- headers over `maxHeaderBytes` (64 KiB) get `431` before any check and are not
  acted on, at any size over it (#105). `net/http`'s own cap allows 4096 bytes
  of slack, so the guard measures the request itself (`headersWithinCap`,
  `server.go`) and answers `431` with nothing about the token, the origin or
  the routes
- every failed check, and an unauthorized request to a path that does not
  exist, gets the same `404` with the same body and headers, and all three
  checks run before any of them is acted on
  (`TestEveryRejectionIsTheSameAnswer`). A refused WebSocket upgrade is turned
  into the same `404` by `handshakeWriter` in `channel.go`.
  `packages/web/src/api/client.ts` relies on this
- `DisableGeneralOptionsHandler` is set because `net/http` answered `OPTIONS *`
  ahead of the guard; `bypass_test.go` sends raw requests to keep any request
  shape from getting a `2xx` without the token

Calling the agent by hand (QA)

With no `Origin`, a `curl` gets the uniform `404`, as above. Start the built
agent with a scratch home, take the base and token from the `open` line, and
send its own origin. A root must be strictly inside `HOME`, else `403`
`forbidden` (`internal/projectfs/CLAUDE.md`), so put the project under the
scratch home:

```sh
S=$(mktemp -d) && mkdir -p "$S/home/proj" "$S/home/.config"
HOME=$S/home XDG_CONFIG_HOME=$S/home/.config ./agent >"$S/out" 2>"$S/err" &
U=$(sed -n 's/^open //p' "$S/out"); B=${U%%/\?*}; T=${U##*token=}
H=(-H "Authorization: Bearer $T" -H "Origin: $B")
curl -s "${H[@]}" "$B/api/health"
curl -s "${H[@]}" -H 'Content-Type: application/json' \
  -d "{\"path\":\"$S/home/proj\"}" "$B/api/roots"
curl -s "${H[@]}" -G --data-urlencode "root=$S/home/proj" \
  --data-urlencode directory=orders "$B/api/pipelines/open"
```

`./agent` is `go build -o agent ./cmd/agent` run in `agent/`; wait for the
`open` line before reading it. The bodies each route takes are its row in
`routeTable` (`agent/cmd/agent/security_routes_test.go`).

The server and the token

- it binds `127.0.0.1` on port 0, and `New` binds before returning, so `Addr`,
  `Port` and `URL` are known before anything is served. Timeouts and a header
  cap below `net/http`'s default are set in `server.go`
- the token is 256 bits from `crypto/rand`, compared with
  `subtle.ConstantTimeCompare` over digests (`source_test.go`). It is written
  only on the startup line, never to the log
- a `Token` cannot be printed: `Format`, `LogValue` and `MarshalText` cover
  `fmt`, `slog` and `encoding/json`, and the plaintext lives in a closure, not a
  field, because `fmt` prints an unexported field without calling its methods.
  Do not add a field that holds it (`token.go`, `token_test.go`)
- `Shutdown` and `Close` stop the deploy service's status tick and log
  followers first (`s.deploy.Close()`, when `Options.Deploy` is wired:
  the tick waited for, the followers cancelled with a bounded wait,
  `ended` reason stopped, ring retained), then close the channel,
  because `net/http` neither closes nor waits for a hijacked connection
