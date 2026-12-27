# internal/writeback

Writes one graph edit back into the source text an imported pipeline was read
from (#97). `Apply(ctx, parser, language, source, Edit)` answers the new text
and that text mapped (`Result`), or a `*Refusal` with a reason word, one
sentence and, when the new text parsed but did not read back, its mapping. The
package comment in `writeback.go` has the model.

It is a pure transform over bytes: it reads no file, stages nothing and never
runs the user's code. The only program that runs is the parser the caller
hands it. From the agent it imports only `internal/mapping`, `internal/parser`
and `internal/pipeline`, and no file, process, network or build package
(`source_test.go`). `internal/importedit` is its caller; it stages what comes
back.

What is written back

- an edit changes the topic of one typed Kafka stage. The edit carries all
  the block's settings; any other setting that differs, is added or is left
  out is `setting`. A topic must keep `schema/pipeline.schema.json`'s
  `kafkaTopic` rule, else `topic`. Only the topic is written because it is the
  one setting every parser reads as a plain literal
- an insert adds a Kafka destination right after the last one in the file,
  as a copy of that statement with the new topic, on its own line with the
  same indent. So it keeps that destination's key, value and options. It
  takes the topic alone (`setting` otherwise), only the `kafkaDestination`
  type (`stepType`), and a file with no destination is `nothingToCopy`
- a delete removes exactly the stage's bytes and keeps the whitespace around
  it, so a Go or Python line keeps its indent. A Go Kafka source is
  `goSource` and never deleted: its statement also creates the client

How it is checked

- the parsers do not say where a topic's literal is, so every
  quote + topic + quote in the stage's bytes is tried in turn, at most 16,
  with the language's quotes (Go also takes a backquote). One that is not
  found, or none that reads back, is `literal`: an escaped or computed topic
  is never rewritten
- every new text is parsed and mapped again and must read back as exactly the
  wanted change: the same blocks with the same settings, the one change, and
  every byte outside it as it was. A text that parses and does not read back
  is `mapsBack` and carries its mapping; a delete that leaves an empty body
  is the usual case
- what a reparse cannot see is refused before it, as `placement`: a statement
  that is not alone on its lines, a TypeScript statement that is the body of
  an if, a loop or a label without braces (found by putting a declaration at
  its start, which then does not parse), and a TypeScript delete that would
  join the lines around it once its semicolon is gone
- a Go delete that would leave a variable or an import unused is `unused`:
  the file would no longer compile. Both texts are type-checked in this
  process with every import an empty package, so nothing is built,
  downloaded or read, and only the new soft errors are compared. The check
  is best-effort and not a promise that the file compiles: with every import
  an empty package, an error that needs an import's types (an undefined name
  in an import, a wrong argument type) is hard and is not compared, and a
  text `go/parser` cannot read is left to the reparse
- an opaque block (`opaqueBlock`), a block id the mapping does not hold
  (`unknownBlock`) and a file that does not parse now (`unparseable`) are
  refused before anything is tried. An opaque block's text is never changed
- a new text over 1 MiB is `mapsBack`: no source file may be larger

A refusal's message names at most a setting, a step type or a block id, never
a line of the file (`refusals_test.go`). A parser that could not run is not a
refusal: its error is answered as it came.

Tests: `bytes_test.go` holds each written-back text byte for byte in every
language, `refusals_test.go` every reason at least once, the topic rule
against the schema's and a parser that cannot run, and `texts_test.go` holds
the source texts, those named after a parser fixture copied from it unchanged.
Python and TypeScript cases skip without python3 or node, as the parser
packages' own tests do.
