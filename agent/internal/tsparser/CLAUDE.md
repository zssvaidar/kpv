# internal/tsparser

The TypeScript and JavaScript parser (#39). `New(parser.Options)
*parser.Parser`, the package's one exported name, hands one `.ts` or `.js`
file's bytes to a `node` sidecar and answers #37's parser contract
(`internal/parser/CLAUDE.md`): a `kafkaSource` stage for each
`@confluentinc/kafka-javascript` consumer subscription, a `kafkaDestination`
stage for each producer send, and everything else as unrecognized regions.
The stages map through #42's configuration (`internal/mapping/CLAUDE.md`). No
route serves it: #96 does, and #41 chooses the file.

## How it runs

- `sidecar.mjs` is the sidecar and `acorn.mjs` is acorn's `dist/acorn.mjs`,
  both embedded with `embed`. `acorn.mjs` is generated: `pnpm generate`
  (`scripts/generate-schema.mjs`) copies it from the installed package after
  checking it is the exact version the root `package.json` pins (8.19.0), it
  is in `generatedPaths` (`scripts/check-generated.mjs`), so `pnpm
generate:check` catches a hand edit or a stale copy, and `.prettierignore`
  and the ESLint ignores skip it. Never edit it; change the pin and run
  `pnpm install` and `pnpm generate`
- `New` takes `process.NodeParser` from the table (`node --input-type=module
-`: an ES module read from stdin, nothing but `PATH` passed through, 10 s,
  8 MiB of stdout, no flag that evaluates a string or loads a file) and gives
  `parser.SidecarScript` acorn, a newline and the sidecar as one module, which
  writes it and then `kpv_parse("<source in base64>")` to stdin. The table
  cannot carry a script path and `--eval` is banned, so the script is never
  written to disk. In that one module `parse` is acorn's, so every name of the
  sidecar's own starts with `kpv`
- the module defines functions and runs nothing until that call. It reduces
  TypeScript to JavaScript with Node's own `module.stripTypeScriptTypes` in
  strip mode, which replaces each type with whitespace of the same UTF-16
  length (checked: a length change is `unparseable`), so every offset is kept
  and plain JavaScript passes through unchanged; it then parses with acorn
  (`ecmaVersion: "latest"`, `sourceType: "module"`, a hashbang allowed) and
  never executes the source: a valid module that would print a canary, write a
  file and start `touch`, TypeScript, and one holding `")`, a newline and a
  backtick all give a valid result with no canary and no file
  (`safety_test.go`). The sidecar imports only `node:buffer`, `node:module`,
  `node:process` and `node:util`, and names no `require`, `import(`, `eval`,
  `Function(`, `fetch`, `node:fs`, `child_process`, `node_modules`,
  `process.env` or `process.stdin`; acorn has no import, `require`, `eval` or
  `new Function` (`source_test.go`). Stdout carries only the contract document;
  `stripTypeScriptTypes`' experimental warning goes to stderr, which the
  harness drops on exit 0, and it exits 0 whatever the source
- the package imports `internal/parser` and `internal/process` and nothing
  else in the agent, nor `os` or `path/filepath`, and `internal/httpapi`
  neither imports it nor embeds anything (`source_test.go`)
- with no `node` on `PATH`, `Parse` answers a `*parser.Error` of kind
  `unavailable` and starts nothing. #96 shows it with #51's `node`
  `notInstalled` sentence, "node is not installed." (`internal/prereq`)
- the script is written for Node 24 (`.nvmrc`), whose `stripTypeScriptTypes`
  and messages the fixtures hold. A stated answer on an older `node` is #122

## What it recognizes

The client is `@confluentinc/kafka-javascript` through its KafkaJS-compatible
API, the `package.json` row of `internal/manifests`' client table (a test
checks the row). Fixtures are in `testdata/fixtures.json`, named below.

- **the import**: only a top-level `import { KafkaJS } from
"@confluentinc/kafka-javascript"`, `KafkaJS` optionally `as` an alias. The
  `Kafka` constructor is then `KafkaJS.Kafka`, or the name a module-level
  `const { Kafka } = KafkaJS` (or `{ Kafka: Other }`) binds. Each name must be
  bound exactly once where it is used and never assigned. Fixtures: "Kafka
  destructured from KafkaJS", "Kafka destructured under another name",
  "KafkaJS imported as an alias", "the client among other imports and
  exports"
- **the clients**: `<k>` is a `const` initialized with `new Kafka(...)`, and
  `<c>` (`<p>`) a `const` initialized with `<k>.consumer(...)`
  (`<k>.producer(...)`). Each is a plain name, bound exactly once, never
  assigned, and declared in the body of the function the use is in (a block
  inside it included) or at module level; a closure over an enclosing
  function's client is not. Fixtures: "nested in a function", "a module-level
  client used in an arrow function", "a client declared in a block of the
  same function", "type annotations on the clients"
- **Kafka source**: an expression statement `[await] <c>.subscribe({ topics:
[<literal>] })` or `[await] <c>.subscribe({ topic: <literal> })`, nothing
  else in the call. The stage is `kafkaSource`, its range the statement (its
  `;` included when it has one), its configuration `{"topic": <literal>}`.
  Fixtures: "module level source and destination", "subscribe with one
  topic", "a statement without await"
- **Kafka destination**: an expression statement `[await] <p>.send({ topic:
<literal>, ... })`: one argument, an object with exactly one `topic`
  property and no spread or computed key. The stage is `kafkaDestination`,
  its range the statement, its configuration `{"topic": <literal>}`.
  Fixtures: "module level source and destination", "a statement over several
  lines"
- `<literal>` is a plain string literal: not a template, a concatenation or a
  name. A stage nested in a function, an `async` function, an arrow function,
  a loop or an `if` is still recognized. Fixture: "nested in an async
  function and a loop"
- a `.ts` and a `.js` file of the same text answer the same, because the
  sidecar is given bytes and never a name, and TypeScript with annotations,
  interfaces, `import type`, `as` and `satisfies` answers what the plain
  JavaScript of its shape does. Fixtures: "plain JavaScript", "TypeScript of
  the same shape", `TestTypeScriptAndJavaScriptAnswerAlike`
- near misses, each a fixture with no stage: "kafkajs's own Kafka", "KafkaJS
  from kafkajs", "a require of the client", "a namespace import of the
  client", "a consumer declared with let", "a consumer declared with var", "a
  Kafka declared with let", "a consumer reassigned", "a producer bound in
  another function", "a producer bound in an enclosing function", "a consumer
  shadowed by a parameter", "KafkaJS shadowed in a function", "Kafka
  destructured inside a function", "a topic held in a variable", "a topic
  built by a template", "a concatenated topic", "two topics in one
  subscribe", "a topic pattern", "subscribe with another option", "subscribe
  on a property" (`this.consumer`), "send on a property", "the
  node-rdkafka-style API" (`KafkaConsumer`, `produce`), "a call that is not
  its own statement" (`const r = await p.send(...)`), "a consumer that
  sends", "a producer that subscribes", "an optional call", "a spread in
  send", "two topics in send", "a computed key in send", "a client from a
  call that is not consumer" and "Kafka called without new"

Other imports and aliases, CommonJS, the node-rdkafka-style API, topics from
constants, client settings, the other step types, JSX and TSX, non-erasable
TypeScript through the full compiler and splitting regions at statements are
#122.

## What it answers

- `parsed`: the stages, and as unrecognized regions the gaps between them
  (from the file's start to the first, between each two, after the last) with
  their leading and trailing ASCII whitespace (space, tab, CR, LF, form feed)
  trimmed, so every other byte, comments and the text between statements
  included, lies in exactly one stage or region. `TestEveryFixture` checks
  this over every fixture
- no stage recognized: `parsed`, the trimmed text as one region and the
  warning "No @confluentinc/kafka-javascript consumer or producer was
  recognized." An empty or whitespace-only file has no stages, no regions and
  that warning
- `unparseable`, with no stages, the trimmed text as one region and one
  warning: what `stripTypeScriptTypes` refuses, a syntax error (JSX among
  them) or TypeScript that is not erasable (`enum`, a `namespace` holding
  values, a parameter property, an angle-bracket assertion: what #89's
  TypeScript runtime cannot run either), as `<Node's message> (line <n>)`; a
  JavaScript error only acorn sees (a redeclaration) as `<acorn's message>
(line <n>)`; and anything else thrown while parsing or walking the tree as
  `Node could not parse this file (<error name>).`, as nesting a few thousand
  deep makes the type stripper's WebAssembly run out of memory (fixture
  "nesting deep enough to exhaust the parser", compared as a prefix).
  Fixtures: "a syntax error", "a redeclaration acorn refuses", "JSX", "an
  enum", "a namespace", "a parameter property", "an angle-bracket type
  assertion"
- byte ranges count bytes of the source as given. The sidecar decodes it as
  UTF-8, keeping a byte-order mark, which it replaces with a space before
  stripping (one UTF-16 unit either way, its 3 bytes left in a region);
  acorn's offsets count UTF-16 units and are converted to UTF-8 byte offsets
  over the decoded text, a character outside the BMP being two units and four
  bytes. Each stage's range read back from the source is its statement's
  text. Fixtures: "non-ASCII in a string before a stage", "non-ASCII in a
  comment before a stage", "non-ASCII in a type annotation before a stage",
  "non-ASCII on the stage's line", "non-ASCII inside a stage", "an emoji
  before, on and inside a stage", "CRLF line endings", "a UTF-8 byte-order
  mark", "a byte-order mark and a stage on line 1", "tabs and a form feed", "a
  hashbang"

## Tests

Every fixture states its status, stages (type, topic and the exact text the
range reads back), regions (the exact text each reads back) and warnings,
and `TestEveryFixture` asserts all of them, the coverage rule, and that
`mapping.Map` adds no warning. The tests run the real `node` through the real
`NodeParser` entry, so its environment holds only `PATH`; like the git tests
they skip with a message when `node` is not on `PATH`, and they log the
version when it is not the major of `.nvmrc`. `TestNoNodeIsUnavailable` sets
`PATH` to an empty directory. `TestTheNodeParserEntryReadsOnlyStdin` reads
the entry's arguments from `programs.go`.
