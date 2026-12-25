// The message editor's model (#28), without rendering anything: no web test
// here can type into a page.

import { describe, expect, it } from 'vitest';

import type { SampledMessage, StoredMessage } from '@kpv/schema';

import {
  addHeader,
  canBeJson,
  draftFromSample,
  draftFromStored,
  isEmptyPayload,
  jsonState,
  messageIssues,
  newMessage,
  sameSet,
  storedFromDraft,
  validSetName,
  withHeaderName,
  withHeaderValue,
  withKey,
  withValue,
  withValueType,
  type SetDraft,
} from './model.ts';

const stored = (change: Partial<StoredMessage>): StoredMessage => ({
  key: null,
  value: 'hello',
  valueType: 'text',
  headers: [],
  ...change,
});

describe('the payload type', () => {
  it('reports malformed JSON, and not once the type is text', () => {
    const text = '{"a": 1,\n\t"b": }  ';
    const json = withValueType(withValue(newMessage(), text), 'json');
    expect(jsonState(json).kind).toBe('invalid');
    expect(messageIssues(json)).toEqual([{ kind: 'json' }]);

    const plain = withValueType(json, 'text');
    expect(jsonState(plain)).toEqual({ kind: 'notJson' });
    expect(messageIssues(plain)).toEqual([]);
    expect(plain.value.text).toBe(text);
  });

  it('keeps text that looks like JSON as text', () => {
    const text = ' { "b": 1.0, "a": [ ] }\n';
    const draft = withValue(newMessage(), text);
    expect(jsonState(draft)).toEqual({ kind: 'notJson' });
    expect(storedFromDraft(draft)).toStrictEqual(stored({ value: text }));

    const json = withValueType(draft, 'json');
    expect(jsonState(json)).toEqual({ kind: 'valid' });
    expect(json.value.text).toBe(text);
    expect(withValueType(json, 'text')).toStrictEqual(draft);
  });

  it('refuses json for a base64 payload until it is emptied', () => {
    const draft = draftFromStored(
      stored({ value: '/wA=', valueEncoding: 'base64' }),
    );
    expect(canBeJson(draft)).toBe(false);
    expect(withValueType(draft, 'json')).toBe(draft);

    const edited = withValue(draft, '/wE=');
    expect(edited.value).toEqual({ text: '/wE=', base64: true });
    expect(canBeJson(edited)).toBe(false);

    const emptied = withValue(edited, '');
    expect(emptied.value).toEqual({ text: '', base64: false });
    expect(canBeJson(emptied)).toBe(true);
    expect(withValue(emptied, 'a').value).toEqual({ text: 'a', base64: false });
  });

  it.each(['text', 'json'] as const)(
    'allows an empty payload of type %s',
    (type) => {
      const draft = withValueType(newMessage(), type);
      expect(draft.valueType).toBe(type);
      expect(isEmptyPayload(draft)).toBe(true);
      expect(messageIssues(draft)).toEqual([]);
    },
  );
});

describe('a saved message', () => {
  it.each<[string, StoredMessage]>([
    ['a null key', stored({ key: null })],
    ['an empty key', stored({ key: '' })],
    [
      'base64 fields',
      stored({
        key: '/w==',
        keyEncoding: 'base64',
        value: '/wA=',
        valueEncoding: 'base64',
        headers: [{ name: 'h', value: 'AA==', valueEncoding: 'base64' }],
      }),
    ],
    [
      'repeated header names, an empty and a null header value',
      stored({
        value: '{"a":1}',
        valueType: 'json',
        headers: [
          { name: 'b', value: '2' },
          { name: 'a', value: '' },
          { name: 'b', value: null },
          { name: 'b', value: '1' },
        ],
      }),
    ],
  ])('comes back exactly: %s', (_, message) => {
    expect(storedFromDraft(draftFromStored(message))).toStrictEqual(message);
  });
});

describe('a sampled message', () => {
  it('pastes as text without its provenance, and is not changed', () => {
    const sample: SampledMessage = {
      key: '/w==',
      keyEncoding: 'base64',
      value: '{"a":1}',
      headers: [
        { name: 'h', value: null },
        { name: 'h', value: 'AA==', valueEncoding: 'base64' },
        { name: 'g', value: null },
      ],
      timestamp: '2026-01-02T03:04:05.678Z',
      partition: 3,
      offset: 42,
      truncated: true,
      valueBytes: 70000,
    };
    const before = structuredClone(sample);

    const { draft, notes } = draftFromSample(sample);
    expect(notes).toEqual(['truncated', 'nullHeaderValue']);
    expect(storedFromDraft(draft)).toStrictEqual({
      key: '/w==',
      keyEncoding: 'base64',
      value: '{"a":1}',
      valueType: 'text',
      headers: [
        { name: 'h', value: '' },
        { name: 'h', value: 'AA==', valueEncoding: 'base64' },
        { name: 'g', value: '' },
      ],
    });
    expect(sample).toStrictEqual(before);
  });
});

describe('the issues of a message', () => {
  it('names the header without a name', () => {
    const named = withHeaderName(addHeader(newMessage()), 0, 'h');
    expect(messageIssues(addHeader(named))).toEqual([
      { kind: 'headerName', header: 1 },
    ]);
  });

  it.each([
    ['a NUL', 'a\0b'],
    ['a lone surrogate', 'a\ud800b'],
  ])('says where %s is', (_, bad) => {
    let draft = withValue(withKey(newMessage(), bad), bad);
    draft = addHeader(addHeader(draft));
    draft = withHeaderValue(withHeaderName(draft, 0, 'h'), 0, bad);
    draft = withHeaderValue(withHeaderName(draft, 1, bad), 1, '\u{1f600}');
    expect(messageIssues(draft)).toEqual([
      { kind: 'notText', field: 'key' },
      { kind: 'notText', field: 'value' },
      { kind: 'notText', field: { header: 0, part: 'value' } },
      { kind: 'notText', field: { header: 1, part: 'name' } },
    ]);
  });
});

describe('a set', () => {
  it.each([
    ['orders-v1.2', true],
    ['../x', false],
    ['.a', false],
    ['a.', false],
    ['a'.repeat(64), true],
    ['a'.repeat(65), false],
  ])('checks the name %s', (name, valid) => {
    expect(validSetName(name)).toBe(valid);
  });

  it('is the same as an equal copy, not after a type change alone', () => {
    const message = withKey(withValue(newMessage(), '1'), 'k');
    const set: SetDraft = { name: 'orders', messages: [message] };
    expect(sameSet(set, structuredClone(set))).toBe(true);
    expect(
      sameSet(set, { ...set, messages: [withValueType(message, 'json')] }),
    ).toBe(false);
  });
});
