//go:build unix

package parser_test

// SidecarScript (#38): the script, then one call line carrying the source as
// base64, on stdin; every check and bound still on the source as given.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/process"
)

// frameProgram is the fake sidecar answering output only when its stdin is
// exactly want.
func frameProgram(t *testing.T, want []byte, output string) process.Program {
	t.Helper()
	sum := sha256.Sum256(want)
	return sidecarProgram(t, "frame", hex.EncodeToString(sum[:]), hex.EncodeToString([]byte(output)))
}

// expectedStdin is the framing written out independently of the code.
func expectedStdin(script, source []byte) []byte {
	out := append([]byte(nil), script...)
	out = append(out, "\nkpv_parse(\""+base64.StdEncoding.EncodeToString(source)+"\")\n"...)
	return out
}

func TestTheStdinIsTheScriptThenOneCallWithTheSourceAsBase64(t *testing.T) {
	t.Parallel()
	if parser.ScriptEntry != "kpv_parse" {
		t.Fatalf("ScriptEntry is %q", parser.ScriptEntry)
	}
	for name, script := range map[string][]byte{
		"ends in a newline": []byte("def kpv_parse(encoded):\n    pass\n"),
		"no final newline":  []byte("def kpv_parse(encoded): pass"),
		"empty":             nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := parser.SidecarScript(frameProgram(t, expectedStdin(script, theSource), validOutput), script, parser.Options{})
			result, err := p.Parse(context.Background(), theSource)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(result.Stages) != 2 || result.Stages[0].Range != (parser.ParserRange{Start: 0, End: 9}) {
				t.Fatalf("stages %+v", result.Stages)
			}
		})
	}
}

// A source that would close the literal or add a line in a naive framing is
// still one base64 literal on one line.
func TestNoSourceCanBreakOutOfTheCallLine(t *testing.T) {
	t.Parallel()
	script := []byte("def kpv_parse(encoded): pass\n")
	for _, source := range []string{"\")\nimport os\n", "\"\"\"", "\\", "'); x = ('", "\n\n"} {
		stdin := expectedStdin(script, []byte(source))
		last := stdin[len(script)+1:]
		if bytes.Count(last, []byte("\n")) != 1 || bytes.Count(last, []byte("\"")) != 2 || bytes.ContainsAny(last[:len(last)-1], "\\'\n") {
			t.Fatalf("the call line for %q is %q", source, last)
		}
		empty := `{"contract":1,"status":"parsed","stages":[],"unrecognized":[],"warnings":[]}`
		p := parser.SidecarScript(frameProgram(t, stdin, empty), script, parser.Options{})
		if _, err := p.Parse(context.Background(), []byte(source)); err != nil {
			t.Fatalf("parse %q: %v", source, err)
		}
	}
}

// The script is copied: changing the caller's slice later changes nothing.
func TestTheScriptIsCopied(t *testing.T) {
	t.Parallel()
	script := []byte("def kpv_parse(encoded): pass\n")
	p := parser.SidecarScript(frameProgram(t, expectedStdin(append([]byte(nil), script...), theSource), validOutput), script, parser.Options{})
	script[0] = 'X'
	if _, err := p.Parse(context.Background(), theSource); err != nil {
		t.Fatalf("parse: %v", err)
	}
}

// The size and validity checks are on the source, not the framed stdin: a
// source of exactly MaxSource passes although its stdin is larger, and the
// refused ones never start the program.
func TestTheChecksApplyToTheSourceNotTheFramedStdin(t *testing.T) {
	t.Parallel()
	script := []byte("def kpv_parse(encoded): pass\n")
	largest := append(append([]byte(nil), theSource...), bytes.Repeat([]byte(" "), parser.MaxSource-len(theSource))...)
	stdin := expectedStdin(script, largest)
	if len(stdin) <= parser.MaxSource {
		t.Fatalf("the framed stdin is %d bytes, this test needs more than MaxSource", len(stdin))
	}
	result, err := parser.SidecarScript(frameProgram(t, stdin, validOutput), script, parser.Options{}).Parse(context.Background(), largest)
	if err != nil || len(result.Stages) != 2 {
		t.Fatalf("a source of exactly MaxSource: %+v, %v", result, err)
	}

	missing := parser.SidecarScript(process.ForTest("kpv-no-such-parser", nil, nil, process.Limits{Timeout: time.Second, MaxStdout: 1}), script, parser.Options{})
	for _, c := range []struct {
		source []byte
		kind   parser.Kind
	}{
		{append(largest, ' '), parser.KindSourceTooLarge},
		{[]byte("a\x00b"), parser.KindInvalidSource},
		{[]byte("caf\xe9"), parser.KindInvalidSource},
		{theSource, parser.KindUnavailable},
	} {
		result, err := missing.Parse(context.Background(), c.source)
		refused(t, result, err, c.kind)
	}
	result, err = parser.SidecarScript(process.Program{}, script, parser.Options{}).Parse(context.Background(), theSource)
	refused(t, result, err, parser.KindUnavailable)
}

// Ranges are validated against the source: a range past the source's end is
// malformed even though the framed stdin is longer.
func TestRangesAreValidatedAgainstTheSource(t *testing.T) {
	t.Parallel()
	script := []byte("def kpv_parse(encoded): pass\n")
	past := `{"contract":1,"status":"parsed","stages":[{"type":"filter","range":{"start":10,"end":17},"configuration":{}}],"unrecognized":[],"warnings":[]}`
	result, err := parser.SidecarScript(frameProgram(t, expectedStdin(script, theSource), past), script, parser.Options{}).Parse(context.Background(), theSource)
	failed := refused(t, result, err, parser.KindMalformed)
	if len(failed.Problems) == 0 {
		t.Fatal("no problems")
	}
}

// The bounds and kinds are Sidecar's.
func TestTheBoundsAndKindsAreTheSidecars(t *testing.T) {
	t.Parallel()
	script := []byte("def kpv_parse(encoded): pass\n")
	result, err := parser.SidecarScript(frameProgram(t, expectedStdin(script, theSource), validOutput), script, parser.Options{MaxOutput: 10}).Parse(context.Background(), theSource)
	refused(t, result, err, parser.KindOutputTooLarge)

	result, err = parser.SidecarScript(sidecarProgram(t, "hang"), script, parser.Options{Timeout: 200 * time.Millisecond}).Parse(context.Background(), theSource)
	refused(t, result, err, parser.KindTimedOut)

	result, err = parser.SidecarScript(sidecarProgram(t, "crash"), script, parser.Options{}).Parse(context.Background(), theSource)
	if failed := refused(t, result, err, parser.KindCrashed); failed.ExitCode != 2 || failed.Stderr != "Traceback: the parser broke" {
		t.Fatalf("crash %+v", failed)
	}

	// A different stdin than the framing exits 3: the fake really checks.
	result, err = parser.SidecarScript(frameProgram(t, theSource, validOutput), script, parser.Options{}).Parse(context.Background(), theSource)
	if failed := refused(t, result, err, parser.KindCrashed); failed.ExitCode != 3 {
		t.Fatalf("a stdin that is not the framing: %+v", failed)
	}
}
