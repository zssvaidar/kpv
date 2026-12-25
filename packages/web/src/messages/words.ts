// What the message editor says (#28). The records are exhaustive over the
// generated error kinds and this folder's own unions, so a new one fails
// typecheck rather than rendering blank.

import type { MessagesError, MessagesErrorKind } from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';
import type { MessagesNotice, SaveBlocker } from './controller.ts';
import type { MessageIssue, PasteNote } from './model.ts';

/** A title for each kind of refused message set request. */
export const messagesErrorWords: Record<MessagesErrorKind, string> = {
  invalid: 'The agent did not accept the request, so nothing was written.',
  notAuthorized:
    'This pipeline is not in an authorized project root any more, so its message sets are neither read nor written.',
  rootUnavailable:
    "This pipeline's project root is unavailable, so its message sets are neither read nor written.",
  notFound:
    'The pipeline, the set or the file of saved sets is not there any more, so nothing was read or written.',
  unreadable:
    'kpv-messages.json could not be read as saved message sets, or it is a link or not a regular file. It is never overwritten; look at it on disk.',
  changed:
    'kpv-messages.json changed on disk, so nothing was written. What you typed is kept.',
  exists:
    'A kpv-messages.json was created on disk meanwhile, so nothing was written. What you typed is kept.',
  tooLarge:
    'kpv-messages.json is over 1 MiB, or would be after this save, so nothing was written.',
  io: 'The agent could not read or write kpv-messages.json.',
};

/**
 * The title, with the agent's own message for an invalid request, which names
 * the rule broken and never holds content, and the reason for an unavailable
 * root.
 */
export const messagesErrorSentence = (error: MessagesError): string => {
  const title = messagesErrorWords[error.error];
  if (error.error === 'invalid') return `${title} ${error.message}`;
  if (error.error === 'rootUnavailable' && error.reason !== undefined) {
    return `${title} (${unavailableWords[error.reason]})`;
  }
  return title;
};

/** Why Save is disabled, said beside it. */
export const saveBlockerWords: Record<SaveBlocker, string> = {
  offline: 'There is no connection to the agent.',
  busy: 'Waiting for the agent to answer.',
  noList: 'The saved sets have not been read yet.',
  stale: 'The saved sets changed on disk: check again before saving.',
  name: 'A set needs a name of 1 to 64 letters, digits, dots, underscores and hyphens, starting with a letter or digit and not ending in a dot. Spaces are not allowed.',
  nameTaken:
    'Another saved set has this name. Choose another name, or open that set to change it.',
  issues: 'A message has something to put right first.',
  unchanged: 'Nothing to save',
};

/** What check() found of the open set. */
export const noticeWords: Record<MessagesNotice, string> = {
  othersChanged:
    'Other saved sets changed on disk, but this one did not. It can be saved.',
  setChanged:
    'This set changed on disk. What you typed is kept, and Save now replaces the version on disk.',
  setGone:
    'This set is not on disk any more. What you typed is kept, and Save now adds it as a new set.',
};

/** What a pasted sample lost or had changed. */
export const pasteNoteWords: Record<PasteNote, string> = {
  truncated:
    'The sample was cut short, so the pasted payload is only its first part.',
  nullHeaderValue:
    'The sample had a header with no value. It was pasted with an empty value.',
};

const notTextWords =
  'holds a NUL or half of a surrogate pair, which text cannot be saved with.';

/** What is wrong with a message, a header counted from 1. */
export const issueSentence = (issue: MessageIssue): string => {
  if (issue.kind === 'json') return messagesWords.plainTextSaves;
  if (issue.kind === 'headerName') {
    return `Header ${issue.header + 1} needs a name.`;
  }
  const { field } = issue;
  if (field === 'key') return `The key ${notTextWords}`;
  if (field === 'value') return `The payload ${notTextWords}`;
  return `The ${field.part} of header ${field.header + 1} ${notTextWords}`;
};

export const messagesWords = {
  section: 'Test messages',
  show: 'Test messages',
  hide: 'Hide',
  reading: 'Reading the saved sets\u2026',
  noSets: 'No saved sets yet.',
  sets: 'Saved sets',
  count: (count: number) => `${count} message${count === 1 ? '' : 's'}`,
  openSet: 'Open',
  deleteSet: 'Delete',
  newSet: 'New set',
  name: 'Set name',
  message: (index: number) => `Message ${index + 1}`,
  type: 'Payload type',
  json: 'JSON',
  text: 'Plain text',
  payload: 'Payload',
  key: 'Key',
  noKey: 'No key',
  emptyKey: '(empty)',
  addKey: 'Add key',
  removeKey: 'Remove key',
  headers: 'Headers',
  headerName: (index: number) => `Name of header ${index + 1}`,
  headerValue: (index: number) => `Value of header ${index + 1}`,
  noValue: 'no value',
  addHeader: 'Add header',
  removeHeader: 'Remove',
  addMessage: 'Add message',
  removeMessage: 'Remove message',
  noMessages: 'This set holds no messages.',
  emptyPayload: 'The payload is empty.',
  invalidJson: 'This is not valid JSON:',
  plainTextSaves: 'Choose Plain text to save it exactly as it is.',
  base64: '(base64)',
  noJsonForBase64:
    'A base64 payload is bytes, not text, so it cannot be JSON. It stays base64 until it is emptied.',
  save: 'Save',
  saving: 'Saving\u2026',
  discardEdits: 'Discard edits',
  close: 'Close',
  checkAgain: 'Check again',
  stale:
    'The saved sets changed on disk since this set was read. What you typed is kept.',
} as const;

/** The question asked before an unsaved set is dropped. */
export const discardSetQuestion =
  'Discard the unsaved changes to the message set? The saved sets stay as they are.';

/** The question a delete always asks first. */
export const deleteSetQuestion = (name: string, unsaved: boolean): string =>
  `Delete the message set ${name} from kpv-messages.json?${unsaved ? ' The unsaved changes to it are discarded too.' : ''}`;
