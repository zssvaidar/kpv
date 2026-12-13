// Package goparser is the Go parser (#40). It reads one Go file's bytes with
// the standard library's go/parser and go/ast in this process — no sidecar, no
// subprocess, no Go toolchain, never a build and never a module download — and
// answers #37's parser contract (internal/parser/CLAUDE.md). The patterns it
// recognizes, the Kafka clients it covers and the ones it names as
// unsupported are in CLAUDE.md.
//
// It imports internal/parser and nothing else in the agent, nor os or
// path/filepath (source_test.go): it is handed one file's bytes at a time and
// never a path, so it holds no project tree, whatever the tree's size.
// #96's import service serves it, and #41 chooses the file.
package goparser

import "github.com/zssvaidar/kpv/agent/internal/parser"

// New is the Go parser: parse, run in this process through
// parser.InProcess. Nothing is started, so it is never unavailable.
func New(options parser.Options) *parser.Parser {
	return parser.InProcess(parse, options)
}
