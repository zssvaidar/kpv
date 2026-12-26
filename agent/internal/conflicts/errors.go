package conflicts

import (
	"errors"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// ErrorKind says why an operation of this package never ran. The values are
// schema/conflicts.schema.json's conflictErrorKind.
type ErrorKind string

const (
	// KindInvalid is a request that is not well formed, or a resolve
	// choosing keepGraph for a stage the graph holds no version of.
	KindInvalid ErrorKind = "invalid"
	// KindNotAuthorized is a root not authorized, or revoked.
	KindNotAuthorized ErrorKind = "notAuthorized"
	// KindRootUnavailable is a stored root that is unavailable; Reason says
	// why.
	KindRootUnavailable ErrorKind = "rootUnavailable"
	// KindNotFound is no listed pipeline there, no such source file, or a
	// resolve naming a stage the report holds no conflict for: there is no
	// such conflict to resolve in this pipeline.
	KindNotFound ErrorKind = "notFound"
	// KindReserved is pipeline.yaml, which is the pipeline itself and never
	// a graph source.
	KindReserved ErrorKind = "reserved"
	// KindGenerated is a path under generated/, which belongs to the tool.
	KindGenerated ErrorKind = "generated"
	// KindLink is a symbolic link on the way to the file or at it.
	KindLink ErrorKind = "link"
	// KindChanged is a directory on the way swapped while it was pinned.
	KindChanged ErrorKind = "changed"
	// KindNotRegularFile is a path naming something that is not a file.
	KindNotRegularFile ErrorKind = "notRegularFile"
	// KindTooLarge is a source file over 1 MiB.
	KindTooLarge ErrorKind = "tooLarge"
	// KindNotText is a source file that is not UTF-8 or holds a NUL.
	KindNotText ErrorKind = "notText"
	// KindUnreadable is a pipeline.yaml that does not load (the catalog's
	// own unreadable, which no conflict check can judge past), or a source
	// file or a directory on its path the agent may not read.
	KindUnreadable ErrorKind = "unreadable"
	// KindUnavailable is a pipeline whose language has no parser available
	// here, so nothing could be parsed.
	KindUnavailable ErrorKind = "unavailable"
	// KindConflict is an unresolved conflict blocking an apply; the gate in
	// internal/httpapi answers it with the report.
	KindConflict ErrorKind = "conflict"
	// KindIO is anything else.
	KindIO ErrorKind = "io"
)

// Error is the one failure this package reports: a kind, and the root's
// reason when the root is unavailable. It never carries an underlying
// error's text, a path or file bytes.
type Error struct {
	Kind ErrorKind
	// Reason is why the root is unavailable, with KindRootUnavailable.
	Reason projectfs.ErrorKind
}

func (e *Error) Error() string {
	out := "conflicts: " + string(e.Kind)
	if e.Reason != "" {
		out += " (" + string(e.Reason) + ")"
	}
	return out
}

// KindOf is the kind of a *Error, "" for anything else.
func KindOf(err error) ErrorKind {
	var fault *Error
	if errors.As(err, &fault) && fault != nil {
		return fault.Kind
	}
	return ""
}

// fromCatalog is err as this package's *Error: its own passed through, a
// catalog kind kept by name, anything else KindIO.
func fromCatalog(err error) *Error {
	var own *Error
	if errors.As(err, &own) {
		return own
	}
	var fault *catalog.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	switch kind := ErrorKind(fault.Kind); kind {
	case KindInvalid, KindNotAuthorized, KindNotFound, KindReserved, KindGenerated,
		KindLink, KindChanged, KindNotRegularFile, KindTooLarge, KindNotText, KindUnreadable:
		return &Error{Kind: kind}
	case KindRootUnavailable:
		return &Error{Kind: kind, Reason: fault.Reason}
	}
	if fault.Kind == catalog.KindRootIsPipeline {
		// An import's directory became a pipeline after it was opened.
		return &Error{Kind: KindChanged}
	}
	return &Error{Kind: KindIO}
}
