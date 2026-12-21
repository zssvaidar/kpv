# internal/predeploy

Pre-deploy validation (#36, slice 1): the checks that can run over an
opened pipeline document before a deploy writes the environment or
generates anything. `Check(ctx, Input) []Finding` is pure: it reads no
file, starts no process, opens no connection, builds nothing, writes
nothing and logs nothing. Slice 1 reports two finding kinds, `schema`
and `requiredConfig`; the connection, syntax, syntaxUnchecked and source
checks, and every warning, arrive with slice 2.

What it may import is in `agent/CLAUDE.md` (`source_test.go`):
`internal/pipeline` and the standard library only, and no `os`,
`path/filepath`, `os/exec`, `internal/process`, `internal/connectionenv`,
`embed`, `net` or other file, process or network package. No lower
package imports it; `internal/deploy` is its only importer, passing the
opened `catalog.Document.JSON` (and carrying the findings as its report's
`Findings`). `internal/httpapi` never imports it.

## Input and answer

`Input{JSON}` is the pipeline as a JSON document, `catalog.Document.JSON`
in the deploy path: the bytes the catalog opened and the generated
validator checks. `Check` returns a non-nil slice, empty when the
pipeline is clean.

`Finding` is the wire shape `schema/deploy.schema.json`'s
`DeployFinding`, mirrored here so this package imports no schema or
httpapi package:

- `Level`: `error` blocks the deploy at the validation step; `warning`
  is reported and the deploy proceeds. Slice 1 emits only `error`.
- `Kind`: `schema`, `requiredConfig`, plus slice 2's `connection`,
  `syntax`, `syntaxUnchecked` and `source` (absent from its answer).
- `BlockID`: `*string`, the block the finding belongs to. It is nil for
  a pipeline-level finding and never points at an arbitrary block.
- `Message`: one fixed sentence for the kind and cause. It never quotes
  a credential value, file content, absolute path or any value from the
  document, and the validator's own localized message is never passed
  through (the `enum`, `pattern` and `const` keywords can echo the
  offending value).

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
through the deploy route; slice 1's `check_test.go` crafts documents
directly to hold them.

## Required configuration

`requiredConfigFindings` decodes the document as generic JSON and
reports, in processing-step order, one error-level `requiredConfig`
finding per missing configuration — the same requirements the
generators would otherwise refuse later during generation:

| Step and configuration                                                            | Fixed sentence                                                                     |
| --------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------- |
| a `customCode` step with no `customCode` field                                    | `this custom-code step names no custom code file`                                  |
| a `customCode` step with an empty `entrypoint`                                    | `this custom-code step names no entrypoint`                                        |
| a `validate` step with `onInvalid: deadLetter` and no non-empty `deadLetterTopic` | `this validate step routes invalid messages to a dead-letter topic but names none` |

Each finding names that step's `id` as `BlockID`. A `customCode` step
without `customCode` and a `validate` step with `deadLetter` but no
topic are schema-valid, so the deploy route reaches them (and blocks
before the environment write). An empty `entrypoint` fails the pipeline
schema itself (`minLength: 1` and the identifier pattern), so `catalog`
refuses it at open and `Check` reports both the schema finding and the
required-config finding; it is reachable at `Check` only.

## Order

Schema findings come first, sorted by instance location then keyword
location; the required-config findings follow in step order, and within
one step in the table's order (missing custom code before empty
entrypoint). Repeated calls on the same input answer identical findings
in the same order; `Check` does not modify its input bytes.

## Tests

- `check_test.go`: clean pipeline and empty input → zero findings;
  duplicate step ids (`x-kpv-uniqueBy`) attributed to the step; a
  missing required step field attributed to the step; a missing
  root-level field with no block id; an enum sentinel never in any
  message; all three required-config cases (including the empty
  entrypoint read through both its schema and required-config
  findings); a clean validate step with its topic; deterministic order;
  input bytes unchanged.
- `source_test.go`: the package's import allowlist and the lower-package
  no-import rule (above).

No test needs Docker, a broker, a network or a writable tree: every
check is in memory over the input document. Slice 1 cannot produce a
warning, so the warnings-proceed path is held by the shared fixtures
(`schema/fixtures/deploy-responses.json`) and waits for slice 2's
warning kinds for an end-to-end test.
