package codegen

import (
	"bytes"
	"context"
	"sort"
	"unicode/utf8"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// maxPreviewTextBytes caps one side (disk or generated) of a preview text:
// above it the file is shown by status and hash only, never by its bytes.
// It is the 1 MiB the agent reads a pipeline.yaml or a source file by
// (catalog.MaxFileSize, which this package does not import), as a local
// const for the same reason.
const maxPreviewTextBytes = 1 << 20

// PreviewFile is one file a regeneration will not overwrite or delete on
// its own, as the locked examination found it. It is the show surface for
// Resolve's choices (#70, slice 2): the status says which choice, if any,
// the file offers, and ExpectedSHA256 is the hash a discard or delete
// carries back.
type PreviewFile struct {
	// Path is relative to generated/, as the generator or the manifest
	// wrote it.
	Path string
	// Status is the examination's verdict: modified, unowned, orphaned,
	// notRegularFile, blocked or failed. No other status is previewed,
	// because no decision is needed anywhere else.
	Status Status
	// ExpectedSHA256 is the SHA-256 of the exact bytes on disk, computed
	// in the examination that produced this file, for a regular file
	// present at Path (modified, unowned, orphaned-regular). It is not
	// the manifest's hash and not the generated hash: it is the source
	// of truth Resolve re-checks at examination and again at the write
	// or delete. "" when no regular file is there to hash.
	ExpectedSHA256 string `json:",omitempty"`
	// DiskText is the file's exact bytes on disk as text, and
	// GeneratedText what a regeneration would write in their place.
	// Both are set exactly when both sides are text-eligible (at most
	// maxPreviewTextBytes, valid UTF-8, no NUL), which is the discard
	// case: what will be lost beside what replaces it, and the only
	// case a preview offers a discard for. An orphaned file carries
	// DiskText alone when its disk side is eligible, because nothing
	// would be generated at its path. A file that is not regular, or
	// whose either side is ineligible, carries neither.
	DiskText      *string `json:",omitempty"`
	GeneratedText *string `json:",omitempty"`
	// Reason and Kind are carried from the examination: the directory
	// refusal for a blocked file, the guard's kind for a failed one.
	Reason Reason              `json:",omitempty"`
	Kind   projectfs.ErrorKind `json:",omitempty"`
}

// Preview runs the generators on model and examines their outputs against
// generated/ and its manifest exactly as Run does — same per-directory
// lock, same pinned tree — and answers only the conflicts: the files a
// regeneration will not overwrite or delete on its own, sorted by path
// (#70, slice 2). It writes nothing: no files, no directories, no
// manifest, not even a temporary's removal.
//
// Each file's ExpectedSHA256 is hashed from the disk bytes the examination
// read, and its texts are those same bytes, so the hashes and texts a
// caller acts on are the ones that were true when the status was decided,
// not a later re-read outside the pin. The failures are the same *Error a
// Run reports before writing anything: a generator error or refused
// output paths, generated/ a link or not a directory, a manifest that
// cannot be read, parsed or understood, or the guard refusing the tree.
func Preview(ctx context.Context, dir projectfs.Path, model *pipeline.Pipeline, generators ...Generator) ([]PreviewFile, error) {
	if model == nil {
		return nil, &Error{Problem: Problem{Kind: ProblemInvalidModel}}
	}

	unlock, err := lockDirectory(ctx, dir.Real())
	if err != nil {
		return nil, &Error{Problem: Problem{Kind: ProblemInterrupted}, Err: err}
	}
	defer unlock()

	var outputs []File
	for _, generator := range generators {
		files, err := generator.Generate(model)
		if err != nil {
			return nil, &Error{Problem: Problem{Kind: ProblemGeneratorFailed, Generator: generator.Name()}, Err: err}
		}
		outputs = append(outputs, copyFiles(files)...)
	}
	paths := make([]string, len(outputs))
	for i, file := range outputs {
		paths[i] = file.Path
	}
	if refused := checkSet(paths); len(refused) > 0 {
		return nil, &Error{Problem: Problem{Kind: ProblemInvalidOutput}}
	}
	sort.Slice(outputs, func(i, j int) bool { return outputs[i].Path < outputs[j].Path })

	t, problem := openTree(dir)
	if problem != nil {
		return nil, problem
	}
	defer t.close()
	previous, problem := t.readManifest()
	if problem != nil {
		return nil, problem
	}

	files := []PreviewFile{}
	emitted := map[string]bool{}
	for _, file := range outputs {
		emitted[file.Path] = true
		report, state := t.examineState(file, entryFor(previous, file.Path))
		if !report.Status.conflict() {
			continue
		}
		previewed := PreviewFile{
			Path:   file.Path,
			Status: report.Status,
			Reason: report.Reason,
			Kind:   report.Kind,
		}
		if state.regular {
			previewed.ExpectedSHA256 = hashOf(state.content)
			if textEligible(state.content) && textEligible(file.Content) {
				previewed.DiskText = textOf(state.content)
				previewed.GeneratedText = textOf(file.Content)
			}
		}
		files = append(files, previewed)
	}
	for _, path := range sortedPaths(previous) {
		if emitted[path] {
			continue
		}
		orphan, present := t.lookForOrphan(path)
		if !present {
			continue
		}
		previewed := PreviewFile{Path: path, Status: StatusOrphaned, Kind: orphan.Kind}
		state := t.lookAtFile(path)
		switch {
		case state.absent:
			// Gone between the two looks under the lock: not shown,
			// as an orphan already gone is not reported by a run.
			continue
		case state.regular:
			previewed.ExpectedSHA256 = hashOf(state.content)
			if textEligible(state.content) {
				previewed.DiskText = textOf(state.content)
			}
		case state.report.Status == StatusFailed:
			previewed.Kind = state.report.Kind
		case state.report.Status == StatusBlocked:
			previewed.Reason = state.report.Reason
		}
		files = append(files, previewed)
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// textEligible reports whether data may be shown as text in a preview:
// at most maxPreviewTextBytes, valid UTF-8, and no NUL — the limits the
// source routes read and write by (#87).
func textEligible(data []byte) bool {
	return len(data) <= maxPreviewTextBytes && utf8.Valid(data) && bytes.IndexByte(data, 0) < 0
}

func textOf(data []byte) *string {
	text := string(data)
	return &text
}
