# internal/gittrack

Whether git already tracks a pipeline's root `.env` (#73), where #68's deploy
writes connection credentials and which #23's `.gitignore` block cannot
untrack. The index file is read in process (`index.go`, after git's
`Documentation/gitformat-index.txt`); `git` is never run, so there is no
`programs.go` entry and nothing here starts a process.

- `Checker.Check(pipeline, root, directory)` takes the pinned pipeline
  directory, the pinned authorized root and the pipeline's single name in it
  (`""` when the root is the pipeline), as `internal/catalog`'s `Open` and
  `Create` hold them; catalog puts the answer on `Document.EnvTracking` and
  `internal/httpapi` maps it onto `pipelineDocument.envTracking`
  (`schema/pipelines.schema.json`)
- where it looks: a `.git` in the pipeline directory and one in the root;
  the path looked for is `.env` or `<directory>/.env` inside that
  repository. When both exist both indexes are read (#115), because a
  pipeline's own `.git` does not stop the root's repository from committing
  `<directory>/.env` (`git commit -am` at the root still does, QA of #73
  found). The answer is `tracked` if either tracks it, else `cannotTell` if
  either could not be read (the pipeline's reason first), never `notTracked`,
  else `notTracked` (`both_test.go`). With one repository, or the pipeline
  as the root itself, it is that repository's answer. A repository above
  the authorized root is never looked for, because the guard forbids
  reading there: that answers
  `noRepository`, even when such a repository tracks the file (#113 holds
  that follow-up). Every look is a `projectfs` `Lstat`, `Pin` or `Open`
- a `.git` that is a regular file (a worktree's or submodule's `gitdir:`
  line) is `cannotTell`/`gitFile`, a link `gitLink`; neither is followed. A
  `.git` directory with no `index` is `notTracked`, as after `git init`
- `tracked` is any entry whose path equals the wanted one ignoring ASCII case
  (`.ENV`, `Billing/.env`), at any stage (a merge conflict's 1 to 3),
  intent-to-add included, whether or not the file is on the disk
- index versions 2, 3 and 4 (v4's prefix-compressed paths) are read; every
  entry and extension must fit the format exactly, or it is `corrupt`.
  Optional extensions (an upper-case first letter) are skipped; `link` (a
  split index) is `splitIndex`, `sdir` (a sparse index) `sparseIndex`, any
  other required one `unknownExtension`. Another version is
  `unsupportedVersion`, a trailer that is not the checksum
  `checksumMismatch` (a truncated index is this), a bad header `corrupt`
- the hash size is decided by the trailer: SHA-1 or SHA-256 of the rest. So a
  SHA-256 repository (`git init --object-format=sha256`) is read correctly.
  A zero trailer, which `index.skipHash=true` writes, is read with no
  checksum to check, with whichever hash size the entries fit exactly (both
  fitting with different answers is `corrupt`). Git 2.34, on the dev box,
  ignores `index.skipHash`, so the test also zeroes the trailer by hand
- an index over `MaxIndexSize` (64 MiB) is `tooLarge` and not read; an
  `index` that is a link is `indexLink`, a directory or other non-regular
  file `indexNotRegular`, unreadable `indexUnreadable`
- an answer is a state and a reason kind only; the one log line, for
  `cannotTell`, carries the reason only, never a path, file content or index
  byte (`leak_test.go`)
- imports only `internal/projectfs` from the agent and neither `os` nor
  `path/filepath` (`source_test.go`). Tests build every index with real `git`
  in scratch directories with no user or system config
  (`GIT_CONFIG_GLOBAL=/dev/null`, `GIT_CONFIG_NOSYSTEM=1`, scratch `HOME`),
  as `internal/secrets`' do, and skip when `git` is not installed
