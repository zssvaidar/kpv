package goparser

// What the fixtures cannot reach: the panic recovered at this package's
// boundary, the context the walk watches, the one answer the same input
// always gets, what a syntax error's warning leaves out, and the client table row this parser shares with
// internal/manifests.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/manifests"
	"github.com/zssvaidar/kpv/agent/internal/parser"
)

// big is a valid Go file of about size bytes: more statements than the walk
// visits between two looks at the context, and more than go/parser reads in
// a millisecond.
func big(size int) []byte {
	var out strings.Builder
	out.WriteString("package main\n\nfunc main() {\n")
	for out.Len() < size {
		out.WriteString("\t_ = 1 + 2 + 3 + 4 + 5 + 6 + 7 + 8 + 9\n")
	}
	out.WriteString("}\n")
	return []byte(out.String())
}

// A panic in the recognizer is recovered here, not by the harness: the file
// is unparseable, with the panic's value in its warning, and the agent keeps
// running.
func TestAPanicInsideParsingIsRecovered(t *testing.T) {
	previous := inspect
	t.Cleanup(func() { inspect = previous })
	inspect = func(context.Context, []byte) (document, error) { panic("a malformed input") }

	source := []byte("package main\n\nfunc main() {}\n")
	result := read(t, source)
	if string(result.Status) != statusUnparseable || len(result.Stages) != 0 {
		t.Fatalf("status %s with %d stages, want unparseable with none", result.Status, len(result.Stages))
	}
	want := "Go could not parse this file (a malformed input)."
	if len(result.Warnings) != 1 || result.Warnings[0].Message != want {
		t.Errorf("warnings %+v, want %q", result.Warnings, want)
	}
	if len(result.Unrecognized) != 1 {
		t.Errorf("regions %+v, want the whole file as one", result.Unrecognized)
	}
	checkCoverage(t, source, result)
}

// The walk watches the context, so a canceled parse stops inside the
// recognizer rather than being waited out. The harness cannot show this: it
// answers at the deadline whatever the parser does.
func TestTheWalkStopsWhenTheContextIsCanceled(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := recognize(ctx, big(400<<10)); !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v, want context.Canceled", err)
	}
}

// The harness's timeout ends a parse of a source too large to read within
// it, and the answer is timedOut rather than a result.
func TestTheHarnessTimeoutEndsTheParse(t *testing.T) {
	t.Parallel()
	started := time.Now()
	_, err := New(parser.Options{Timeout: time.Millisecond}).Parse(context.Background(), big(900<<10))
	if kind := parser.KindOf(err); kind != parser.KindTimedOut {
		t.Fatalf("error %v of kind %q, want timedOut", err, kind)
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("the parse took %s after a 1 ms timeout", took)
	}
}

// The same bytes always answer the same, although the stages are collected
// from a map.
func TestTheSameSourceAlwaysAnswersTheSame(t *testing.T) {
	t.Parallel()
	source := []byte(`package main

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

func main() {
	a, _ := kgo.NewClient(kgo.ConsumeTopics("one"))
	b, _ := kgo.NewClient(kgo.ConsumeTopics("two"))
	a.Produce(context.TODO(), &kgo.Record{Topic: "out"}, nil)
	b.ProduceSync(context.TODO(), &kgo.Record{Topic: "other"})
}
`)
	first, err := parse(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		again, err := parse(context.Background(), source)
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != string(first) {
			t.Fatalf("a second parse answered\n%s\nand the first\n%s", again, first)
		}
	}
	result := read(t, source)
	if len(result.Stages) != 4 {
		t.Errorf("%d stages, want 4: %+v", len(result.Stages), result.Stages)
	}
	checkCoverage(t, source, result)
}

// The covered client is the go.mod row of internal/manifests' client table
// (#22), which is also the client the #19 runtime uses.
func TestTheCoveredClientIsTheManifestsTableRow(t *testing.T) {
	t.Parallel()
	for _, client := range manifests.Clients() {
		if client.Kind == manifests.GoMod && client.Name == coveredModule {
			if !strings.HasPrefix(coveredPackage, coveredModule+"/") {
				t.Errorf("the covered package %q is not inside the module %q", coveredPackage, coveredModule)
			}
			return
		}
	}
	t.Fatalf("internal/manifests' client table has no go.mod row %s: %+v", coveredModule, manifests.Clients())
}

// No client named unsupported is the covered one, and none is named twice:
// a module moved into the covered set has to leave this table.
func TestTheUnsupportedClientsAreNotTheCoveredOne(t *testing.T) {
	t.Parallel()
	seen := map[string]bool{}
	for _, client := range unsupportedClients {
		for _, module := range client.modules {
			if seen[module] {
				t.Errorf("%s is named twice", module)
			}
			seen[module] = true
			if module == coveredModule || strings.HasPrefix(coveredPackage, module+"/") {
				t.Errorf("%s is the covered client", module)
			}
		}
	}
	if _, found := unsupportedClient(coveredPackage); found {
		t.Errorf("%s is named unsupported", coveredPackage)
	}
}

// TestASyntaxErrorCarriesNoSourceText: Go copies the literal it stopped at,
// and the rest of a comment after an invalid //line directive, into its
// message. The warning keeps what Go expected and the line, and none of the
// file's text; the tokens and words Go spells itself stay.
func TestASyntaxErrorCarriesNoSourceText(t *testing.T) {
	for _, kase := range []struct{ name, source, want string }{
		{"an identifier", "MARKER main\n", "expected 'package' (line 1)"},
		{"a string", "package main\n\nvar a = 1 \"MARKER two\"\n", "expected ';' (line 3)"},
		{"a raw string over lines", "package main\n\nvar a = 1 `MARKER\ntwo\nthree`\n", "expected ';' (line 3)"},
		{"a raw string that ends like a token", "package main\n\nvar a = 1 `MARKER, found 'EOF'`\n", "expected ';' (line 3)"},
		{"a rune literal of many characters", "package main\n\nvar a = 1 'MARKER two'\n", "illegal rune literal (line 3)"},
		{"a line directive", "package main\n\n//line x.go:MARKER two\nvar a = 1\n", "invalid line number (line 3)"},
		{"a column directive", "package main\n\n//line x.go:1:0\nvar a = 1\n", "invalid column number (line 3)"},
		{"a keyword", "import \"fmt\"\n", "expected 'package', found 'import' (line 1)"},
		{"the end of a line", "package main\n\nvar a\n", "expected type, found newline (line 3)"},
	} {
		t.Run(kase.name, func(t *testing.T) {
			result := read(t, []byte(kase.source))
			if len(result.Warnings) != 1 || result.Warnings[0].Message != kase.want {
				t.Fatalf("want the one warning %q, got %+v", kase.want, result.Warnings)
			}
		})
	}
}
