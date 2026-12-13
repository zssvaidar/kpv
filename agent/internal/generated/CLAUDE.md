# internal/generated

The preview/resolve service over `internal/codegen` for the files a
regeneration will not overwrite (#70, slice 2). What it may import is in
`agent/CLAUDE.md` (`source_test.go`): `internal/catalog`,
`internal/codegen`, `internal/pipeline` and `internal/projectfs`, and
nothing else in the agent, nor `os` or `path/filepath`; no lower package
imports it. `internal/httpapi` holds a `*Store` in `Options.Generated` and
imports only this package of the three — never `internal/codegen` or
`internal/pipeline`, and never the parsed model.

How a call runs

- `Preview(ctx, location)` and `Resolve(ctx, location, pipelineSHA256,
choices)` both open the pipeline fresh through `catalog.Open` (model,
  directory and the SHA-256 of its `pipeline.yaml`), resolve the
  directory through the guard again (`guard.Resolve(doc.Dir)`), and select
  the generators for the pipeline: the runtime generator wired for
  `doc.Pipeline.Language`, then the always-on generators the factory
  (`GeneratorFactory`, supplied by `cmd/agent`) builds for
  `doc.Location`. A language with no wired runtime pair is `unavailable`
  before the factory is called or anything is examined, shown or written,
  however many always-on generators exist. `cmd/agent` wires three pairs
  today, `{LanguagePython, python.New()}`,
  `{LanguageTypescript, typescript.New()}` and
  `{LanguageGo, golang.New()}` (#17, #18, #19), and a factory returning
  `compose.NewFor(loc.Root, loc.Directory)` (#21) and `image.New()` (#20).
  Selection
  evolvability is the point of the explicit pairing plus the factory: a
  language-agnostic generator joining later changes selection here, not in
  callers, and this package imports no generator package. A factory
  answering a nil generator is `generator` before anything runs; a nil
  factory is refused at `New`, with the pairs
- `Resolve` compares the fresh document's hash with `pipelineSHA256`
  after selection and before `codegen.Resolve`: a mismatch is `changed`
  and nothing is written — the model changed since the preview the user
  decided on, slice 1's stale-choice principle extended to its input
- catalog failures keep their kinds (`invalid`, `notAuthorized`,
  `rootUnavailable` with its reason, `notFound`, `unreadable`, else `io`);
  a guard refusal resolving the opened directory is `notAuthorized` when
  forbidden, else `io`

What answers where

- `Preview` returns codegen's conflicts with the disk hash and texts
  computed in its locked examination (see `codegen/CLAUDE.md`); this
  package only turns them into plain values. Its failures are pre-write
  ones: a generator failure or refused output is `generator`, a manifest
  or `generated/` problem is `unreadable`, anything else `io`
- `Resolve` answers the report whenever the resolve ran — conflicts, an
  invalid choice set, a write that failed part-way included, statuses,
  reasons and problem kinds verbatim from slice 1 — and errors only for a
  request that never ran (the location/language/hash failures above, and
  the same pre-write generator/manifest problems, which stop the resolve
  before it examines anything). An interrupted or guard failure with
  files already reported is a partial run's report; with none, it never
  ran and is `io`
- offered choices are the preview's to state, not this package's to
  invent: discard only for a modified/unowned file with its hash and
  both texts, delete only for an orphaned-regular file with its hash,
  keep by omission or explicitly, and nothing explicit for a
  not-regular, blocked or failed file — httpapi's schema descriptions say
  the same, and slice 3 renders from them

Writes

- none of this package's own: every write and delete is `codegen.Resolve`'s,
  through its pinned tree and the guard, under its per-directory lock.
  This package opens no file and creates no directory

Tests

- `generated_test.go`: `New` refuses a nil catalog/guard, no pairs, a nil
  generator, an empty language, a duplicate language and a nil always-on
  factory (the wiring cmd/agent passes is checked at startup, not
  discovered per request), and with the real generators wired in their
  stores a TypeScript pipeline previews against the real TypeScript
  output (#18) while a Go (and Python) pipeline previews and resolves, a
  language with no pair wired in its store answering unavailable (#19);
  `TestComposeJoinsTheSelection` runs the real Python, compose and image
  generators through the selection — no false orphan/unowned for
  `compose.yaml` or the image files after a run, Resolve regenerating
  `compose.yaml` when the ID changes, a root-is-itself-the-pipeline location
  selecting compose for `""`, and a nil always-on generator refused as
  `generator` with nothing written; `TestImageJoinsTheSelection` runs all
  three languages through the same factory `cmd/agent` wires and holds the
  image files owned with the real generator's bytes (#20)
- the routes end to end — preview hashes and texts against fixture
  bytes and `python.New()` computed in-test, stale and wrong-verb
  choices, a changed `pipelineSha256`, language gating, the rejection
  matrix — are `internal/httpapi/generated_test.go`'s
