# internal/detect

Which supported languages a project directory holds and a ranked list of
candidate entry-point files, each with its language and the reasons it is on
the list (#41), reported before anything is parsed. #96 serves the report,
lets the user pick a candidate and parses it with that language's parser. It
never picks and never writes. A candidate is only a file worth parsing: it is
found by a text match on its imports, not a parse, and supporting a language
is not a claim to support every project in it.

- `Detect(directory)` takes a pin's `projectfs.Path`, as `manifests.Detect`
  does, and returns a `Report`. Every read goes through that path (a
  projectfs `Pin`, `ReadDir`, `Lstat`, `Stat` or `Open`); it starts no process
  and logs nothing. Its error is the directory's own: it cannot be looked in,
  or it stops being authorized (revoked, its pin closed) during the walk.
  Every problem with an entry below it is a warning instead. #96's
  import service serves the report over HTTP (and parses the chosen
  candidate); this package still starts no process and picks nothing
- imports `internal/projectfs` and `internal/manifests` and nothing else in
  the agent, nor `os`, `path/filepath`, `os/exec`, `syscall`,
  `internal/process` or a logger; `internal/projectfs`, `internal/manifests`,
  `internal/pipeline`, `internal/codegen`, `internal/channel` and
  `internal/httpapi` do not import it (`source_test.go`)

## The report

- `Languages`: every supported language found, in the order Python,
  TypeScript, Go. A manifest of a kind found by `manifests.Detect` (called once
  on the directory, never reparsed, its report carried as `Manifests`) counts
  as its language whatever its outcome: `requirements.txt` and
  `pyproject.toml` Python, `package.json` TypeScript, `go.mod` Go. So does a
  source file the walk sees, read or not. Each entry has the manifest file
  names and the number of source files
- `Candidates`, ranked as below, none marked chosen. Each has its `Path`,
  relative to the directory with `/` separators, its `Language` and
  `Reasons`, every reason that applied, as fixed sentences in this order:
  - `its name is a conventional entry point`
  - `it is in the directory itself, not a subdirectory`
  - the marker's sentence, `it imports <client>` (table below)
  - `<manifest file> declares <client>`, for each parsed manifest of the
    candidate's language declaring a recognized client
    (`manifests.Manifest.Clients`), for example
    `requirements.txt declares confluent-kafka`
- `Outcome`: `found` (one candidate or more), `noCandidate` (supported
  source files, none of them a candidate; no low-confidence guess is made) or
  `noSupportedLanguage` (no source file of a supported language, a Java
  project for example, even beside a supported manifest; never mapped to the
  nearest supported language, naming the unsupported one is #123's)
- `Stopped`: the walk reached `MaxEntries` with entries left; what it had not
  reached is not in the report
- `Warnings`, in walk order, one per entry skipped, with its relative path
  and a kind: `unreadable` (a file or directory this process cannot open or
  read, a directory that opens but cannot be searched included), `changed`
  (swapped for something else between the look and the open), `tooLarge` (a
  source file over `MaxSourceSize`, not read) or `notText` (a source file
  that is not UTF-8 or holds a NUL byte, not a candidate). An entry gone by
  the time it is looked at is skipped with no warning

## The walk

- depth first in name order, a directory's files before its subdirectories,
  holding one directory descriptor at a time: each subdirectory is reached by
  a `Pin` from the directory detected in, which walks it one name at a time
  and refuses a link or a swap on the way, and its pin is closed before its
  own subdirectories are walked
- symbolic links are never followed, to a file or a directory, and a FIFO, a
  device or a socket is never opened: an entry is acted on only when its
  `Lstat` says directory or regular file. A file is opened only after that
  `Lstat`, and refused `changed` unless what was opened is a regular file of
  the same size and modification time. The window between the `Lstat` and
  the open, in which a FIFO swapped in would block the open, is #120's: there
  is no non-blocking, no-follow open in projectfs's exported API yet (only
  `browse.go`'s unexported `openToRead`), and the shared helper #120 adds
  should serve this package too
- excluded directories, never walked into below the directory detected in
  (which is walked whatever its name): `.git`, `node_modules`, `.venv`,
  `venv`, `__pycache__`, `vendor`, `dist`, `build`, and every name starting
  with `.` (`excludedDirectories`). Reading `.gitignore` is #123's
- `MaxEntries` is 10000: every name a directory lists counts once (an
  excluded directory and a link included, nothing inside an excluded
  directory), and the walk stops before the next one past it
- source files: `.py` Python; `.ts`, `.mts`, `.js` and `.mjs` TypeScript;
  `.go` Go (`extensions`, exact and case-sensitive). `.cjs`, `.tsx` and
  `.jsx` are #123's. `MaxSourceSize` is 1 MiB, `catalog.MaxFileSize`
  (`markers_test.go` holds them equal)
- Go files Go's build rules exclude by name on this host — `*_test.go`, a
  name starting with `.` or `_`, and `*_GOOS.go`, `*_GOARCH.go` or
  `*_GOOS_GOARCH.go` for values other than this host's — still count in
  `SourceFiles` (they are Go source files the walk saw) but are never read
  and never candidates, so no parser is ever offered one. `goBuildExcluded`
  (`gonames.go`) holds Go's own `KnownOS`/`KnownArch` tables and name rules
  (the prefix, `goodOSArchFile` and host tag aliases, with the host passed
  into `goBuildExcludedFor` so tests can exercise the aliases); it is not a
  guessed suffix list: `gonames_test.go` holds both tables equal to the Go
  toolchain's `internal/syslist` and holds the answers against
  `go/build.Context.MatchFile` over every OS/arch combination for the
  runtime host and the `android/arm64`, `illumos/amd64` and `ios/arm64`
  contexts, because the projectfs boundary scan refuses `go/build` in
  non-test files. Tag-based `//go:build` constraints stay goparser's
  (`internal/goparser/CLAUDE.md`)

## Candidates and their markers

A candidate is a source file whose text imports its own language's
recognized client. `markers` in `markers.go` has one marker per client in
`manifests.Clients()` (`internal/manifests/CLAUDE.md`), keyed by its name;
`markers_test.go` fails when a client has no marker or a marker no client, so
#38-#40 adding a client add its marker here.

| Client                           | Language   | Matched                                                                                                                                                                                           |
| -------------------------------- | ---------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `confluent-kafka`                | Python     | a statement at the start of a line or after `;`, outside a `#` comment: `import confluent_kafka` (or a submodule, among other modules, with or without `as`) or `from confluent_kafka[.x] import` |
| `@confluentinc/kafka-javascript` | TypeScript | the package or a path inside it, quoted after `from` (`import`/`export ... from`), after `import` (bare or dynamic `import(...)`) or in `require(...)`; a commented-out one counts too            |
| `github.com/twmb/franz-go`       | Go         | an `import` declaration, single or a block, of a path that is the module or starts with it and `/`, with or without a name                                                                        |

Ranking (`rank`): a conventional entry-point name first (`main.py`,
`__main__.py`, `app.py`, `main.ts`, `index.ts`, `main.js`, `index.js`,
`main.go`), then fewer directories deep, then path order (bytes). The same
tree always gives the same order. Other entry-point signals (a consumer loop,
`if __name__ == "__main__"`, `package.json` `main`, `func main`), a
confidence and a primary language are #123's.

## Tests

Every test detects through `tree.detect` (`helpers_test.go`), which
snapshots the root (names, modes, sizes, modification times, SHA-256) before
and after and fails on any difference, as `internal/manifests`' does. It
calls `Detect`, or the internal `detect` with a smaller entry limit.
`TestGoFilesExcludedByNameContributeNoCandidate` covers the Go name filter
over a fixture tree (`main_test.go`, `thing_windows.go`, `thing_linux.go`,
`thing_amd64.go`, `thing_arm64.go` and an included `main.go`, plus oversized
excluded test and platform files proving excluded names skip before the
size read and warn nothing), asking `go/build`'s own context with this
host's `GOOS`/`GOARCH` for the expected candidates and asserting excluded
files contribute none.
`TestGoBuildNameTableMatchesGoBuild` holds the table and matching rules
against the toolchain's `internal/syslist` and `go/build`'s `MatchFile`
over every OS/arch combination for the runtime host and the
`android/arm64`, `illumos/amd64` and `ios/arm64` alias contexts.
