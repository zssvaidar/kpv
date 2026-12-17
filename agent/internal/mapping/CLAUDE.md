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
  the parser's, when it gave one
- no code is left out between the ranges (#96, decision (a), settled
  2026-12-13): each maximal gap between the ordered regions — before the
  first, between two successive ones, after the last — that holds a rune
  `unicode.IsSpace` does not call whitespace becomes an opaque
  `unsupportedCode` block too, holding the gap whole and byte for byte,
  surrounding whitespace included, with its range and no `reason`, in source
  order among the other blocks and numbered in the same `<type>-<n>` series.
  A gap of whitespace alone becomes no block, so the newlines between stages
  add nothing, and an `unparseable` result still maps to no blocks. The
  parser contract is unchanged: this is the safety net that keeps a function
  a parser skipped from vanishing from the graph, not something #38-#40 owe.
  Bytes that are not valid UTF-8 decode to U+FFFD, which is not whitespace,
  so such a gap is kept in a block; what its `sourceText` then says is
  #114's rule, not this one's
- the trim-set invariant behind that rule: every parser's region trim set must
  be a subset of the runes `unicode.IsSpace` calls whitespace, the same
  predicate `holdsCode` scans gaps with. Widening any sidecar's trim set past
  that subset breaks the guarantee that real parsers never produce gap blocks:
  a real parser would trim away a byte the mapping then mints a spurious
  `unsupportedCode` block for. The three trim sets today hold it — pythonparser
  trims `b" \t\r\n\f"`, tsparser trims `0x20, 0x09, 0x0d, 0x0a, 0x0c`, and
  goparser trims ASCII space, tab, CR, LF and form feed. The demonstrated
  regression is Python's bare `str.strip()`, which strips `\x1c`–`\x1f` that
  `unicode.IsSpace` rejects. `trim_set_test.go` reads each sidecar's own trim
  definition and fails if any trim rune is outside `unicode.IsSpace`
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
