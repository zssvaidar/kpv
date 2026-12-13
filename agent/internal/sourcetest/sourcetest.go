// Package sourcetest holds the test helpers the packages share: the
// readers the structural tests use, the whole-tree Snapshot the
// unchanged-tree assertions compare, and the LockedBuffer tests log
// to. Each source_test.go asks which packages a directory's non-test
// files import, or parses those files to look inside them, because an
// import boundary is not observable from behaviour; the reading itself
// was copied in twenty-one of them. The snapshot walk and the locked
// buffer were likewise copied in ten packages each.
//
// Test-only, and held that way: only _test.go files import this package
// (source_test.go), so no production file reaches a file through it. The
// files are ordinary .go files because the go command does not let one
// package's tests import a package that has only _test.go files in it;
// internal/projectfs's boundary test therefore allows this package to read
// directories for the source tests and snapshot trees for them, and no
// other package.
package sourcetest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Imports is every import path of the non-test Go files in directory,
// parsed with parser.ImportsOnly. Subdirectories and _test.go files are
// left out, and a directory with no non-test source fails the test, so a
// scan that found nothing cannot pass by looking at nothing.
func Imports(t testing.TB, directory string) map[string]bool {
	t.Helper()
	_, files := read(t, directory, false, parser.ImportsOnly)
	out := map[string]bool{}
	for _, file := range files {
		for _, path := range ImportPaths(t, file) {
			out[path] = true
		}
	}
	return out
}

// Files parses every non-test Go file in directory in full, comments
// included, keyed by file name, and returns the file set they were parsed
// in, for a test that prints nodes back to Go or reads a doc comment. The
// exclusions and the failure are Imports'.
func Files(t testing.TB, directory string) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	return read(t, directory, false, parser.ParseComments)
}

// FilesIncludingTests is Files with the _test.go files left in, for the
// one scan that holds a package's tests to the same boundary as its code.
func FilesIncludingTests(t testing.TB, directory string) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	return read(t, directory, true, parser.ParseComments)
}

// File parses one Go file in full.
func File(t testing.TB, path string) *ast.File {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

// ImportPaths is file's imports, in the order written.
func ImportPaths(t testing.TB, file *ast.File) []string {
	t.Helper()
	out := make([]string, 0, len(file.Imports))
	for _, spec := range file.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, path)
	}
	return out
}

func read(t testing.TB, directory string, includeTests bool, mode parser.Mode) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	set := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") ||
			(!includeTests && strings.HasSuffix(name, "_test.go")) {
			continue
		}
		file, err := parser.ParseFile(set, filepath.Join(directory, name), nil, mode)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = file
	}
	if len(files) == 0 {
		t.Fatalf("no source files in %s", directory)
	}
	return set, files
}
