// The container log viewer's model (#34, slice 2): pure functions that
// turn the agent's log snapshot (GET /api/pipelines/logs, DeployLogs)
// and the channel's live log events into the rows a viewer draws. No
// React, no client, no wording.
//
// Generations: each successful deploy starts a new follower generation.
// A live event of a generation the view has not seen starts a new view
// (the old generation is remembered in past, and its late events are
// ignored), but stays unread: a live event alone cannot say it is the
// newest generation, so the snapshot decides. A snapshot of the view's
// own generation is merged by seq; one of another generation replaces
// the view only when the view has not moved since the request was sent,
// otherwise it may be old and is dropped, and the caller reads again.
// A line missing from 1 to lastSeq is shown where it belongs, pending
// while a snapshot could still hold it and settled once one cannot
// (evicted from the agent's ring, or cut by this view's own bound).
//
// Severity comes only from a line that is a whole JSON object with a
// level of exactly debug, info, warn or error. It is never guessed from
// words: "ERROR" in prose, a traceback or a cut-off line is unknown.
//
// A line's stream field says which of Compose's streams it came from
// (Compose merges the containers' output onto its own stdout), never
// which stream the container wrote it to.
//
// Nothing here is kept after the page closes.

import type {
  ChannelMessage,
  DeployLogs,
  LogEndedReason,
  LogLine,
} from '@kpv/schema';
import { logEndedReasonSchema, logLineSchema } from '@kpv/schema';

/** A live log event from the channel, narrowed. */
export type LogEvent =
  | { event: 'lines'; generation: string; lines: LogLine[] }
  | { event: 'ended'; generation: string; seq: number; reason: LogEndedReason };

const generationPattern = /^log-[0-9a-f]{16}$/;

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * Parses one channel message as a log event, or null when it is not one
 * (another kind, an unknown event, a malformed payload). Extra fields
 * beside the known ones are tolerated, as the payload is open by design.
 */
export function parseLogEvent(message: ChannelMessage): LogEvent | null {
  if (message.kind !== 'log') return null;
  const payload = message.payload;
  if (!isRecord(payload)) return null;
  const { event, generation } = payload;
  if (typeof generation !== 'string' || !generationPattern.test(generation)) {
    return null;
  }
  switch (event) {
    case 'lines': {
      if (!Array.isArray(payload.lines) || payload.lines.length === 0) {
        return null;
      }
      const lines: LogLine[] = [];
      for (const raw of payload.lines as unknown[]) {
        const parsed = logLineSchema.safeParse(raw);
        if (!parsed.success) return null;
        const previous = lines[lines.length - 1];
        if (previous !== undefined && parsed.data.seq <= previous.seq) {
          return null;
        }
        lines.push(parsed.data);
      }
      return { event, generation, lines };
    }
    case 'ended': {
      const { seq } = payload;
      if (typeof seq !== 'number' || !Number.isInteger(seq) || seq < 0) {
        return null;
      }
      const reason = logEndedReasonSchema.safeParse(payload.reason);
      if (!reason.success) return null;
      return { event, generation, seq, reason: reason.data };
    }
    default:
      return null;
  }
}

/** What the page knows of one pipeline's container log. */
export interface LogView {
  /** null: no follower has run, as far as is known. */
  generation: string | null;
  /** Generations this view has left behind. */
  past: readonly string[];
  /** Ascending by seq, each seq once. */
  lines: readonly LogLine[];
  /** The highest seq known to exist. */
  lastSeq: number;
  /** Up to here, a missing line cannot be read any more. */
  settledTo: number;
  /** A snapshot is needed whatever the seqs say. */
  unread: boolean;
  ended: LogEndedReason | null;
}

export const emptyView: LogView = Object.freeze({
  generation: null,
  past: Object.freeze([]),
  lines: Object.freeze([]),
  lastSeq: 0,
  settledTo: 0,
  unread: true,
  ended: null,
});

/** The agent's own ring cap in lines: the view keeps no more. */
export const viewBound = 1000;

/** A fresh view of a generation the old view leaves behind. */
const startView = (view: LogView, generation: string | null): LogView => ({
  generation,
  past: view.generation === null ? view.past : [...view.past, view.generation],
  lines: [],
  lastSeq: 0,
  settledTo: 0,
  unread: true,
  ended: null,
});

/** Merges two ascending runs by seq; a seq already held keeps its line. */
const mergeLines = (
  held: readonly LogLine[],
  incoming: readonly LogLine[],
): readonly LogLine[] => {
  const merged: LogLine[] = [];
  let i = 0;
  let j = 0;
  let added = false;
  while (i < held.length || j < incoming.length) {
    const a = held[i];
    const b = incoming[j];
    if (b === undefined || (a !== undefined && a.seq < b.seq)) {
      if (a !== undefined) merged.push(a);
      i += 1;
    } else if (a === undefined || b.seq < a.seq) {
      merged.push(b);
      added = true;
      j += 1;
    } else {
      merged.push(a);
      i += 1;
      j += 1;
    }
  }
  return added ? merged : held;
};

/** Keeps the newest viewBound lines; cut lines are settled. */
const bound = (view: LogView): LogView => {
  if (view.lines.length <= viewBound) return view;
  const lines = view.lines.slice(view.lines.length - viewBound);
  const first = lines[0];
  const settledTo =
    first === undefined
      ? view.settledTo
      : Math.max(view.settledTo, first.seq - 1);
  return { ...view, lines, settledTo };
};

const sameLines = (a: readonly LogLine[], b: readonly LogLine[]): boolean =>
  a === b ||
  (a.length === b.length && a.every((line, index) => line === b[index]));

/** The old view when next holds nothing new, else next. */
const settle = (view: LogView, next: LogView): LogView =>
  next.generation === view.generation &&
  next.past === view.past &&
  next.lastSeq === view.lastSeq &&
  next.settledTo === view.settledTo &&
  next.unread === view.unread &&
  next.ended === view.ended &&
  sameLines(next.lines, view.lines)
    ? view
    : next;

/** Applies one live log event; the same view back when nothing changed. */
export function applyLogEvent(view: LogView, event: LogEvent): LogView {
  if (view.past.includes(event.generation)) return view;
  const base =
    event.generation === view.generation
      ? view
      : startView(view, event.generation);
  let next: LogView;
  if (event.event === 'lines') {
    const last = event.lines[event.lines.length - 1];
    next = {
      ...base,
      lines: mergeLines(base.lines, event.lines),
      lastSeq: Math.max(base.lastSeq, last === undefined ? 0 : last.seq),
    };
  } else {
    next = {
      ...base,
      ended: event.reason,
      lastSeq: Math.max(base.lastSeq, event.seq),
    };
  }
  return settle(view, bound(next));
}

/**
 * Applies a snapshot answer. asked is view.generation at the moment the
 * request was sent: when the view has since moved to another generation
 * than the answer's, the answer may be old and the same view comes back,
 * still unread, so the caller reads again.
 */
export function applySnapshot(
  view: LogView,
  logs: DeployLogs,
  asked: string | null,
): LogView {
  const generation = logs.generation ?? null;
  let next: LogView;
  if (generation === view.generation) {
    next = {
      ...view,
      lines: mergeLines(view.lines, logs.lines),
      lastSeq: Math.max(view.lastSeq, logs.lastSeq),
      settledTo: Math.max(view.settledTo, logs.lastSeq),
      unread: false,
      ended: logs.ended ?? view.ended,
    };
  } else if (view.generation === asked) {
    next =
      generation === null
        ? { ...startView(view, null), unread: false }
        : {
            ...startView(view, generation),
            lines: [...logs.lines],
            lastSeq: logs.lastSeq,
            settledTo: logs.lastSeq,
            unread: false,
            ended: logs.ended ?? null,
          };
  } else {
    return view;
  }
  return settle(view, bound(next));
}

/** Whether the view should read a snapshot. */
export function needsSnapshot(view: LogView): boolean {
  if (view.unread) return true;
  let readable = 0;
  for (const line of view.lines) {
    if (line.seq > view.settledTo && line.seq <= view.lastSeq) readable += 1;
  }
  return readable < view.lastSeq - view.settledTo;
}

export type LogSeverity = 'debug' | 'info' | 'warn' | 'error';

const severities: readonly LogSeverity[] = ['debug', 'info', 'warn', 'error'];

/**
 * A line's severity: only a whole-text JSON object whose level is exactly
 * debug, info, warn or error has one. Everything else is unknown; words
 * are never read for a level.
 */
export function severityOf(text: string): LogSeverity | 'unknown' {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    return 'unknown';
  }
  if (!isRecord(parsed)) return 'unknown';
  const level = parsed.level;
  return typeof level === 'string' &&
    (severities as readonly string[]).includes(level)
    ? (level as LogSeverity)
    : 'unknown';
}

export interface LogFilter {
  search: string;
  severity: 'all' | LogSeverity;
  hideUnknown: boolean;
}

export const noFilter: LogFilter = Object.freeze({
  search: '',
  severity: 'all',
  hideUnknown: false,
});

const matchesWith = (
  line: LogLine,
  severity: LogSeverity | 'unknown',
  filter: LogFilter,
): boolean => {
  if (
    filter.search !== '' &&
    !line.text.toLowerCase().includes(filter.search.toLowerCase())
  ) {
    return false;
  }
  if (severity === 'unknown') return !filter.hideUnknown;
  return filter.severity === 'all' || filter.severity === severity;
};

/**
 * Whether a line passes the filter: search is a case-insensitive
 * substring as typed; a level keeps lines of exactly that level and
 * unknown lines; hideUnknown leaves unknown lines out.
 */
export function matchesFilter(line: LogLine, filter: LogFilter): boolean {
  return matchesWith(line, severityOf(line.text), filter);
}

export type LogRow =
  | { kind: 'newRun' }
  | { kind: 'missing'; from: number; to: number; pending: boolean }
  | { kind: 'line'; line: LogLine; severity: LogSeverity | 'unknown' }
  | { kind: 'ended'; reason: LogEndedReason };

/**
 * The rows to draw, in order: a new run marker, then every missing run
 * and matching line by seq, then the ended marker. The filter removes
 * line rows only; markers always stay.
 */
export function logRows(view: LogView, filter: LogFilter): LogRow[] {
  const rows: LogRow[] = [];
  if (view.past.length > 0 && view.generation !== null) {
    rows.push({ kind: 'newRun' });
  }
  const missing = (from: number, to: number): LogRow => ({
    kind: 'missing',
    from,
    to,
    pending: to > view.settledTo,
  });
  let next = 1;
  for (const line of view.lines) {
    if (line.seq > next) rows.push(missing(next, line.seq - 1));
    const severity = severityOf(line.text);
    if (matchesWith(line, severity, filter)) {
      rows.push({ kind: 'line', line, severity });
    }
    next = line.seq + 1;
  }
  if (next <= view.lastSeq) rows.push(missing(next, view.lastSeq));
  if (view.ended !== null) rows.push({ kind: 'ended', reason: view.ended });
  return rows;
}
