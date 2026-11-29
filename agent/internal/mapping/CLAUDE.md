# internal/mapping

Turns a parser's validated answer about one source file (#37,
`parser.Result`) into a mapped pipeline the graph draws (#42):
`Map(result, source, language)` answers the generated
`pipeline.MappedPipeline` (`schema/pipeline.schema.json`
`$defs/mappedPipeline`). `Pipeline` is unchanged: a mapped pipeline may lack a
source or a destination and may hold opaque blocks, so it is never a
`pipeline.yaml`, and `processingStep` does not accept an opaque block.

- a pure transform: it reads no file and starts no process. From the agent it
  imports only `internal/parser` and `internal/pipeline`, and no `os`, `io/fs`,
  `path/filepath`, `embed`, `os/exec`, `syscall` or `net` package
  (`source_test.go`)
- the stage configuration a parser emits (#38, #39, #40 write to this): a
  stage's `configuration` holds the block's own properties from
  `pipeline.schema.json`, all but `type` and `id`, which the mapping adds. For
  `kafkaSource` and `kafkaDestination` that is `topic`, `connection` and the
  rest (`{"topic": "orders", "autoOffsetReset": "earliest"}`); for a step it is
  `configuration` and `customCode`
  (`{"configuration": {"expression": "paid"}, "customCode": {"path": "src/f.py"}}`).
  Numbers are kept as the parser's `json.Number`
- a stage whose configuration, with `type` and an id added, fails its block's
  definition (or itself holds `type` or `id`) becomes an opaque block of its
  range, plus a warning naming that block (`blockId`) and the schema problems,
  sorted. A bad parser answer never fails the mapping
- every unrecognized region becomes an opaque `unsupportedCode` block whose
  `sourceText` is exactly the source bytes of its range, and whose `reason` is
  the parser's, when it gave one. Bytes between ranges belong to no block
- blocks are in source order, each with its byte `range` (#97 rewrites only
  that range; #44 compares stage by stage). Ids are `<type>-<n>`, the n-th
  block of that type in source order (`kafkaSource-1`, `unsupportedCode-2`),
  so the same input always maps to the same ids and ranges
- warnings: the parser's first, unchanged and in order with their ranges, then
  the mapping's own. An `unparseable` result maps to no blocks and its
  warnings
- `Map` errors only on what no block could keep: a nil result, an unknown
  language, or a range outside the source, splitting a character or
  overlapping another. A result from `parser.Parse` for the same bytes has
  none of those
- the tests feed `parser.InProcess` fixed results (`mapping_test.go`) and
  check every answer against `$defs/mappedPipeline`, and that the ranges
  joined with the bytes between them give back the source.
  `fixtures_test.go` is the Go half of `schema/fixtures/mapped-pipelines.json`
