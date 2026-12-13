package generated

import (
	"errors"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// ErrorKind says why a preview or resolve never ran. The values are
// schema/generated.schema.json's GeneratedErrorKind. A request that ran —
// including one whose choices were stale, unknown, duplicated or asked
// for the wrong verb — is not an error here: it answers the resolve's
// report.
type ErrorKind string

const (
	// KindInvalid is a request that is not well formed: an empty root, a
	// directory name that is not a single name, or wiring refused at New.
	KindInvalid ErrorKind = "invalid"
	// KindNotAuthorized is a root the roots store does not hold, or no
	// longer holds because it was revoked.
	KindNotAuthorized ErrorKind = "notAuthorized"
	// KindRootUnavailable is a stored root that is unavailable; Reason
	// says why.
	KindRootUnavailable ErrorKind = "rootUnavailable"
	// KindNotFound is no listed pipeline at that location.
	KindNotFound ErrorKind = "notFound"
	// KindUnreadable is a pipeline.yaml that did not load, or generated/,
	// its manifest or the tree under it that could not be read.
	KindUnreadable ErrorKind = "unreadable"
	// KindUnavailable is a pipeline language with no wired generator;
	// nothing is shown or written.
	KindUnavailable ErrorKind = "unavailable"
	// KindChanged is a resolve whose pipelineSha256 is not the current
	// pipeline.yaml's hash; nothing was written.
	KindChanged ErrorKind = "changed"
	// KindGenerator is the generator failing or returning paths it may
	// not write, before anything was shown or written.
	KindGenerator ErrorKind = "generator"
	// KindIO is a guard or filesystem refusal before a report exists, or
	// anything else.
	KindIO ErrorKind = "io"
)

// Error is the one failure this package reports for a request that never
// ran. It carries a kind and, for a rootUnavailable, the root's reason —
// never a path beyond the location asked for and never an underlying
// error's text, so httpapi can answer it as it is.
type Error struct {
	Kind ErrorKind
	// Reason is why the root is unavailable, set with KindRootUnavailable.
	Reason projectfs.ErrorKind
}

func (e *Error) Error() string {
	out := "generated files: " + string(e.Kind)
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
