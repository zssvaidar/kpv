# internal/goparser

The Go parser (#40). `New(parser.Options) *parser.Parser`, the package's one
exported name, reads one Go file's bytes **in this process** and answers
#37's parser contract (`internal/parser/CLAUDE.md`): a `kafkaSource` stage
for each franz-go consumer the file subscribes to a topic, a
`kafkaDestination` stage for each produce call, and everything else as
unrecognized regions. The stages map through #42's configuration
(`internal/mapping/CLAUDE.md`). #96's import service serves it, and #41 chooses
the file. What every language parser shares (the one export, the import rule,
the regions, the no-stage and `unparseable` shapes, ASCII topics, the fixture
tests) is under "Writing a language parser" in `internal/parser/CLAUDE.md`;
this page holds only what is Go's.

## How it runs

- in process, through `parser.InProcess`: no sidecar, no `programs.go` entry,
  no `processImporters` row, and so never `unavailable`. It imports
  `internal/parser` and nothing else in the agent, and neither `os`,
  `path/filepath`, `embed`, `os/exec`, `syscall`, `internal/process`,
  `go/build`, `go/importer` nor `go/types` (`source_test.go`)
- the whole recognizer is `go/parser` and `go/ast` over the bytes it was
  given, plus `go/build/constraint` for the lines above the package clause. It
  never type checks, never runs `go build`, never downloads a module and needs
  no Go toolchain on the machine, so the Go version it runs under decides
  nothing but which syntax errors Go's own message names
- one file's bytes at a time, at most `parser.MaxSource` (1 MiB) of them, and
  never a path or a directory: whatever the project's size, nothing holds more
  than the file being read. Which files to offer is #41's and #96's;
  `internal/detect` excludes Go files Go's build rules exclude by name before
  any candidate reaches here (see below)
- the walk looks at the context every 512 nodes, so the harness's timeout (or
  a cancellation) stops the recognizer rather than being waited out. The
  harness answers `timedOut` at the deadline whatever the parser does, so the
  answer is the same either way; what this buys is that the goroutine the
  harness can no longer kill stops working
- a panic anywhere in the recognizer is recovered at this package's boundary
  (`boundary` in `parse.go`), and answered as an `unparseable` file whose
  warning names the panic's value, exactly as any other failure to read the
  file is. The harness's own `panicked` kind is never reached from here. The
  recognizer is held in the `inspect` variable only so one test can replace it
  with a function that panics; no non-test file assigns it
  (`TestOnlyTheBoundaryTestReplacesTheRecognizer`)

## What it recognizes

The client is **franz-go** (`github.com/twmb/franz-go`, read through its
`pkg/kgo` package), the `go.mod` row of `internal/manifests`' client table
(#22, a test checks the row) and the client the #19 runtime generates against.
It is the only covered client; widening the set is #22's and #19's to settle,
not this parser's. Fixtures are in `testdata/fixtures.json`, named below.

- **the import**: the file imports `github.com/twmb/franz-go/pkg/kgo` exactly
  once, under its own name or an alias. A blank (`_`) or dot (`.`) import, two
  imports of it, or a file that binds the package's local name to something
  else of its own recognizes nothing. The module's other packages
  (`pkg/kadm`, `pkg/sasl/...`) are read past. Fixtures: "the client package
  under an alias", "the client among other imports"
- **the consumer loop**: a client is `<name>`, bound by
  `<name>, err := kgo.NewClient(...)` (`:=` or `=`, one or two names on the
  left, `_` allowed) or by a `var <name>, err = kgo.NewClient(...)`
  declaration of its own. The statement is a `kafkaSource` stage when the
  options hold exactly one `kgo.ConsumeTopics(<literal>)` with one topic, no
  `kgo.ConsumeRegex` and no spread (`options...`); its range is the whole
  statement or declaration, its configuration `{"topic": <literal>}`. The
  poll loop itself (`client.PollFetches(ctx)`, `fetches.EachRecord(...)`) is
  not a stage and stays in a region: the topic the loop reads is the one the
  client was built with, and nothing else of the loop is a step yet.
  Fixtures: "a consumer loop and a produce in its callback", "a package-level
  client used in a function", "a raw string topic"
- **Kafka destination**: an expression statement
  `<client>.Produce(ctx, &kgo.Record{Topic: <literal>, ...}, callback)` or
  `<client>.ProduceSync(ctx, &kgo.Record{Topic: <literal>, ...})`, with
  exactly one record literal among the arguments, every field of it keyed by
  a name, exactly one `Topic` field, and `<client>` a plain name that is a
  franz-go client where it is used. The stage is `kafkaDestination`, its range
  the statement, its configuration `{"topic": <literal>}`. Fixtures:
  "ProduceSync as its own statement", "a produce over several lines"
- **scope**: a name is the client it is bound to in the function the use is
  in (a block of it included), or, when that function binds it nowhere, in
  the nearest enclosing function that does, or at file level — so the produce
  in a `fetches.EachRecord(func(...) {...})` callback finds the client the
  loop's function built. The innermost function that binds the name at all
  answers, so a client shadowed by a parameter is not the outer one. A name
  bound twice in that scope is no client, whichever binding came first. Blocks
  are not scopes of their own here: two siblings in one function are read as
  one scope, which is wider than Go's own rule and is why a name bound twice
  recognizes nothing. Fixtures: "a produce in a block of the same function",
  "a method's client", "a consumer and a producer client"
- `<literal>` is one plain string literal, interpreted, a raw (backquoted)
  one included, and never empty: not a concatenation, a constant, a name, a
  conversion or a `fmt.Sprintf`
- two stages can never overlap, as the contract requires: a produce statement
  inside a client's own construction (a callback in its options) is dropped
  and stays in the construction's stage. Fixture: "a produce inside the
  client's own construction"
- near misses, each a fixture with no stage: "a blank import of the client",
  "a dot import of the client", "the client imported twice", "a topic held in
  a variable", "a concatenated topic", "two topics in one ConsumeTopics",
  "two ConsumeTopics options", "a topic pattern" (`kgo.ConsumeRegex`),
  "options in a slice", "an empty topic", "a client reassigned", "a client
  declared in a var group", "a produce on a client from another function", "a
  produce on a field" (`p.client.Produce`), "a record held in a variable", "a
  positional record literal", "two records in one produce", "a produce that is
  not its own statement" (`if err := c.ProduceSync(...).FirstErr(); ...`), "a
  topic held in a record field variable", "the package name shadowed", "a
  client shadowed where it is used", "a produce on something that is not a
  client" and "a client from a call that is not NewClient"

Topics from constants, a client reached through a struct field or a function
argument, block scopes read as Go reads them, the settings beside the topic
(`kgo.ConsumerGroup`, `kgo.SeedBrokers`), `ProduceSync` inside an `if`, the
other step types and splitting regions at statements are not covered. The #19
runtime's own adapter is not recognized either, and cannot be: it reads every
topic from a `KPV_` environment variable, so there is no literal in it to
read. This parser is for hand-written pipelines.

## The Kafka clients it covers

- **covered**: `github.com/twmb/franz-go`, through `pkg/kgo` (`clients.go`,
  `coveredPackage`)
- **named unsupported** (`unsupportedClients` in `clients.go`): a file that
  imports one of these, or a package inside it, is answered with no stage, the
  file as one region, and a warning naming the client and the import path,
  with the import's own range. The point is that a person is told why nothing
  was recognized instead of guessing:
  - `confluent-kafka-go` - `github.com/confluentinc/confluent-kafka-go` (`/v2`
    and later included)
  - `sarama` - `github.com/IBM/sarama`, `github.com/Shopify/sarama`
  - `kafka-go` - `github.com/segmentio/kafka-go`
  - `goka` - `github.com/lovoo/goka`
  - `sangrenel` - `github.com/jamiealquiza/sangrenel`
- a client in neither list is simply not recognized, with the shared no-stage
  sentence. The warning is emitted whenever such an import is there, so a file
  that uses franz-go **and** an unsupported client keeps its stages and gains
  the warning (fixture "an unsupported client beside franz-go")

## What it answers

Every warning it writes is one of these sentences (`document.go`):

- no stage recognized: "No franz-go consumer or producer was recognized."
- a client outside the covered set: "This file uses <client>
  (<import path>), which the Go parser does not recognize. It recognizes
  franz-go (github.com/twmb/franz-go/pkg/kgo)."
- a build-constrained file: "A build constraint (<the line>) may exclude
  this file, so it was not read as active code."
- a syntax error: Go's own first message with its line, "<message>
  (line <n>)", without the text Go copied from the file into it
  (`withoutSource`): an identifier or literal after "found", and the rest of
  an invalid `//line` directive. A scanner error can still name the one
  character it stopped at ("illegal character U+000C"). The status is
  `unparseable`. The partial tree `go/parser` returns is never read: a stage
  recognized in half a file would be a stage the deployed program does not
  hold. An empty or whitespace-only file is `unparseable` too, because Go
  needs a package clause ("expected 'package', found 'EOF'"), and has no
  region
- anything else that goes wrong, a recovered panic included: "Go could not
  parse this file (<value>)."

Build constraints, since the parser cannot know the deploy target's: a
`//go:build` or `// +build` line **above the package clause** means the file
is never read as active code. It is `parsed` with no stage, the whole file as
one region and that one warning, whatever is in it — a file excluded on the
target would otherwise contribute stages the deployed program does not run.
A `//go:build` line below the package clause is not a constraint and changes
nothing (fixtures "a build-tag-excluded file", "an old-style build tag", "a
build constraint after a doc comment", "a go:build line below the package
clause").

Name-based constraints (`_test`, `_GOOS` and `_GOARCH` suffixes, such as
`foo_test.go`, `foo_windows.go`, `foo_amd64.go` or `foo_linux_arm64.go`) are
invisible to goparser by design: it is handed bytes, never a path. Excluding
such files is the caller's obligation; `internal/detect` is the caller that
does it, removing every Go file Go's build rules exclude by name on this host
from its candidates before any file is offered here.

Byte ranges count bytes of the source as given: `go/token` positions are byte
offsets, so a non-ASCII character before, on or inside a stage moves the
ranges exactly as its bytes do, and region trimming takes ASCII whitespace
only, so no range ends inside a character. Fixtures: "non-ASCII before a
stage", "non-ASCII on the stage's line", "non-ASCII inside a stage", "an emoji
before and inside a stage", "CRLF line endings", "tabs and blank lines". A
form feed outside a comment or string is an illegal character to Go, so that
file is `unparseable` (fixture "a form feed outside a comment").

## Tests

As in `internal/parser/CLAUDE.md`, with no program to skip for: the fixtures
run the real parser through `parser.InProcess` and need nothing installed.
`behaviour_test.go` holds what a fixture cannot reach: the recovered panic,
the canceled walk, the harness timeout ending a parse of a 900 KiB file, the
same bytes always answering the same bytes (the stages are collected from a
map and sorted), and the `internal/manifests` row.
