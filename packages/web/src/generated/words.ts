// What the generated-files view says (#70, slice 3): a sentence for every
// status a preview file can have, every status and reason a resolve report
// can carry, every problem kind, and every error kind the agent answers.
// The records are exhaustive over the generated enums, so a new enum value
// fails typecheck rather than rendering blank.

import type {
  GeneratedError,
  GeneratedErrorKind,
  GeneratedFileReport,
  GeneratedPreviewStatus,
  GeneratedProblem,
  GeneratedProblemKind,
  GeneratedReason,
  GeneratedRootReason,
  GeneratedStatus,
} from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';

/** Why regeneration will not act on a previewed file on its own. */
export const previewStatusWords: Record<GeneratedPreviewStatus, string> = {
  modified:
    'Edited since it was generated, so regeneration will not overwrite it.',
  unowned:
    'A file regeneration does not own, so regeneration will not overwrite it.',
  orphaned:
    'Generated before, but no longer produced, so regeneration will not delete it on its own.',
  notRegularFile:
    'A directory or link is where a generated file belongs, so regeneration will not touch it.',
  blocked: 'A directory on the way is a link or not a directory.',
  failed: 'The agent could not examine this path.',
};

/** What a resolve did with one path. */
export const statusWords: Record<GeneratedStatus, string> = {
  written: 'written',
  unchanged: 'already held exactly what was generated',
  regenerated: 'regenerated (it had been deleted)',
  modified: 'still modified, left as it is',
  unowned: 'still unowned, left as it is',
  notRegularFile: 'left in place (not a regular file)',
  orphaned: 'still orphaned, left on disk',
  discarded: 'discarded and replaced with the generated text',
  deleted: 'deleted',
  refused: 'refused, nothing was written',
  blocked: 'blocked by a directory on the way',
  failed: 'failed, nothing was written there',
  notWritten: 'not written',
};

/** Why a path was refused, blocked, or a choice was not acted on. */
export const reasonWords: Record<GeneratedReason, string> = {
  empty: 'the path is empty',
  absolute: 'the path is absolute',
  dotSegment: 'the path holds a "." or ".." segment',
  emptySegment: 'the path holds an empty segment',
  nul: 'the path holds a NUL',
  backslash: 'the path holds a backslash',
  trailingSeparator: 'the path ends in a separator',
  manifest: 'the path names the manifest itself',
  temporaryName: 'the path names a temporary file',
  duplicate: 'the path was named twice',
  caseCollision: 'the path collides with another by case',
  fileDirectoryCollision: 'the path is both a file and a directory',
  directoryIsLink: 'a directory on the way is a link',
  directoryNotDirectory: 'a directory on the way is not a directory',
  changedDuringRun: 'the file changed while the resolve was running',
  invalidChoice: 'the choice names no generated or formerly generated path',
  staleChoice: 'changed since shown, left as it is',
};

/** Why a resolve did not complete cleanly. */
export const problemKindWords: Record<GeneratedProblemKind, string> = {
  invalidModel: 'The resolve could not run.',
  generatorFailed: 'A generator failed, so the resolve did not complete.',
  invalidOutput:
    'A generator produced paths it may not write; see the refused paths below.',
  conflicts:
    'Some files were left for the next look, because they were kept or their choices went stale.',
  generatedIsLink:
    'The generated/ directory is a link, so nothing was written.',
  generatedNotDirectory:
    'generated/ is not a directory, so nothing was written.',
  manifestUnreadable: 'The manifest could not be read, so nothing was written.',
  manifestInvalid: 'The manifest is not valid, so nothing was written.',
  manifestUnknownVersion:
    'The manifest is a version this agent does not know, so nothing was written.',
  guard:
    'The pipeline directory or generated/ was refused, so the resolve did not complete.',
  writeFailed:
    'Writing stopped partway. What landed is what the report below shows.',
  interrupted:
    'The resolve was interrupted partway. What landed is what the report below shows.',
  invalidChoice: 'Nothing was written: a choice was invalid.',
};

/** What a refused generated-files request says, by kind (slice 2's table). */
export const generatedErrorWords: Record<GeneratedErrorKind, string> = {
  invalid:
    "The agent did not understand the request: name a listed root and its pipeline directory, and send the preview's pipelineSha256 with per-file choices.",
  notAuthorized:
    'This pipeline is not in an authorized project root any more, so nothing was shown or written.',
  rootUnavailable:
    "This pipeline's project root is unavailable, so nothing was shown or written.",
  notFound: 'There is no pipeline in this directory any more.',
  unreadable:
    "This pipeline's generated files or manifest could not be read, so nothing was shown or written. Fix or remove it outside this tool, then re-preview.",
  unavailable:
    "No generator is wired for this pipeline's language yet, so nothing is shown or written.",
  changed:
    'This pipeline.yaml changed since the preview, so nothing was resolved. The preview is drawn again.',
  generator:
    'The generator could not produce this pipeline\u2019s files, so nothing was shown or written by this attempt.',
  io: 'The generated files could not be read or resolved, so nothing was shown or written by this attempt.',
};

/**
 * Why a stored root is unavailable, in words: the same values as the
 * pipelines root reason, so the picker's sentences serve here too.
 */
export const generatedRootReasonWords: Record<GeneratedRootReason, string> =
  unavailableWords;

/** The sentence for one typed error, with its root reason where it has one. */
export const generatedErrorSentence = (error: GeneratedError): string =>
  error.error === 'rootUnavailable' && error.reason !== undefined
    ? `${generatedErrorWords[error.error]} ${generatedRootReasonWords[error.reason]}`
    : generatedErrorWords[error.error];

/** What a resolve report's problem says, naming the generator where it has one. */
export const problemSentence = (problem: GeneratedProblem): string =>
  problem.kind === 'generatorFailed' && problem.generator !== undefined
    ? `${problemKindWords[problem.kind]} (${problem.generator})`
    : problemKindWords[problem.kind];

/** What one file in a resolve report says of what happened to it. */
export const reportSentence = (file: GeneratedFileReport): string => {
  const status = statusWords[file.status];
  if (file.reason === 'staleChoice')
    return `${status}: ${reasonWords.staleChoice}`;
  const extra: string[] = [];
  if (file.reason !== undefined) extra.push(reasonWords[file.reason]);
  if (file.kind !== undefined) extra.push(file.kind);
  if (file.at !== undefined) extra.push(`at ${file.at}`);
  return extra.length === 0 ? status : `${status} (${extra.join('; ')})`;
};

export const generatedWords = {
  title: 'Generated files',
  conflicts: (count: number) =>
    `${count} file${count === 1 ? '' : 's'} regeneration will not overwrite or delete on its own`,
  review: 'Review generated files',
  open: 'Open generated files',
  nothingConflicted:
    'Nothing is conflicted: regeneration owns every generated file.',
  loading: 'Reading the generated files.',
  noDiff: 'No diff is shown for this file.',
  discardNotOffered:
    'Its text could not be shown beside the generated text, so it cannot be discarded here; it is kept.',
  manualOnly:
    'A directory or link is where a file belongs; the tool will not remove it \u2014 remove it yourself and re-preview.',
  onDisk: 'On disk (yours)',
  onDiskLost: 'On disk (yours) \u2014 lost if discarded',
  generatedLabel: 'Generated (replacing)',
  orphanDisk: 'On disk \u2014 removed if deleted',
  manifestWritten: 'The manifest was written.',
  manifestNotWritten: 'The manifest was not written.',
  regenerate: 'Regenerate',
  applyChoices: 'Apply choices',
  repreview: 'Re-preview',
  busy: 'Waiting for the agent',
  unavailable: (offline: string) => `Unavailable: ${offline}`,
  discardChoice: 'Discard this file (lose the on-disk text)',
  deleteChoice: 'Delete this file',
} as const;
