// The log viewer's model (#34, slice 2): live events and snapshots
// merged into one view per generation, the missing lines between them,
// severity read only from JSON levels, and the filters over line rows.

import { describe, expect, it } from 'vitest';

import type { ChannelMessage, DeployLogs, LogLine } from '@kpv/schema';

import shared from '../../../../schema/fixtures/channel-messages.json';
import type { LogEvent, LogFilter, LogRow, LogView } from './logs.ts';
import {
  applyLogEvent,
  applySnapshot,
  emptyView,
  logRows,
  matchesFilter,
  needsSnapshot,
  noFilter,
  parseLogEvent,
  severityOf,
  viewBound,
} from './logs.ts';

const genA = 'log-0123456789abcdef';
const genB = 'log-fedcba9876543210';

const fixture = (name: string): ChannelMessage => {
  const found = shared.valid.find((entry) => entry.name === name);
  if (found === undefined) throw new Error(`no fixture ${name}`);
  return found.message as unknown as ChannelMessage;
};

const logMessage = (payload: Record<string, unknown>): ChannelMessage => ({
  kind: 'log',
  pipelineId: 'orders-to-billing',
  payload,
});

const line = (seq: number, text = `line ${seq}`): LogLine => ({
  seq,
  stream: 'out',
  text,
});

const range = (from: number, to: number): LogLine[] =>
  Array.from({ length: to - from + 1 }, (_, index) => line(from + index));

const lines = (generation: string, from: number, to: number): LogEvent => ({
  event: 'lines',
  generation,
  lines: range(from, to),
});

const ended = (generation: string, seq: number): LogEvent => ({
  event: 'ended',
  generation,
  seq,
  reason: 'replaced',
});

/** A snapshot of retained lines, following unless said otherwise. */
const snapshot = (
  generation: string | null,
  retained: LogLine[],
  extra: Partial<DeployLogs> = {},
): DeployLogs => {
  const first = retained[0];
  const last = retained[retained.length - 1];
  return {
    ...(generation === null ? {} : { generation }),
    following: generation !== null,
    lastSeq: last === undefined ? 0 : last.seq,
    ...(first === undefined ? {} : { firstSeq: first.seq }),
    droppedBefore: first === undefined ? 0 : first.seq - 1,
    lines: retained,
    ...extra,
  };
};

const apply = (view: LogView, ...events: LogEvent[]): LogView =>
  events.reduce(applyLogEvent, view);

const seqs = (view: LogView): number[] => view.lines.map((held) => held.seq);

const markers = (rows: LogRow[]): LogRow[] =>
  rows.filter((row) => row.kind !== 'line');

const deepFreeze = <T>(value: T): T => {
  if (typeof value === 'object' && value !== null) {
    for (const inner of Object.values(value)) deepFreeze(inner);
    Object.freeze(value);
  }
  return value;
};

describe('parseLogEvent', () => {
  it('reads the shared lines and ended fixtures and refuses the bare log message', () => {
    expect(parseLogEvent(fixture('a-log-lines-message'))).toEqual({
      event: 'lines',
      generation: genA,
      lines: [
        { seq: 1, stream: 'out', text: 'consumer started' },
        { seq: 2, stream: 'err', text: '…[truncated]' },
      ],
    });
    expect(parseLogEvent(fixture('a-log-ended-message'))).toEqual({
      event: 'ended',
      generation: genA,
      seq: 42,
      reason: 'replaced',
    });
    expect(parseLogEvent(fixture('a-log-message'))).toBeNull();
  });

  it('refuses malformed payloads and tolerates an extra field', () => {
    const good = { event: 'lines', generation: genA, lines: [line(1)] };
    expect(parseLogEvent({ ...logMessage(good), kind: 'deploy' })).toBeNull();
    expect(
      parseLogEvent(logMessage({ ...good, generation: 'log-0123' })),
    ).toBeNull();
    expect(
      parseLogEvent(
        logMessage({ ...good, generation: 'log-0123456789ABCDEF' }),
      ),
    ).toBeNull();
    expect(parseLogEvent(logMessage({ ...good, lines: [] }))).toBeNull();
    expect(
      parseLogEvent(logMessage({ ...good, lines: [line(2), line(1)] })),
    ).toBeNull();
    expect(
      parseLogEvent(logMessage({ ...good, lines: [line(1), line(1)] })),
    ).toBeNull();
    expect(
      parseLogEvent(
        logMessage({
          event: 'ended',
          generation: genA,
          seq: 3,
          reason: 'crashed',
        }),
      ),
    ).toBeNull();
    expect(
      parseLogEvent(
        logMessage({
          event: 'ended',
          generation: genA,
          seq: -1,
          reason: 'stopped',
        }),
      ),
    ).toBeNull();
    expect(parseLogEvent(logMessage({ ...good, extra: true }))).toEqual(good);
  });
});

describe('applyLogEvent and applySnapshot', () => {
  it('merges live lines 5 to 6 with a snapshot of 1 to 5, each once', () => {
    const live = apply(emptyView, lines(genA, 5, 6));
    const view = applySnapshot(live, snapshot(genA, range(1, 5)), null);
    expect(seqs(view)).toEqual([1, 2, 3, 4, 5, 6]);
    expect(markers(logRows(view, noFilter))).toEqual([]);
    expect(needsSnapshot(view)).toBe(false);
  });

  it('shows a live gap as pending until a snapshot fills it', () => {
    const live = apply(emptyView, lines(genA, 1, 2), lines(genA, 5, 5));
    expect(markers(logRows(live, noFilter))).toEqual([
      { kind: 'missing', from: 3, to: 4, pending: true },
    ]);
    expect(needsSnapshot(live)).toBe(true);
    const view = applySnapshot(live, snapshot(genA, range(1, 5)), genA);
    expect(seqs(view)).toEqual([1, 2, 3, 4, 5]);
    expect(markers(logRows(view, noFilter))).toEqual([]);
    expect(needsSnapshot(view)).toBe(false);
  });

  it('settles a gap the snapshot no longer holds', () => {
    const live = apply(emptyView, lines(genA, 1, 2), lines(genA, 5, 5));
    const view = applySnapshot(live, snapshot(genA, [line(5)]), genA);
    expect(markers(logRows(view, noFilter))).toEqual([
      { kind: 'missing', from: 3, to: 4, pending: false },
    ]);
    expect(needsSnapshot(view)).toBe(false);
  });

  it('shows an evicted start as missing and settled', () => {
    const view = applySnapshot(
      emptyView,
      snapshot(genA, range(101, 103), { droppedBefore: 100 }),
      null,
    );
    const rows = logRows(view, noFilter);
    expect(rows[0]).toEqual({
      kind: 'missing',
      from: 1,
      to: 100,
      pending: false,
    });
    expect(rows).toHaveLength(4);
    expect(needsSnapshot(view)).toBe(false);
  });

  it('shows lines an ended event counts but never delivered as pending', () => {
    const view = apply(emptyView, lines(genA, 1, 2), ended(genA, 4));
    expect(markers(logRows(view, noFilter))).toEqual([
      { kind: 'missing', from: 3, to: 4, pending: true },
      { kind: 'ended', reason: 'replaced' },
    ]);
  });

  it('starts a new run on a live event of a new generation and ignores the old one after', () => {
    const old = applySnapshot(emptyView, snapshot(genA, range(1, 3)), null);
    const view = applyLogEvent(old, lines(genB, 1, 2));
    expect(view.generation).toBe(genB);
    expect(view.past).toEqual([genA]);
    expect(seqs(view)).toEqual([1, 2]);
    expect(logRows(view, noFilter)[0]).toEqual({ kind: 'newRun' });
    expect(needsSnapshot(view)).toBe(true);
    expect(applyLogEvent(view, lines(genA, 4, 4))).toBe(view);
    expect(applyLogEvent(view, ended(genA, 4))).toBe(view);
  });

  it('drops an older snapshot once a live event moved the view', () => {
    const old = applySnapshot(emptyView, snapshot(genA, range(1, 3)), null);
    const asked = old.generation;
    const moved = applyLogEvent(old, lines(genB, 1, 1));
    const view = applySnapshot(moved, snapshot(genA, range(1, 4)), asked);
    expect(view).toBe(moved);
    expect(view.unread).toBe(true);
    expect(needsSnapshot(view)).toBe(true);
  });

  it('adopts a newer generation from a snapshot when the view did not move', () => {
    const old = applySnapshot(emptyView, snapshot(genA, range(1, 3)), null);
    const view = applySnapshot(old, snapshot(genB, range(1, 2)), genA);
    expect(view.generation).toBe(genB);
    expect(view.past).toEqual([genA]);
    expect(seqs(view)).toEqual([1, 2]);
    expect(view.unread).toBe(false);
    expect(needsSnapshot(view)).toBe(false);
  });

  it('empties the view on an agent restart, with no new run marker', () => {
    const old = applySnapshot(emptyView, snapshot(genA, range(1, 3)), null);
    const view = applySnapshot(old, snapshot(null, []), genA);
    expect(view.generation).toBeNull();
    expect(view.lines).toEqual([]);
    expect(view.lastSeq).toBe(0);
    expect(logRows(view, noFilter)).toEqual([]);
    expect(needsSnapshot(view)).toBe(false);
  });

  it('keeps an ended event that overtook an older snapshot', () => {
    const live = apply(emptyView, lines(genA, 1, 3), ended(genA, 3));
    const view = applySnapshot(live, snapshot(genA, range(1, 3)), null);
    expect(view.ended).toBe('replaced');
    expect(logRows(view, noFilter).at(-1)).toEqual({
      kind: 'ended',
      reason: 'replaced',
    });
    expect(needsSnapshot(view)).toBe(false);
  });

  it('keeps the newest viewBound lines and never asks for the cut ones', () => {
    const events = Array.from({ length: 12 }, (_, index) =>
      lines(genA, index * 100 + 1, index * 100 + 100),
    );
    const live = apply(emptyView, ...events);
    expect(live.lines).toHaveLength(viewBound);
    expect(live.lines[0]?.seq).toBe(201);
    expect(live.lastSeq).toBe(1200);
    const view = applySnapshot(
      live,
      snapshot(genA, range(201, 1200), { droppedBefore: 200 }),
      null,
    );
    expect(view.lines).toHaveLength(viewBound);
    expect(needsSnapshot(view)).toBe(false);
    expect(markers(logRows(view, noFilter))).toEqual([
      { kind: 'missing', from: 1, to: 200, pending: false },
    ]);
  });

  it('gives the same view back for a repeated event and changes no frozen input', () => {
    const event = deepFreeze(lines(genA, 1, 3));
    const once = applyLogEvent(emptyView, event);
    expect(applyLogEvent(once, event)).toBe(once);
    const endedEvent = deepFreeze(ended(genA, 3));
    const closed = applyLogEvent(once, endedEvent);
    expect(applyLogEvent(closed, endedEvent)).toBe(closed);

    const view = deepFreeze(closed);
    const before = structuredClone(view);
    const logs = deepFreeze(snapshot(genA, range(1, 5)));
    const logsBefore = structuredClone(logs);
    const filter = deepFreeze<LogFilter>({
      search: 'line',
      severity: 'info',
      hideUnknown: false,
    });
    applySnapshot(view, logs, genA);
    applySnapshot(view, snapshot(genB, range(1, 2)), genA);
    applyLogEvent(view, lines(genB, 1, 1));
    logRows(view, filter);
    expect(view).toEqual(before);
    expect(logs).toEqual(logsBefore);
    expect(emptyView).toEqual({
      generation: null,
      past: [],
      lines: [],
      lastSeq: 0,
      settledTo: 0,
      unread: true,
      ended: null,
    });
  });
});

describe('severityOf', () => {
  it('reads only an exact JSON level and calls everything else unknown', () => {
    expect(severityOf('{"level":"debug","msg":"x"}')).toBe('debug');
    expect(severityOf('{"level":"info"}')).toBe('info');
    expect(severityOf(' {"level":"warn"} ')).toBe('warn');
    expect(severityOf('{"msg":"boom","level":"error"}')).toBe('error');

    expect(severityOf('an error occurred in the consumer')).toBe('unknown');
    expect(severityOf('ERROR consumer failed')).toBe('unknown');
    expect(severityOf('{"level":"ERROR"}')).toBe('unknown');
    expect(severityOf('{"level":"warning"}')).toBe('unknown');
    expect(severityOf('[{"level":"error"}]')).toBe('unknown');
    expect(severityOf('null')).toBe('unknown');
    expect(severityOf('42')).toBe('unknown');
    expect(severityOf('{"level":"error","msg":"cut…[truncated]')).toBe(
      'unknown',
    );
    expect(severityOf('')).toBe('unknown');
  });
});

describe('filters', () => {
  const info = line(1, '{"level":"info","msg":"Consumer Started"}');
  const error = line(2, '{"level":"error","msg":"lost broker"}');
  const prose = line(3, 'Traceback (most recent call last):');

  it('searches case-insensitively, as typed', () => {
    const search = (text: string): LogFilter => ({ ...noFilter, search: text });
    expect(matchesFilter(info, search('consumer started'))).toBe(true);
    expect(matchesFilter(info, search('CONSUMER'))).toBe(true);
    expect(matchesFilter(info, search(' consumer'))).toBe(false);
    expect(matchesFilter(prose, search(''))).toBe(true);
  });

  it('keeps unknown lines under a level unless hidden', () => {
    const errors: LogFilter = { ...noFilter, severity: 'error' };
    expect(matchesFilter(error, errors)).toBe(true);
    expect(matchesFilter(info, errors)).toBe(false);
    expect(matchesFilter(prose, errors)).toBe(true);
    expect(matchesFilter(prose, { ...errors, hideUnknown: true })).toBe(false);
    expect(matchesFilter(prose, { ...noFilter, hideUnknown: true })).toBe(
      false,
    );
    expect(matchesFilter(info, { ...noFilter, hideUnknown: true })).toBe(true);
  });

  it('removes line rows only, never markers', () => {
    const old = applySnapshot(emptyView, snapshot(genA, range(1, 2)), null);
    const view = apply(
      old,
      { event: 'lines', generation: genB, lines: [info, prose] },
      { event: 'lines', generation: genB, lines: [line(5, error.text)] },
      ended(genB, 6),
    );
    const expected: LogRow[] = [
      { kind: 'newRun' },
      { kind: 'missing', from: 2, to: 2, pending: true },
      { kind: 'missing', from: 4, to: 4, pending: true },
      { kind: 'missing', from: 6, to: 6, pending: true },
      { kind: 'ended', reason: 'replaced' },
    ];
    const filters: LogFilter[] = [
      noFilter,
      { search: 'nothing matches this', severity: 'all', hideUnknown: true },
      { search: '', severity: 'debug', hideUnknown: true },
      { search: '', severity: 'warn', hideUnknown: false },
    ];
    for (const filter of filters) {
      expect(markers(logRows(view, filter))).toEqual(expected);
    }
    expect(
      logRows(view, { ...noFilter, severity: 'error' })
        .filter((row) => row.kind === 'line')
        .map((row) => (row.kind === 'line' ? row.line.seq : 0)),
    ).toEqual([3, 5]);
  });
});
