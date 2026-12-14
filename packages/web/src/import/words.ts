// What the import flow says about everything the agent can answer (#96,
// slice C). One module, so every kind has words and a test can hold them
// apart; the flow branches on the kind the agent sent, never on its
// message, exactly as the pipeline list does (pipelines/words.ts).
//
// Two sentences are the agent's own rather than the page's: a detection
// whose outcome is not `found` carries the sentence for that outcome, and
// an `unavailable` error's message is the missing parser program's own
// sentence. Both are shown as they arrived, with a heading from here.

import type {
  ImportErrorKind,
  ImportLanguage,
  ImportRootReason,
  ImportWarningKind,
  PipelineLocation,
} from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';

/**
 * Why a root is unavailable: the directory picker's words again, so a root
 * reads the same in the picker, the pipeline list and here.
 */
export const importRootReasonWords: Record<ImportRootReason, string> =
  unavailableWords;

/** A heading for each error an import request can answer. */
export const importErrorTitles: Record<ImportErrorKind, string> = {
  invalid: 'Not a valid request',
  notAuthorized: 'Not an authorized project directory',
  rootUnavailable: 'Project directory unavailable',
  notFound: 'Nothing to import here',
  alreadyPipeline: 'This directory is a pipeline',
  noCandidate: 'No entry point to import',
  noSupportedLanguage: 'No supported source files',
  notCandidate: 'Not an offered entry point',
  tooLarge: 'Too large to read',
  notText: 'Not text',
  unavailable: 'No parser available',
  parseFailed: 'Could not be parsed',
  io: 'Not read',
};

/**
 * What each refusal means on this page, in the page's own words. The kinds
 * a person meets while importing a directory the list offered are the
 * interesting ones: a parse that failed, a file over 1 MiB and a file that
 * is not text each say so in their own sentence, and the import stops with
 * nothing drawn. `unavailable` is the one kind whose own sentence the agent
 * writes, so this is only the part the page adds to it.
 */
export const importErrorWords: Record<ImportErrorKind, string> = {
  invalid:
    'The agent did not accept this import request, so nothing was parsed.',
  notAuthorized:
    'This is not an authorized project directory any more, so nothing was read. Authorize it again to import from it.',
  rootUnavailable:
    'This project directory could not be looked in, so nothing was read.',
  notFound:
    'There is no importable directory here any more: it is gone, or it is not a directory the agent will look in. Refresh the list to see what is there now.',
  alreadyPipeline:
    'This directory holds a pipeline.yaml, so it is opened as a pipeline rather than imported. Refresh the list and open it there.',
  noCandidate:
    'Supported source files were found here, but none of them imports a supported Kafka client, so there is no entry point to import.',
  noSupportedLanguage:
    'No supported source files were found here (Python, TypeScript or Go), so there is nothing to import.',
  notCandidate:
    'This entry point is not one detection offers for this directory any more, so nothing was parsed. Start the import again to choose from the candidates as they are now.',
  tooLarge:
    'This entry point is larger than 1 MiB, so it was not read and nothing was drawn.',
  notText:
    'This entry point is not UTF-8 text without a NUL byte, so it was not read and nothing was drawn.',
  unavailable:
    "The parser for this entry point's language is not available here, so nothing was parsed.",
  parseFailed:
    'This entry point could not be parsed, so nothing was drawn. Nothing was written into the project.',
  io: 'The import could not be read, so nothing was drawn.',
};

/** What a skipped entry of the detection walk is, in words. */
export const importWarningWords: Record<ImportWarningKind, string> = {
  unreadable: 'could not be opened or read, so it was skipped',
  changed: 'changed between being listed and being opened, so it was skipped',
  tooLarge: 'is larger than 1 MiB, so it was not read',
  notText: 'is not UTF-8 text without a NUL byte, so it was not read',
};

/** A language, as a person reads it. */
export const importLanguageWords: Record<ImportLanguage, string> = {
  python: 'Python',
  typescript: 'TypeScript',
  go: 'Go',
};

/** Where an importable directory is, as one line. */
export function importLocationWords(location: PipelineLocation): string {
  return location.directory === undefined
    ? location.root
    : `${location.root}/${location.directory}`;
}

/** The words the flow itself uses. */
export const importWords = {
  /** The control the pipeline list offers for an importable directory. */
  offer: 'Import',
  offering: 'Reading…',
  rootItself: 'this project directory itself',
  heading: 'Import an existing project',
  detecting: 'Looking at what is here…',
  /** Said above the candidates, so the ranking is never read as a choice. */
  choose:
    'Choose the entry point to import. The candidates are ranked, and none of them is chosen for you.',
  /** Said above a single candidate, which is still shown and confirmed. */
  chooseOne:
    'One entry point was found. Choose it to import it; nothing is imported until you do.',
  candidatesLabel: 'Entry point',
  reasonsLabel: 'Why it is a candidate',
  importing: 'Importing…',
  submit: 'Import this entry point',
  cancel: 'Cancel',
  back: 'Back to the pipelines',
  /** The walk stopped at its limit, so the candidates may be incomplete. */
  stopped:
    'Not everything here was looked at: this directory holds more entries than the walk examines, so a candidate may be missing from this list.',
  languagesLabel: 'Languages found',
  noLanguages: 'No supported language was found here.',
  warningsLabel: 'Skipped while looking',
  /** The mapping's and the parser's warnings, above the graph. */
  mappedWarningsLabel: 'What the parser and the mapping reported',
  noBlocks:
    'No block could be mapped from this file, so there is nothing to draw. What the parser reported is above.',
  opaqueNote:
    'Code no parser recognized is drawn as an unsupported-code block, so nothing in the file is left invisible.',
  readOnlyTitle: 'Read-only import',
  readOnly:
    'An imported pipeline is read-only: writing a graph edit back into the source is not built yet (#97), so the editing controls are disabled. Nothing was written into this project.',
  /** The heading of the drawn result. */
  drawn: (entryPoint: string, language: ImportLanguage) =>
    `${entryPoint} · ${importLanguageWords[language]}`,
};
