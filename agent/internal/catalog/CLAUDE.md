# internal/catalog

Where pipelines live (#48): the list of every pipeline under the authorized
project roots, open, create, `Load`/`Save` of a `pipeline.yaml`, reading and
writing a pipeline's source files (#87), and listing one directory inside a
pipeline (#91). Parsing,
validating and rendering are `internal/pipeline`'s; every filesystem operation
is `internal/projectfs`'s. What it may import is in `agent/CLAUDE.md`
(`source_test.go`).

Where a pipeline lives

- a pipeline is a directory holding a file named `pipeline.yaml`: an
  authorized root itself, or a directory directly inside one
  (`<root>/<dir>/pipeline.yaml`). Nothing deeper is looked at. A root that
  holds `pipeline.yaml` at its top is that one pipeline, and its
  subdirectories are not scanned (nor opened, nor created in:
  `rootIsPipeline`)
- a pipeline is addressed by its root and directory name (`Location`), never
  by its id: two directories can hold the same id (`Entry.Duplicates`).
  `internal/codegen` and `internal/secrets` already take the pipeline
  directory from their caller; `Entry.Dir` and `Document.Dir` are its real
  path, which `secrets` requires
- a subdirectory whose name starts with `.` is not scanned, a symbolic link is
  not followed (`Root.SkippedLinks` counts them), one that cannot be read or
  searched is an `unreadable` entry, and one without `pipeline.yaml` is not
  listed. `.pipeline.yaml.tmp-*` is never a pipeline

The list (`list.go`)

- `Catalog.List` is an in-process Go method, no HTTP, so #24 and #77 call it.
  Every root `Roots.List` holds is in the answer, in its order; pipelines are
  sorted by directory name, byte order
- `Roots.List` is asked before the scan and again after it. A root unavailable
  in either, or whose scan failed part-way, has its reason and no pipelines,
  never a partial list (`TestARootThatGoesAwayWhileItIsScannedIsUnavailableNotPartial`)
- at most `projectfs.MaxListing` entries of a root are examined; more is
  `Truncated`, which #24 treats as unchecked
- each root and each pipeline directory is pinned (`Path.Pin`) before
  `pipeline.yaml` is read by its single name through the pin, and read
  with `Path.OpenForRead` (#80, `file.go`'s `readBytesIn`): a
  `pipeline.yaml` that is a link is `link`, a directory, FIFO or device
  `notRegularFile`, over 1 MiB `tooLarge`, and none of them is read. A link
  or FIFO swapped in between the description and the open is the same
  answer with nothing read, the link's sibling `link` included; the swap
  tests are `swap_test.go` (List, Open and Load, through the
  `beforePipelineOpen` hook) and `swap_unix_test.go` (the FIFO, inside a
  2-second bound with no writer).
- a file that fails to parse or fails the schema is `parse` or `schema` with
  every problem (pointer, line, column, message) and no id, name or language.
  Problems are in one total order, by line, column, pointer, then message (a
  problem with no known line first), because the validator's own order for a
  `oneOf` failure varies between validations and two lists of an unchanged
  disk, and every open, have to be identical (`sortProblems` in `file.go`,
  `TestASchemaFailureListsAndOpensWithTheSameProblemsInTheSameOrderEveryTime`).
  This applies to list, open, and a create's `invalid` problems
- nothing is cached or watched, and the list never changes the disk

Open and create (`open.go`, `create.go`)

- `Open` applies the list's location rules (an authorized, available root;
  one directory name, not `.`-prefixed, not a link, not inside a root that is
  itself a pipeline), but not its cap: a pipeline past the root's first
  `projectfs.MaxListing` (1000) entries, which the list leaves out as
  `truncated` (`readNames` in `list.go`), still opens. It re-reads the file
  and checks the root again after the read. A directory it cannot search (`Pin`'s
  `changed`, `projectfs/CLAUDE.md`) is looked at again as the list does: still a
  directory is `unreadable`, gone or a link `notFound`, so open and the list
  agree. The JSON is converted from the file's bytes, so
  no default is filled in; `SHA256` is of the exact bytes, for #78
- `Open` and `Create` also answer `Document.EnvTracking` (#73): whether git
  tracks the pipeline's `.env`, from `internal/gittrack`, handed the pinned
  pipeline directory, the pinned root and the directory name. The check is
  called here rather than through `httpapi`'s `Options` because only here
  are both directories pinned; `httpapi` maps the answer by its strings and
  does not import `gittrack`. Tests: `tracking_test.go`
- `Create` validates and renders with `pipeline.MarshalYAML` before touching
  anything, claims `<root>/<id>` with one `Mkdir` (`0755`, never an existing
  name), pins it, and writes `pipeline.yaml` with `Path.WriteAtomically`
  (`0644`). The id is `deriveID` of the name, then `-2`, `-3`... for an id a
  name in the root or any listed pipeline (ignoring case) has. Creates are
  serialized by a mutex
- after `pipeline.yaml`, and before the `EnvTracking` check, `Create` writes
  `internal/secrets`' `.gitignore` block (`.env`, `..env.tmp-*`) into the new
  directory with `(*secrets.Files).WriteGitignore`, handed `pin.Path().Real()`
  (#74), so a `.env` written there by hand is ignored by git from the start.
  The `Files` is built in `New` with `secrets.New(guard, logger)`; `secrets`
  is reached only through `WriteGitignore`. A refused or failed write does not
  fail the create and leaves the directory and `pipeline.yaml` in place: it is
  logged as one line `a pipeline's .gitignore was not written` with the first
  problem's kind only. Open and the list never write it. Tests:
  `gitignore_test.go` (real git, hook `beforeGitignore`)
- after a failure past the `Mkdir`, the directory is removed only when it is
  empty and the same inode as the pin (`sameFile`, by reflection on
  `Sys()`, because `os` may not be imported); `DirectoryLeftBehind` says which
- errors are `*Error`, a kind plus the document's problems, never a path or
  an underlying error's text; logs carry kinds and counts
- tests reach inside an operation through `Catalog.hook` (`afterMkdir`,
  `beforeWrite`, `beforeGitignore`, `scanning`, `beforePin`, `midSourceWrite`,
  `beforeSourcePin`, `beforePipelineOpen`); every test uses a scratch home
  and roots store

The save (`save.go`, #78)

- `Save` writes an opened pipeline's edits to its `pipeline.yaml`. It is
  handed the pipeline as JSON (so `internal/httpapi` carries it without
  importing `internal/pipeline`), the `Location`, and the SHA-256 the open
  answered, and answers the hash of the bytes it wrote
- the order of the checks is the order the acceptance criteria need:
  the location and a non-empty hash (`invalid`), then the document is parsed,
  validated and rendered with `pipeline.MarshalYAML` before anything is
  touched (`invalid` with its problems, sorted as the list sorts them), then a
  rendering over 1 MiB is `tooLarge`, so nothing is written that the list
  would refuse to read back (`MaxFileSize`)
- then the pipeline directory is pinned as `Open` pins it (an authorized,
  available root; `notFound`, `rootUnavailable`, `notAuthorized`,
  `unreadable`, `link`), and the file's **bytes** are read through the pin
  (`readBytesIn`, `file.go`), not parsed: a file whose content no longer
  parses, is no longer valid, or is no longer UTF-8 is still a file whose hash
  can be compared, so it answers `changed` with the hash it has now, never
  `unreadable`. `unreadable` is only a file that cannot be read at all (a
  link, not a regular file, over 1 MiB, an unsearchable directory)
- a hash that differs is `changed` with the current hash in `Error.SHA256`
  and nothing is written. The root is asked about once more after the read,
  then the file is written with `Path.WriteAtomically` by its single name in
  the pin, which keeps an existing file's mode
- saves hold `Catalog.source`, the same lock `WriteSource` and `WithFiles`
  take, so a save never interleaves with a source write or a #43 apply, and
  two concurrent saves with the same hash leave exactly one written and the
  other `changed`
- after a written save, leftover `.pipeline.yaml.tmp-*` **regular** files in
  the pipeline directory are removed (`sweepTemporaries`): a directory or a
  link with that prefix is left alone, a failure is only logged, and a
  refused save sweeps nothing. The list, open and create never remove
  anything
- tests: `save_test.go`

Source files (`source.go`, #87)

- `ReadSource` and `WriteSource` address a file by the pipeline's `Location`
  and a path relative to the pipeline directory (a `customCode.path`). The
  path is checked before anything is touched: the schema's pattern and length,
  then no empty, `.`, `..` or dot-led segment, no trailing `/` (`invalid`).
  The only name rules are `generated/` as the first segment (readable,
  `Generated` set; a write is `generated`) and `pipeline.yaml` and
  `kpv-messages.json` at the top (`reserved`, read and write), all ignoring
  case; deeper than the top either is an ordinary source file
- the pipeline directory is found as `Open` finds it (the list's location
  rules but not its cap, else `notFound`; the root answers as for `Open`;
  `pinPipelineDirectory`), and it and every directory
  on the path are pinned one name at a time (`pinOne`): a link is `link`, a
  swap `changed`, an unsearchable directory `unreadable`. The file is read by
  its single name in the last pin (`readSourceIn`: a link `link`, not regular
  `notRegularFile`, over 1 MiB `tooLarge`, not UTF-8 or a NUL `notText`, the
  open file `sameFile` as the one described)
- a write takes exactly one of `ExpectedSHA256` (mismatch `changed` with the
  current hash in `Error.SHA256`; no file `notFound`) and `ExpectedAbsent`
  (a file there is `exists`); only an `ExpectedAbsent` write creates missing
  directories (`Mkdir` `0755` inside the pin above). The file is written with
  `Path.WriteAtomically` (`0644` new), and writes are serialized by
  `Catalog.source`, so a second write with the same hash is `changed`. Tests:
  `sources_test.go`, hooks `midSourceWrite` and `beforeSourcePin`
- the path verdicts (schema, read, write) for every path class are the one
  corpus in `schema/fixtures/source-paths.json` (#130): `sourcepaths_test.go`
  drives `ReadSource`/`WriteSource` against it (creating each allowed file
  first), and `packages/web/src/blocks/source-buffer.test.ts` drives the
  TypeScript verdicts and the schema against the same file, so neither side
  drifts from the other or from the schema. `ListSourceFiles` (#91) shares
  `sourceSegments` (its absent path for the pipeline directory itself is
  outside the corpus, which is about file paths a step names)

Listing a pipeline directory (`sourcelisting.go`, #91)

- `ListSourceFiles` lists one directory inside a listed pipeline: the
  pipeline's `Location` as `ReadSource` takes it and a `path` that is absent
  (`""`) for the pipeline directory itself or a directory path under it,
  checked by `sourceSegments` before anything is touched (`invalid`). The
  pipeline directory and every directory on the path are pinned one name at
  a time (`pinOne`, with each name first `Lstat`ed so something that is not
  a directory is `notDirectory` where a source read's file would be
  `notFound`); a link anywhere on the path is `link`, a swap `changed`, a
  missing directory `notFound`, an unsearchable one `unreadable`, and the
  root answers as for `ReadSource`
- the listed directory is read through its pin and each entry described by
  its single name (`Lstat`, never opened, so nothing is read from any file
  and a FIFO cannot block it): `file` (with its size), `directory`, `link`
  (never followed) or `other`. Entries are sorted by name in byte order. A
  name starting with `.` is not listed (`.env` and `.gitignore` are never
  offered) and `HiddenCount` says how many of the examined entries were
  left out. At most `projectfs.MaxListing` entries are examined; more is
  `Truncated`, never an error. An entry under `generated/` (first segment,
  ignoring case) and `generated` itself is `Generated`; `pipeline.yaml` at
  the top (ignoring case) is `Reserved`, and so is `kpv-messages.json`, as a
  source read refuses them. The list changes nothing on disk. Tests: `sourcelisting_test.go`, hook
  `beforeSourcePin`

Importable directories (`importable.go`, #96, slice B)

- an importable directory is one holding **no** `pipeline.yaml`: an
  authorized root itself, or a directory directly inside one that holds
  none. A directory holding one — of any kind, readable or not — is a
  listed pipeline (#48), opened as one, never imported; a root that is
  itself a pipeline has no importable directories at all and its
  subdirectories are not looked at, as the list does not look inside it.
  Only a directory proved to hold no `pipeline.yaml` is listed or
  pinned: one that cannot be pinned or looked in is left out, never
  guessed at
- `ListImportable` mirrors `List`: the roots are asked before the scan
  and again after it, a root unavailable in either or failed part-way
  has its reason and no directories, at most `projectfs.MaxListing`
  entries of a root are examined (`Truncated`), dot-led names and links
  are not followed (`SkippedLinks`). The root itself (directory `""`)
  comes first when it holds no `pipeline.yaml`, then the subdirectories
  in byte order. Nothing is cached, watched or written
- `PinImportable` pins one as `Open` pins a pipeline directory, inverted:
  the location rules are the list's (a single directory name, not
  dot-led, not a link, in an authorized available root, not inside a
  root that is itself a pipeline), and a directory holding
  `pipeline.yaml` — the root itself included — is `KindRootIsPipeline`,
  which `internal/importer` answers as its `alreadyPipeline`. The root
  is asked once more after the pin
- **where an imported pipeline's model is kept: nowhere** (decision,
  #96, settled 2026-12-13). An import's model is computed fresh on each
  open — detect, candidate choice, parse, map — and is kept in no agent
  store and no `pipeline.yaml`; the source project is the only truth,
  so a changed project is always re-read as it now stands, at the price
  of re-choosing among ranked candidates on each import. This package
  holds no import state at all: the listing and the pin are read from
  disk on every call, and `internal/importer` keeps nothing between
  requests either. A stored-imports cache keyed by source hashes is a
  possible future issue, explicitly not #96. Tests:
  `importable_test.go`, including the whole-tree snapshot around listing
  and pinning. An edit of an imported graph (#97) does not change this: its
  text is staged in the import's working copy (`internal/workcopy`), which
  is the user's change waiting to be applied, not a model
- `WithImportedFiles` is `WithFiles` over an importable directory, pinned as
  `PinImportable` pins it, so a pipeline directory is never handed out there
  (`KindRootIsPipeline`). The `Files` it hands out refuses `pipeline.yaml` at
  the top, in any letter case, as `KindReserved` in `Read`, `Write` and
  `Remove`, so staging never turns an import into a pipeline, and `Verify`
  also refuses a directory that has become a pipeline since it was pinned. A
  failure to look for `pipeline.yaml` is refused, never read as its absence.
  `ReadImportedSource` is `ReadSource` pinned the same way. `WithFiles` and
  `ReadSource` still refuse an importable directory. The working copy and the
  conflict store reach an import through these two only. Tests:
  `imported_files_test.go`

Staged writes (`files.go`, #43)

- a user's own save stays a direct write here (`WriteSource`, #78's save,
  #48's create), because the user saw what the hash check says they replace;
  only an edit the tool composes for them is staged, in `internal/workcopy`.
  The full list of which is which is in `internal/workcopy/CLAUDE.md`
- `internal/workcopy` reaches the project only through `WithFiles`, which
  holds `Catalog.source` (so an apply and a `WriteSource` never interleave)
  and hands it a `Files` over the pinned pipeline directory: `Read` (what is
  at a path, `Current`), `Verify` (the root asked about again and every held
  pin still under its name: `link`, `changed`), `Write`
  (`Path.WriteAtomically`, `0644` new, missing directories `0755` inside their
  pin) and `Remove` (a regular file only; an emptied directory is kept). It
  shares `pinOne`, `readSourceIn` and the path rules: `CheckStagedPath` is
  `sourceSegments` with `pipeline.yaml` allowed, `generated/` refused and
  `kpv-messages.json` at the top `reserved` (a staged write or delete of it:
  only the messages routes write it), `CheckStagedText` is
  `tooLarge`/`notText`

Saved message sets (`messages.go`, #28)

- a pipeline's saved message sets are one file, `kpv-messages.json`
  (`MessagesFileName`), at the top of the pipeline directory beside
  `pipeline.yaml`. `ReadMessages(location)` and `WriteMessages(write)` read
  and write it whole, as bytes only: parsing it, set names, and the count
  and byte caps on sets are the caller's. The pipeline directory is pinned
  as `ReadSource` pins it (`pinPipelineDirectory`) and the file is read by
  its single name (`readSourceIn`), so every refusal a source read has
  applies; a missing file is no error but `Present` false, with `Data` nil
  and `SHA256` empty
- a write takes exactly one of `ExpectedSHA256` (mismatch `changed` with the
  current hash in `Error.SHA256`; no file `notFound`) and `ExpectedAbsent`
  (a file there is `exists`), else `invalid`. The cap is `MaxFileSize`
  (`tooLarge`), and the bytes must be UTF-8 without a NUL (`notText`), both
  before anything is touched. The file is written with
  `Path.WriteAtomically` through `replaceFile`, which `WriteSource` shares
  (`0644` new; a failed write leaves the previous bytes, `io`), under
  `Catalog.source`, so writes are serialized with `WriteSource`, a save and a
  #43 apply, and a second write with the same hash is `changed`
- the file is never deleted here: deleting the last set writes a file
  holding none. Tests: `messages_test.go`, hook `midSourceWrite`
- the file is the user's, as `src/` is: outside `generated/`, never
  regenerated, and not agent state; it is not under the config directory
  (that is the storage decision). `ReadMessages` refuses a file over
  `MaxFileSize` (`tooLarge`), as a read of source does, so the 1 MiB cap
  holds on read and on write. A `notText`, `link` or `notRegularFile` file
  is unreadable in the httpapi mapping
- all set logic (parse, validate, render, the 50, 100, 64 and byte caps) is
  in `httpapi` (`messages_set.go`), not here; the listing's `Reserved` mark
  is `true` for it (`sourcelisting.go`)
