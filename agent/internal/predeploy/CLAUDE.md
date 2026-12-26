# internal/predeploy

Pre-deploy validation (#36): the checks that run over an opened pipeline
document before a deploy writes the environment or generates anything.
`Check(ctx, Input) []Finding` opens no file, starts no process, opens no
connection, builds nothing, writes nothing and logs nothing itself: custom
code is read through the reader it is given and parsed through the parsers
it is given, never run, imported or built. It reports six finding kinds:
`schema`, `requiredConfig`, `connection`, `syntax`, `syntaxUnchecked` and
`source`.

What it may import is in `agent/CLAUDE.md` (`source_test.go`): five
internal packages, `internal/catalog` (read-error kinds only),
`internal/connectionenv` (its refusal type only), `internal/expression`,
`internal/parser` and `internal/pipeline`, and the standard library, and no
`os`, `path/filepath`, `os/exec`, `syscall`, `embed`, `net`,
`internal/process` or parser package (`internal/pythonparser`,
`internal/tsparser`, `internal/goparser`). No other package imports it but
`internal/deploy`, which builds the `Input` and carries the findings as its
report's `Findings`. `internal/httpapi` never imports it.

## Input and answer

`Input` has four fields, each set by `internal/deploy`'s run:

- `JSON`: the pipeline as a JSON document, `catalog.Document.JSON`: the
  bytes the catalog opened and the generated validator checks. Empty, and
  `Check` answers no finding.
- `ConnectionProblems`: what `connectionenv.Mapping.Check(plan)` answered,
  the refusals `Apply` would make before it touches the `.env`.
- `ReadSource`: reads one custom-code file by its path in the pipeline,
  `catalog.ReadSource` at the pipeline's location. Nil means custom code is
  not checked and no finding says so, which is why `deploy.New` refuses a
  generator language without a parser and `run` always sets the reader.
- `Parsers`: the parser for each pipeline language, as `cmd/agent` wires
  them for deploy (Python's and TypeScript's sidecars, Go's in-process
  parser).

`Check` returns a non-nil slice, empty when the pipeline is clean.

`Finding` is the wire shape `schema/deploy.schema.json`'s
`DeployFinding`, mirrored here so this package imports no schema or
httpapi package:

- `Level`: `error` blocks the deploy at the validation step; `warning`
  is reported and the deploy proceeds. Only `syntaxUnchecked` is a
  warning.
- `Kind`: one of the six above.
- `BlockID`: `*string`, the block the finding belongs to. It is nil for a
  schema finding about the pipeline and for the reserved-name connection
  finding, and never points at an arbitrary block.
- `Message`: one fixed sentence for the kind and cause (`messages.go`). It
  never quotes a credential value, file content, a path, a connection name
  or a parser's own message, and the validator's own localized message is
  never passed through (the `enum`, `pattern` and `const` keywords can echo
  the offending value). Its one variable part is a `KPV_` variable name,
  in the two connection sentences that end with one.

## Schema findings

`schemaFindings` validates the document through `pipeline.Parse`, the
same `pipeline.Validate` the catalog and the generator path use
(including the `x-kpv-uniqueBy` duplicate-step-identifier rule). Every
`pipeline.ValidationError` becomes an error-level `schema` finding:

- The instance location is parsed as an RFC 6901 JSON Pointer. A pointer
  under `/source` or `/destination` names that block's non-empty string
  `id`; a pointer under `/processingSteps/<i>` names that step's
  non-empty string `id`, read from the decoded JSON document. Anything
  else — the root, a missing root field, `runtimeConfiguration`, an
  unknown property — names no block (`BlockID` nil). A pointer to a
  block whose `id` is missing or empty also names no block.
- The message is chosen only by the final token of the keyword location:
  `required`, `type`, `enum`, `pattern`, `minLength`, `maxLength`,
  `minimum`, `maximum`, `const`, `minItems`, `uniqueItems`,
  `additionalProperties`, `x-kpv-uniqueBy`, or the generic
  `messageSchema` for any other keyword. The validator's `Message` is
  ignored.
- A document that fails to validate against the schema is sorted by
  `InstanceLocation` then `KeywordLocation` (stable), and identical
  location pairs are reported once. A document `pipeline.Parse` cannot
  even decode is reported as one error-level `schema` finding with the
  fixed `messageSchemaUnchecked` sentence and no block id.

The catalog refuses a schema-invalid `pipeline.yaml` at `catalog.Open`,
so schema findings are reachable at the `Check` surface only, not
through the deploy route; `check_test.go` crafts documents directly to
hold them.

## Required configuration

`requiredConfigFindings` decodes the document as generic JSON and
reports, in processing-step order, error-level `requiredConfig` findings
on that step's `id`: what the generators would otherwise refuse later
during generation on a step the schema allows. This package imports no
generator, so it writes their rules again;
`TestTheGeneratorsRefuseWhatRequiredConfigReports` runs the three
generators over the same documents and holds the two together:

| Step and configuration                                                                          | Fixed sentence                                                                                |
| ----------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------- |
| a `customCode` step with no `customCode` field                                                  | `this custom-code step names no custom code file`                                             |
| a step of any type whose `customCode.path` is under `generated/`                                | `the custom code file this step names is under generated/, which belongs to the tool`         |
| a step of any type whose `customCode.path` is `pipeline.yaml`                                   | `the custom code file this step names is the pipeline's own pipeline.yaml`                    |
| a step of any type whose `customCode.path` lacks the language's extension (`.py`, `.ts`, `.go`) | `the custom code file this step names does not have the extension of the pipeline's language` |
| a `customCode` step with an empty `entrypoint`                                                  | `this custom-code step names no entrypoint`                                                   |
| a Go `customCode` step whose `entrypoint` does not start with an upper-case letter              | `this custom-code step's entrypoint does not start with an upper-case letter, which Go needs` |
| a `validate` step with `onInvalid: deadLetter` and no non-empty `deadLetterTopic`               | `this validate step routes invalid messages to a dead-letter topic but names none`            |
| a filter's `expression` or a transform mapping's `expression` that does not parse               | `an expression in this step does not parse`                                                   |
| a transform mapping's `targetField` or a validate rule's `field` that does not parse as path    | `a field path in this step does not parse`                                                    |

Expressions and field paths go through `internal/expression`, the parser
every generator uses; each sentence comes at most once per step, and a
value that is missing, not a string or empty is the schema's finding and
is skipped. A path gets one finding, the first that fits in the table's
order; `generated` and `pipeline.yaml` ignore letter case, because the
disk may. A `customCode` step without `customCode`, a `validate` step
with `deadLetter` but no topic, a refused path, a Go entrypoint in lower
case and an expression that does not parse are schema-valid, so the deploy
route reaches them. An empty `entrypoint` fails the pipeline schema itself,
so `catalog` refuses it at open and it is reachable at `Check` only.

## Connection findings

`connectionFindings` turns each `connectionenv.Error` it is given into one
error-level `connection` finding, in the order given. The connection name
and any value are never carried: only the block, and for two kinds the
`KPV_` variable, and only when the name has the shape of #89's table
(`connectionVariable`).

| Refusal                                   | Block   | Fixed sentence                                                                                      |
| ----------------------------------------- | ------- | --------------------------------------------------------------------------------------------------- |
| `KindConnectionNotFound`                  | its own | `this block names a connection the agent does not have`                                             |
| `KindInvalidValue` naming a variable      | its own | `the connection this block names holds a value that cannot be used for <KPV_ name>`                 |
| `KindReservedName` naming a variable      | none    | `the pipeline lists <KPV_ name>, which is reserved for its connections, as an environment variable` |
| any other kind, or a variable of no shape | its own | `the connection of this block could not be checked`                                                 |

A reserved name has no block: the name is in the pipeline's runtime
configuration, not in a block, although the refusal carries the block it
is reserved for. That is the one non-schema finding without a block id,
and the shared fixtures' block id rule names its sentence exactly.

## Custom-code findings

`customCodeFindings` checks every `customCode` step with a non-empty string
`customCode.path`, in step order. A path with a required-configuration
finding is left to that finding: its file is not read. Each distinct path
is read and parsed once, and every step naming it gets its own finding. The
file is read through `ReadSource`; a read error is an error-level `source`
finding by its catalog kind, never by its text:

| Catalog kind     | Fixed sentence                                                                                                |
| ---------------- | ------------------------------------------------------------------------------------------------------------- |
| `notFound`       | `the custom code file this step names does not exist`                                                         |
| `link`           | `the custom code file this step names is a symbolic link, which is never followed`                            |
| `notRegularFile` | `the custom code file this step names is not a regular file`                                                  |
| `tooLarge`       | `the custom code file this step names is larger than 1 MiB`                                                   |
| `notText`        | `the custom code file this step names is not UTF-8 text without a NUL`                                        |
| `reserved`       | `the custom code file this step names is one of the pipeline's own files, pipeline.yaml or kpv-messages.json` |
| anything else    | `the custom code file this step names could not be read`                                                      |

The `reserved` sentence is a backstop: the required configuration reports
`pipeline.yaml` and, by its extension, `kpv-messages.json` before a read.

A file that was read is parsed with the parser of the pipeline's
`language`. A result `unparseable` is an error-level `syntax` finding,
`this step's custom code does not parse`, unless its first warning starts
with one of the parser-failure prefixes below. Everything else that keeps
the check from answering is a `syntaxUnchecked` warning, `this step's
custom code was not checked, because its syntax check could not run`: no
parser for the language, a parser error (its program absent, crashed,
timed out after the harness's 10 seconds, or answering malformed output),
or the run's context done.

The parser-failure prefixes (`parserFailurePrefixes` in `code.go`) are the
parsers' own sentences for failing on the file themselves rather than
finding a syntax error in it: `Python could not parse this file (`,
`Node could not parse this file (` (an exception while parsing or walking
the tree, which nesting deep enough can cause in valid code), `Go could not
parse this file (` (a recovered panic or a failure without a position) and
`Stripping the TypeScript types moved the code`. They come with status
`unparseable` although the file may be valid, so they are a warning that
the check could not run. A warning never reads as a pass, and never
refuses code that may be valid.

Once `ctx` is done, nothing more is read or parsed, and every step not yet
checked gets the `syntaxUnchecked` warning. Deploy then stops at its
environment step (`internal/deploy/CLAUDE.md`).

## Order

Schema findings first, sorted by instance location then keyword location;
then the required-configuration findings in step order, and within one
step in the table's order; then the connection findings in the order
given (`Mapping.Check` answers the source side, the destination side, then
the reserved names as the pipeline lists them); then the custom-code
findings in step order. Repeated calls on the same input answer identical
findings in the same order; `Check` does not modify its input bytes.

## Tests

- `check_test.go`: clean pipeline and empty input → zero findings;
  duplicate step ids (`x-kpv-uniqueBy`) attributed to the step; a
  missing required step field attributed to the step; a missing
  root-level field with no block id; an enum sentinel never in any
  message; the required-config cases (the empty entrypoint read through
  both its schema and required-config findings, and each expression and
  field path that does not parse); a clean validate step with its topic;
  deterministic order; input bytes unchanged.
- `connection_test.go`: each refusal kind's finding and sentence, the
  reserved name with no block, and the order given.
- `code_test.go`: valid code and a syntax error per language through the
  real parsers, each read error's sentence, a missing toolchain, a missing
  parser, a parser that fails or gives up on valid code as warnings, one
  read per path with a finding per step, a canceled check reading nothing,
  no reader checking nothing, code parsed and never run, every kind
  together in order, and no message quoting the file, the path or the
  connection.
- `reference_test.go`: each path and entrypoint a generator refuses or
  takes, per language, through the generator and through `Check`, and no
  read of a refused file.
- `source_test.go`: the package's import allowlist, no parser package, and
  no other importer but `internal/deploy`.

TypeScript and Go syntax are held here only: the deploy and route tests
run under a scratch `PATH` whose `node` may be too old for the TypeScript
parser, so they use Python. No test needs Docker, a broker, a network or a
writable tree.
