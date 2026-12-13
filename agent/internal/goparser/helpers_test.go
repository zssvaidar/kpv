package goparser

// What the fixture and behaviour tests share: one parse through the real
// surface, and the coverage check every language parser's tests run
// ("Writing a language parser", internal/parser/CLAUDE.md).

import (
	"context"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/parser"
)

// read runs the real parser, in process, over source.
func read(t *testing.T, source []byte) *parser.Result {
	t.Helper()
	result, err := New(parser.Options{}).Parse(context.Background(), source)
	if err != nil {
		t.Fatalf("parse: %v (%+v)", err, err)
	}
	return result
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
