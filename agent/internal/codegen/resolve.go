package codegen

import (
	"context"
	"sort"

	"github.com/zssvaidar/kpv/agent/internal/pipeline"
	"github.com/zssvaidar/kpv/agent/internal/projectfs"
)

// ResolveAction is what the user chose for one conflicted file.
type ResolveAction string

const (
	// ResolveDiscard discards a modified or unowned file: what is on disk
	// is replaced with what the generators emit now.
	ResolveDiscard ResolveAction = "discard"
	// ResolveDelete deletes an orphaned file: one the manifest lists and
	// no generator emits any more.
	ResolveDelete ResolveAction = "delete"
	// ResolveKeep keeps a conflicted file exactly as it is. Leaving a
	// conflicted file out of the choices keeps it too; there is no
	// choice that acts on every file at once.
	ResolveKeep ResolveAction = "keep"
)

// Reasons a choice was not acted on. They ride on the file's report entry
// beside the status the file has now.
const (
	// ReasonInvalidChoice is a choice this operation refused as a whole:
	// its path is neither a generator output nor a manifest entry, so
	// there is nothing of the tool's at that path to act on. A file the
	// user put under generated/ itself is such a path, and is never
	// discarded or deleted here.
	ReasonInvalidChoice Reason = "invalidChoice"
	// ReasonStaleChoice is a choice whose file is no longer what the user
	// was shown: it changed on disk (its hash is not the choice's), or it
	// is no longer the kind of file the choice acts on. The file is
	// reported again in its current status and is not acted on.
	ReasonStaleChoice Reason = "staleChoice"
)

// Choice is the user's decision for one path a regeneration would not
// overwrite or delete.
type Choice struct {
	// Path is relative to generated/, as a report wrote it.
	Path string
	// Action is discard, delete or keep.
	Action ResolveAction
	// ExpectedSHA256 is the SHA-256 of the bytes on disk when the file
	// was shown to the user. Discard and delete require it, and act only
	// if the file still hashes to it when the write or delete is about
	// to happen: a file changed since it was shown is reported again
	// rather than overwritten or deleted on a stale decision. Keep
	// destroys nothing, so a mismatched hash there only marks the kept
	// file staleChoice rather than refusing the keep.
	ExpectedSHA256 string
}

// Resolve regenerates model into dir/generated/ acting on the user's
// choices for the files a plain Run would refuse (#70, slice 1).
//
// choices are per file, and a conflicted file left out is kept. Unlike
// Run, a kept or stale file does not stop the others: files with no
// conflict are written as Run writes them, valid discards are written
// and valid orphan deletes are removed, and every file left as it was
// is reported in its current status, so the next regeneration reports
// it again.
//
//   - discard applies only to a modified or unowned file, delete only
//     to an orphaned one. A not-regular file (a directory or a link
//     where a file belongs) can be neither discarded nor deleted here;
//     it stays and is reported.
//   - a choice whose file has changed since it was shown, or whose
//     action no longer applies to it, is stale: the file is reported
//     again with ReasonStaleChoice and is not acted on, whatever its
//     current status is. The hash is checked when the choice is
//     examined and again a moment before the write or delete itself,
//     through the same pinned tree Run uses — no filesystem path of
//     this package's own is added, so a directory swapped for a link
//     is never written or deleted through.
//   - a choice naming a path that is neither emitted nor in the
//     manifest, a malformed choice, or the same path chosen twice
//     refuses the whole operation (ProblemInvalidChoice) before
//     anything is written or deleted.
//
// The manifest describes what is on disk afterwards, as Run's does: a
// discarded file is recorded with its new hash, a deleted orphan is
// dropped, a kept modified file keeps its old entry and a kept orphan
// stays listed as orphaned. A choice naming an orphan that is already
// gone, or that is gone when looked at again just before its delete,
// has nothing to act on: like Run, it is dropped from the manifest
// and not reported. A discard whose file is gone at that second look
// is not written and is reported notWritten with ReasonStaleChoice,
// so it still conflicts; its previous manifest entry, if any, is
// carried as before.
//
// A failure part-way (the guard refusing, the filesystem failing, the
// context ending) stops the remaining writes and deletes, as Run does,
// and the manifest still records what landed. The error is a *Error
// whenever anything is left conflicted: ProblemConflicts when the only
// remainder is files reported again. Resolve takes the same
// per-directory lock as Run and Inspect.
func Resolve(ctx context.Context, dir projectfs.Path, model *pipeline.Pipeline, choices []Choice, generators ...Generator) (Report, error) {
	return resolve(ctx, dir, model, choices, generators, hooks{})
}

func resolve(ctx context.Context, dir projectfs.Path, model *pipeline.Pipeline, choices []Choice, generators []Generator, hook hooks) (Report, error) {
	var report Report
	stop := func(problem *Error) (Report, error) {
		sortReports(report.Files)
		report.Problem = &problem.Problem
		return report, problem
	}
	if model == nil {
		return stop(&Error{Problem: Problem{Kind: ProblemInvalidModel}})
	}
	if refused := invalidChoices(choices); len(refused) > 0 {
		for path, reason := range refused {
			report.Files = append(report.Files, FileReport{Path: path, Status: StatusRefused, Reason: reason})
		}
		return stop(&Error{Problem: Problem{Kind: ProblemInvalidChoice}})
	}
	choiceByPath := make(map[string]Choice, len(choices))
	for _, choice := range choices {
		choiceByPath[choice.Path] = choice
	}

	unlock, err := lockDirectory(ctx, dir.Real())
	if err != nil {
		return stop(&Error{Problem: Problem{Kind: ProblemInterrupted}, Err: err})
	}
	defer unlock()

	// Generate and check every path, as Run does, before looking at disk.
	var outputs []File
	for _, generator := range generators {
		files, err := generator.Generate(model)
		if err != nil {
			return stop(&Error{Problem: Problem{Kind: ProblemGeneratorFailed, Generator: generator.Name()}, Err: err})
		}
		outputs = append(outputs, copyFiles(files)...)
	}
	paths := make([]string, len(outputs))
	for i, file := range outputs {
		paths[i] = file.Path
	}
	if refused := checkSet(paths); len(refused) > 0 {
		reported := map[string]bool{}
		for _, path := range paths {
			if reported[path] {
				continue
			}
			reported[path] = true
			if reason, ok := refused[path]; ok {
				report.Files = append(report.Files, FileReport{Path: path, Status: StatusRefused, Reason: reason})
			} else {
				report.Files = append(report.Files, FileReport{Path: path, Status: StatusNotWritten})
			}
		}
		return stop(&Error{Problem: Problem{Kind: ProblemInvalidOutput}})
	}
	sort.Slice(outputs, func(i, j int) bool { return outputs[i].Path < outputs[j].Path })

	t, problem := openTree(dir)
	if problem != nil {
		return stop(problem)
	}
	defer t.close()
	previous, problem := t.readManifest()
	if problem != nil {
		return stop(problem)
	}

	// Examine every output and orphan before acting on any choice.
	emitted := make(map[string]int, len(outputs))
	planned := make([]FileReport, len(outputs))
	for i, file := range outputs {
		emitted[file.Path] = i
		planned[i] = t.examine(file, entryFor(previous, file.Path))
	}
	var orphans []FileReport
	orphanAt := map[string]int{}
	missing := map[string]bool{}
	for _, path := range sortedPaths(previous) {
		if _, ok := emitted[path]; ok {
			continue
		}
		if orphan, present := t.lookForOrphan(path); present {
			orphanAt[path] = len(orphans)
			orphans = append(orphans, orphan)
		} else {
			missing[path] = true
		}
	}

	// Classify each choice against what is there now. A choice that no
	// longer applies, or whose hash no longer matches, is stale and its
	// file is not acted on; a path that is neither emitted nor listed
	// refuses the whole operation.
	stale := map[string]bool{}
	discard := map[string]bool{}
	deleteOrphan := map[string]bool{}
	var unknown []string
	for _, choice := range choices {
		if i, ok := emitted[choice.Path]; ok {
			valid := false
			switch choice.Action {
			case ResolveDiscard:
				if planned[i].Status == StatusModified || planned[i].Status == StatusUnowned {
					if state := t.lookAtFile(choice.Path); state.regular && hashOf(state.content) == choice.ExpectedSHA256 {
						valid = true
					}
				}
			case ResolveKeep:
				valid = planned[i].Status.conflict()
				if valid && choice.ExpectedSHA256 != "" {
					if state := t.lookAtFile(choice.Path); state.regular && hashOf(state.content) != choice.ExpectedSHA256 {
						planned[i].Reason = ReasonStaleChoice
					}
				}
			}
			if valid {
				if choice.Action == ResolveDiscard {
					discard[choice.Path] = true
				}
			} else {
				stale[choice.Path] = true
				if planned[i].Reason == "" {
					planned[i].Reason = ReasonStaleChoice
				}
			}
			continue
		}
		if i, ok := orphanAt[choice.Path]; ok {
			switch choice.Action {
			case ResolveDelete:
				if state := t.lookAtFile(choice.Path); state.regular && hashOf(state.content) == choice.ExpectedSHA256 {
					deleteOrphan[choice.Path] = true
				} else {
					stale[choice.Path] = true
					orphans[i].Reason = ReasonStaleChoice
				}
			case ResolveKeep:
				// Kept: it stays on disk and in the manifest as orphaned.
				if choice.ExpectedSHA256 != "" {
					if state := t.lookAtFile(choice.Path); state.regular && hashOf(state.content) != choice.ExpectedSHA256 {
						orphans[i].Reason = ReasonStaleChoice
					}
				}
			case ResolveDiscard:
				stale[choice.Path] = true
				orphans[i].Reason = ReasonStaleChoice
			}
			continue
		}
		if missing[choice.Path] {
			// Already gone, and no longer emitted: Run drops such an
			// entry without reporting it, and so does this.
			continue
		}
		unknown = append(unknown, choice.Path)
	}
	if len(unknown) > 0 {
		for i := range planned {
			if writes(planned[i].Status) {
				planned[i].Status = StatusNotWritten
			}
		}
		report.Files = append(append(report.Files, planned...), orphans...)
		for _, path := range unknown {
			report.Files = append(report.Files, FileReport{Path: path, Status: StatusRefused, Reason: ReasonInvalidChoice})
		}
		return stop(&Error{Problem: Problem{Kind: ProblemInvalidChoice}})
	}

	// Write and delete. A stale or kept file is skipped; a failure stops
	// what is left, as in Run.
	var failure *Error
	if !t.exists {
		if err := t.createGenerated(); err != nil {
			for i := range planned {
				if writes(planned[i].Status) {
					planned[i].Status = StatusNotWritten
				}
			}
			report.Files = append(append(report.Files, planned...), orphans...)
			return stop(guardProblem(ProblemGuard, err))
		}
	}
	t.removeTemporaries(append(paths, sortedPaths(previous)...))

	for i, file := range outputs {
		path := file.Path
		if discard[path] {
			if failure != nil {
				continue
			}
			if err := ctx.Err(); err != nil {
				failure = &Error{Problem: Problem{Kind: ProblemInterrupted}, Err: err}
				continue
			}
			if hook.beforeWrite != nil {
				hook.beforeWrite(path)
			}
			// Look again, a moment before writing: the status and the
			// hash the user decided on must still be what is there.
			again := t.examine(file, entryFor(previous, path))
			switch {
			case again.Status == StatusUnchanged:
				again.Reason = ReasonStaleChoice
				planned[i] = again
				continue
			case again.Status != StatusModified && again.Status != StatusUnowned:
				planned[i] = again
				if again.Status == StatusFailed {
					failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: again.Kind}}
					continue
				}
				// A file deleted after it was shown examines as
				// Written (unowned) or Regenerated (a manifest entry
				// is present), but nothing was written here: report
				// it notWritten, like the other stale outcomes, so
				// it still conflicts.
				if again.Status == StatusWritten || again.Status == StatusRegenerated {
					if state := t.lookAtFile(path); state.absent {
						planned[i] = FileReport{Path: path, Status: StatusNotWritten, Reason: ReasonStaleChoice}
						continue
					}
				}
				if again.Reason == "" {
					planned[i].Reason = ReasonStaleChoice
				}
				continue
			}
			if state := t.lookAtFile(path); !state.regular || hashOf(state.content) != choiceByPath[path].ExpectedSHA256 {
				planned[i] = again
				planned[i].Reason = ReasonStaleChoice
				continue
			}
			if blocked := t.makeDirectories(path); blocked != nil {
				planned[i] = *blocked
				failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: blocked.Kind}}
				if blocked.Status == StatusBlocked {
					failure.Problem.Kind = ProblemConflicts
				}
				continue
			}
			if err := t.writeFile(path, file.Content); err != nil {
				planned[i] = FileReport{Path: path, Status: StatusFailed, Kind: kindOf(err)}
				failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: kindOf(err)}, Err: err}
				continue
			}
			planned[i] = FileReport{Path: path, Status: StatusDiscarded}
			continue
		}
		if stale[path] {
			if writes(planned[i].Status) {
				planned[i].Status = StatusNotWritten
			}
			continue
		}
		if !writes(planned[i].Status) {
			continue
		}
		if failure != nil {
			planned[i].Status = StatusNotWritten
			continue
		}
		if err := ctx.Err(); err != nil {
			failure = &Error{Problem: Problem{Kind: ProblemInterrupted}, Err: err}
			planned[i].Status = StatusNotWritten
			continue
		}
		if hook.beforeWrite != nil {
			hook.beforeWrite(path)
		}
		if blocked := t.makeDirectories(path); blocked != nil {
			planned[i] = *blocked
			failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: blocked.Kind}}
			if blocked.Status == StatusBlocked {
				failure.Problem.Kind = ProblemConflicts
			}
			continue
		}
		if again := t.examine(file, entryFor(previous, path)); !writes(again.Status) {
			if again.Status == StatusUnchanged {
				planned[i] = again
				continue
			}
			planned[i] = again
			if again.Status == StatusFailed {
				failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: again.Kind}}
				continue
			}
			if again.Reason == "" {
				planned[i].Reason = ReasonChangedDuringRun
			}
			failure = &Error{Problem: Problem{Kind: ProblemConflicts}}
			continue
		}
		if err := t.writeFile(path, file.Content); err != nil {
			planned[i] = FileReport{Path: path, Status: StatusFailed, Kind: kindOf(err)}
			failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: kindOf(err)}, Err: err}
		}
	}

	deleted := map[string]bool{}
	gone := map[string]bool{}
	for _, orphan := range orphans {
		path := orphan.Path
		if !deleteOrphan[path] || failure != nil {
			continue
		}
		at := orphanAt[path]
		if err := ctx.Err(); err != nil {
			failure = &Error{Problem: Problem{Kind: ProblemInterrupted}, Err: err}
			continue
		}
		if hook.beforeDelete != nil {
			hook.beforeDelete(path)
		}
		// Look again, a moment before deleting, as for a discard.
		state := t.lookAtFile(path)
		if state.absent {
			// Deleted after it was shown: like an orphan already
			// gone when examined, it is dropped below and not
			// reported, rather than left orphaned for one more run.
			gone[path] = true
			continue
		}
		if !state.regular || hashOf(state.content) != choiceByPath[path].ExpectedSHA256 {
			if state.report.Status == StatusFailed {
				orphans[at].Kind = state.report.Kind
				failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: state.report.Kind}}
			} else {
				orphans[at].Reason = ReasonStaleChoice
			}
			continue
		}
		handle, err := t.at(path)
		if err != nil {
			orphans[at] = FileReport{Path: path, Status: StatusFailed, Kind: kindOf(err)}
			failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: kindOf(err)}, Err: err}
			continue
		}
		if err := handle.Remove(); err != nil {
			orphans[at] = FileReport{Path: path, Status: StatusFailed, Kind: kindOf(err)}
			failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: kindOf(err)}, Err: err}
			continue
		}
		orphans[at] = FileReport{Path: path, Status: StatusDeleted}
		deleted[path] = true
	}

	if len(gone) > 0 {
		kept := make([]FileReport, 0, len(orphans))
		for _, orphan := range orphans {
			if !gone[orphan.Path] {
				kept = append(kept, orphan)
			}
		}
		orphans = kept
	}

	// The manifest, last, describing what is on disk now.
	next := manifest{}
	for i, file := range outputs {
		if landed(planned[i].Status) && t.holds(file.Path, file.Content) {
			next[file.Path] = manifestEntry{Path: file.Path, SHA256: hashOf(file.Content)}
		} else if entry := entryFor(previous, file.Path); entry != nil {
			next[file.Path] = manifestEntry{Path: entry.Path, SHA256: entry.SHA256}
		}
	}
	for _, orphan := range orphans {
		if deleted[orphan.Path] {
			continue
		}
		entry := previous[orphan.Path]
		entry.Orphaned = true
		next[orphan.Path] = entry
	}
	if encoded := next.encode(); string(encoded) != string(t.manifestBytes) {
		if err := t.writeFile(ManifestName, encoded); err != nil {
			if failure == nil {
				failure = &Error{Problem: Problem{Kind: ProblemWriteFailed, GuardKind: kindOf(err)}, Err: err}
			}
		} else {
			report.ManifestWritten = true
		}
	}

	report.Files = append(append(report.Files, planned...), orphans...)
	if failure != nil {
		return stop(failure)
	}
	if stillConflicted(report.Files) {
		return stop(&Error{Problem: Problem{Kind: ProblemConflicts}})
	}
	sortReports(report.Files)
	return report, nil
}

// stillConflicted reports whether any file is left reported again: a
// conflict that was kept or went stale, or a clean file a stale choice
// kept from being written.
func stillConflicted(files []FileReport) bool {
	for _, file := range files {
		switch file.Status {
		case StatusModified, StatusUnowned, StatusNotRegularFile, StatusOrphaned, StatusBlocked, StatusFailed, StatusRefused:
			return true
		case StatusNotWritten:
			if file.Reason == ReasonStaleChoice {
				return true
			}
		}
	}
	return false
}

// invalidChoices refuses a choice set that cannot be acted on: a path
// that is not a generated path, the same path chosen twice (in any
// letter case), an unknown action, or a discard or delete without the
// hash of what was shown. It returns the refusal for each offending
// path.
func invalidChoices(choices []Choice) map[string]Reason {
	refused := map[string]Reason{}
	refuse := func(path string, reason Reason) {
		if _, already := refused[path]; !already {
			refused[path] = reason
		}
	}
	seen := map[string]int{}
	for _, choice := range choices {
		seen[choice.Path]++
	}
	spelled := map[string]string{}
	for _, choice := range choices {
		if reason := checkPath(choice.Path); reason != "" {
			refuse(choice.Path, reason)
			continue
		}
		if seen[choice.Path] > 1 {
			refuse(choice.Path, ReasonDuplicate)
			continue
		}
		key := fold(choice.Path)
		if other, ok := spelled[key]; ok && other != choice.Path {
			refuse(choice.Path, ReasonCaseCollision)
			refuse(other, ReasonCaseCollision)
		} else {
			spelled[key] = choice.Path
		}
		switch choice.Action {
		case ResolveKeep:
			if choice.ExpectedSHA256 != "" && !isHash(choice.ExpectedSHA256) {
				refuse(choice.Path, ReasonInvalidChoice)
			}
		case ResolveDiscard, ResolveDelete:
			if !isHash(choice.ExpectedSHA256) {
				refuse(choice.Path, ReasonInvalidChoice)
			}
		default:
			refuse(choice.Path, ReasonInvalidChoice)
		}
	}
	return refused
}
