// The sampled message rendering and words (#31): the timestamp built from
// its UTC parts, values never decoded, headers in order, the list row's key
// preview, and the exhaustive words.

import { afterEach, describe, expect, it, vi } from 'vitest';

import type { SampledMessage } from '@kpv/schema';
import { sampleErrorKindSchema, sampleOutcomeSchema } from '@kpv/schema';

import { headerRows, keyPreview, timestampWords, valueView } from './render.ts';
import {
  metadataWords,
  outcomeWords,
  sampleErrorSentence,
  sampleErrorWords,
} from './words.ts';

const message = (overrides: Partial<SampledMessage> = {}): SampledMessage => ({
  key: 'order-1',
  value: '{}',
  headers: [],
  timestamp: '2026-03-04T05:06:07.089Z',
  partition: 0,
  offset: 0,
  truncated: false,
  valueBytes: 2,
  ...overrides,
});

describe('timestampWords', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('gives the exact UTC string for a fixed instant', () => {
    expect(timestampWords('2026-03-04T05:06:07.089Z')).toBe(
      '2026-03-04 05:06:07.089 UTC',
    );
  });

  it('shows .000 when the instant has no decimals', () => {
    expect(timestampWords('2026-12-31T23:59:59Z')).toBe(
      '2026-12-31 23:59:59.000 UTC',
    );
  });

  it('shows an instant with an offset in UTC', () => {
    expect(timestampWords('2026-03-04T01:30:00.500+02:00')).toBe(
      '2026-03-03 23:30:00.500 UTC',
    );
  });

  it('reads the same under any time zone: no local part or locale is used', () => {
    const local = [
      'getFullYear',
      'getMonth',
      'getDate',
      'getHours',
      'getMinutes',
      'getSeconds',
      'getMilliseconds',
      'getTimezoneOffset',
      'toLocaleString',
      'toLocaleDateString',
      'toLocaleTimeString',
      'toString',
    ] as const;
    for (const name of local)
      vi.spyOn(Date.prototype, name).mockImplementation(() => {
        throw new Error(`${name} depends on the time zone`);
      });
    expect(timestampWords('2026-03-04T05:06:07.089Z')).toBe(
      '2026-03-04 05:06:07.089 UTC',
    );
  });

  it('gives back a string that is not a date unchanged', () => {
    expect(timestampWords('not a date')).toBe('not a date');
  });
});

describe('valueView', () => {
  it('tells null, empty, text and base64 apart', () => {
    expect(valueView(null, undefined)).toEqual({ kind: 'null' });
    expect(valueView('', undefined)).toEqual({ kind: 'empty' });
    expect(valueView('', 'base64')).toEqual({ kind: 'empty' });
    expect(valueView('abc', undefined)).toEqual({ kind: 'text', text: 'abc' });
    expect(valueView('AAE=', 'base64')).toEqual({
      kind: 'base64',
      text: 'AAE=',
    });
  });

  it('leaves markup and line breaks unchanged', () => {
    expect(valueView('<b>x</b>', undefined)).toEqual({
      kind: 'text',
      text: '<b>x</b>',
    });
    expect(valueView('a\nb\r\nc', undefined)).toEqual({
      kind: 'text',
      text: 'a\nb\r\nc',
    });
  });
});

describe('headerRows', () => {
  it('keeps two headers with one name in their order', () => {
    expect(
      headerRows([
        { name: 'trace', value: 'first' },
        { name: 'other', value: null },
        { name: 'trace', value: 'AAE=', valueEncoding: 'base64' },
      ]),
    ).toEqual([
      { name: 'trace', value: { kind: 'text', text: 'first' } },
      { name: 'other', value: { kind: 'null' } },
      { name: 'trace', value: { kind: 'base64', text: 'AAE=' } },
    ]);
  });

  it('gives [] for no headers', () => {
    expect(headerRows([])).toEqual([]);
  });
});

describe('keyPreview', () => {
  it('says null and empty in their words', () => {
    expect(keyPreview(message({ key: null }))).toBe(metadataWords.nullKey);
    expect(keyPreview(message({ key: '' }))).toBe(metadataWords.emptyKey);
  });

  it('shows a short key as it is', () => {
    expect(keyPreview(message({ key: 'order-1' }))).toBe('order-1');
  });

  it('cuts at 40 code points, never inside an emoji', () => {
    const key = `${'a'.repeat(39)}\u{1F600}${'b'.repeat(10)}`;
    expect(keyPreview(message({ key }))).toBe(
      `${'a'.repeat(39)}\u{1F600}\u2026`,
    );
    expect(keyPreview(message({ key: 'a'.repeat(40) }))).toBe('a'.repeat(40));
  });

  it('shows line breaks and tabs as spaces', () => {
    expect(keyPreview(message({ key: 'a\nb\tc\r\nd' }))).toBe('a b c  d');
  });

  it('marks a base64 key', () => {
    expect(keyPreview(message({ key: 'AAE=', keyEncoding: 'base64' }))).toBe(
      'AAE= (base64)',
    );
  });
});

describe('the sample words', () => {
  it('has a sentence for every error kind, no two the same', () => {
    const titles = sampleErrorKindSchema.options.map(
      (kind) => sampleErrorWords[kind],
    );
    expect(titles).toHaveLength(10);
    for (const title of titles) expect(title.length).toBeGreaterThan(0);
    expect(new Set(titles).size).toBe(titles.length);
  });

  it('has a sentence for every outcome', () => {
    for (const outcome of sampleOutcomeSchema.options)
      expect(outcomeWords[outcome].length).toBeGreaterThan(0);
  });

  it('puts the title, the message and each problem in the sentence', () => {
    const sentence = sampleErrorSentence({
      error: 'invalid',
      message: 'The request is not valid.',
      problems: [
        { pointer: '/count', message: 'count must be at most 100' },
        { pointer: '', message: 'the body is too large' },
      ],
    });
    expect(sentence).toContain(sampleErrorWords.invalid);
    expect(sentence).toContain('The request is not valid.');
    expect(sentence).toContain('/count: count must be at most 100');
    expect(sentence).toContain('the body is too large');
  });
});
