package httpapi

import (
	"errors"
	"net/http"

	"github.com/zssvaidar/kpv/agent/internal/catalog"
)

// The pipeline files endpoint (#91): list one directory inside a listed
// pipeline's directory, beside the source file endpoints (sources.go) and
// through the same *catalog.Catalog, so #15's file tree can show only paths
// the agent listed. Registered by newHandler beside them, inside the same
// wrap, for the reason directoriesPattern gives. Every shape it takes and
// answers is generated from schema/source.schema.json.
const sourceFilesPattern = "GET /api/pipelines/files"

// sourceFilesFailure is the whole of a failed files request's answer: a
// status, a kind and a fixed sentence.
type sourceFilesFailure struct {
	status  int
	message string
}

// sourceFilesFailures is what each kind answers. Nothing from an underlying
// error is passed on, and no path.
var sourceFilesFailures = map[SourceFilesErrorKind]sourceFilesFailure{
	SourceFilesErrorKindInvalid: {http.StatusBadRequest,
		"name a listed root, its pipeline directory and, if any, a relative directory path inside it to list"},
	SourceFilesErrorKindNotAuthorized: {http.StatusForbidden,
		"this is not an authorized project directory"},
	SourceFilesErrorKindRootUnavailable: {http.StatusConflict,
		"this project directory is unavailable"},
	SourceFilesErrorKindNotFound: {http.StatusNotFound,
		"there is no such pipeline, or no such directory in it"},
	SourceFilesErrorKindNotDirectory: {http.StatusConflict,
		"this path is not a directory"},
	SourceFilesErrorKindLink: {http.StatusConflict,
		"a symbolic link on the way to this directory, or the directory itself, is never followed"},
	SourceFilesErrorKindChanged: {http.StatusConflict,
		"a directory on the path changed while it was being opened"},
	SourceFilesErrorKindUnreadable: {http.StatusUnprocessableEntity,
		"the agent may not read or search this directory or a directory on its path"},
	SourceFilesErrorKindIo: {http.StatusInternalServerError,
		"the directory could not be read"},
}

// sourceFilesRoute answers GET /api/pipelines/files?root=...&directory=...&path=...
func (g *guard) sourceFilesRoute() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if g.pipelines == nil {
			reject(w)
			return
		}
		location, path, ok := readSourceFilesQuery(r)
		if !ok {
			writeSourceFilesError(w, &catalog.Error{Kind: catalog.KindInvalid})
			return
		}
		listing, err := g.pipelines.ListSourceFiles(location, path)
		if err != nil {
			g.logger.Debug("a pipeline directory was not listed", "kind", string(catalog.KindOf(err)))
			writeSourceFilesError(w, err)
			return
		}
		writeJSONStatus(w, http.StatusOK, sourceFilesOf(listing))
	}
}

// readSourceFilesQuery reads the files route's query: root once, directory
// at most once and not empty, path at most once and not empty when present,
// and nothing else but the token the guard reads. path is absent for the
// pipeline directory itself. catalog.ListSourceFiles checks the path.
func readSourceFilesQuery(r *http.Request) (catalog.Location, string, bool) {
	query := r.URL.Query()
	for name := range query {
		if name != rootParameter && name != directoryParameter && name != pathParameter && name != tokenParameter {
			return catalog.Location{}, "", false
		}
	}
	roots, directories, paths := query[rootParameter], query[directoryParameter], query[pathParameter]
	if len(roots) != 1 || roots[0] == "" || len(directories) > 1 || len(paths) > 1 {
		return catalog.Location{}, "", false
	}
	location := catalog.Location{Root: roots[0]}
	if len(directories) == 1 {
		if directories[0] == "" {
			return catalog.Location{}, "", false
		}
		location.Directory = directories[0]
	}
	path := ""
	if len(paths) == 1 {
		if paths[0] == "" {
			return catalog.Location{}, "", false
		}
		path = paths[0]
	}
	return location, path, true
}

// sourceFilesOf turns the catalog's listing into the generated answer.
func sourceFilesOf(listing *catalog.SourceListing) SourceFiles {
	out := SourceFiles{
		Root: listing.Root, Directory: directoryOf(listing.Directory),
		Entries:   make([]SourceFileEntry, 0, len(listing.Entries)),
		Truncated: listing.Truncated, HiddenCount: listing.HiddenCount,
	}
	if listing.Path != "" {
		path := SourcePath(listing.Path)
		out.Path = &path
	}
	for _, entry := range listing.Entries {
		converted := SourceFileEntry{
			Name: entry.Name, Kind: SourceFileEntryKind(entry.Kind),
			Generated: entry.Generated, Reserved: entry.Reserved,
		}
		if entry.HasSize {
			size := int(entry.Size)
			converted.Size = &size
		}
		out.Entries = append(out.Entries, converted)
	}
	return out
}

// writeSourceFilesError answers a failed files request from the
// *catalog.Error err is: its kind's status and sentence, and the root's
// reason for rootUnavailable.
func writeSourceFilesError(w http.ResponseWriter, err error) {
	var fault *catalog.Error
	if !errors.As(err, &fault) {
		fault = &catalog.Error{Kind: catalog.KindIO}
	}
	kind := SourceFilesErrorKind(fault.Kind)
	failure, known := sourceFilesFailures[kind]
	if !known {
		kind = SourceFilesErrorKindIo
		failure = sourceFilesFailures[kind]
	}
	answer := SourceFilesError{Error: kind, Message: failure.message}
	if kind == SourceFilesErrorKindRootUnavailable {
		reason := SourceRootReason(rootReasonOf(string(fault.Reason)))
		answer.Reason = &reason
	}
	writeJSONStatus(w, failure.status, answer)
}
