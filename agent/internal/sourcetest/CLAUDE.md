# internal/sourcetest

The source readers the packages' structural tests share: which non-test
files a directory holds, and what they import. Each package's
`source_test.go` keeps its own allowed and forbidden lists and its own
assertions; only the reading is here, because the same directory walk and
parse was copied in twenty-one of them and an import boundary is not
observable from behaviour, so a change to the reading has to be made once.

- test-only: only `_test.go` files import it, and `source_test.go` walks
  the module and fails if a non-test file does, as
  `internal/codegen/casetest`'s does for itself. The files are ordinary
  `.go` files because the go command does not let one package's tests
  import a package that has only `_test.go` files in it; that is why
  `internal/projectfs`'s boundary test allows this package the directory
  reads below, and no other package, with nothing reachable from
  production code through it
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
- deliberately not here: a recursive walk (only
  `internal/codegen/casetest`'s test-only proof walks the module, over
  `File`), parses of planted source strings (a test making its own
  fixture is not reading a directory), and `internal/projectfs`'s
  boundary scans, which read the whole module with comments and their
  own checks

## Tests

`sourcetest_test.go` plants a directory with a non-test file, a `_test.go`
file and a subdirectory file, and holds each reader to exactly the file
set it promises. `source_test.go` is the test-only proof above.
