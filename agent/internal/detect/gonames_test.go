package detect

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// A Go file Go's build rules exclude by name contributes no candidate, while
// its included sibling does: main_test.go carries a tempting client call and
// the platform files name other OSes and architectures. The expectation is
// asked of go/build's own context on these files, not repeated as a suffix
// list, and tag-based //go:build lines are goparser's test, not this one's.
func TestGoFilesExcludedByNameContributeNoCandidate(t *testing.T) {
	t.Parallel()
	tr := newTree(t)
	otherOS := "windows"
	if runtime.GOOS == "windows" {
		otherOS = "linux"
	}
	hugePlatform := "huge_" + otherOS + ".go"
	names := []string{
		"main.go",
		"main_test.go",
		"huge_test.go",
		"thing_windows.go",
		"thing_linux.go",
		"thing_amd64.go",
		"thing_arm64.go",
		hugePlatform,
	}
	for _, name := range names {
		content := goImport
		switch name {
		case "main_test.go":
			content = "package main\n\nimport \"github.com/twmb/franz-go/pkg/kgo\"\n\n" +
				"func testClient() {\n\t_, _ = kgo.NewClient(kgo.ConsumeTopics(\"orders.test.in\"))\n}\n"
		case "huge_test.go", hugePlatform:
			content = goImport + strings.Repeat("x", MaxSourceSize)
		}
		tr.write(name, content)
	}
	report := tr.mustDetect()

	ctxt := build.Context{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH}
	var want []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		match, err := ctxt.MatchFile(tr.root, name)
		if err != nil {
			t.Fatal(err)
		}
		if match {
			want = append(want, name)
		}
	}
	sort.Strings(want)
	same(t, paths(report), want)
	same(t, report.Languages, []LanguageFound{{Language: Go, SourceFiles: len(names)}})
	if report.Outcome != Found {
		t.Errorf("outcome %s, want found", report.Outcome)
	}
	if len(report.Warnings) != 0 {
		t.Errorf("warnings %v, want none", report.Warnings)
	}
}

// The tables and matching in gonames.go are held against the Go toolchain's
// own: the OS and architecture sets equal go/build's internal/syslist, and
// goBuildExcludedFor answers the same as go/build.Context.MatchFile over
// every OS/arch combination for the runtime host and for the android,
// illumos and ios contexts (whose tag aliases do not run on this host),
// with _test.go excluded as Go's package files exclude it. A GOOS or
// GOARCH Go adds, or a wrong alias, therefore fails this test until the
// tables and rules catch up, rather than drifting silently.
func TestGoBuildNameTableMatchesGoBuild(t *testing.T) {
	t.Parallel()
	wantOS, wantArch := goToolchainSyslist(t)
	same(t, sortedKeys(goBuildKnownOS), sortedKeys(wantOS))
	same(t, sortedKeys(goBuildKnownArch), sortedKeys(wantArch))

	names := []string{
		"main.go", "linux.go", "windows.go", "amd64.go", "main_test.go",
		"_hidden.go", ".dot.go", "foo_bar.go", "foo_unix.go", "foo_test.go",
	}
	for _, osName := range sortedKeys(wantOS) {
		names = append(names, "thing_"+osName+".go", "thing_"+osName+"_test.go")
		for _, archName := range sortedKeys(wantArch) {
			names = append(names,
				"thing_"+osName+"_"+archName+".go",
				"thing_"+osName+"_"+archName+"_test.go",
			)
		}
	}
	for _, archName := range sortedKeys(wantArch) {
		names = append(names, "thing_"+archName+".go", "thing_"+archName+"_test.go")
	}
	hosts := []struct{ goos, goarch string }{
		{runtime.GOOS, runtime.GOARCH},
		{"android", "arm64"},
		{"illumos", "amd64"},
		{"ios", "arm64"},
	}
	for _, host := range hosts {
		ctxt := build.Context{
			GOOS:   host.goos,
			GOARCH: host.goarch,
			OpenFile: func(string) (io.ReadCloser, error) {
				return io.NopCloser(strings.NewReader("package p\n")), nil
			},
		}
		for _, name := range names {
			match, err := ctxt.MatchFile("", name)
			if err != nil {
				t.Fatalf("%s/%s MatchFile(%q): %v", host.goos, host.goarch, name, err)
			}
			// MatchFile matches a _test.go file when its name fits; Go excludes
			// test files from the package's ordinary Go files separately.
			want := !match || strings.HasSuffix(name, "_test.go")
			if got := goBuildExcludedFor(host.goos, host.goarch, name); got != want {
				t.Errorf("%s/%s goBuildExcludedFor(%q) = %v, want %v (go/build MatchFile = %v)",
					host.goos, host.goarch, name, got, want, match)
			}
		}
	}
}

// goToolchainSyslist reads KnownOS and KnownArch from the toolchain's
// go/build table source, internal/syslist/syslist.go.
func goToolchainSyslist(t *testing.T) (knownOS, knownArch map[string]bool) {
	t.Helper()
	path := filepath.Join(build.Default.GOROOT, "src", "internal", "syslist", "syslist.go")
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the Go build syslist: %v", err)
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
	if err != nil {
		t.Fatalf("parse the Go build syslist: %v", err)
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value, ok := spec.(*ast.ValueSpec)
			if !ok || len(value.Names) != 1 || len(value.Values) != 1 {
				continue
			}
			if value.Names[0].Name != "KnownOS" && value.Names[0].Name != "KnownArch" {
				continue
			}
			literal, ok := value.Values[0].(*ast.CompositeLit)
			if !ok {
				t.Fatalf("%s is not a map literal", value.Names[0].Name)
			}
			set := map[string]bool{}
			for _, element := range literal.Elts {
				key, ok := element.(*ast.KeyValueExpr)
				if !ok {
					t.Fatalf("%s has a non-keyed element", value.Names[0].Name)
				}
				basic, ok := key.Key.(*ast.BasicLit)
				if !ok || basic.Kind != token.STRING {
					t.Fatalf("%s has a non-string key", value.Names[0].Name)
				}
				set[strings.Trim(basic.Value, `"`)] = true
			}
			switch value.Names[0].Name {
			case "KnownOS":
				knownOS = set
			case "KnownArch":
				knownArch = set
			}
		}
	}
	if len(knownOS) == 0 || len(knownArch) == 0 {
		t.Fatalf("did not find KnownOS and KnownArch in %s (OS %d, arch %d)", path, len(knownOS), len(knownArch))
	}
	return knownOS, knownArch
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
