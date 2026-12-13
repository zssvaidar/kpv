# internal/codegen

Emits the files a pipeline is generated into, and holds the line between them
and the user's code (#16). The package comment in `codegen.go` explains the
model; the running agent reaches `Preview` and `Resolve` only through
`internal/generated` (#70, behind the preview/resolve routes), and `Run`
through `internal/deploy` (#32, its first caller, behind the deploy route).

- a `Generator` is a pure function: `*pipeline.Pipeline` in, `[]File` (paths
  relative to `generated/`, bytes) out. It never touches the filesystem; `Run`
  decides whether each path may be written, so the boundary does not depend on
  a generator behaving. The runtime generators are #17-#19, which follow the runtime
  contract in `internal/runtimecontract/CLAUDE.md` (#89), refusals included;
  `compose/` (#21) and `image/` (#20) emit beside them without following it;
  the tests use a fake single-file one (`fake` in `helpers_test.go`)
- the Python generator is `python/` (#17, `python/CLAUDE.md`), the
  TypeScript generator is `typescript/` (#18, `typescript/CLAUDE.md`) and
  the Go generator is `golang/` (#19, `golang/CLAUDE.md`); the runtime
  tests of all three share `casetest/` (`casetest/CLAUDE.md`), which reads
  #89's and #90's cases and judges what a runtime reports. Beside a runtime,
  every pipeline also gets the language-agnostic ones: `compose/` (#21,
  `compose/CLAUDE.md`) emits `compose.yaml` from a location bound at
  construction (`NewFor`), and `image/` (#20, `image/CLAUDE.md`) emits the
  runtime `Dockerfile` and `Dockerfile.dockerignore` from the language
  alone; `internal/generated` selects runtime-by-language plus the
  always-on factory `cmd/agent` wires for the location
- `Run(ctx, dir, model, generators...)` takes the pipeline directory as a
  `projectfs.Path`; it does not decide where a pipeline lives (#48). Only
  `dir/generated/` is ever created, changed or removed. Every test compares the
  rest of the tree byte for byte (`sourcetest.Snapshot`)
- the order is fixed (doc comment on `Run`): generate and check every path
  (`paths.go`), read `generated/` and the manifest, check every output against
  the disk, and only then write, each file with `Path.WriteAtomically`, the
  manifest last. A run that finds any conflict writes nothing and reports all
  of them
- the report (`report.go`) is per path: `written`, `unchanged`, `regenerated`,
  `modified`, `unowned`, `notRegularFile`, `orphaned`, `discarded` and
  `deleted` (Resolve's two acted-on outcomes), plus `refused`, `blocked`,
  `failed` and `notWritten`. It never holds file contents. A guard refusal is
  carried as its `projectfs` kind, `forbidden` included
- the manifest is `generated/kpv-manifest.json` (`manifest.go` documents the
  format): version 1, entries sorted by path with a SHA-256 over the exact
  bytes, no line-ending or newline normalization, so an `autocrlf` checkout is
  `modified`. An orphan stays listed with `"orphaned": true` and its original
  hash until it is deleted. A manifest that does not read, parse or have
  version 1 stops the run and is not written over
- a file already holding exactly the bytes to be written is `unchanged` and
  recorded, whether or not the manifest lists it; that is what makes a run
  interrupted before its manifest harmless (`interrupt_test.go`)
- a `generated/` that is a link or not a directory, and a link or file where a
  directory under it should be, is refused before anything is written through
  it (`symlink_test.go`). A pipeline directory with a link on its path is the
  guard's `changed`
- the pipeline directory, `generated/` and every directory under it that a run
  uses are pinned (`projectfs.Path.Pin`) when checked, and each file is reached
  by its single name in its pinned directory (`tree.go`). A directory swapped
  for a link later is never written through; one renamed keeps the run's
  writes in its new place (`swap_test.go`, hooks and a racing goroutine)
- a failed run's manifest carries over the previous entry for a file it could
  not write; a killed first run's files are `unowned` to a different model; a
  run that writes nothing leaves leftover temporary files for the next run that
  writes (`swap_test.go`)
- two runs, or a run, an `Inspect` or a `Resolve`, for one directory in one
  agent never interleave: a lock keyed by the directory's real path
  (`lock.go`, `concurrency_test.go`). Two agent processes are not kept apart
- `Inspect` reads the manifest against the disk without generating
- `Preview(ctx, dir, model, generators...)` (#70, slice 2) is `Run`'s
  examination without the writes: same lock, tree and manifest, answering
  only the conflicts a regeneration will not act on (`modified`, `unowned`,
  `orphaned`, `notRegularFile`, `blocked`, `failed`), sorted by path, each
  with `ExpectedSHA256` hashed from the disk bytes that examination read
  (`` when no regular file is there) and both exact texts only when both
  sides are text-eligible (at most 1 MiB, valid UTF-8, no NUL; an orphan
  carries its disk text alone). It creates nothing, removes no temporary
  and writes no manifest; `Inspect` is unchanged
- `Resolve(ctx, dir, model, choices, generators...)` (#70, slice 1) acts on
  the user's per-file choices through the same tree, manifest and lock:
  `discard` replaces a modified or unowned file with the generated bytes
  (`discarded`, recorded with the new hash), `delete` removes an orphan
  (`deleted`, dropped from the manifest) and `keep` — or leaving a file out,
  there being no overwrite-all — leaves it byte-for-byte to be reported
  again. Unlike `Run` it writes the unconflicted files even while kept ones
  remain, and answers `ProblemConflicts` when anything is left. Every
  discard and delete carries `ExpectedSHA256`, the hash of what was shown,
  checked when the choice is examined and again just before the write or
  delete through the pinned directories, so a file changed since it was
  shown, or a verb that no longer applies to it, is re-reported with
  `ReasonStaleChoice` and not acted on, while the sound choices still apply;
  a file deleted before its discard's second look is `notWritten` with
  `ReasonStaleChoice` (its previous manifest entry, if any, is carried), and
  an orphan deleted before its delete's second look is dropped and not
  reported, like one already gone when examined; a not-regular file can be
  neither discarded nor deleted. A choice naming
  a path neither emitted nor in the manifest (the user's own file under
  `generated/` included), a malformed or duplicated choice, refuses the
  whole operation (`ProblemInvalidChoice`, offending paths `refused`)
  before anything is written. The route and schema are #70 slice 2
  (`internal/generated`, `internal/httpapi/generated.go`); the view is
  slice 3
- tests that need to act between two writes (revoke the root, cancel, edit a
  file) call the unexported `run` or `resolve` with `hooks` (`beforeWrite`,
  and `beforeDelete` for Resolve's deletes); `Run` and `Resolve` pass none
- imports only `internal/projectfs` and `internal/pipeline` from the agent, the
  standard library otherwise, and no `os` (`source_test.go`)
