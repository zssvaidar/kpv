package writeback

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"testing"

	"github.com/zssvaidar/kpv/agent/internal/goparser"
	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/pythonparser"
	"github.com/zssvaidar/kpv/agent/internal/tsparser"
)

// needPython skips the test when python3 is not on PATH, as
// internal/pythonparser's tests do.
func needPython(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not on PATH, so the Python parser sidecar cannot be run")
	}
}

// needNode skips the test when node is not on PATH, as internal/tsparser's
// tests do.
func needNode(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not on PATH, so the TypeScript parser sidecar cannot be run")
	}
}

// parserFor is the real parser of language, skipping when its program is
// not installed.
func parserFor(t *testing.T, language pipeline.Language) *parser.Parser {
	t.Helper()
	switch language {
	case pipeline.LanguagePython:
		needPython(t)
		return pythonparser.New(parser.Options{})
	case pipeline.LanguageTypescript:
		needNode(t)
		return tsparser.New(parser.Options{})
	case pipeline.LanguageGo:
		return goparser.New(parser.Options{})
	}
	t.Fatalf("no parser for %q", language)
	return nil
}

// apply runs Apply with the real parser, holding that the input is never
// changed.
func apply(t *testing.T, language pipeline.Language, source string, edit Edit) (*Result, error) {
	t.Helper()
	input := []byte(source)
	result, err := Apply(context.Background(), parserFor(t, language), language, input, edit)
	if !bytes.Equal(input, []byte(source)) {
		t.Fatalf("Apply changed its input to %q", input)
	}
	return result, err
}

// byteCase is one edit written back, with the whole text it must give.
type byteCase struct {
	name     string
	language pipeline.Language
	source   string
	edit     Edit
	want     string
}

// runBytes runs each case twice and holds every byte of the answer.
func runBytes(t *testing.T, cases []byteCase) {
	t.Helper()
	for _, test := range cases {
		t.Run(string(test.language)+"/"+test.name, func(t *testing.T) {
			t.Parallel()
			result, err := apply(t, test.language, test.source, test.edit)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if string(result.Source) != test.want {
				t.Fatalf("the new text is\n%q\nwant\n%q", result.Source, test.want)
			}
			if !result.Changed || result.Mapped == nil {
				t.Fatalf("changed %v, mapped %v", result.Changed, result.Mapped)
			}
			again, err := apply(t, test.language, test.source, test.edit)
			if err != nil || !bytes.Equal(again.Source, result.Source) {
				t.Fatalf("a second call gave %q, %v", again.Source, err)
			}
		})
	}
}

// refusalOf is err as a *Refusal, failing when it is not one.
func refusalOf(t *testing.T, err error) *Refusal {
	t.Helper()
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("the answer is %v, not a refusal", err)
	}
	return refusal
}

func topic(name string) map[string]any { return map[string]any{"topic": name} }

func edit(blockID, name string) Edit {
	return Edit{Action: ActionEdit, BlockID: blockID, Wanted: topic(name)}
}

func insert(name string) Edit {
	return Edit{Action: ActionInsert, Type: kafkaDestination, Wanted: topic(name)}
}

func remove(blockID string) Edit { return Edit{Action: ActionDelete, BlockID: blockID} }

const (
	python     = pipeline.LanguagePython
	typescript = pipeline.LanguageTypescript
	golang     = pipeline.LanguageGo
)
