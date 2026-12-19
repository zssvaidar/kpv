package replay

import (
	"errors"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// ErrorKind says why a replay never ran. The values are
// schema/replay.schema.json's ReplayErrorKind. A replay that ran is not an
// error here, whatever its messages say: a message that failed, was
// filtered, timed out or was not run comes back in the result.
type ErrorKind string

const (
	// KindInvalid is a request that is not well formed: an empty root, a
	// directory name that is not a single name, more messages than the
	// cap, a payload over the per-message cap, or wiring refused at New.
	KindInvalid ErrorKind = "invalid"
	// KindNotAuthorized is a root the roots store does not hold, or no
	// longer holds because it was revoked.
	KindNotAuthorized ErrorKind = "notAuthorized"
	// KindRootUnavailable is a stored root that is unavailable; Reason
	// says why.
	KindRootUnavailable ErrorKind = "rootUnavailable"
	// KindNotFound is no listed pipeline at that location.
	KindNotFound ErrorKind = "notFound"
	// KindUnreadable is a pipeline.yaml that did not load.
	KindUnreadable ErrorKind = "unreadable"
	// KindBusy is as many replays as this agent runs at once already
	// running. Replay has its own bound and shares none with deploy, so a
	// long replay never makes a deploy busy and no deploy makes a replay
	// busy.
	KindBusy ErrorKind = "busy"
	// KindIO is anything else before a result exists.
	KindIO ErrorKind = "io"
)

// Error is the one failure this package reports for a replay that never
// ran. It carries a kind and the root's reason for a rootUnavailable —
// never a path beyond the location asked for, never a message value and
// never an underlying error's text, so httpapi can answer it as it is.
type Error struct {
	Kind ErrorKind
	// Reason is why the root is unavailable, set with KindRootUnavailable.
	Reason projectfs.ErrorKind
}

func (e *Error) Error() string {
	out := "replay: " + string(e.Kind)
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

// fromCatalog maps an open failure onto this package's kinds, as deploy's
// own mapping does: the location kinds carry over by name and the root's
// reason rides with rootUnavailable. Anything else is io.
func fromCatalog(err error) *Error {
	var fault *catalog.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	switch ErrorKind(fault.Kind) {
	case KindInvalid, KindNotAuthorized, KindNotFound, KindUnreadable, KindIO:
		return &Error{Kind: ErrorKind(fault.Kind)}
	case KindRootUnavailable:
		return &Error{Kind: KindRootUnavailable, Reason: fault.Reason}
	}
	return &Error{Kind: KindIO}
}
