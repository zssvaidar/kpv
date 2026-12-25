// The payload comparison the replay stage inspector shows (#30):
// pure, tested without a DOM, as review/diff.ts is (a different algorithm:
// field-level JSON comparison rather than a line diff, and review/diff.ts is
// deliberately not imported here).
//
// #29 captures JSON payloads already parsed ({format:"json", json?}) and
// text payloads as strings ({format:"text", text}) — JSON formatting is lost
// at capture and no base64 marker appears on a stage payload. So the two
// honesty states that can be observed are "json-equal" (parsed values deep
// equal; original spacing and key order are not captured) and
// "text-identical" (the exact strings are equal). The "same value, different
// formatting" state is unreachable from the landed #29 response and is not
// claimed. Text payloads are shown as plain text, never line-diffed, and a
// format mismatch is plain side-by-side too. Equal text is said to be
// identical at any size; only different text and JSON are held to the bounds.
//
// Large integers lose precision when the response is parsed as JSON; the
// comparison works on the parsed values it was handed and makes no claim
// about the original digits.

import type { ReplayPayload } from '@kpv/schema';

/** The most UTF-8 bytes of serialized payload either side may have to be diffed. */
export const MAX_DIFF_TEXT_BYTES = 256 * 1024;
/** The most JSON values (containers and scalars) either side may hold to be diffed. */
export const MAX_DIFF_NODES = 10_000;
/** The deepest JSON nesting either side may have to be diffed (the root is depth 0). */
export const MAX_DIFF_DEPTH = 100;

/** Lines shown per side before Expand is offered. */
export const RENDER_LINES = 500;
/** Lines each Expand adds, up to RENDER_LINES_HARD. */
export const RENDER_LINES_STEP = 500;
/** The most lines a side ever shows, however often Expand is used. */
export const RENDER_LINES_HARD = 5_000;

/** How many lines printLines counts before it reports the total as unknown. */
const PRINT_COUNT_LIMIT = 100_000;

export type FieldChange = 'unchanged' | 'changed' | 'added' | 'removed';

/** One printed line of a JSON payload in the field diff. */
export interface JsonLine {
  depth: number;
  key?: string | undefined;
  index?: number | undefined;
  /** The line's JSON token or punctuation, including any trailing comma. */
  text: string;
  change: FieldChange;
}

export type ComparisonWhy =
  'text' | 'format-mismatch' | 'too-large' | 'too-deep' | 'too-many-nodes';

export type Comparison =
  | { kind: 'identical'; reason: 'json-equal' | 'text-identical' }
  | { kind: 'field-diff'; input: JsonLine[]; output: JsonLine[] }
  | { kind: 'plain'; why: ComparisonWhy };

/** The UTF-8 byte length of one code point. */
function codePointBytes(code: number): number {
  if (code < 0x80) return 1;
  if (code < 0x800) return 2;
  if (code < 0x10000) return 3;
  return 4;
}

/**
 * The UTF-8 bytes of a string spelled as JSON: quotes, escapes for quotes,
 * backslashes and control characters, lone surrogates escaped as \uXXXX
 * (as well-formed JSON.stringify writes them), everything else as UTF-8.
 */
function jsonStringBytes(text: string): number {
  let bytes = 2;
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code === 0x22 || code === 0x5c) {
      bytes += 2;
    } else if (code < 0x20) {
      bytes +=
        code === 0x08 ||
        code === 0x0c ||
        code === 0x0a ||
        code === 0x0d ||
        code === 0x09
          ? 2
          : 6;
    } else if (code >= 0xd800 && code <= 0xdbff) {
      const next = text.charCodeAt(i + 1);
      if (next >= 0xdc00 && next <= 0xdfff) {
        bytes += 4;
        i++;
      } else {
        bytes += 6;
      }
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      bytes += 6;
    } else {
      bytes += codePointBytes(code);
    }
  }
  return bytes;
}

function utf8Bytes(text: string): number {
  let bytes = 0;
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code >= 0xd800 && code <= 0xdbff) {
      const next = text.charCodeAt(i + 1);
      if (next >= 0xdc00 && next <= 0xdfff) {
        bytes += 4;
        i++;
      } else {
        bytes += 3;
      }
    } else if (code >= 0xdc00 && code <= 0xdfff) {
      bytes += 3;
    } else {
      bytes += codePointBytes(code);
    }
  }
  return bytes;
}

const isContainer = (value: unknown): value is object =>
  typeof value === 'object' && value !== null;

const isJsonObject = (value: unknown): value is Record<string, unknown> =>
  isContainer(value) && !Array.isArray(value);

/** The serialized bytes of one scalar value, as JSON spells it. */
function scalarBytes(value: unknown): number {
  if (typeof value === 'string') return jsonStringBytes(value);
  if (typeof value === 'number') return String(value).length;
  if (typeof value === 'boolean') return value ? 4 : 5;
  return 4;
}

interface Frame {
  value: unknown;
  depth: number;
  keyPrefix: number;
}

/**
 * Checks a parsed JSON value against the diff bounds, iteratively with an
 * explicit stack and never calling JSON.stringify on the unchecked value.
 * The size is the UTF-8 length of the value's serialized JSON, computed as
 * the walk goes; the first bound exceeded decides the answer.
 */
export function jsonBounds(
  value: unknown,
):
  | { ok: true }
  | { ok: false; why: 'too-large' | 'too-deep' | 'too-many-nodes' } {
  let nodes = 0;
  let bytes = 0;
  const stack: Frame[] = [{ value, depth: 0, keyPrefix: 0 }];
  while (stack.length > 0) {
    const frame = stack.pop() as Frame;
    const current = frame.value;
    if (frame.depth > MAX_DIFF_DEPTH) return { ok: false, why: 'too-deep' };
    nodes++;
    if (nodes > MAX_DIFF_NODES) return { ok: false, why: 'too-many-nodes' };
    bytes += frame.keyPrefix;
    if (bytes > MAX_DIFF_TEXT_BYTES) return { ok: false, why: 'too-large' };
    if (Array.isArray(current)) {
      const n = current.length;
      bytes += 2 + (n > 0 ? n - 1 : 0);
      if (bytes > MAX_DIFF_TEXT_BYTES) return { ok: false, why: 'too-large' };
      for (let i = n - 1; i >= 0; i--) {
        stack.push({ value: current[i], depth: frame.depth + 1, keyPrefix: 0 });
      }
    } else if (isJsonObject(current)) {
      const keys = Object.keys(current);
      const n = keys.length;
      bytes += 2 + (n > 0 ? n - 1 : 0);
      if (bytes > MAX_DIFF_TEXT_BYTES) return { ok: false, why: 'too-large' };
      for (let i = n - 1; i >= 0; i--) {
        const key = keys[i] as string;
        stack.push({
          value: current[key],
          depth: frame.depth + 1,
          keyPrefix: jsonStringBytes(key) + 1,
        });
      }
    } else {
      bytes += scalarBytes(current);
      if (bytes > MAX_DIFF_TEXT_BYTES) return { ok: false, why: 'too-large' };
    }
  }
  return { ok: true };
}

const sameLeaf = (a: unknown, b: unknown): boolean =>
  Object.is(a, b) || (a === 0 && b === 0);

/**
 * Deep equality of two parsed JSON values, iteratively and bounded by the
 * caller's jsonBounds checks on both sides. Objects compare by key set (key
 * order is not significant); arrays compare index-wise; -0 and 0 are equal.
 */
export function deepEqual(a: unknown, b: unknown): boolean {
  const stack: [unknown, unknown][] = [[a, b]];
  while (stack.length > 0) {
    const pair = stack.pop() as [unknown, unknown];
    const left = pair[0];
    const right = pair[1];
    if (left === right) continue;
    if (left === 0 && right === 0) continue;
    if (!isContainer(left) || !isContainer(right)) {
      if (!sameLeaf(left, right)) return false;
      continue;
    }
    const leftArray = Array.isArray(left);
    const rightArray = Array.isArray(right);
    if (leftArray !== rightArray) return false;
    if (leftArray && rightArray) {
      if (left.length !== right.length) return false;
      for (let i = 0; i < left.length; i++) {
        stack.push([left[i], right[i]]);
      }
      continue;
    }
    if (leftArray || rightArray) return false;
    const leftObject = left as Record<string, unknown>;
    const rightObject = right as Record<string, unknown>;
    const leftKeys = Object.keys(leftObject);
    const rightKeys = Object.keys(rightObject);
    if (leftKeys.length !== rightKeys.length) return false;
    for (const key of leftKeys) {
      if (!Object.prototype.hasOwnProperty.call(rightObject, key)) return false;
      stack.push([leftObject[key], rightObject[key]]);
    }
  }
  return true;
}

function scalarText(value: unknown): string {
  if (typeof value === 'string') return JSON.stringify(value);
  if (typeof value === 'number') return String(value);
  if (typeof value === 'boolean') return value ? 'true' : 'false';
  return 'null';
}

const indent = (depth: number): string => '  '.repeat(depth);

const prefixOf = (
  key: string | undefined,
  index: number | undefined,
): string =>
  key !== undefined
    ? `${JSON.stringify(key)}: `
    : index !== undefined
      ? `[${index}]: `
      : '';

/**
 * Prints one payload (JSON as pretty lines, text as its own lines) storing at
 * most `cap` lines; the traversal is iterative and stops counting (reporting
 * the total as 'unknown') after PRINT_COUNT_LIMIT lines, so a pathological
 * value cannot hang or overflow the stack. For JSON, an absent json member
 * is JSON null.
 */
export function printLines(
  payload: ReplayPayload | undefined,
  cap: number,
): { lines: string[]; total: number | 'unknown'; capped: boolean } {
  if (payload === undefined) return { lines: [], total: 0, capped: false };
  const lines: string[] = [];
  let total = 0;
  const emit = (text: string) => {
    total++;
    if (lines.length < cap) lines.push(text);
  };
  if (payload.format === 'text') {
    const text = payload.text ?? '';
    let start = 0;
    for (;;) {
      if (total >= PRINT_COUNT_LIMIT)
        return { lines, total: 'unknown', capped: true };
      const at = text.indexOf('\n', start);
      if (at < 0) {
        emit(text.slice(start));
        break;
      }
      emit(text.slice(start, at));
      start = at + 1;
    }
    return { lines, total, capped: total > lines.length };
  }
  const root = payload.json === undefined ? null : payload.json;
  type Job =
    | {
        kind: 'value';
        value: unknown;
        depth: number;
        key: string | undefined;
        index: number | undefined;
        comma: boolean;
      }
    | { kind: 'text'; text: string }
    | {
        kind: 'object';
        object: Record<string, unknown>;
        keys: string[];
        at: number;
        depth: number;
        comma: boolean;
      }
    | {
        kind: 'array';
        array: unknown[];
        at: number;
        depth: number;
        comma: boolean;
      };
  const stack: Job[] = [
    {
      kind: 'value',
      value: root,
      depth: 0,
      key: undefined,
      index: undefined,
      comma: false,
    },
  ];
  while (stack.length > 0) {
    if (total >= PRINT_COUNT_LIMIT)
      return { lines, total: 'unknown', capped: true };
    const job = stack.pop() as Job;
    if (job.kind === 'text') {
      emit(job.text);
      continue;
    }
    if (job.kind === 'object') {
      if (job.at >= job.keys.length) continue;
      const key = job.keys[job.at] as string;
      stack.push({ ...job, at: job.at + 1 });
      stack.push({
        kind: 'value',
        value: job.object[key],
        depth: job.depth + 1,
        key,
        index: undefined,
        comma: job.at < job.keys.length - 1,
      });
      continue;
    }
    if (job.kind === 'array') {
      if (job.at >= job.array.length) continue;
      stack.push({ ...job, at: job.at + 1 });
      stack.push({
        kind: 'value',
        value: job.array[job.at],
        depth: job.depth + 1,
        key: undefined,
        index: job.at,
        comma: job.at < job.array.length - 1,
      });
      continue;
    }
    const value = job.value;
    const lead = `${indent(job.depth)}${prefixOf(job.key, job.index)}`;
    if (Array.isArray(value)) {
      if (value.length === 0) {
        emit(`${lead}[]${job.comma ? ',' : ''}`);
        continue;
      }
      emit(`${lead}[`);
      stack.push({
        kind: 'text',
        text: `${indent(job.depth)}]${job.comma ? ',' : ''}`,
      });
      stack.push({
        kind: 'array',
        array: value,
        at: 0,
        depth: job.depth,
        comma: job.comma,
      });
      continue;
    }
    if (isJsonObject(value)) {
      const keys = Object.keys(value);
      if (keys.length === 0) {
        emit(`${lead}{}${job.comma ? ',' : ''}`);
        continue;
      }
      emit(`${lead}{`);
      stack.push({
        kind: 'text',
        text: `${indent(job.depth)}}${job.comma ? ',' : ''}`,
      });
      stack.push({
        kind: 'object',
        object: value,
        keys,
        at: 0,
        depth: job.depth,
        comma: job.comma,
      });
      continue;
    }
    emit(`${lead}${scalarText(value)}${job.comma ? ',' : ''}`);
  }
  return { lines, total, capped: total > lines.length };
}

/** Formats a whole value with one change label on every line it prints. */
function emitWhole(
  lines: JsonLine[],
  value: unknown,
  depth: number,
  key: string | undefined,
  index: number | undefined,
  change: FieldChange,
  comma: boolean,
): void {
  const push = (
    text: string,
    d: number,
    k: string | undefined,
    i: number | undefined,
  ) => {
    const line: JsonLine = { depth: d, text, change };
    if (k !== undefined) line.key = k;
    if (i !== undefined) line.index = i;
    lines.push(line);
  };
  if (Array.isArray(value)) {
    if (value.length === 0) {
      push(`[]${comma ? ',' : ''}`, depth, key, index);
      return;
    }
    push('[', depth, key, index);
    value.forEach((item, i) => {
      emitWhole(
        lines,
        item,
        depth + 1,
        undefined,
        i,
        change,
        i < value.length - 1,
      );
    });
    push(`]${comma ? ',' : ''}`, depth, undefined, undefined);
    return;
  }
  if (isJsonObject(value)) {
    const keys = Object.keys(value);
    if (keys.length === 0) {
      push(`{}${comma ? ',' : ''}`, depth, key, index);
      return;
    }
    push('{', depth, key, index);
    keys.forEach((childKey, i) => {
      emitWhole(
        lines,
        value[childKey],
        depth + 1,
        childKey,
        undefined,
        change,
        i < keys.length - 1,
      );
    });
    push(`}${comma ? ',' : ''}`, depth, undefined, undefined);
    return;
  }
  push(`${scalarText(value)}${comma ? ',' : ''}`, depth, key, index);
}

/**
 * Emits the aligned input and output lines of a pair of values. Only called
 * on values already checked by jsonBounds on both sides, so the recursion is
 * bounded to MAX_DIFF_DEPTH frames.
 */
function emitPair(
  input: JsonLine[],
  output: JsonLine[],
  a: unknown,
  b: unknown,
  depth: number,
  key: string | undefined,
  index: number | undefined,
  commaInput: boolean,
  commaOutput: boolean,
): void {
  if (deepEqual(a, b)) {
    emitWhole(input, a, depth, key, index, 'unchanged', commaInput);
    emitWhole(output, b, depth, key, index, 'unchanged', commaOutput);
    return;
  }
  const pushLine = (
    lines: JsonLine[],
    text: string,
    d: number,
    k: string | undefined,
    i: number | undefined,
    change: FieldChange,
  ) => {
    const line: JsonLine = { depth: d, text, change };
    if (k !== undefined) line.key = k;
    if (i !== undefined) line.index = i;
    lines.push(line);
  };
  const leftArray = Array.isArray(a);
  const rightArray = Array.isArray(b);
  if (leftArray && rightArray) {
    const max = Math.max(a.length, b.length);
    if (max > 0) {
      pushLine(input, '[', depth, key, index, 'changed');
      pushLine(output, '[', depth, key, index, 'changed');
    }
    for (let i = 0; i < max; i++) {
      const hasA = i < a.length;
      const hasB = i < b.length;
      const leftComma = hasA && i < a.length - 1;
      const rightComma = hasB && i < b.length - 1;
      if (hasA && hasB) {
        emitPair(
          input,
          output,
          a[i],
          b[i],
          depth + 1,
          undefined,
          i,
          leftComma,
          rightComma,
        );
      } else if (hasA) {
        emitWhole(input, a[i], depth + 1, undefined, i, 'removed', leftComma);
      } else {
        emitWhole(output, b[i], depth + 1, undefined, i, 'added', rightComma);
      }
    }
    if (max > 0) {
      pushLine(
        input,
        `]${commaInput ? ',' : ''}`,
        depth,
        undefined,
        undefined,
        'changed',
      );
      pushLine(
        output,
        `]${commaOutput ? ',' : ''}`,
        depth,
        undefined,
        undefined,
        'changed',
      );
    }
    return;
  }
  const leftObject = isJsonObject(a);
  const rightObject = isJsonObject(b);
  if (leftObject && rightObject) {
    const leftKeys = Object.keys(a);
    const rightKeys = Object.keys(b);
    const leftSet = new Set(leftKeys);
    const rightSet = new Set(rightKeys);
    const order = [
      ...leftKeys,
      ...rightKeys.filter((childKey) => !leftSet.has(childKey)),
    ];
    const visibleForLeft = order.filter((childKey) => leftSet.has(childKey));
    const visibleForRight = order.filter((childKey) => rightSet.has(childKey));
    const lastLeftVisible =
      visibleForLeft.length > 0
        ? visibleForLeft[visibleForLeft.length - 1]
        : undefined;
    const lastRightVisible =
      visibleForRight.length > 0
        ? visibleForRight[visibleForRight.length - 1]
        : undefined;
    if (leftKeys.length === 0) {
      pushLine(
        input,
        `{}${commaInput ? ',' : ''}`,
        depth,
        key,
        index,
        'changed',
      );
    } else {
      pushLine(input, '{', depth, key, index, 'changed');
    }
    if (rightKeys.length === 0) {
      pushLine(
        output,
        `{}${commaOutput ? ',' : ''}`,
        depth,
        key,
        index,
        'changed',
      );
    } else {
      pushLine(output, '{', depth, key, index, 'changed');
    }
    for (const childKey of order) {
      const inLeft = leftSet.has(childKey);
      const inRight = rightSet.has(childKey);
      const leftComma = inLeft && childKey !== lastLeftVisible;
      const rightComma = inRight && childKey !== lastRightVisible;
      if (inLeft && inRight) {
        emitPair(
          input,
          output,
          a[childKey],
          b[childKey],
          depth + 1,
          childKey,
          undefined,
          leftComma,
          rightComma,
        );
      } else if (inLeft) {
        emitWhole(
          input,
          a[childKey],
          depth + 1,
          childKey,
          undefined,
          'removed',
          leftComma,
        );
      } else {
        emitWhole(
          output,
          b[childKey],
          depth + 1,
          childKey,
          undefined,
          'added',
          rightComma,
        );
      }
    }
    if (leftKeys.length > 0) {
      pushLine(
        input,
        `}${commaInput ? ',' : ''}`,
        depth,
        undefined,
        undefined,
        'changed',
      );
    }
    if (rightKeys.length > 0) {
      pushLine(
        output,
        `}${commaOutput ? ',' : ''}`,
        depth,
        undefined,
        undefined,
        'changed',
      );
    }
    return;
  }
  emitWhole(input, a, depth, key, index, 'changed', commaInput);
  emitWhole(output, b, depth, key, index, 'changed', commaOutput);
}

/**
 * Compares a stage's captured input and output payloads. Missing payloads
 * are handled by the panel before this is called; both absent reads as plain
 * text so the function stays total.
 */
export function comparePayloads(
  input: ReplayPayload | undefined,
  output: ReplayPayload | undefined,
): Comparison {
  if (input === undefined || output === undefined) {
    return { kind: 'plain', why: 'text' };
  }
  if (input.format !== output.format) {
    return { kind: 'plain', why: 'format-mismatch' };
  }
  if (input.format === 'text') {
    const left = input.text ?? '';
    const right = output.text ?? '';
    // String equality is one linear pass with no diff behind it, so text of
    // any size can be said to be identical. Only different text is held to
    // the bound, which says how much the panel will compare.
    if (left === right) return { kind: 'identical', reason: 'text-identical' };
    if (
      utf8Bytes(left) > MAX_DIFF_TEXT_BYTES ||
      utf8Bytes(right) > MAX_DIFF_TEXT_BYTES
    ) {
      return { kind: 'plain', why: 'too-large' };
    }
    return { kind: 'plain', why: 'text' };
  }
  // JSON is held to the bounds before deepEqual: the walk that compares two
  // values is the costly part, and it must never run on an unbounded value.
  const left = input.json === undefined ? null : input.json;
  const right = output.json === undefined ? null : output.json;
  const leftBounds = jsonBounds(left);
  if (!leftBounds.ok) return { kind: 'plain', why: leftBounds.why };
  const rightBounds = jsonBounds(right);
  if (!rightBounds.ok) return { kind: 'plain', why: rightBounds.why };
  if (deepEqual(left, right))
    return { kind: 'identical', reason: 'json-equal' };
  const inputLines: JsonLine[] = [];
  const outputLines: JsonLine[] = [];
  emitPair(
    inputLines,
    outputLines,
    left,
    right,
    0,
    undefined,
    undefined,
    false,
    false,
  );
  return { kind: 'field-diff', input: inputLines, output: outputLines };
}
