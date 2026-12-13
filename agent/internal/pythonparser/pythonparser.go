// Package pythonparser is the Python parser (#38): the sidecar script
// sidecar.py, embedded here and sent to python3 on stdin through
// parser.SidecarScript, which reads one Python file's bytes with the standard
// library's ast module, never running them, and answers the parser contract.
// The patterns it recognizes are in CLAUDE.md.
//
// It imports internal/parser and internal/process and nothing else in the
// agent, nor os or path/filepath (source_test.go). #96's import service
// serves it, wired there as a value.
package pythonparser

import (
	_ "embed"

	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/process"
)

//go:embed sidecar.py
var script []byte

// New is the Python parser: process.PythonParser, python3 -I - with nothing
// but PATH, given the embedded script and then the source. With no python3 on
// PATH, Parse answers a *parser.Error of kind unavailable and starts nothing.
func New(options parser.Options) *parser.Parser {
	program, _ := process.Lookup(process.PythonParser)
	return parser.SidecarScript(program, script, options)
}
