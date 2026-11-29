package pythonparser

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/runtimecontract"
)

var logVersion sync.Once

// needPython skips the test when python3 is not on PATH, as the git tests
// skip without git, and logs once which python3 the tests run.
func needPython(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH, so the Python parser sidecar cannot be run")
	}
	logVersion.Do(func() {
		out, err := exec.Command("python3", "--version").CombinedOutput()
		version := strings.TrimSpace(string(out))
		if err != nil || !strings.HasPrefix(version, "Python "+runtimecontract.LowestPython+".") {
			t.Logf("the sidecar tests run %q (%v); the fixtures are written against Python %s, runtimecontract.LowestPython", version, err, runtimecontract.LowestPython)
		}
	})
}

// parse runs the real python3 through the real PythonParser table entry.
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
