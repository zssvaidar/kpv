# internal/connectionenv

The deploy-time environment mapping (#68, slice 1 of its grooming split): the
connection a pipeline's Kafka source and destination block name becomes the
`KPV_` variables of the pipeline's `.env`. Deploy (#32) calls `Apply` and
builds no environment of its own; it is `Apply`'s first caller, behind
`POST /api/pipelines/deploy`.

It consumes three packages and nothing else from the agent
(`source_test.go`): the connection store (#24, `internal/connections`), the
merged `.env` write (#23, `internal/secrets`) and the variable table (#89,
`internal/runtimecontract`). It reaches no file itself: every read and write
is the secrets package's, through the path guard (#6).

## The names are #89's, never this package's

`internal/runtimecontract/CLAUDE.md` is the table: eight variables a side,
what each value is, and what an absent one means. No name is spelled here.
`names.go` holds one struct of that package's constants per side, and
`TestTheNamesAreTheContractsTableInItsOrder` holds `all()` against
`runtimecontract.Names(side)`, so a name added, dropped or reordered there
fails here. `Reserved(side)` is that list for a caller.

- there is no third side: a validate step's dead letters go through the
  `DESTINATION` variables, as the contract says
- the `KPV_` prefix is the tool's. A pipeline whose
  `runtimeConfiguration.environmentVariableNames` lists one of the table's
  names is refused by that name (`KindReservedName`) and never resolved;
  `Check` answers it before a deploy, and #36's validation reports it as a
  connection finding with no block

## What one side becomes

`Variables(side, connection)` is pure and holds the whole value rule. Each
field that is set becomes its variable; an unset optional field becomes no
variable rather than an empty one, which is what lets a runtime read an
absent `KPV_<SIDE>_SECURITY_PROTOCOL` as `PLAINTEXT` and an absent SASL
mechanism as no SASL.

- bootstrap servers are joined by `,` in their order, each entry exactly, so
  `[::1]:9092` survives in `Variables` (docker mode's loopback translation is
  `VariablesIn`'s, below)
- the three PEM fields are the base64 of their exact text, standard alphabet
  and padded, because the `.env` write refuses a line feed and the Kafka
  clients take PEM as text. They are ordinary variables: no file is written
  for TLS material, no path and no mount point is invented here, and nothing
  of it lands under `generated/` or in an image. The end-to-end deploy with a
  TLS connection is slice 2
- the schema's own rules for a value live in `variables.go`'s constants and
  `bootstrapServerPattern`, and `TestTheValueRulesAreTheConnectionSchemas`
  reads `schema/connection.schema.json` (the copy `internal/connections`
  embeds) and fails when one drifts. The protocols are
  `internal/connections`' constants

## The network mode: `VariablesIn`

`VariablesIn(mode, side, connection)` (`translate.go`) applies the
pipeline's network mode to `Variables`' answer. In `NetworkDocker` only,
each bootstrap server whose host is `localhost` in any letter case,
`127.0.0.1` or `[::1]` has that host replaced by `host.docker.internal`
with its port and its place in the order kept, and is returned as a
`Translation{From, To}` (`Apply` fills in `BlockID`). Those three forms are
the whole list: `127.0.0.2`, `localhost.example.com` and every other host are
written exactly as stored, and every other variable is unchanged. In `NetworkHost`
nothing is translated. `VariablesIn` checks the connection through
`Variables` first, so what is refused does not depend on the mode.
`Variables` remains the raw rule, used by `Redact` and by callers with no
mode.

## One fail-closed rule

A value the mapping will not put in one environment variable is refused by
the name of the variable it came from, in the table's order, with a message
that names the variable, the block and the connection and never the value
(`KindInvalidValue`). Nothing is stripped, escaped, quoted or truncated, and
nothing is written. **The newline decision is this: refuse.** A value holding
a line feed, a carriage return or a NUL byte does not reach the container at
all.

The same rule covers a value the connection schema would refuse, so a stored
record that was never valid, or was hand-edited into the store file, is
refused here rather than written and found by a runtime at startup: an empty
value, a protocol or mechanism outside its enum, a SASL field under a
protocol without SASL or a TLS field under one without TLS, no bootstrap
servers at all, a bootstrap entry that is not `host:port`, one named twice,
more than the schema allows, a username, password or PEM longer than the
schema allows, and a client
certificate without its key or a key without its certificate (the absent one
is named). `TestAValueTheMappingWillNotWriteIsRefusedByItsVariable` is that
one table.

PEM text carries the line feeds of its own blocks, so its rule is the same
one without the line-break part (`pemValue`); the value the variable gets is
the base64, and the sweep at the end of `Variables` holds every value
written, credential or not, to the one-line rule.

## What `Apply` does

`Plan` carries the pipeline's `NetworkMode` beside both blocks; `Apply` and
`Check` resolve each side with `VariablesIn` under that mode. Both sides are
resolved separately against the store, then written in one merged write:
`set` is both sides' variables, `remove` is every reserved name of either
side that `set` does not hold. That is what makes a connection taken away or
swapped leave nothing of the deploy before it behind, while a remove never
touches a line outside the marker block, so user entries stay.

`Apply`'s `Report` embeds the `.env` write's `secrets.Report` and carries
`Translations []Translation`: nil when nothing was translated (always in
host mode), otherwise the source's translations then the destination's,
each in the connection's order, with the block id filled in. Addresses are
not credentials and are never logged by deploy. `Check` uses the same
resolution, so its refusals are mode-independent.

- a block with no `connection` gets no tool-written variables for its side,
  and the `.env` entries a user put there by hand under those names are kept
  and used
- a block with no `connection` and no bootstrap variable for its side that
  survives the write is `KindBootstrapMissing`, naming the block and the
  variable, before anything is written: a deploy stops there rather than
  building a container that cannot connect. Surviving means a user line
  outside the marker block holding a value (`Entry.InBlock` is #23's record
  of which side an entry sits on, and a merged write never touches an
  outside line, so no read-back after the write is needed). The bootstrap
  entry a previous deploy wrote inside the block does not count -- this
  write removes it with the rest of that side's names, so counting it would
  let removing a `connection` succeed with no bootstrap variable left -- and
  a hand-set line with an empty value is no variable either
- a `connection` no stored record has is `KindConnectionNotFound`, naming the
  block and the connection, with nothing written for either side. No
  hand-set value stands in for a connection that was named
- a refused or failed `.env` read or write is `KindEnvRefused`, carrying the
  secrets problems and wrapping its error, so `secrets.Error` and the guard's
  kinds are reachable with `errors.As`

## The reserved-name refusal, in two places

A user line outside the marker block on one of a connected side's names is
`KindReservedName`, and the user's line is never changed. It is found in two
ways:

- a name the mapping sets: the write itself refuses it
  (`secrets.KindSetOutsideBlock`), so nothing is written at all
- a name the mapping only removes: the block, after the write, holds exactly
  what was set for that side, so such an entry can only be a user line. It is
  read back after the write and refused then. The write of the mapping's own
  values has happened by that point; the user's entry has not been touched,
  and `Apply` answers the report with the error

## Check, before the .env

`Mapping.Check(plan)` (#36) answers every refusal `Apply` would make before
it touches the `.env`, without writing and without reading the file: each
side's connection, source first (`KindConnectionNotFound`, and
`KindInvalidValue` for a value that cannot be one variable, such as a SASL
password with a line feed), then every name the pipeline reserves in the
order it lists them (`KindReservedName`), also when a side's connection
could not be resolved. Each refusal names the variable, the block and the
connection, never a value, as `Apply`'s do. Deploy calls it in its
validation step and hands the answer to `internal/predeploy`, which keeps
only the block and the variable.

What it leaves to `Apply`, because each needs the `.env`:
`KindBootstrapMissing` (a block with no connection and no bootstrap line of
the user's), a user line outside the marker block on a reserved name, and
`KindEnvRefused`. A connection changed in the store between `Check` and
`Apply` is caught by `Apply` too. `check_test.go` holds every refusal
without the `.env`, no value in any of them, and the project unchanged.

## Credentials

- a credential travels as a `secrets.Secret` from the store to the `.env`
  write. `value.go` is the only file that calls `Reveal`, and only to see
  whether a value fits in one variable and to encode a PEM field
  (`TestOnlyValueGoRevealsACredential`)
- no message, error, reason or report holds a value. `leak_test.go` sends a
  canary password and a canary client key through every refusal and the write
  that goes through, renders every error and report, and also checks that the
  pipeline directory gained nothing but `.env` and `.gitignore`
- `Redact(plan, text)` (redact.go, #32) is deploy's #32 addition here, the
  one place a resolved credential may be taken apart for a caller: it
  resolves the plan's connections from the same store and by the same
  `Variables` rule `Apply` wrote from, and replaces every credential value
  — the SASL username and password, each TLS variable's base64 value, and
  the PEM texts and client key text behind them, longest first — with
  `[redacted]`. It is line-aware for multi-line values: each line of
  a PEM text is itself a redactable value, replaced after the whole
  texts, so a PEM echoed line by line (deploy's streaming sink sees
  one line at a time, where a body line is neither the whole text
  nor its prefix) leaks no line; an end-of-line fragment of such a
  line (8 bytes or more) is stripped from a text's end as below.
  `TestRedactReplacesEachLineOfAMultiLineValue` holds it. It then
  strips a trailing fragment that is a proper
  prefix of a resolved value — what a truncated capture (deploy's
  retained stderr cut at `MaxStderr`) leaves when a value straddles
  the cut, which whole-value replacement cannot match (B1);
  `TestRedactStripsTrailingCredentialPrefixes` holds it, single-line
  and multi-line alike. Deploy runs it over captured build output before that
  output is returned or logged. A block naming no connection contributes
  nothing: a hand-set user value is not one this package resolved. The
  reveals stay in `value.go` (`credentialValues`, `rawCredential`), held
  by the same source test. `redact_test.go` holds every form, planted in
  text built from the `.env` the mapping itself wrote

## How it is tested

`apply_test.go` drives `Apply` through the real surface a caller has today:
real records in a `connections.Store`, a real pipeline directory inside a
real `projectfs` root, the merged `.env` write actually performed, and the
file's own bytes asserted. Each side on its own connection, both on one, a
side with no `connection` keeping a hand-set value, a dangling name refusing
before anything is written, switching and removing a connection (including
removing it with nothing hand-set -- and with only an empty hand-set line --
in its place, which refuses and leaves the file unchanged), the
reserved-name collision, a value with `$`, `#`, `=`, quotes, spaces or a
backslash surviving into the line, and the fail-closed refusal of a stored
password holding a line feed are all held there, not below it.
`translate_test.go` drives the mode through the same real `Apply`: the three
translated forms, the case of `localhost`, the other dot-one and
other hosts left exact, host mode and no mode writing and reporting none,
translations in source-then-destination order with each block id, the mode
rewritten on a switch with user lines kept, a hand-set bootstrap line never
translated, and no other variable touched.

What stays at unit level, and why: the rest of the fail-closed table
(`Variables` directly), because the connection store refuses those records on
the way in -- an empty value, a protocol or mechanism outside its enum, a
SASL field under `PLAINTEXT`, no bootstrap servers, a bootstrap entry that
is not `host:port` or named twice, an over-long value, a half of a client
certificate pair -- so a caller cannot reach them through the store. A fake
store (`oneConnection`)
stands in for exactly that: a record the real store would never hold, which
the mapping must still refuse rather than trust.

## Deferred, with what unblocks each

Slice 1 is the package and its tests. These criteria of #68 are not met here
and are not stubbed:

- a test per runtime that fails if its emitted code reads a name the table
  does not hold, or misses one: #17, #18, #19
- the byte-for-byte test through the env file a Compose service references:
  #21
- the image-layer credential scan: #20
- the end-to-end deploy with a TLS connection, and the two-broker end-to-end
  test: slice 2 and #32
