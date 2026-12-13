package catalog

import (
	"errors"
	"io"
	"io/fs"
	"strings"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// Saving an opened pipeline's edits back to its pipeline.yaml (#78).
//
// A save is the user's own write of a file they opened, so it goes straight
// to pipeline.yaml (internal/workcopy/CLAUDE.md says which writes are staged
// instead), and it says what it replaces: the SHA-256 Open answered. The file
// is read again through the pinned pipeline directory and written only when
// it still has that hash, so a pipeline.yaml changed on disk since it was
// opened is never written over without the person being told.

// temporaryPrefix is the start of the name projectfs.Path.WriteAtomically
// gives the temporary file it writes pipeline.yaml through, before it renames
// it. A leftover is only possible where the cleanup itself could not run (a
// SIGKILL, or a directory that cannot be written), so the previous
// pipeline.yaml is intact and a leftover is untidiness, not a lost file; the
// next save sweeps them (sweepTemporaries).
const temporaryPrefix = "." + FileName + ".tmp-"

// SaveRequest is a save of one opened pipeline's pipeline.yaml.
type SaveRequest struct {
	Location
	// Pipeline is the pipeline to write, as a JSON document. It is validated
	// against the pipeline schema and rendered by internal/pipeline before
	// anything on disk is touched.
	Pipeline []byte
	// ExpectedSHA256 is the hash Open answered for the bytes of
	// pipeline.yaml, or the one the last save answered. A file that no longer
	// has it is KindChanged, with the hash it has now in Error.SHA256, and
	// nothing is written.
	ExpectedSHA256 string
}

// Save writes the pipeline in request to the pipeline.yaml of the pipeline at
// request.Location and answers the SHA-256 of the bytes written, which the
// next save sends as its ExpectedSHA256.
//
// Nothing on disk is touched before the pipeline is known to be writable: a
// request that is not well formed, or a pipeline the pipeline schema refuses,
// is KindInvalid (with the schema's problems where that is why), and one
// whose rendered pipeline.yaml would be over MaxFileSize is KindTooLarge, so
// a save never writes a file the list would then call tooLarge.
//
// The pipeline is then found as Open finds it, through the pinned root and
// the pinned pipeline directory: a root that is not stored or was revoked is
// KindNotAuthorized, an unavailable one KindRootUnavailable, a directory the
// list would not show or one without pipeline.yaml KindNotFound, a directory
// that is a link KindLink and one that cannot be searched KindUnreadable. The
// file is read again by its single name through that pin; one that cannot be
// read at all (a link, a directory, a FIFO, a file over MaxFileSize, or one
// the agent may not read) is KindUnreadable with that kind, because there is
// nothing there to compare. A file whose bytes are not the ones Open answered
// is KindChanged with the hash it has now, whether it was hand-edited into
// something valid or into something that no longer parses, and nothing is
// written.
//
// The write itself is Path.WriteAtomically by the single name pipeline.yaml
// in the pinned directory (0644 for a file that is not there; an existing one
// keeps its mode), so the file is either the whole new pipeline or still the
// previous one. The root is asked about once more right before it, as
// internal/workcopy's apply does.
//
// Saves are serialized by Catalog.source, the lock WriteSource and WithFiles
// take, so a save never interleaves with a source write or with an apply of
// staged changes: a second save with the same expected hash sees the first's
// bytes and is KindChanged.
func (c *Catalog) Save(request SaveRequest) (string, error) {
	sum, err := c.save(request)
	if err != nil {
		c.logger.Info("a pipeline was not saved", "kind", string(KindOf(err)))
		return "", err
	}
	c.logger.Info("a pipeline was saved")
	return sum, nil
}

func (c *Catalog) save(request SaveRequest) (string, error) {
	if !validLocation(request.Location) || request.ExpectedSHA256 == "" {
		return "", &Error{Kind: KindInvalid}
	}
	data, err := renderJSON(request.Pipeline)
	if err != nil {
		return "", err
	}
	if len(data) > MaxFileSize {
		return "", &Error{Kind: KindTooLarge}
	}

	c.source.Lock()
	defer c.source.Unlock()

	dir, release, err := c.pinPipelineDirectory(request.Location)
	if err != nil {
		return "", err
	}
	defer release()

	current, problem, _, err := readBytesIn(dir, c.hook.beforePipelineOpen)
	switch {
	case errors.Is(err, errNoPipeline):
		return "", c.notFoundUnlessRootGone(request.Root)
	case err != nil:
		return "", c.rootFault(request.Root, projectfs.KindOf(err))
	case problem != nil:
		return "", &Error{Kind: KindUnreadable, Unreadable: problem}
	}
	if now := digest(current); now != request.ExpectedSHA256 {
		return "", &Error{Kind: KindChanged, SHA256: now}
	}
	if fault := c.rootStatus(request.Root); fault != nil {
		return "", fault
	}
	if err := writeIn(dir, data); err != nil {
		return "", err
	}
	c.sweepTemporaries(dir)
	return digest(data), nil
}

// renderJSON validates a pipeline given as JSON and renders it as the bytes
// of a pipeline.yaml. A document that is not a valid pipeline is KindInvalid
// with the schema's problems, in the one order sortProblems gives, so the
// same pipeline is refused the same way every time.
func renderJSON(document []byte) ([]byte, error) {
	if len(document) == 0 {
		return nil, &Error{Kind: KindInvalid}
	}
	model, _, err := pipeline.Parse(document)
	if err != nil {
		var problems pipeline.ValidationErrors
		if errors.As(err, &problems) && len(problems) > 0 {
			return nil, &Error{Kind: KindInvalid, Problems: schemaProblems(nil, problems)}
		}
		return nil, &Error{Kind: KindInvalid}
	}
	return render(model)
}

// sweepTemporaries removes every leftover temporary file of a pipeline.yaml
// write in the pinned pipeline directory dir: a regular file whose name
// starts with temporaryPrefix. It runs after a save wrote, so the save's own
// temporary has already been renamed away.
//
// Only a regular file is removed, and only by its single name through the
// pin: a directory, a link or anything else of that name is left exactly as
// it is, and so is every other name, pipeline.yaml included. At most
// projectfs.MaxListing entries are examined, as the list examines a root's,
// so a directory with more than that has the rest swept by a later save. A
// failure to list or to remove is logged by count and does not fail the save,
// which has already written. The list, an open and a create never remove
// anything.
func (c *Catalog) sweepTemporaries(dir projectfs.Path) {
	opened, err := dir.Open()
	if err != nil {
		c.logger.Debug("a pipeline directory's temporary files were not swept", "kind", string(projectfs.KindOf(err)))
		return
	}
	entries, err := opened.ReadDir(projectfs.MaxListing)
	_ = opened.Close()
	if err != nil && !errors.Is(err, io.EOF) {
		c.logger.Debug("a pipeline directory's temporary files were not swept", "kind", string(projectfs.KindOf(err)))
		return
	}
	swept, failed := 0, 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), temporaryPrefix) {
			continue
		}
		file, err := dir.Join(entry.Name())
		if err != nil {
			failed++
			continue
		}
		// Described through the pin, never followed: a link, a directory or
		// anything else of that name is left alone.
		info, err := file.Lstat()
		if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
			continue
		}
		if err := file.Remove(); err != nil {
			failed++
			continue
		}
		swept++
	}
	if swept > 0 || failed > 0 {
		c.logger.Debug("stale pipeline.yaml temporary files", "swept", swept, "failed", failed)
	}
}
