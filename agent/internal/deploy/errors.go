package deploy

import (
	"errors"

	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// ErrorKind says why a deploy, a stop or a recreate never ran. The
// values are schema/deploy.schema.json's DeployErrorKind. An operation
// that ran — including one stopped by an environment refusal, a
// generation conflict, a failed down or a failed build — is not an error
// here: it answers the report. A stop never answers KindUnavailable,
// KindPrerequisites or KindUnsupported.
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
	// KindUnreadable is a pipeline.yaml that did not load.
	KindUnreadable ErrorKind = "unreadable"
	// KindUnavailable is a pipeline language with no wired generator;
	// nothing is generated or written.
	KindUnavailable ErrorKind = "unavailable"
	// KindPrerequisites is Docker or Compose v2 unavailable (the
	// prereq.Check finding); Sentences carries each failing entry's
	// fixed sentence. Nothing is generated or written, .env included.
	KindPrerequisites ErrorKind = "prerequisites"
	// KindBusy is a deploy, a stop or a recreate already running for
	// this pipeline (#32, slice 2; #33): one operation per location at a
	// time, and the running one is unaffected. Nothing is generated or written.
	KindBusy ErrorKind = "busy"
	// KindUnsupported is a pipeline whose networkMode is host on an agent
	// that does not run on Linux (#45): Docker's host networking shares
	// the Linux host's own network, which Docker Desktop elsewhere does not
	// give a container. Nothing is written or generated and no compose
	// runs; it never falls back to docker mode. A stop never answers it.
	KindUnsupported ErrorKind = "unsupported"
	// KindIO is a guard refusal resolving the opened directory, a wired
	// generator that is nil, or anything else before a report exists.
	KindIO ErrorKind = "io"
)

// Error is the one failure this package reports for an operation that
// never ran. It carries a kind, the root's reason for a rootUnavailable and the
// failing prereq entries' sentences for prerequisites — never a path
// beyond the location asked for, never a value and never an underlying
// error's text, so httpapi can answer it as it is.
type Error struct {
	Kind ErrorKind
	// Reason is why the root is unavailable, set with KindRootUnavailable.
	Reason projectfs.ErrorKind
	// Sentences is each unavailable prerequisite's own sentence, set
	// with KindPrerequisites, Docker before Compose.
	Sentences []string
}

func (e *Error) Error() string {
	out := "deploy: " + string(e.Kind)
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
