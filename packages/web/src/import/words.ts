// What the import flow says about everything the agent can answer (#96,
// slice C), and what editing an imported pipeline says (#97). One module, so
// every kind has words and a test can hold them apart; the flow branches on
// the kind the agent sent, never on its message, exactly as the pipeline
// list does (pipelines/words.ts).
//
// Three sentences are the agent's own rather than the page's: a detection
// whose outcome is not `found` carries the sentence for that outcome, an
// `unavailable` error's message is the missing parser program's own
// sentence, and a refused edit's `refusal.message` says what the write-back
// would not write. Each is shown as it arrived, with a heading from here.

import type {
  ImportEditErrorKind,
  ImportEditRefusalReason,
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

/** A heading for each error an import, graph or edit request can answer. */
export const importErrorTitles: Record<ImportEditErrorKind, string> = {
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
  changed: 'Changed meanwhile',
  refused: 'Not written back',
  link: 'A symbolic link',
  generated: 'A generated file',
  reserved: 'A reserved path',
  notRegularFile: 'Not a regular file',
  unreadable: 'Not readable',
  tooMany: 'Too many staged files',
};

/**
 * What each refusal means on this page, in the page's own words. The kinds
 * a person meets while importing a directory the list offered are the
 * interesting ones: a parse that failed, a file over 1 MiB and a file that
 * is not text each say so in their own sentence, and the import stops with
 * nothing drawn. `unavailable` is the one kind whose own sentence the agent
 * writes, so this is only the part the page adds to it.
 */
export const importErrorWords: Record<ImportEditErrorKind, string> = {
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
  changed:
    'The entry point changed while it was being read, so nothing was drawn. Import it again.',
  refused: 'The agent refused this request, so nothing was drawn.',
  link: 'The entry point, or a directory on its path, is a symbolic link, which the agent never follows, so nothing was drawn.',
  generated:
    'The entry point is under generated/, which belongs to the tool, so nothing was drawn.',
  reserved:
    'The entry point is a path the tool reserves, so nothing was drawn.',
  notRegularFile:
    'The entry point is not a regular file, so nothing was drawn.',
  unreadable:
    'The agent may not read the entry point or a directory on its path, so nothing was drawn.',
  tooMany:
    "The import's working copy holds more files than it may, so nothing was drawn.",
};

/**
 * What each refused graph edit means (#97). An edit's failure stages
 * nothing, which is what these say; nothing is written into the project by
 * an edit in any case. `changed` and `refused` have more said beside them
 * (`importEditWords.changed`, the refusal's own title and message).
 */
export const importEditErrorWords: Record<ImportEditErrorKind, string> = {
  invalid: 'The agent did not accept this edit, so nothing was staged.',
  notAuthorized:
    'This is not an authorized project directory any more, so nothing was staged.',
  rootUnavailable:
    'This project directory could not be looked in, so nothing was staged.',
  notFound:
    'The entry point or its directory is not there any more, so nothing was staged.',
  alreadyPipeline:
    'This directory holds a pipeline.yaml now, so it is opened as a pipeline and nothing was staged.',
  noCandidate:
    'Detection no longer finds an entry point here, so nothing was staged.',
  noSupportedLanguage:
    'Detection no longer finds a supported source file here, so nothing was staged.',
  notCandidate:
    'This entry point is not one detection offers here any more, so nothing was staged.',
  tooLarge:
    'The entry point is larger than 1 MiB, so it was not read and nothing was staged.',
  notText:
    'The entry point is not UTF-8 text without a NUL byte, so nothing was staged.',
  unavailable:
    "The parser for this entry point's language is not available here, so nothing was staged.",
  parseFailed: 'The entry point could not be parsed, so nothing was staged.',
  io: 'The edit could not be staged.',
  changed:
    'The file or its staged change moved since this graph was drawn, so nothing was staged.',
  refused:
    'This edit cannot be written back into the source, so nothing was staged.',
  link: 'The entry point, or a directory on its path, is a symbolic link, which the agent never follows, so nothing was staged.',
  generated:
    'The entry point is under generated/, which belongs to the tool, so nothing was staged.',
  reserved:
    'The entry point is a path the tool reserves, so nothing was staged.',
  notRegularFile:
    'The entry point is not a regular file, so nothing was staged.',
  unreadable:
    'The agent may not read the entry point or a directory on its path, so nothing was staged.',
  tooMany:
    "The import's working copy would hold more files than it may, so nothing was staged.",
};

/**
 * A heading for each reason the write-back refuses an edit. The sentence
 * under it is the agent's own `refusal.message`, which names at most a
 * setting, a type or a block id.
 */
export const importRefusalTitles: Record<ImportEditRefusalReason, string> = {
  unparseable: 'The file does not parse',
  unknownBlock: 'No such block in the file',
  opaqueBlock: 'Code the tool cannot read',
  setting: 'Only the topic can change',
  topic: 'Not a topic Kafka accepts',
  literal: 'The topic is not plain text in the code',
  stepType: 'This step type is not written back',
  nothingToCopy: 'No Kafka destination to copy',
  placement: 'The statement is not alone on its lines',
  goSource: 'A Go Kafka source is not deleted',
  unused: 'The rest of the file would not compile',
  mapsBack: 'The change does not read back',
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
  /** The heading of the drawn result. */
  drawn: (entryPoint: string, language: ImportLanguage) =>
    `${entryPoint} · ${importLanguageWords[language]}`,
};

/** What editing an imported pipeline says (#97). */
export const importEditWords = {
  /** Said once, at the top of a drawn import. */
  staging:
    'Edits made here are staged, not written: the project changes only when the staged changes are applied from the review.',
  staged: 'The graph shows the staged change, not the project file as it is.',
  outdated:
    "The file changed in the project since the change was staged, so the graph shows the project's version. Resolve the conflict under Conflicts, or discard the staged change in the review.",
  selectBlock: 'Select a block in the graph to change its topic or delete it.',
  blockLabel: 'Selected block',
  settingsLabel: 'Its settings',
  noSettings: 'No settings.',
  topicLabel: 'Topic',
  changeTopic: 'Change topic',
  changing: 'Staging…',
  remove: 'Delete block',
  removing: 'Staging…',
  insertLegend: 'Add a Kafka destination after the last one',
  insertTopicLabel: 'Topic of the new destination',
  insert: 'Add destination',
  inserting: 'Staging…',
  otherLegend: 'Not written back',
  moveEarlier: 'Move earlier',
  moveLater: 'Move later',
  redraw: 'Read the file again',
  reading: 'Reading the file…',
  opaque:
    'This block is code the tool cannot read, so it is never changed. Its text stays in the file as it is.',
  /** The heading of a refused edit's parsed result. */
  wouldRead: 'What the changed file would read as',
  changed:
    'The file or its staged change moved since this graph was drawn. The graph was drawn again; make the edit again on it.',
  conflict:
    'The file has a conflict or does not parse, so nothing was staged. The conflicts are under Conflicts.',
  invalid:
    'The agent sent a graph this page cannot read, so the graph was not drawn again.',
} as const;

/** Why a control is disabled. */
export const offerWords = {
  outdated:
    'The file changed in the project since the change was staged: resolve the conflict or discard the staged change first.',
  noBlock: 'Select a block first.',
  notKafka: 'Only the topic of a Kafka block can be written back.',
  noTopic: 'Type a new topic first.',
  emptyTopic: 'A topic cannot be empty.',
  sameTopic: 'This is the topic it already has.',
  opaque: 'Code the tool cannot read is never changed.',
  goSource:
    'A Go Kafka source also creates the client, so it is not deleted.',
  noDestination:
    'A new Kafka destination is a copy of the last one, and this file has none.',
  noInsertTopic: 'Type a topic for the new destination first.',
  notWrittenBack: 'The tool cannot write this back into source code.',
} as const;
