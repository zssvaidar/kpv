// What the pipeline list says about each thing the agent can answer (#48).
// One module, so every kind has words and a test can hold them apart; the
// list branches on the kind the agent sent, never on its message.

import type {
  EnvTrackingReason,
  PipelineLocation,
  PipelineRootReason,
  PipelinesErrorKind,
  UnreadableKind,
} from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';

/** Why a pipeline.yaml did not load, in words. */
export const unreadableWords: Record<UnreadableKind, string> = {
  parse:
    'pipeline.yaml is not one well-formed YAML document a pipeline can be read from',
  schema: 'pipeline.yaml is not a valid pipeline',
  tooLarge: 'pipeline.yaml is larger than 1 MiB, so it was not read',
  link: 'pipeline.yaml is a symbolic link, which is never read',
  notRegularFile:
    'pipeline.yaml is not a regular file: it is a directory, pipe or device',
  unreadable: 'the agent may not read this directory or its pipeline.yaml',
};

/**
 * Why a root is unavailable: the directory picker's words, so a root reads
 * the same in both places.
 */
export const rootReasonWords: Record<PipelineRootReason, string> =
  unavailableWords;

/** A heading for each error a pipeline request can answer. */
export const pipelinesErrorTitles: Record<PipelinesErrorKind, string> = {
  invalid: 'Not a valid request',
  notAuthorized: 'Not an authorized project directory',
  rootUnavailable: 'Project directory unavailable',
  notFound: 'No pipeline here',
  unreadable: 'Pipeline did not load',
  rootIsPipeline: 'This project directory is a pipeline',
  changed: 'Changed on disk',
  tooLarge: 'Too large to write',
  noFreeId: 'No free id',
  io: 'Not read or written',
};

/** What a truncated root is, so its list is never taken for all of it. */
export const truncatedNote =
  'Not every directory here was looked at: this project directory holds more than 1000 entries, so a pipeline may be missing from this list.';

export function skippedLinksNote(count: number): string {
  return count === 1
    ? '1 symbolic link here was not followed.'
    : `${count} symbolic links here were not followed.`;
}

/** Where a pipeline is, as one line: its root and directory. */
export function locationWords(location: PipelineLocation): string {
  return location.directory === undefined
    ? location.root
    : `${location.root}/${location.directory}`;
}

/** What a duplicate id is, naming the other locations. */
export function duplicateWords(others: PipelineLocation[]): string {
  return `Another pipeline has this id: ${others.map(locationWords).join(', ')}.`;
}

/** Whether a failed create left its directory behind, when it says. */
export function leftBehindWords(left: boolean | undefined): string | null {
  if (left === undefined) return null;
  return left
    ? 'The directory it made is still there; nothing in it is a pipeline.'
    : 'The directory it made was removed again.';
}

/**
 * What a save of an opened pipeline says (#78). The page branches on the
 * kind the agent sent, never on its message, so `changed` has its own
 * sentence here rather than the agent's, which covers a failed create too.
 */
export const saveWords = {
  save: 'Save',
  saving: 'Saving…',
  unsaved: 'Unsaved changes',
  saved: 'No unsaved changes',
  changedTitle: 'Changed on disk',
  changed:
    'This pipeline.yaml changed on disk since it was opened, so nothing was written. Go back to the pipelines and open it again to see what is there now; the edits here stay until then.',
  offline: (reason: string) => `Not saved: ${reason}.`,
  conflict:
    'Not saved: a source file of this pipeline does not parse. Your edits are still here.',
  /** Asked before edits that were not saved are left behind. */
  discard:
    'Discard the unsaved changes to this pipeline? pipeline.yaml on disk stays as last saved.',
};

export const noRootsWords =
  'No project directory is authorized yet, so there are no pipelines to list. Choose one with the directory picker.';

export const emptyRootWords = 'No pipelines here yet.';

/**
 * Why the agent could not tell whether git tracks the pipeline's .env
 * (#73), in words.
 */
export const envTrackingReasonWords: Record<EnvTrackingReason, string> = {
  gitFile:
    '.git is a file pointing at a worktree or submodule repository, which kpv does not follow',
  gitLink: '.git is a symbolic link, which kpv does not follow',
  gitUnreadable: 'the .git directory could not be read',
  indexLink: "the repository's index is a symbolic link, which is never read",
  indexNotRegular: "the repository's index is not a regular file",
  indexUnreadable: "the repository's index could not be read",
  tooLarge: "the repository's index is larger than 64 MiB, so it was not read",
  unsupportedVersion:
    "the repository's index has a format version kpv does not read",
  splitIndex:
    'the repository uses a split index, whose entries kpv does not read',
  sparseIndex:
    'the repository uses a sparse index, which does not list every file',
  unknownExtension:
    "the repository's index has an extension kpv does not understand",
  checksumMismatch:
    "the repository's index does not match its checksum, as when it is cut short",
  corrupt: "the repository's index is not in git's index format",
};

/** What the page says about a tracked .env, or one it could not check. */
export const envTrackingWords = {
  trackedTitle: 'git tracks .env',
  tracked:
    "git already tracks this pipeline's .env. Listing .env in .gitignore does not stop git from committing a file it already tracks, so the connection credentials a deploy writes there would be committed.",
  untrack:
    'To stop tracking it, run git rm --cached .env in the pipeline directory yourself; kpv never runs git.',
  cannotTell: (reason: EnvTrackingReason) =>
    `kpv could not check whether git tracks .env: ${envTrackingReasonWords[reason]}.`,
};
