# internal/sourcetest

The test helpers the packages share, in three parts. The source readers:
which non-test files a directory holds, and what they import. Each
package's `source_test.go` keeps its own allowed and forbidden lists and
its own assertions; only the reading is here, because the same directory
walk and parse was copied in twenty-one of them and an import boundary
is not observable from behaviour, so a change to the reading has to be
made once. The tree snapshot and the locked log buffer: the unchanged-tree
assertions and the log capture every behavioural test needs, likewise
copied in ten packages each before they were made once here.

- test-only: only `_test.go` files import it, and `source_test.go` walks
  the module and fails if a non-test file does, as
  `internal/codegen/casetest`'s does for itself. The files are ordinary
  `.go` files because the go command does not let one package's tests
  import a package that has only `_test.go` files in it; that is why
  `internal/projectfs`'s boundary test allows this package to read
  directories for the source tests and snapshot trees for them, and no
  other package, with nothing reachable from production code through it
- `Imports(t, directory)` is every import of the directory's non-test
  files, parsed with `parser.ImportsOnly`; `Files(t, directory)` parses
  them in full, keyed by file name, with the file set for a test that
  prints nodes back. Subdirectories and `_test.go` files are left out,
  and a directory with no non-test source fails the test rather than
  scanning nothing. `FilesIncludingTests` is `Files` with the `_test.go`
  files left in, for the one scan that holds a package's tests to the
  same boundary as its code (`internal/prereq`)
- `File(t, path)` parses one file in full, and `ImportPaths(t, file)` is
  a parsed file's imports in the order written, for the per-file scans
  whose failures name the file
- `Snapshot(t, directory, skip...)` is every entry under the directory,
  keyed by path relative to it: mode, a regular file's content, a link's
  target, nothing read from anything else (a FIFO cannot block it).
  `skip` names relative paths left out, with their subtree for a
  directory. A regular file unreadable for permission reasons is its
  mode plus `(unreadable)`, never a failed snapshot: trees under test
  hold chmod-0 files as fixtures and must still be shown unchanged
  around them. Comparing two snapshots stays with each package: the
  comparators differ (`sameSnapshot`, `sameTree`, `sameTreeText`, a
  whole-tree equality) in how they report and go on, and are not this
  package's to unify
- `LockedBuffer` is the goroutine-safe log sink: `Write`, `String` and
  a copying `Bytes`. `Second()` is a second sink under the same lock
  whose bytes follow the first sink's in `String`/`Bytes`, for a test
  logging the same records as text and as JSON and searching both as
  one string (`internal/secrets`)
- deliberately not here: a recursive walk (only
  `internal/codegen/casetest`'s test-only proof walks the module, over
  `File`), parses of planted source strings (a test making its own
  fixture is not reading a directory), and `internal/projectfs`'s
  boundary scans, which read the whole module with comments and their
  own checks. Two snapshot forms stay where they are because they do a
  different job: `internal/detect`'s and `internal/manifests`' (names,
  modes, sizes, modification times and content hashes, run through
  their read-only checks), and `cmd/agent`'s security harness (a
  structured entry per path, unreadable planted directories recorded
  rather than failed, and the mode/body/target fields its leak checks
  read)

## Tests

`sourcetest_test.go` plants a directory with a non-test file, a `_test.go`
file and a subdirectory file, and holds each reader to exactly the file
set it promises. `snapshot_test.go` plants a tree and holds `Snapshot`
to its exact descriptions, the skipped subtree and file, and the
`(unreadable)` marking; `lockedbuffer_test.go` holds the two sinks'
order, `Bytes` as a copy, and concurrent use. `source_test.go` is the
test-only proof above.
