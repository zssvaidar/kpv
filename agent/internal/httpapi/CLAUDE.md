# internal/httpapi

The agent's HTTP server: `net/http` and `http.ServeMux`, no framework.
`agent/cmd/agent` binds it, prints the startup lines and serves. What this
package may import is in `agent/CLAUDE.md`.

Adding a route

- `newHandler` in `routes.go` is the only place a mux exists, and it returns
  it wrapped in the one `guard`. Request-and-answer routes that read nothing
  are rows in `apiRoutes()` (`/api/health`, `/api/version`); the channel,
  `/api/directories`, `/api/roots`, `/api/pipelines`,
  `/api/pipelines/source`, `/api/connections` and `/api/workcopies` are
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
  `connections_test.go`, `sources_test.go` and `workcopies_test.go` have
- an error answers a kind and a fixed sentence from the table in its handler
  file (`directories.go`, `roots.go`, `pipelines.go`, `connections.go`,
  `sources.go`, which also hold the status per kind), never text from the
  underlying error: a `projectfs` refusal can describe what is outside the
  roots. The pipeline errors' schema
  problems are the one exception: they describe the document, not the disk
- a request body is `application/json` and bounded; `/api/roots` reads it
  token by token (at most 4096 bytes, one object, `path` once and nothing
  else), because `encoding/json` keeps the last of two keys and matches keys
  case-insensitively (`roots.go`). `POST /api/pipelines` reads its six string
  fields the same way (at most 8192 bytes, each once, spelled exactly)
- the connection bodies (`POST`, `PUT`, `DELETE /api/connections`) are read the
  same way, at most 262144 bytes (`maxConnectionRequestBytes`: three PEM
  fields of up to 65536 characters and the rest), each field once and spelled
  exactly, and no object anywhere inside. A body over the cap is refused
  `invalid` without being read further or echoed

The connection endpoints (`connections.go`, #24)

- `GET /api/connections` lists summaries, `GET /api/connections/names` only
  the names (#12's select; empty store, empty list), `POST` creates, `PUT`
  updates the connection named `current`, `DELETE` deletes and answers what is
  left. They go through the `*connections.Store` in `Options.Connections`,
  wired in `cmd/agent/main.go` with the same catalog for its reference check
- a credential (`saslPassword`, `tlsClientKey`) is wrapped in a
  `secrets.Secret` the moment its token is read (`connections.Credential`),
  never decoded into the generated `Connection` or `ConnectionUpdate`, which
  hold them as strings, and the store's in-process `Get` is never called here
  (`TestNoHandlerHoldsACredentialAsAString`). A summary says only
  `saslPasswordSet` and `tlsClientKeySet`
- `invalid` carries problems (a field pointer and a sentence that quotes no
  value); `referenced` carries the pipelines that name the connection and the
  places that could not be checked, and the request sent again with
  `confirm` goes ahead. `connections_test.go` has the leak test over every
  route and failure, response bodies and log lines

The pipeline endpoints (`pipelines.go`, #48)

- `GET /api/pipelines` lists, `GET /api/pipelines/open?root=&directory=` opens
  (`directory` left out for a root that is itself the pipeline; empty is
  `invalid`), `POST /api/pipelines` creates. They go through the
  `*catalog.Catalog` in `Options.Pipelines`, wired in `cmd/agent/main.go`. This
  package only converts its answers; it never touches the parsed model, and a
  `catalog.Entry`'s real directory path is not sent: an answer carries no path
  but the listed root and directory

The source file endpoints (`sources.go`, #87)

- `GET /api/pipelines/source?root=&directory=&path=` reads one file of a
  listed pipeline (`root` and `directory` as the open route takes them, `path`
  inside the pipeline directory) and answers its exact text, its SHA-256 and
  whether it is under `generated/`. `PUT /api/pipelines/source` writes it,
  with exactly one of `expectedSha256` and `expectedAbsent: true`, and answers
  the new hash. Both call `ReadSource`/`WriteSource` on `Options.Pipelines`;
  `internal/catalog/CLAUDE.md` has the rules
- the `PUT` body is read token by token like the others, at most
  `maxSourceRequestBytes` (six times 1 MiB, the most JSON escaping makes of
  a 1 MiB text, plus 16384); over that is `invalid`, and a decoded text over
  1 MiB is `tooLarge`. `changed` carries the current hash, never the text; no
  answer or log line carries a path or the text (`sources_test.go`)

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

The checks every request gets (`guard.go`, `origin.go`, `guard_test.go`,
`origin_test.go`)

- the token is presented as `Authorization: Bearer` or the `token` query
  parameter, which is how the startup URL carries it
- `Origin` must be exactly the agent's own origin or one in
  `Options.AllowedOrigins`. A request with no `Origin` is rejected, except
  (#58) a `GET`/`HEAD` with no `Upgrade` whose single `Sec-Fetch-Site` is
  `same-origin` or `none`; the token is still required. So `POST`, `DELETE`
  and the WebSocket handshake always need an allowed `Origin`.
  `originRequired` and `fetchSiteVouches` are the rule, and `rule_test.go`
  fails when their code and the comment beside them disagree, so change both
- every failed check, and an unauthorized request to a path that does not
  exist, gets the same `404` with the same body and headers, and both checks
  run before either is acted on (`TestEveryRejectionIsTheSameAnswer`). A
  refused WebSocket upgrade is turned into the same `404` by `handshakeWriter`
  in `channel.go`. `packages/web/src/api/client.ts` relies on this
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
- `Shutdown` and `Close` close the channel first, because `net/http` neither
  closes nor waits for a hijacked connection
