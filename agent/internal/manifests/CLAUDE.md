# internal/manifests

Which dependency manifests a directory holds, the names each declares and
which of those are recognized Kafka clients (#22). #41 reads it as a
language signal and #38-#40 share its client table. It reports findings and
decides nothing: it names no primary manifest.

- `Detect(directory)` takes a directory the caller reached through the
  guard, a pin's `projectfs.Path` as `internal/gittrack`'s `Check` is handed,
  and returns a `Report`. Every look is a `projectfs` `Stat`, `Lstat` or
  `Open` on that path; it starts no process and logs nothing. Its error is
  the directory's own (not a directory, cannot be searched); a manifest's
  problem is its entry's outcome. No route serves the report: #41 and #96 do
- it looks in exactly that directory, not below it, for files named exactly
  `requirements.txt`, `pyproject.toml`, `package.json` and `go.mod` (#89's
  manifests at the pipeline root, plus `pyproject.toml` for imported Python
  projects). `Report.Manifests` is one entry per file found, in that order,
  each with the file name (never a path), its `Kind` and an `Outcome`:
  `parsed`, `notParsed` (`pyproject.toml` only, whose dependencies are #117's)
  or a warning. None of the four is no entries and one `noManifest` finding
- a `parsed` entry lists the declared names in file order, each once (a
  `package.json` name once per section), and `Clients`, the table's names
  among them. Names only: no version, specifier, extra, marker, URL, path or
  index option ever reaches the report (`canary_test.go`)
- `requirements.txt`: `\` continuations joined (a comment line never
  continues), `#` at the start or after whitespace a comment, a
  requirement's leading PEP 508 name normalized as PEP 503 says (lower case,
  each run of `-`, `_`, `.` one `-`). An option (`-r`, `-c`, `-e`,
  `--index-url`, ...), a URL or a path (a name followed by anything but
  whitespace, `[`, `(`, a comparison, `;` or `@`, or ending like an archive)
  is not followed and is one `unsupportedLine` finding with the line it starts
  on. Following `-r` and `-c` is #117's
- `package.json`: the keys of `dependencies` and `devDependencies` as
  written, each with its section; a section given twice is the last, as
  `JSON.parse`. Invalid JSON, a top level that is not an object, or either
  section not an object of strings is `unparseable`
- `go.mod`: every `require` module path, on one line or in a block, quoted
  or not, with `Indirect` for `// indirect` (or `// indirect; ...`).
  `module`, `go`, `toolchain`, `replace`, `exclude`, `retract`, `tool`,
  `godebug` and `ignore` are read past. An unknown directive, a require that
  is not a path and a version, a stray parenthesis, a bad quoted string or an
  unclosed block is `unparseable`
- warnings, each one entry with no names while the other manifests are still
  read: `unparseable` (also any file that is not UTF-8), `tooLarge` (over
  `MaxManifestSize`, 1 MiB, not read), `notRegularFile` (a directory, a FIFO,
  or a symbolic link, never followed, as `internal/gittrack` treats one) and
  `unreadable`
- every test detects through `tree.detect` (`helpers_test.go`), which
  snapshots the root (names, modes, sizes, modification times, SHA-256)
  before and after and fails on any difference
- imports only `internal/projectfs` from the agent, nor `os`,
  `path/filepath`, `os/exec`, `syscall`, `internal/process` or a logger;
  `internal/projectfs`, `internal/pipeline`, `internal/codegen` and
  `internal/channel` do not import it (`source_test.go`)

## Recognized Kafka clients

One table, `clients` in `clients.go` (`Clients()` hands out a copy). A
client is matched only in its own manifest kind:

| Manifest           | Client                           | Matched                                                                |
| ------------------ | -------------------------------- | ---------------------------------------------------------------------- |
| `requirements.txt` | `confluent-kafka`                | after PEP 503 normalizing, so `confluent_kafka` matches                |
| `package.json`     | `@confluentinc/kafka-javascript` | exactly                                                                |
| `go.mod`           | `github.com/twmb/franz-go`       | the exact module path, so `github.com/twmb/franz-go/pkg/kadm` does not |

It starts from #89's runtime clients (`internal/runtimecontract/CLAUDE.md`).
#38, #39 and #40 add to it the clients their patterns cover. A declared
version is not compared with #89's: that is #117's.
