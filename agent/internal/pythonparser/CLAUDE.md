# internal/pythonparser

The Python parser (#38). `New(parser.Options) *parser.Parser`, the package's
one exported name, hands one Python file's bytes to a `python3` sidecar and
answers #37's parser contract (`internal/parser/CLAUDE.md`): a `kafkaSource`
stage for each `confluent-kafka` consumer subscription, a `kafkaDestination`
stage for each `confluent-kafka` produce call, and everything else as
unrecognized regions. The stages map through #42's configuration
(`internal/mapping/CLAUDE.md`). No route serves it: #96 does, and #41 chooses
the file.

## How it runs

- `sidecar.py` is the whole sidecar, embedded with `embed`. `New` takes
  `process.PythonParser` from the table (`python3 -I -`: isolated mode, the
  program read from stdin, nothing but `PATH` passed through, 10 s, 8 MiB of
  stdout) and gives it to `parser.SidecarScript`, which writes the script and
  then `kpv_parse("<source in base64>")` to stdin. The table cannot carry a
  script path and `-c` is banned, so the script is never written to disk
- the script defines functions and runs nothing until that call. It parses
  with the standard library's `ast` and never executes the source: a source
  that would print a canary and create files, one holding `")`, a newline and
  `import os`, and one holding `"""` all give a valid result with no canary
  and no file (`safety_test.go`). It imports only `ast`, `base64`, `io`,
  `json`, `re`, `sys` and `tokenize`, reads no file, and names no `open`,
  `exec`, `eval`, `compile(`, `os`, `subprocess` or `sys.stdin`
  (`source_test.go`). Stdout carries only the contract document; it exits 0
  whatever the source
- the package imports `internal/parser` and `internal/process` and nothing
  else in the agent, nor `os` or `path/filepath`, and `internal/httpapi`
  neither imports it nor embeds anything (`source_test.go`)
- with no `python3` on `PATH`, `Parse` answers a `*parser.Error` of kind
  `unavailable` and starts nothing. #96 shows it with #51's `python3`
  `notInstalled` sentence, "python3 is not installed." (`internal/prereq`)
- the script is written for Python 3.10 (`runtimecontract.LowestPython`) and
  the fixtures' Python messages are 3.10's. A stated answer on an older
  `python3` is #121

## What it recognizes

The client is `confluent-kafka`, the Python row of `internal/manifests`'
client table (a test checks the row). Fixtures are in
`testdata/fixtures.json`, named below.

- **the import**: only a module-level (a direct child of the module, not
  inside a function, `if` or `try`) `from confluent_kafka import Consumer,
Producer`, each name optionally `as` an alias, or `import confluent_kafka`,
  optionally `as` an alias (then `<alias>.Consumer(...)`). The imported name
  must be bound exactly once in the module: a second import, an assignment or
  a star import in the module makes it unrecognized. Fixtures: "from import
  with aliases", "import confluent_kafka", "import confluent_kafka as an
  alias"
- **the client**: `<name>` is a plain name, bound exactly once, by
  `<name> = Consumer(...)` (or `<name>: T = Consumer(...)`), in the function
  body (or class body) the statement is in, or, when that body never binds
  it, at module level with no function declaring it `global` and no enclosing
  function binding it. A parameter, a loop variable, a chained assignment, an
  augmented assignment or a second assignment is another binding. Fixtures:
  "nested in a function and a loop", "a module-level client used in a
  function", "an annotated assignment"
- **Kafka source**: an expression statement `<name>.subscribe([<literal>])`
  or `<name>.subscribe((<literal>,))`, nothing else in the call, with `<name>`
  bound to the imported `Consumer`. The stage is `kafkaSource`, its range the
  statement, its configuration `{"topic": <literal>}`. Fixtures: "module level
  source and destination", "a one-element tuple"
- **Kafka destination**: an expression statement
  `<name>.produce(<literal>, ...)` or `<name>.produce(topic=<literal>, ...)`
  (no positional argument then), with `<name>` bound to the imported
  `Producer`, no `**` and not both forms. The stage is `kafkaDestination`, its
  range the statement, its configuration `{"topic": <literal>}`. Fixtures:
  "import confluent_kafka as an alias", "a statement over several lines"
- `<literal>` is one plain string literal (any quotes or `r`/`u` prefix): not
  an f-string, a `+` or implicit concatenation, bytes, or a name. A stage
  nested in a function, loop, `if` or `with` is still recognized
- near misses, each a fixture with no stage: "kafka-python's KafkaConsumer",
  "kafka.KafkaConsumer", "a Consumer from another module", "a relative import
  of confluent_kafka", "Consumer rebound after the import", "a star import",
  "a topic held in a variable", "a topic built by an f-string", "a
  concatenated topic", "a bytes topic", "two topics in one subscribe",
  "subscribe with more arguments", "produce with an ambiguous topic", "a
  client assigned twice", "a client bound in another function", "a module
  client rebound by a global", "a client shadowed in the function", "a client
  from a chained assignment", "a client bound by a for loop", "a consumer that
  produces", "a client on an attribute" (`self.consumer`), "an import inside a
  function", "an import inside a try", "an import inside a try with no
  rebinding" and "a call that is not its own statement"
  (`x = c.subscribe([...])`)

Topics from module constants, settings such as `group.id`, clients on
attributes or passed between functions, imports in functions or `try`, the
other step types and splitting regions at statements are #121.

## What it answers

- `parsed`: the stages, and as unrecognized regions the gaps between them
  (from the file's start to the first, between each two, after the last) with
  their leading and trailing ASCII whitespace (space, tab, CR, LF, form feed)
  trimmed, so every other byte, comments and the text between statements
  included, lies in exactly one stage or region. `TestEveryFixture` checks
  this over every fixture
- no stage recognized: `parsed`, the trimmed text as one region and the
  warning "No confluent-kafka consumer or producer was recognized." An empty
  or whitespace-only file has no stages, no regions and that warning
- `unparseable`: Python's `SyntaxError` (with `IndentationError`) as one
  warning, `<message> (line <n>)`, the trimmed text as one region, no
  stages. Any other exception while parsing or walking the tree is
  `Python could not parse this file (<exception>).` the same way; fixture
  "nesting deep enough to exhaust the parser" (100000 `-` operators, a
  `MemoryError` on 3.10; its warning is compared as a prefix)
- byte ranges count bytes of the source as given. The script decodes it as
  UTF-8 and parses the `str`, so a coding line (`# -*- coding: latin-1 -*-`)
  changes nothing; a byte-order mark is dropped before parsing and line 1's
  columns are moved past its 3 bytes, which stay in a region; lines end at
  CRLF, CR or LF, as Python's tokenizer splits them, and `ast`'s columns are
  UTF-8 byte offsets. Fixtures: "non-ASCII before a stage", "non-ASCII on the
  stage's line", "non-ASCII inside a stage", "CRLF line endings", "a UTF-8
  byte-order mark", "a byte-order mark with a stage on line 1", "tabs", "a
  coding line", "a form feed and a vertical tab"

## Tests

Every fixture states its status, stages (type, topic and the exact text the
range reads back), regions (the exact text each reads back) and warnings,
and `TestEveryFixture` asserts all of them, the coverage rule, and that
`mapping.Map` adds no warning. The tests run the real `python3` through the
real `PythonParser` entry, so its environment holds only `PATH`; like the git
tests they skip with a message when `python3` is not on `PATH`, and they log
the version when it is not 3.10. `TestNoPython3IsUnavailable` sets `PATH` to
an empty directory.
