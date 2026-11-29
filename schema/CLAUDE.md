# Schemas

Each schema here is the single source of truth for its shape.
`scripts/generate-schema.mjs` (`pnpm generate`) writes the TypeScript types,
Zod schemas and raw schema into `packages/schema/src/generated/<prefix>-*.ts`,
and Go structs plus a copy of the schema into the Go package. Adding a schema
is a row in that script's `schemas` table, plus the schema and every file the
row writes in `generatedPaths` in `scripts/check-generated.mjs`. Nothing fails
when that second list is short: `generate:check` simply stops covering the
new outputs (missed in #48, added in #24).

| Schema                   | Go output (plus the schema copy beside it)                                                            | Shared fixtures                     | Fixture tests                                                                                         |
| ------------------------ | ----------------------------------------------------------------------------------------------------- | ----------------------------------- | ----------------------------------------------------------------------------------------------------- |
| `pipeline.schema.json`   | `agent/internal/pipeline/models_gen.go`                                                               | `fixtures/pipelines.json`           | `packages/schema/src/fixtures.test.ts`, `pipeline/fixtures_test.go`                                   |
| `channel.schema.json`    | `agent/internal/channel/models_gen.go`                                                                | `fixtures/channel-messages.json`    | `channel-fixtures.test.ts`, `channel/fixtures_test.go`                                                |
| `directory.schema.json`  | `agent/internal/httpapi/models_gen.go`                                                                | `fixtures/directory-responses.json` | `directory-fixtures.test.ts`, `httpapi/directory_fixtures_test.go`                                    |
| `roots.schema.json`      | `agent/internal/httpapi/roots_models_gen.go`                                                          | `fixtures/roots-responses.json`     | `roots-fixtures.test.ts`, `httpapi/roots_fixtures_test.go`                                            |
| `pipelines.schema.json`  | `agent/internal/httpapi/pipelines_models_gen.go`                                                      | `fixtures/pipelines-responses.json` | `pipelines-fixtures.test.ts`, `httpapi/pipelines_fixtures_test.go`                                    |
| `connection.schema.json` | `agent/internal/httpapi/connections_models_gen.go`, and a schema copy in `agent/internal/connections` | `fixtures/connections.json`         | `connection-fixtures.test.ts`, `connections/fixtures_test.go`, `httpapi/connections_fixtures_test.go` |
| `source.schema.json`     | `agent/internal/httpapi/sources_models_gen.go`                                                        | `fixtures/source-responses.json`    | `source-fixtures.test.ts`, `httpapi/sources_fixtures_test.go`                                         |
| `parser.schema.json`     | `agent/internal/parser/models_gen.go`                                                                 | `fixtures/parser-results.json`      | `parser-fixtures.test.ts`, `parser/fixtures_test.go`                                                  |
| `workcopy.schema.json`   | `agent/internal/httpapi/workcopies_models_gen.go`                                                     | `fixtures/workcopy-responses.json`  | `workcopy-fixtures.test.ts`, `httpapi/workcopies_fixtures_test.go`                                    |

The generators are pinned: `go-jsonschema` as a `tool` directive in
`agent/go.mod`, `json-schema-to-typescript` and `json-schema-to-zod` as root
devDependencies.

What a schema change can break without the change looking wrong

- The pipeline id pattern is written twice, `pipeline.schema.json`
  `$defs/identifier` and `channel.schema.json` `$defs/pipelineId`, because a
  `$ref` cannot cross files. Generation fails when they differ
  (`generate-schema.mjs`)
- A required property may not carry a `default`: the generated Zod would make
  it optional and disagree with a JSON Schema validator. Generation refuses it
  (`generate-schema.mjs`). So a required property has no default to show or
  promise; the value a newly inserted block starts with is the web's
  `newStepConfiguration` (`packages/web/src/graph/edit.ts`), not a schema
  default (#13 failed QA on that wording)
- Every `$defs` name becomes a type and a `<name>Schema` Zod constant that
  `packages/schema/src/index.ts` re-exports with `export type *` and
  `export *`, so a name used in two schemas collides. `pnpm typecheck` fails with TS2308; give the second
  one its own name (#24 chose `kafkaConnectionName`)
- `x-kpv-uniqueBy` (step ids unique within a pipeline) is not JSON Schema, so
  it is implemented twice: `agent/internal/pipeline/validate.go` and
  `packages/schema/src/unique-by.ts`. A new `x-kpv-*` keyword needs both, and
  fixtures in `pipelines.json` that hold them to the same answer
- The Zod generator drops `if`/`then` and the Go one turns `oneOf` into
  `interface{}`, so two `roots.schema.json` pairings are held by tests instead:
  a root has a `reason` exactly when it is unavailable, and an error names a
  `root` exactly when it is `overlaps` (`roots-fixtures.test.ts`,
  `httpapi/roots_fixtures_test.go`, `httpapi/roots_test.go`)
- `pipelines.schema.json` `$defs/pipelineRootReason` copies `roots.schema.json`
  `$defs/rootUnavailableReason`, so the pipeline list says an unavailable root
  in the picker's words; generation fails when they differ. Its open answer's
  `pipeline` is a plain object, because a `$ref` cannot reach
  `pipeline.schema.json`: the page parses it with the generated pipeline Zod.
  The pairings its descriptions state (a `reason` exactly when unavailable or
  `rootUnavailable`, `id` and `language` exactly when readable, `unreadable`
  exactly when not) are held by `pipelines-fixtures.test.ts` and
  `httpapi/pipelines_fixtures_test.go`. Its `envTracking` (#73) has a
  `reason` exactly when `cannotTell`, held by the same two tests, and the
  fixtures hold every state
- A connection name is written twice, `pipeline.schema.json`
  `$defs/kafkaConnectionName` (the `connection` a Kafka block names) and
  `connection.schema.json` `$defs/connectionName`; generation fails when their
  type, length and pattern differ, and `fixtures/connections.json` `names`
  holds both to the same names. The connection schema's `uncheckedReason`
  starts with `pipelines.schema.json`'s `unreadableKind`, also checked by
  generation
- The connection combination rules (which fields a security protocol allows
  and needs, a client certificate and its key together, no bootstrap server
  twice) are stated in the schema's descriptions, not as `if`/`then`, which
  the Zod generator drops. They are implemented twice:
  `agent/internal/connections/rules.go` and
  `packages/schema/src/connection-rules.ts`, held to the same answers by
  `fixtures/connections.json` `records` (a failure names a `keywordLocation`
  or a `rule`). Whether PEM text parses is the agent's check only
- `connection.schema.json`'s generated Go `Connection` and `ConnectionUpdate`
  hold the credentials as strings, so `httpapi` reads those bodies token by
  token into `secrets.Secret` and never uses the two structs
  (`httpapi/source_test.go`); `internal/connections` gets only the schema
  copy, no structs
- `source.schema.json` (#87) copies two rules: `$defs/sourcePath` is
  `pipeline.schema.json`'s `customCodeReference.path` (type, length,
  pattern) and `$defs/sourceRootReason` is `pipelines.schema.json`'s
  `pipelineRootReason`; generation fails when either differs. The pattern lets
  `src/../../x` and `src/.env` through, so the segment rules (no empty, `.`,
  `..` or dot-led segment, no trailing `/`) are the agent's
  (`catalog/source.go`). Its pairings (a write has exactly one of
  `expectedSha256` and `expectedAbsent`; an error has `reason` exactly when
  `rootUnavailable` and `sha256` only when `changed`) are stated in words and
  held by `source-fixtures.test.ts` and `httpapi/sources_fixtures_test.go`,
  with `pairingViolations` cases that pass the schema and break one
- `parser.schema.json` (#37) `$defs/parserStageType` copies the step type
  discriminators of `pipeline.schema.json` (every definition whose required
  `type` is pinned to one value: `kafkaSource`, `filter`, `transform`,
  `validate`, `customCode`, `kafkaDestination`); generation fails when the
  two sets differ, so a new block type needs its stage type to. The
  opaque `unsupportedCodeBlock` (#42) is pinned the same way but left out of
  that check (`generate-schema.mjs`, `parser-fixtures.test.ts`): it is what the
  mapping makes of a region no parser recognized, never a stage a parser
  reports
- `pipeline.schema.json` also holds `$defs/mappedPipeline` (#42): a parse
  mapped onto graph blocks, with `graphBlock` (the six blocks and the opaque
  `unsupportedCodeBlock`), `mappedBlock` (a block and its `blockRange`) and
  `mappedWarning`. `Pipeline` does not refer to them, so the pipeline row sets
  `unreachableDefinitions`, which also makes `json-schema-to-typescript` emit
  structural duplicates such as `KafkaSourceBlock1`. A Pipeline never accepts
  an opaque step (`pipelines.json` `opaque-block-as-a-step`). Its shared
  fixtures are `fixtures/mapped-pipelines.json`, held by
  `mapped-fixtures.test.ts` and `mapping/fixtures_test.go`; the rules it
  states in words (unique ids, source order, opaque text equal to its range)
  are `agent/internal/mapping`'s
- A parser range counts integer byte offsets into the exact bytes the parser
  was given (UTF-8, as `catalog.ReadSource` answers them), `start` inclusive
  and `end` exclusive, never characters or UTF-16 units. In the source
  `x="é"`, é is the two bytes `0xC3 0xA9` at offsets 3 and 4, so its range is
  `{"start": 3, "end": 5}`, and the closing `"` is at 5, not 4 as a
  JavaScript string index would say. The rules a schema cannot state (inside
  the source, on a character boundary, no overlaps, an `unparseable` result's
  stages and warnings, no duplicate key, nothing after the document) are the
  harness's, in
  `agent/internal/parser/validate.go`, and not checked on the TypeScript side
- `workcopy.schema.json` (#43) copies `source.schema.json`'s `sourcePath` as
  `workcopyPath` and `sourceRootReason` as `workcopyRootReason`; generation
  fails when either differs. Its pairings (a review has `revision` exactly
  when it has files, texts only for a `ready` file, `baseText` unless added,
  `stagedText` unless deleted; a report is `complete` exactly when nothing
  failed or was not written, an outcome has `kind` exactly when failed; an
  error has `reason` exactly when `rootUnavailable` and `drift` exactly when
  `drift`, never `ready`; a summary has `reason` exactly when unavailable)
  are held by `workcopy-fixtures.test.ts` and
  `httpapi/workcopies_fixtures_test.go` with `pairingViolations`
- The channel envelope is its own schema because it carries a pipeline id and
  is not a pipeline, and `internal/channel` may not import `internal/pipeline`
  (`agent/CLAUDE.md`)
- `httpapi` may not import `embed`, so its schema copies are read by its tests
  only
