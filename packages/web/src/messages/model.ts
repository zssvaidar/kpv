// The message editor's model (#28), apart from React, the client and the
// wording, so it is tested in Node.
//
//   - A payload's type is what the person chose, never inferred: text that
//     looks like JSON stays text, and a sample always pastes as text.
//     Changing the type never changes the text, and JSON is only parsed to
//     check it: the parsed value is thrown away.
//   - base64 is a mark on a field, never decoded here. It stays while the
//     text is edited and goes once the text is empty. A base64 payload
//     cannot be of type json.
//   - No key is not an empty key, and a header without a value is not one
//     with an empty value. A null header value in a saved set stays null
//     until it is typed in; only a pasted null becomes empty, and is noted.
//   - An empty payload is allowed for both types. That it is empty is
//     derived, never stored.
//   - Headers keep their order and their repeated names.
//   - The byte caps, and whether base64 decodes, are the agent's to check at
//     save; nothing here restates them. The rule for a set's name is
//     messageNameSchema from @kpv/schema.
//   - Every function is pure: no argument is changed.

import type {
  SampledMessage,
  StoredEncoding,
  StoredHeader,
  StoredMessage,
  StoredValueType,
} from '@kpv/schema';
import { messageNameSchema } from '@kpv/schema';

/** A key, payload or header value as it is edited. */
export interface FieldDraft {
  text: string;
  /** Whether the text is the base64 of the field's bytes. */
  base64: boolean;
}

export interface HeaderDraft {
  name: string;
  /** `null` when the header has no value, which is not an empty one. */
  value: FieldDraft | null;
}

export interface MessageDraft {
  /** `null` when the message has no key, which is not an empty one. */
  key: FieldDraft | null;
  value: FieldDraft;
  valueType: StoredValueType;
  headers: HeaderDraft[];
}

export interface SetDraft {
  name: string;
  messages: MessageDraft[];
}

/** What a pasted sample lost or had changed. */
export type PasteNote = 'truncated' | 'nullHeaderValue';

export type JsonState =
  | { kind: 'notJson' }
  | { kind: 'empty' }
  | { kind: 'valid' }
  /** detail is the JSON engine's own message. */
  | { kind: 'invalid'; detail: string };

export type MessageIssue =
  | { kind: 'json' }
  | { kind: 'headerName'; header: number }
  | {
      kind: 'notText';
      field: 'key' | 'value' | { header: number; part: 'name' | 'value' };
    };

const plain = (text: string): FieldDraft => ({ text, base64: false });

const fieldFrom = (
  text: string,
  encoding: StoredEncoding | undefined,
): FieldDraft => ({ text, base64: encoding === 'base64' });

/** A new message: plain text, an empty payload, no key and no headers. */
export function newMessage(): MessageDraft {
  return { key: null, value: plain(''), valueType: 'text', headers: [] };
}

/** The draft of a saved message; storedFromDraft gives the same one back. */
export function draftFromStored(message: StoredMessage): MessageDraft {
  return {
    key:
      message.key === null ? null : fieldFrom(message.key, message.keyEncoding),
    value: fieldFrom(message.value, message.valueEncoding),
    valueType: message.valueType,
    headers: message.headers.map((header) => ({
      name: header.name,
      value:
        header.value === null
          ? null
          : fieldFrom(header.value, header.valueEncoding),
    })),
  };
}

const storedHeader = ({ name, value }: HeaderDraft): StoredHeader => ({
  name,
  value: value === null ? null : value.text,
  ...(value?.base64 === true ? { valueEncoding: 'base64' } : {}),
});

/** What is saved for a draft. An encoding is left out, never undefined. */
export function storedFromDraft(draft: MessageDraft): StoredMessage {
  return {
    key: draft.key === null ? null : draft.key.text,
    ...(draft.key?.base64 === true ? { keyEncoding: 'base64' } : {}),
    value: draft.value.text,
    ...(draft.value.base64 ? { valueEncoding: 'base64' } : {}),
    valueType: draft.valueType,
    headers: draft.headers.map(storedHeader),
  };
}

/**
 * The draft of a sampled message, always of type text, without what only
 * describes the broker's record. A truncated sample is noted, because its
 * payload is only the first part, and so is a null header value, which
 * becomes an empty one.
 */
export function draftFromSample(message: SampledMessage): {
  draft: MessageDraft;
  notes: PasteNote[];
} {
  const notes: PasteNote[] = [];
  if (message.truncated) notes.push('truncated');
  if (message.headers.some((header) => header.value === null)) {
    notes.push('nullHeaderValue');
  }
  const draft: MessageDraft = {
    key:
      message.key === null ? null : fieldFrom(message.key, message.keyEncoding),
    value: fieldFrom(message.value, message.valueEncoding),
    valueType: 'text',
    headers: message.headers.map((header) => ({
      name: header.name,
      value:
        header.value === null
          ? plain('')
          : fieldFrom(header.value, header.valueEncoding),
    })),
  };
  return { draft, notes };
}

/** Whether the payload may be of type json: not when it is base64. */
export function canBeJson(draft: MessageDraft): boolean {
  return !draft.value.base64;
}

/** The type changed and the text untouched; the same draft if refused. */
export function withValueType(
  draft: MessageDraft,
  type: StoredValueType,
): MessageDraft {
  if (type === 'json' && !canBeJson(draft)) return draft;
  return { ...draft, valueType: type };
}

/** The text changed; the base64 mark stays unless the text is now empty. */
export function withText(field: FieldDraft, text: string): FieldDraft {
  return { text, base64: field.base64 && text !== '' };
}

export function withValue(draft: MessageDraft, text: string): MessageDraft {
  return { ...draft, value: withText(draft.value, text) };
}

/** `null` removes the key; '' is an empty key. */
export function withKey(
  draft: MessageDraft,
  text: string | null,
): MessageDraft {
  if (text === null) return { ...draft, key: null };
  return { ...draft, key: withText(draft.key ?? plain(''), text) };
}

/** A header at the end, with an empty name and an empty value. */
export function addHeader(draft: MessageDraft): MessageDraft {
  return {
    ...draft,
    headers: [...draft.headers, { name: '', value: plain('') }],
  };
}

/** The same draft when there is no header at the index. */
export function removeHeader(draft: MessageDraft, index: number): MessageDraft {
  if (draft.headers[index] === undefined) return draft;
  return { ...draft, headers: draft.headers.filter((_, at) => at !== index) };
}

const withHeader = (
  draft: MessageDraft,
  index: number,
  change: (header: HeaderDraft) => HeaderDraft,
): MessageDraft => {
  const header = draft.headers[index];
  if (header === undefined) return draft;
  return { ...draft, headers: draft.headers.with(index, change(header)) };
};

/** The same draft when there is no header at the index. */
export function withHeaderName(
  draft: MessageDraft,
  index: number,
  name: string,
): MessageDraft {
  return withHeader(draft, index, (header) => ({ ...header, name }));
}

/**
 * The same draft when there is no header at the index. A header that had no
 * value gets a plain text one.
 */
export function withHeaderValue(
  draft: MessageDraft,
  index: number,
  text: string,
): MessageDraft {
  return withHeader(draft, index, (header) => ({
    ...header,
    value: withText(header.value ?? plain(''), text),
  }));
}

/** Whether a payload of type json parses. Type text is never looked at. */
export function jsonState(draft: MessageDraft): JsonState {
  if (draft.valueType !== 'json') return { kind: 'notJson' };
  if (draft.value.text === '') return { kind: 'empty' };
  try {
    JSON.parse(draft.value.text);
    return { kind: 'valid' };
  } catch (error) {
    return {
      kind: 'invalid',
      detail: error instanceof Error ? error.message : String(error),
    };
  }
}

/** Whether the payload is marked as empty: derived, never stored. */
export function isEmptyPayload(draft: MessageDraft): boolean {
  return draft.value.text === '' && !draft.value.base64;
}

/** Whether text holds a NUL or a lone surrogate, which no text field may. */
const notText = (text: string): boolean =>
  text.includes('\0') || /\p{Surrogate}/u.test(text);

const fieldNotText = (field: FieldDraft | null): boolean =>
  field !== null && !field.base64 && notText(field.text);

/** What is wrong with a message: its JSON, key, payload, then each header. */
export function messageIssues(draft: MessageDraft): MessageIssue[] {
  const issues: MessageIssue[] = [];
  if (jsonState(draft).kind === 'invalid') issues.push({ kind: 'json' });
  if (fieldNotText(draft.key)) issues.push({ kind: 'notText', field: 'key' });
  if (fieldNotText(draft.value)) {
    issues.push({ kind: 'notText', field: 'value' });
  }
  draft.headers.forEach(({ name, value }, header) => {
    if (name === '') issues.push({ kind: 'headerName', header });
    if (notText(name)) {
      issues.push({ kind: 'notText', field: { header, part: 'name' } });
    }
    if (fieldNotText(value)) {
      issues.push({ kind: 'notText', field: { header, part: 'value' } });
    }
  });
  return issues;
}

/** Whether a set may have the name exactly as it is typed. */
export function validSetName(name: string): boolean {
  return messageNameSchema.safeParse(name).success;
}

// storedFromDraft writes its keys in one fixed order, so equal text here is
// equal content.
const storedText = (set: SetDraft): string =>
  JSON.stringify([set.name, set.messages.map(storedFromDraft)]);

/** Whether two sets would be stored the same. */
export function sameSet(a: SetDraft, b: SetDraft): boolean {
  return storedText(a) === storedText(b);
}
