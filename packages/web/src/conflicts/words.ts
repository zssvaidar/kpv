// What the conflict page says (#44): a sentence for every kind the agent
// answers, every reason a finding has and every file state but parsed. The
// records are typed over the generated enums, so a new value fails the
// typecheck. The page branches on kinds and shows these, never the agent's
// `message`.
//
// "The graph" in a report is the version the agent holds for this session,
// so no sentence here says the drawn graph or pipeline.yaml changed.

import type {
  ConflictError,
  ConflictErrorKind,
  ConflictFileState,
  ConflictReason,
  ConflictRootReason,
} from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';

/** What a refused conflicts request says. */
export const conflictErrorWords: Record<ConflictErrorKind, string> = {
  invalid: 'The agent did not understand the request, so nothing was changed.',
  notAuthorized:
    'This pipeline is not in an authorized project root any more, so its source files are not compared.',
  rootUnavailable:
    "This pipeline's project root is unavailable, so its source files are not compared.",
  notFound:
    'The pipeline, the source file or the conflict is not there any more.',
  reserved:
    'pipeline.yaml is the pipeline itself, so it is not compared as a source file.',
  generated:
    'Files under generated/ belong to the tool, so they are not compared as source files.',
  link: 'The source file, or a directory on its path, is a symbolic link, which the agent never follows.',
  changed:
    'A directory on the way to a source file changed while the agent was reading it. Check again.',
  notRegularFile:
    'The path names a directory or a special file, not a regular file.',
  tooLarge: 'The source file is over 1 MiB, more than the agent compares.',
  notText: 'The source file is not UTF-8 text without NUL characters.',
  unreadable:
    "This pipeline's pipeline.yaml does not load, or the agent may not read a source file.",
  unavailable:
    "This pipeline's language has no parser here, so nothing is compared.",
  conflict: 'An unresolved conflict blocks this pipeline.',
  io: 'The agent could not compare the source files.',
};

/** Why a root is unavailable: the picker's sentences, the same values. */
export const conflictRootReasonWords: Record<ConflictRootReason, string> =
  unavailableWords;

/** The sentence for one typed error, with its root reason where it has one. */
export const conflictErrorSentence = (error: ConflictError): string =>
  error.error === 'rootUnavailable' && error.reason !== undefined
    ? `${conflictErrorWords[error.error]} ${conflictRootReasonWords[error.reason]}`
    : conflictErrorWords[error.error];

/** Why a finding is what it is. */
export const conflictReasonWords: Record<ConflictReason, string> = {
  updated:
    'The source changed and the version the tool held matched it, so the tool took the source version.',
  unreliableSource:
    'The tool cannot read this stage in the source as a block, so it does not match it on its own.',
  unreliableGraph:
    'The version the tool holds for this stage is code it cannot read as a block, so it does not match it on its own.',
  unmatched:
    'No stage with this id is on the other side: a stage was added, removed or moved, and the tool does not guess a match.',
  keptGraph:
    'The version the tool holds was kept by choice, and the source has changed again since.',
  stagedChange:
    'The source changed, but this file also has a staged change, so both versions are kept.',
  opaqueAdjacent:
    'This change is next to code the tool cannot read as a block, so it may affect that code.',
  parseFailed: 'The file no longer parses.',
  missing: 'The file is no longer there.',
};

/** What a tracked file is, when it is not parsed. */
export const fileStateWords: Record<
  Exclude<ConflictFileState, 'parsed'>,
  string
> = {
  parseFailed:
    'This file no longer parses, so nothing in it was compared. Staged changes are not applied and the pipeline is not saved until it parses again.',
  missing: 'This file is no longer there, so nothing in it was compared.',
};

export const conflictsWords = {
  title: 'Conflicts',
  close: 'Close',
  checkAgain: 'Check again',
  loading: 'Checking the source files.',
  refusedApply:
    'Nothing was applied: these conflicts have to be resolved first.',
  refusedSave:
    'Nothing was saved: a source file does not parse. Fix the file, then save again.',
  refusedEdit:
    'Nothing was staged: these conflicts have to be resolved first.',
  keepGraph: 'Keep the graph version',
  keepSource: 'Keep the source version',
  inGraph: 'In the graph',
  inSource: 'In the source',
  opaque: 'Code the tool cannot read as a block.',
  noSource: 'Not in the source any more.',
  noGraph: 'The tool holds no version of this stage.',
  emptyVersion: 'No settings.',
  pipelineLevel: 'The whole file',
  nextTo: (opaqueBlockId: string) => `Next to ${opaqueBlockId}.`,
  nothingFound: 'No conflicts were found in the files the agent checks.',
  noFiles: 'No source file of this pipeline is being compared.',
  resolved: (target: { path: string; blockId: string; keptSource: boolean }) =>
    `Resolved: ${target.keptSource ? 'the source version' : 'the graph version'} of ${target.blockId} in ${target.path} stands.`,
} as const;

/** The question Keep the source asks first, naming the block and the file. */
export const keepSourceQuestion = (
  blockId: string,
  path: string,
  inSource: boolean,
): string =>
  inSource
    ? `Keep the source version of ${blockId} in ${path}? The version the tool held for it is dropped.`
    : `Keep the source version of ${blockId} in ${path}? The stage is gone from the source, so the version the tool held for it is dropped.`;

/** Said after Keep the source on a file that also has a staged change. */
export const stagedChangeWords = (path: string): string =>
  `${path} also has a staged change. Discard it before you apply, or the apply can be refused.`;

/** An unreadable version: never its hash, its reason when it has one. */
export const opaqueWords = (reason: string | undefined): string =>
  reason === undefined || reason === ''
    ? conflictsWords.opaque
    : `${conflictsWords.opaque} ${reason}`;

/** What the conflicts summary says. */
export const entryWords = {
  count: (count: number) => `${count} conflict${count === 1 ? '' : 's'}`,
  blocking: 'Staged changes are not applied until this is resolved.',
  resolve: 'Resolve conflicts',
  open: 'Show conflicts',
} as const;
