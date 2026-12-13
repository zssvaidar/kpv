package importer

import (
	"errors"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// ErrorKind says why an import never ran. The values are
// schema/import.schema.json's ImportErrorKind. An import that ran —
// including one whose file no parser could read, which answers the mapped
// pipeline with its warnings and no blocks — is not an error here.
type ErrorKind string

const (
	// KindInvalid is a request that is not well formed: an empty root, a
	// directory name that is not a single name, or an entry point that is
	// empty or not a relative path, or wiring refused at New.
	KindInvalid ErrorKind = "invalid"
	// KindNotAuthorized is a root the roots store does not hold, or no
	// longer holds because it was revoked.
	KindNotAuthorized ErrorKind = "notAuthorized"
	// KindRootUnavailable is a stored root that is unavailable; Reason
	// says why.
	KindRootUnavailable ErrorKind = "rootUnavailable"
	// KindNotFound is no importable directory at that location: gone, a
	// link, dot-led, or inside a root that is itself a pipeline.
	KindNotFound ErrorKind = "notFound"
	// KindAlreadyPipeline is a directory holding a pipeline.yaml: it is
	// opened as a pipeline (#48), never imported.
	KindAlreadyPipeline ErrorKind = "alreadyPipeline"
	// KindNoCandidate is a fresh detection that found supported source
	// files but no candidate entry point.
	KindNoCandidate ErrorKind = "noCandidate"
	// KindNoSupportedLanguage is a fresh detection that found no
	// supported source file.
	KindNoSupportedLanguage ErrorKind = "noSupportedLanguage"
	// KindNotCandidate is an entry point the fresh detection did not
	// offer for this directory, so nothing was parsed.
	KindNotCandidate ErrorKind = "notCandidate"
	// KindTooLarge is the entry point over 1 MiB.
	KindTooLarge ErrorKind = "tooLarge"
	// KindNotText is the entry point not UTF-8 text without a NUL.
	KindNotText ErrorKind = "notText"
	// KindUnavailable is the entry point's language with no parser
	// available here: none wired, or the program its parser runs is not
	// installed, which Sentence then says in prereq's words.
	KindUnavailable ErrorKind = "unavailable"
	// KindParseFailed is the parser harness refusing the parse: crashed,
	// timed out, output breaking the parser contract, and the like.
	KindParseFailed ErrorKind = "parseFailed"
	// KindIO is anything else before the import could run.
	KindIO ErrorKind = "io"
)

// Error is the one failure this package reports for an import that never
// ran. It carries a kind, the root's reason for a rootUnavailable and the
// missing program's own sentence for an unavailable whose program prereq
// could name — never a path beyond the location and entry point asked
// for, never file bytes and never an underlying error's text, so httpapi
// can answer it as it is.
type Error struct {
	Kind ErrorKind
	// Reason is why the root is unavailable, set with KindRootUnavailable.
	Reason projectfs.ErrorKind
	// Sentence is the unavailable program's own fixed sentence, set with
	// KindUnavailable when prereq names the program not installed.
	Sentence string
}

func (e *Error) Error() string {
	out := "import: " + string(e.Kind)
	if e.Reason != "" {
		out += " (" + string(e.Reason) + ")"
	}
	return out
}

// KindOf is the kind of an *Error, "" for anything else.
func KindOf(err error) ErrorKind {
	var fault *Error
	if errors.As(err, &fault) && fault != nil {
		return fault.Kind
	}
	return ""
}
