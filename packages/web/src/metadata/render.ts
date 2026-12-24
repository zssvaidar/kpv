// How a sampled message's metadata is put into words for the bottom panel
// (#31). Nothing here decodes a value: base64 stays exactly as the agent
// sent it and is only marked. The timestamp is built from its UTC parts, so
// the same instant reads the same in every time zone and locale.

import type {
  SampledEncoding,
  SampledHeader,
  SampledMessage,
} from '@kpv/schema';

import { metadataWords } from './words.ts';

const pad = (value: number, width: number): string =>
  String(value).padStart(width, '0');

/**
 * The instant as "YYYY-MM-DD HH:mm:ss.SSS UTC", always three decimals. A
 * string that is not a date comes back unchanged.
 */
export const timestampWords = (timestamp: string): string => {
  const instant = new Date(timestamp);
  const time = instant.getTime();
  if (Number.isNaN(time)) return timestamp;
  const date = `${pad(instant.getUTCFullYear(), 4)}-${pad(instant.getUTCMonth() + 1, 2)}-${pad(instant.getUTCDate(), 2)}`;
  const clock = `${pad(instant.getUTCHours(), 2)}:${pad(instant.getUTCMinutes(), 2)}:${pad(instant.getUTCSeconds(), 2)}.${pad(instant.getUTCMilliseconds(), 3)}`;
  return `${date} ${clock} UTC`;
};

/** What a key or header value is, for display: never decoded. */
export type ValueView =
  | { kind: 'null' }
  | { kind: 'empty' }
  | { kind: 'text'; text: string }
  | { kind: 'base64'; text: string };

export const valueView = (
  value: string | null,
  encoding: SampledEncoding | undefined,
): ValueView => {
  if (value === null) return { kind: 'null' };
  if (value === '') return { kind: 'empty' };
  if (encoding === 'base64') return { kind: 'base64', text: value };
  return { kind: 'text', text: value };
};

export interface HeaderRow {
  name: string;
  value: ValueView;
}

/** The headers in the record's order, repeated names kept. */
export const headerRows = (headers: readonly SampledHeader[]): HeaderRow[] =>
  headers.map((header) => ({
    name: header.name,
    value: valueView(header.value, header.valueEncoding),
  }));

const previewLength = 40;

/**
 * The key for a list row: the null or empty word, or the key cut to 40 code
 * points (never inside a surrogate pair) with line breaks and tabs shown as
 * spaces, and " (base64)" when the key is base64.
 */
export const keyPreview = (message: SampledMessage): string => {
  const view = valueView(message.key, message.keyEncoding);
  if (view.kind === 'null') return metadataWords.nullKey;
  if (view.kind === 'empty') return metadataWords.emptyKey;
  const points = Array.from(view.text.replace(/[\r\n\t]/g, ' '));
  const cut =
    points.length > previewLength
      ? `${points.slice(0, previewLength).join('')}\u2026`
      : points.join('');
  return view.kind === 'base64' ? `${cut} ${metadataWords.base64}` : cut;
};
