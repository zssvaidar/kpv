package tsparser

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/parser"
)

var logVersion sync.Once

// needNode skips the test when node is not on PATH, as the git tests skip
// without git, and logs once when the node the tests run is not the major
// .nvmrc names (24), the one the fixtures are written against.
func needNode(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH, so the TypeScript parser sidecar cannot be run")
	}
	logVersion.Do(func() {
		nvmrc, err := os.ReadFile("../../../.nvmrc")
		if err != nil {
			t.Fatal(err)
		}
		major, _, _ := strings.Cut(strings.TrimSpace(string(nvmrc)), ".")
		out, err := exec.Command("node", "--version").CombinedOutput()
		version := strings.TrimSpace(string(out))
		if err != nil || !strings.HasPrefix(version, "v"+major+".") {
			t.Logf("the sidecar tests run node %q (%v); the fixtures are written against Node %s, the major of .nvmrc", version, err, major)
		}
	})
}

// parse runs the real node through the real NodeParser table entry.
func parse(t *testing.T, source []byte) *parser.Result {
	t.Helper()
	result, err := New(parser.Options{}).Parse(context.Background(), source)
	if err != nil {
		t.Fatalf("parse: %v (%+v)", err, err)
	}
	return result
}

// isSpace is the ASCII whitespace a region is trimmed of.
func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n' || b == '\f'
}

// checkCoverage asserts every byte that is not ASCII whitespace lies in
// exactly one stage or region, and that no region starts or ends with
// whitespace.
func checkCoverage(t *testing.T, source []byte, result *parser.Result) {
	t.Helper()
	count := make([]int, len(source))
	cover := func(span parser.ParserRange) {
		for i := span.Start; i < span.End; i++ {
			count[i]++
		}
	}
	for _, stage := range result.Stages {
		cover(stage.Range)
	}
	for _, region := range result.Unrecognized {
		cover(region.Range)
		if isSpace(source[region.Range.Start]) || isSpace(source[region.Range.End-1]) {
			t.Errorf("region %q is not trimmed", source[region.Range.Start:region.Range.End])
		}
	}
	for i, b := range source {
		if !isSpace(b) && count[i] != 1 {
			t.Fatalf("byte %d (%q) lies in %d stages and regions, want exactly 1", i, b, count[i])
		}
	}
}
