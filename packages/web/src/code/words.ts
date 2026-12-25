// What the code view says (#15): one module, so every kind has words, a test
// can hold the kinds apart, and the view branches on the kind the agent sent
// and never on its message. Generated and reserved marking here is only
// wording; whether an entry is generated or reserved is the agent's answer
// (#87, #91), carried on the entry itself. Only which of the two reserved
// files it is, pipeline.yaml or kpv-messages.json, is read from its name.

import type {
  SourceFileEntryKind,
  SourceFilesError,
  SourceFilesErrorKind,
} from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';

/** Why a directory could not be listed, one sentence per kind (#91). */
export const listingWords: Record<SourceFilesErrorKind, string> = {
  invalid:
    'This path is not a directory inside the pipeline directory the agent will list: it has an empty, ".", ".." or dot-led segment, a backslash or a trailing "/".',
  notAuthorized:
    'This pipeline is not in an authorized project root any more, so the agent will not list its directory.',
  rootUnavailable:
    "This pipeline's project root is unavailable, so its directory cannot be listed.",
  notFound: 'This directory is not there.',
  notDirectory: 'This path is not a directory, so it cannot be listed.',
  link: 'This directory, or a directory on its path, is a symbolic link, which the agent never follows.',
  changed:
    'A directory on the path changed while the agent was opening it. Expand it again to try again.',
  unreadable:
    'The agent may not read this directory or a directory on its path.',
  io: 'The agent could not list this directory.',
};

/** The sentence for one listing failure, with a root's reason when it has one. */
export function listingFailureWords(error: SourceFilesError): string {
  const sentence = listingWords[error.error];
  if (error.error !== 'rootUnavailable' || error.reason === undefined) {
    return sentence;
  }
  return `${sentence} (${unavailableWords[error.reason]})`;
}

export const treeWords = {
  heading: 'Files in this pipeline',
  loading: 'Listing this directory.',
  refresh: 'Refresh',
  truncated:
    'Not every entry in this directory is shown: it holds more than the agent examined.',
  generated: 'generated',
  graphFile: "the graph's file",
  messagesFile: 'the saved message sets',
  reserved:
    'pipeline.yaml is the pipeline itself and is edited through the graph, and kpv-messages.json holds its saved message sets and is edited in Test messages, so neither opens a tab here.',
  noFileOpen: 'No file is open. Choose a file in the tree to open it here.',
  openInCodeView: 'Open in code view',
  closeTab: (path: string) => `Close ${path}`,
} as const;

/** What a file the agent marked reserved is, by its name. */
export const reservedMark = (name: string): string =>
  name.toLowerCase() === 'kpv-messages.json'
    ? treeWords.messagesFile
    : treeWords.graphFile;

/** How many dot-led entries a listing left out (#91's hiddenCount). */
export function hiddenCountWords(count: number): string {
  return count === 1
    ? '1 entry was left out because its name starts with a dot.'
    : `${count} entries were left out because their names start with a dot.`;
}

/** What an entry is, in words, never only an icon or a colour. */
export const entryKindWords: Record<SourceFileEntryKind, string> = {
  file: 'file',
  directory: 'directory',
  link: 'link',
  other: 'other',
};
