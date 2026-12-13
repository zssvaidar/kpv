// Package tsparser is the TypeScript and JavaScript parser (#39): the sidecar
// script sidecar.mjs, with the acorn.mjs that `pnpm generate` copies in before
// it, embedded here and sent to node on stdin as one ES module through
// parser.SidecarScript. It strips one file's TypeScript types with Node's own
// module.stripTypeScriptTypes, reads what is left with acorn, never running
// it, and answers the parser contract. The patterns it recognizes are in
// CLAUDE.md.
//
// It imports internal/parser and internal/process and nothing else in the
// agent, nor os or path/filepath (source_test.go). #96's import service
// serves it, wired there as a value.
package tsparser

import (
	_ "embed"

	"github.com/zssvaidar/kpv/agent/internal/parser"
	"github.com/zssvaidar/kpv/agent/internal/process"
)

// acorn is acorn's dist/acorn.mjs at the exact version the root package.json
// pins, copied by `pnpm generate` and checked by `pnpm generate:check`.
//
//go:embed acorn.mjs
var acorn []byte

//go:embed sidecar.mjs
var sidecar []byte

// New is the TypeScript parser: process.NodeParser, node
// --input-type=module - with nothing but PATH, given acorn, a newline and the
// embedded sidecar as one module, and then the source. With no node on PATH,
// Parse answers a *parser.Error of kind unavailable and starts nothing.
func New(options parser.Options) *parser.Parser {
	program, _ := process.Lookup(process.NodeParser)
	return parser.SidecarScript(program, script(), options)
}

// script is the module node reads: acorn, a newline, the sidecar.
func script() []byte {
	out := make([]byte, 0, len(acorn)+1+len(sidecar))
	out = append(out, acorn...)
	out = append(out, '\n')
	return append(out, sidecar...)
}
