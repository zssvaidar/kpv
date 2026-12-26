package httpapi

import (
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
	"github.com/zssvaidar/kpv/agent/internal/conflicts"
	"github.com/zssvaidar/kpv/agent/internal/workcopy"
)

// The working-copy endpoints (#43): list the working copies, review what is
// staged for one pipeline, apply it, restore a snapshot, discard a working
// copy and remove a snapshot. They go through the *workcopy.Store in
// Options.Workcopies and are registered by newHandler beside the source
// endpoints, inside the same wrap, for the reason directoriesPattern gives.
// No route stages a change: staging is the in-process workcopy.Store.Stage
// and StageImported, which only internal/importedit calls today (#97; #77
// will call Stage), and internal/workcopy/source_test.go holds that this
// package names no staging method. The import edit route stages through
// that service, never here. Every shape is generated from
// schema/workcopy.schema.json.
//
// Apply, restore, discard and snapshot removal change state, so #58's
// relaxation does not reach them.
const (
	workcopiesListPattern   = "GET /api/workcopies"
	workcopyReviewPattern   = "GET /api/workcopies/review"
	workcopyApplyPattern    = "POST /api/workcopies/apply"
	workcopyRestorePattern  = "POST /api/workcopies/restore"
	workcopyDiscardPattern  = "POST /api/workcopies/discard"
	workcopySnapshotPattern = "DELETE /api/workcopies/snapshot"
)

// maxWorkcopyRequestBytes caps an apply, restore, discard or snapshot body:
// a root, a directory, a revision or snapshot id and the keys.
const maxWorkcopyRequestBytes = 8192

var (
	revisionPattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	snapshotIDPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}$`)
)

// workcopyFailures is what each kind answers: a status and a fixed sentence,
// nothing from an underlying error and no path.
var workcopyFailures = map[WorkcopyErrorKind]sourceFailure{
	WorkcopyErrorKindInvalid: {http.StatusBadRequest,
		"name a listed root and its pipeline directory, and a revision or snapshot as the review gave it"},
	WorkcopyErrorKindUnavailable: {http.StatusServiceUnavailable,
		"the agent has no config directory, so it keeps no staged changes and applies none"},
	WorkcopyErrorKindNotAuthorized: {http.StatusForbidden,
		"this is not an authorized project directory, so nothing was written"},
	WorkcopyErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable, so nothing was written"},
	WorkcopyErrorKindNotFound: {http.StatusNotFound,
		"there is no such pipeline or snapshot"},
	WorkcopyErrorKindLink: {http.StatusConflict,
		"a symbolic link on the way to a staged file, or the file itself, is never followed, so nothing was written"},
	WorkcopyErrorKindChanged: {http.StatusConflict,
		"what is staged changed since the review was drawn, or a directory on the way changed, so nothing was written; look at the review again"},
	WorkcopyErrorKindUnreadable: {http.StatusUnprocessableEntity,
		"the agent may not read or search a staged file or a directory on its path"},
	WorkcopyErrorKindGenerated: {http.StatusForbidden,
		"files under generated/ belong to the tool and are never staged"},
	WorkcopyErrorKindReserved: {http.StatusForbidden,
		"pipeline.yaml is the pipeline itself and is never deleted, and kpv-messages.json is the saved message sets and is never staged"},
	WorkcopyErrorKindNotRegularFile: {http.StatusUnprocessableEntity,
		"a staged path names a directory, FIFO, socket or device, not a file"},
	WorkcopyErrorKindTooLarge: {http.StatusRequestEntityTooLarge,
		"a staged file is over 1 MiB"},
	WorkcopyErrorKindNotText: {http.StatusUnprocessableEntity,
		"a staged file is not UTF-8 text without NUL bytes"},
	WorkcopyErrorKindTooMany: {http.StatusUnprocessableEntity,
		"more than 32 files would be staged"},
	WorkcopyErrorKindDrift: {http.StatusConflict,
		"some project files are not what was staged from, so nothing was written"},
	WorkcopyErrorKindSnapshot: {http.StatusInternalServerError,
		"the snapshot could not be written, so nothing in the project was"},
	WorkcopyErrorKindIo: {http.StatusInternalServerError,
		"the staged changes could not be read or written"},
}

// workcopiesListRoute answers GET /api/workcopies.
func (g *guard) workcopiesListRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if g.workcopies == nil {
			reject(w)
			return
		}
		list, err := g.workcopies.List()
		if err != nil {
			writeWorkcopyError(w, err)
			return
		}
		answer := WorkcopyList{Copies: []WorkcopySummary{}, Unreadable: list.Unreadable}
		for _, copy := range list.Copies {
			summary := WorkcopySummary{
				Root: copy.Root, Directory: directoryOf(copy.Directory), Revision: WorkcopyRevision(copy.Revision),
				Files: copy.Files, Available: copy.Available,
			}
			if !copy.Available {
				reason := workcopyKindOf(copy.Reason)
				summary.Reason = &reason
				if reason == WorkcopyErrorKindRootUnavailable {
					root := WorkcopyRootReason(rootReasonOf(string(copy.RootReason)))
					summary.RootReason = &root
				}
			}
			answer.Copies = append(answer.Copies, summary)
		}
		writeJSON(w, answer)
	}
}

// workcopyReviewRoute answers GET /api/workcopies/review?root=...&directory=...
func (g *guard) workcopyReviewRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.workcopies == nil {
			reject(w)
			return
		}
		location, ok := readOpenQuery(r)
		if !ok {
			writeWorkcopyError(w, &workcopy.Error{Kind: workcopy.KindInvalid})
			return
		}
		review, err := g.workcopies.Review(location)
		if err != nil {
			g.logger.Debug("a review was not drawn", "kind", string(workcopy.KindOf(err)))
			writeWorkcopyError(w, err)
			return
		}
		answer := WorkcopyReview{
			Root: review.Root, Directory: directoryOf(review.Directory), Files: []WorkcopyFile{},
			Unreadable: review.Unreadable, Snapshots: []WorkcopySnapshot{},
		}
		if review.Revision != "" {
			revision := WorkcopyRevision(review.Revision)
			answer.Revision = &revision
		}
		for _, file := range review.Files {
			entry := WorkcopyFile{Path: WorkcopyPath(file.Path), Change: WorkcopyChange(file.Change), State: WorkcopyState(file.State)}
			if file.State == workcopy.Ready {
				if file.Change != workcopy.Added {
					text := string(file.Base)
					entry.BaseText = &text
				}
				if file.Change != workcopy.Deleted {
					text := string(file.Staged)
					entry.StagedText = &text
				}
			}
			answer.Files = append(answer.Files, entry)
		}
		for _, snapshot := range review.Snapshots {
			paths := make([]WorkcopyPath, 0, len(snapshot.Paths))
			for _, path := range snapshot.Paths {
				paths = append(paths, WorkcopyPath(path))
			}
			answer.Snapshots = append(answer.Snapshots, WorkcopySnapshot{
				ID: WorkcopySnapshotID(snapshot.ID), Taken: snapshot.Taken.UTC().Truncate(time.Second), Paths: paths,
			})
		}
		writeJSON(w, answer)
	}
}

// workcopyApplyRoute answers POST /api/workcopies/apply.
func (g *guard) workcopyApplyRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.workcopies == nil {
			reject(w)
			return
		}
		location, revision, ok := readWorkcopyRequest(w, r, "revision", revisionPattern)
		if !ok {
			writeWorkcopyError(w, &workcopy.Error{Kind: workcopy.KindInvalid})
			return
		}
		// The conflict gate (#44): the third detection trigger. Every file
		// tracked for this pipeline is reparsed, remapped and compared
		// (conflicts.Precheck, which takes no update: an apply that goes
		// through shows nobody the report, so the next query reports and
		// takes it) before workcopy.Apply is called at all, so the race
		// window between a staged edit and an external one is closed with a
		// stage-level snapshot compare, as #43's own file-level drift check
		// closes it at file level. An unresolved conflict is the ConflictError kind
		// conflict (409) with the report, and nothing is written; the gate
		// is pipeline-scoped because an apply is atomic per working copy.
		// #43's own KindDrift remains its own outcome when no stage report
		// explains it. A nil service gates nothing.
		//
		// The check opens the pipeline before anything else, so it is the
		// first to refuse a location; such a refusal is answered as this
		// route's own (gateLocationRefusal), so a location answers one
		// shape and one sentence per kind on this route whichever check
		// saw it first.
		if g.conflicts != nil {
			blocking, err := g.conflicts.Precheck(r.Context(), location, g.stagedPaths(location))
			if err != nil {
				g.logger.Debug("an apply's conflict pre-check did not run", "kind", string(conflicts.KindOf(err)))
				if refusal := gateLocationRefusal(err); refusal != nil {
					writeWorkcopyError(w, refusal)
					return
				}
				writeConflictError(w, err)
				return
			}
			if blocking.Blocked {
				g.logger.Debug("an apply was blocked by an unresolved conflict", "kind", string(conflicts.KindConflict))
				writeConflictBlocked(w, blocking)
				return
			}
		}
		report, err := g.workcopies.Apply(location, revision)
		if err != nil {
			writeWorkcopyError(w, err)
			return
		}
		// The conflict store learns which files the apply wrote, an
		// incomplete apply's included, so an import's staged edit becomes
		// the snapshot it is compared against from now on (#97).
		if g.conflicts != nil {
			written := []string{}
			for _, file := range report.Files {
				if file.Result == workcopy.Written {
					written = append(written, file.Path)
				}
			}
			g.conflicts.Applied(location, written)
		}
		writeJSON(w, reportOf(report))
	}
}

// workcopyRestoreRoute answers POST /api/workcopies/restore.
func (g *guard) workcopyRestoreRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.workcopies == nil {
			reject(w)
			return
		}
		location, id, ok := readWorkcopyRequest(w, r, "snapshot", snapshotIDPattern)
		if !ok {
			writeWorkcopyError(w, &workcopy.Error{Kind: workcopy.KindInvalid})
			return
		}
		report, err := g.workcopies.Restore(location, id)
		if err != nil {
			writeWorkcopyError(w, err)
			return
		}
		writeJSON(w, reportOf(report))
	}
}

// workcopyDiscardRoute answers POST /api/workcopies/discard.
func (g *guard) workcopyDiscardRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.workcopies == nil {
			reject(w)
			return
		}
		location, revision, ok := readWorkcopyRequest(w, r, "revision", revisionPattern)
		if !ok {
			writeWorkcopyError(w, &workcopy.Error{Kind: workcopy.KindInvalid})
			return
		}
		count, err := g.workcopies.Discard(location, revision)
		if err != nil {
			writeWorkcopyError(w, err)
			return
		}
		writeJSON(w, WorkcopyDiscarded{Root: location.Root, Directory: directoryOf(location.Directory), Discarded: count})
	}
}

// workcopySnapshotRoute answers DELETE /api/workcopies/snapshot.
func (g *guard) workcopySnapshotRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.workcopies == nil {
			reject(w)
			return
		}
		location, id, ok := readWorkcopyRequest(w, r, "snapshot", snapshotIDPattern)
		if !ok {
			writeWorkcopyError(w, &workcopy.Error{Kind: workcopy.KindInvalid})
			return
		}
		if err := g.workcopies.RemoveSnapshot(location, id); err != nil {
			writeWorkcopyError(w, err)
			return
		}
		writeJSON(w, WorkcopySnapshotRemoved{Root: location.Root, Directory: directoryOf(location.Directory), Snapshot: WorkcopySnapshotID(id)})
	}
}

func reportOf(report *workcopy.Report) WorkcopyReport {
	answer := WorkcopyReport{
		Root: report.Root, Directory: directoryOf(report.Directory), Snapshot: WorkcopySnapshotID(report.Snapshot),
		Complete: report.Complete, Files: []WorkcopyOutcome{},
	}
	for _, file := range report.Files {
		outcome := WorkcopyOutcome{Path: WorkcopyPath(file.Path), Result: WorkcopyResult(file.Result)}
		if file.Result == workcopy.Failed {
			kind := workcopyKindOf(file.Kind)
			outcome.Kind = &kind
		}
		answer.Files = append(answer.Files, outcome)
	}
	return answer
}

// readWorkcopyRequest reads a WorkcopyRevisionRequest or a
// WorkcopySnapshotRequest body, whose third field is named field and must
// match pattern, or false for anything that is not exactly one: a
// Content-Type other than application/json, a body over
// maxWorkcopyRequestBytes or not UTF-8, anything but one JSON object of
// strings, a key that is not root, directory or field exactly, a key given
// twice, root or field missing or empty, or an empty directory. The object
// is read by readObjectFields, for the reason it gives.
func readWorkcopyRequest(w http.ResponseWriter, r *http.Request, field string, pattern *regexp.Regexp) (catalog.Location, string, bool) {
	body, ok := readJSONBody(w, r, maxWorkcopyRequestBytes)
	if !ok {
		return catalog.Location{}, "", false
	}
	sent, ok := readObjectFields(body, map[string]bool{"root": true, "directory": true, field: true})
	if !ok {
		return catalog.Location{}, "", false
	}
	fields := map[string]string{}
	for name, raw := range fieldsByName(sent) {
		text, isString := stringValue(raw)
		if !isString {
			return catalog.Location{}, "", false
		}
		fields[name] = text
	}
	root, directory, value := fields["root"], fields["directory"], fields[field]
	_, hasDirectory := fields["directory"]
	if root == "" || (hasDirectory && directory == "") || !pattern.MatchString(value) {
		return catalog.Location{}, "", false
	}
	return catalog.Location{Root: root, Directory: directory}, value, true
}

// workcopyKindOf is a workcopy kind as the schema's, io for anything unknown.
func workcopyKindOf(kind workcopy.ErrorKind) WorkcopyErrorKind {
	if _, known := workcopyFailures[WorkcopyErrorKind(kind)]; known {
		return WorkcopyErrorKind(kind)
	}
	return WorkcopyErrorKindIo
}

// gateLocationRefusal is the conflict check's refusal of the location
// itself as the working-copy error of the same kind, or nil for anything
// else. invalid, notAuthorized, rootUnavailable and notFound are only ever
// the catalog's answer to the location in a Precheck (a tracked file that is
// gone is a finding, not an error), and they are the refusals
// workcopy.Apply would have answered for the same location, so the apply
// route keeps its own words for them. Every other kind the check answers is
// about the source it reads or the parser, and stays a ConflictError.
func gateLocationRefusal(err error) *workcopy.Error {
	var fault *conflicts.Error
	if !errors.As(err, &fault) || fault == nil {
		return nil
	}
	switch fault.Kind {
	case conflicts.KindInvalid:
		return &workcopy.Error{Kind: workcopy.KindInvalid}
	case conflicts.KindNotAuthorized:
		return &workcopy.Error{Kind: workcopy.KindNotAuthorized}
	case conflicts.KindNotFound:
		return &workcopy.Error{Kind: workcopy.KindNotFound}
	case conflicts.KindRootUnavailable:
		return &workcopy.Error{Kind: workcopy.KindRootUnavailable, Reason: fault.Reason}
	}
	return nil
}

// writeWorkcopyError answers a failed working-copy request from the
// *workcopy.Error err is: its kind's status and sentence, the root's reason
// for rootUnavailable, and every drifted file for drift.
func writeWorkcopyError(w http.ResponseWriter, err error) {
	var fault *workcopy.Error
	if !errors.As(err, &fault) {
		fault = &workcopy.Error{Kind: workcopy.KindIO}
	}
	kind := workcopyKindOf(fault.Kind)
	failure := workcopyFailures[kind]
	answer := WorkcopyError{Error: kind, Message: failure.message}
	switch kind {
	case WorkcopyErrorKindRootUnavailable:
		reason := WorkcopyRootReason(rootReasonOf(string(fault.Reason)))
		answer.Reason = &reason
	case WorkcopyErrorKindDrift:
		for _, drift := range fault.Drift {
			answer.Drift = append(answer.Drift, WorkcopyDrift{Path: WorkcopyPath(drift.Path), Now: WorkcopyState(drift.Now)})
		}
		if len(answer.Drift) == 0 {
			kind = WorkcopyErrorKindIo
			answer = WorkcopyError{Error: kind, Message: workcopyFailures[kind].message}
			failure = workcopyFailures[kind]
		}
	}
	writeJSONStatus(w, failure.status, answer)
}
