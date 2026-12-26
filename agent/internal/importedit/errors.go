package importedit

import (
	"encoding/json"
	"errors"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/importer"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
	"github.com/zssvaidar/kpv/agent/internal/writeback"
)

// ErrorKind says why a graph or an edit was not answered. The values are
// schema/import.schema.json's importEditErrorKind, and conflict, which the
// route answers as the conflicts schema's ConflictError.
type ErrorKind string

// Every importer kind, and the kinds of an edit.
const (
	KindInvalid             = ErrorKind(importer.KindInvalid)
	KindNotAuthorized       = ErrorKind(importer.KindNotAuthorized)
	KindRootUnavailable     = ErrorKind(importer.KindRootUnavailable)
	KindNotFound            = ErrorKind(importer.KindNotFound)
	KindAlreadyPipeline     = ErrorKind(importer.KindAlreadyPipeline)
	KindNoCandidate         = ErrorKind(importer.KindNoCandidate)
	KindNoSupportedLanguage = ErrorKind(importer.KindNoSupportedLanguage)
	KindNotCandidate        = ErrorKind(importer.KindNotCandidate)
	KindTooLarge            = ErrorKind(importer.KindTooLarge)
	KindNotText             = ErrorKind(importer.KindNotText)
	KindUnavailable         = ErrorKind(importer.KindUnavailable)
	KindParseFailed         = ErrorKind(importer.KindParseFailed)
	KindIO                  = ErrorKind(importer.KindIO)

	// KindChanged is a text that is no longer the one the edit was made
	// on: another SHA-256 than the request's, a staged text derived from a
	// project file that changed since, or a file that changed while it was
	// staged.
	KindChanged ErrorKind = "changed"
	// KindConflict is a file whose conflict report stops the edit: it does
	// not parse as it is, or it has an unresolved conflict. Report says
	// which.
	KindConflict ErrorKind = "conflict"
	// KindRefused is an edit the write-back does not write; Refusal says
	// why.
	KindRefused ErrorKind = "refused"
	// KindLink is a symbolic link on the way to the file or at it.
	KindLink ErrorKind = "link"
	// KindGenerated is a path under generated/, which belongs to the tool.
	KindGenerated ErrorKind = "generated"
	// KindReserved is a path the catalog reserves.
	KindReserved ErrorKind = "reserved"
	// KindNotRegularFile is a path naming something that is not a file.
	KindNotRegularFile ErrorKind = "notRegularFile"
	// KindUnreadable is a file or directory the agent may not read.
	KindUnreadable ErrorKind = "unreadable"
	// KindTooMany is a working copy that would stage more than
	// workcopy.MaxFiles files.
	KindTooMany ErrorKind = "tooMany"
)

// kinds is every kind of this package, which an error of another package
// keeps by name.
var kinds = map[ErrorKind]bool{
	KindInvalid: true, KindNotAuthorized: true, KindRootUnavailable: true, KindNotFound: true,
	KindAlreadyPipeline: true, KindNoCandidate: true, KindNoSupportedLanguage: true, KindNotCandidate: true,
	KindTooLarge: true, KindNotText: true, KindUnavailable: true, KindParseFailed: true, KindIO: true,
	KindChanged: true, KindConflict: true, KindRefused: true, KindLink: true, KindGenerated: true,
	KindReserved: true, KindNotRegularFile: true, KindUnreadable: true, KindTooMany: true,
}

// Error is the one failure this package reports. It never carries a path,
// file text or an underlying error's text; a refusal's own sentence is the
// write-back's, which names at most a setting or a block id.
type Error struct {
	Kind ErrorKind
	// Reason is why the root is unavailable, with KindRootUnavailable.
	Reason projectfs.ErrorKind
	// Sentence is the importer's sentence for a parser program that is not
	// installed, with KindUnavailable.
	Sentence string
	// Refusal is why the write-back refused the edit, with KindRefused.
	Refusal *Refusal
	// Report is the conflict report that stopped the edit, with
	// KindConflict.
	Report *conflicts.Report
}

// Refusal is the write-back's refusal as the route answers it: its reason,
// its own sentence, and the new text mapped as JSON when it was parsed but
// did not read back as the edit.
type Refusal struct {
	Reason       string
	Message      string
	PipelineJSON []byte
}

// refusalOf is a write-back refusal as a Refusal.
func refusalOf(refusal *writeback.Refusal) *Refusal {
	out := &Refusal{Reason: string(refusal.Reason), Message: refusal.Message}
	if refusal.Mapped != nil {
		if encoded, err := json.Marshal(refusal.Mapped); err == nil {
			out.PipelineJSON = encoded
		}
	}
	return out
}

func (e *Error) Error() string {
	out := "import edit: " + string(e.Kind)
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

// fromImporter is an importer error in this package's kinds, which are its
// own.
func fromImporter(err error) *Error {
	var fault *importer.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	return &Error{Kind: ErrorKind(fault.Kind), Reason: fault.Reason, Sentence: fault.Sentence}
}

// fromWorkcopy is a working-copy error kept by name, io for a kind this
// package does not have.
func fromWorkcopy(err error) *Error {
	var fault *workcopy.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	kind := ErrorKind(fault.Kind)
	if !kinds[kind] || kind == KindConflict || kind == KindRefused {
		return &Error{Kind: KindIO}
	}
	return &Error{Kind: kind, Reason: fault.Reason}
}

// fromConflicts is a conflicts error kept by name, io for a kind this
// package does not have.
func fromConflicts(err error) *Error {
	var fault *conflicts.Error
	if !errors.As(err, &fault) {
		return &Error{Kind: KindIO}
	}
	kind := ErrorKind(fault.Kind)
	if !kinds[kind] || kind == KindConflict {
		return &Error{Kind: KindIO}
	}
	return &Error{Kind: kind, Reason: fault.Reason}
}

// conflictsKinds are the conflicts kinds a Writer's failure keeps by name.
var conflictsKinds = map[conflicts.ErrorKind]bool{
	conflicts.KindInvalid: true, conflicts.KindNotAuthorized: true, conflicts.KindRootUnavailable: true,
	conflicts.KindNotFound: true, conflicts.KindReserved: true, conflicts.KindGenerated: true,
	conflicts.KindLink: true, conflicts.KindChanged: true, conflicts.KindNotRegularFile: true,
	conflicts.KindTooLarge: true, conflicts.KindNotText: true, conflicts.KindUnreadable: true,
	conflicts.KindUnavailable: true,
}

// toConflicts is a kind of another package as the conflicts kind of the same
// name, KindIO when conflicts has none. A pipeline directory where the
// import was is changed: it is no longer the import it was opened as.
func toConflicts(kind string, reason projectfs.ErrorKind) *conflicts.Error {
	if kind == string(catalog.KindRootIsPipeline) {
		return &conflicts.Error{Kind: conflicts.KindChanged}
	}
	own := conflicts.ErrorKind(kind)
	if !conflictsKinds[own] {
		return &conflicts.Error{Kind: conflicts.KindIO}
	}
	if own != conflicts.KindRootUnavailable {
		reason = ""
	}
	return &conflicts.Error{Kind: own, Reason: reason}
}

// catalogToConflicts is a catalog read failure as a conflicts error.
func catalogToConflicts(err error) *conflicts.Error {
	var fault *catalog.Error
	if !errors.As(err, &fault) {
		return &conflicts.Error{Kind: conflicts.KindIO}
	}
	return toConflicts(string(fault.Kind), fault.Reason)
}

// workcopyToConflicts is a staging failure as a conflicts error.
func workcopyToConflicts(err error) *conflicts.Error {
	var fault *workcopy.Error
	if !errors.As(err, &fault) {
		return &conflicts.Error{Kind: conflicts.KindIO}
	}
	return toConflicts(string(fault.Kind), fault.Reason)
}
