// The container log viewer's owning state (#34, slice 2): one opened
// pipeline's log, followed through the channel's log events and filled
// by the snapshot query (`client.ts`'s `deployLogs`), because the
// channel has no replay. The merging, gaps and generations are the
// model's (`logs.ts`); this file decides when to read.
//
// It is active only while the agent is there and the panel is shown.
// Becoming active it subscribes first (one hold on the monitor's
// `watch`) and reads second, so no line falls between the two. There is
// never more than one read in flight, nor more than one started per
// second: a read is sent when the view needs one (a gap, a generation
// the snapshot has not confirmed) or one is due, and otherwise waits
// for the cooling time to pass. A failed read stops automatic reads
// until a new log event, becoming active again, or retry().
//
// Nothing is stored outside memory, and no line is written to the
// console.

import type {
  ChannelMessage,
  DeployError,
  PipelineLocation,
} from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';
import type { ConnectionMonitor, Timers } from '../connection/monitor.ts';
import {
  applyLogEvent,
  applySnapshot,
  emptyView,
  needsSnapshot,
  noFilter,
  parseLogEvent,
  type LogFilter,
  type LogView,
} from './logs.ts';

/** The least time between the starts of two reads. */
const coolingMs = 1000;

/** How long without a log event before the quiet check runs. */
const quietMs = 1000;

/**
 * The agent's logPublishCap (agent/internal/deploy/logs.go): it
 * publishes at most 200 lines per 100 ms window, and the lines past the
 * cap stay in its ring unpublished. A gap in the middle of a burst shows
 * as a seq gap in the next event, but lines cut at the end of a burst
 * are followed by no event at all, so nothing on the channel reveals
 * them. The quiet check covers that: after 200 or more live lines and
 * then a second of silence, it reads.
 */
const logPublishCap = 200;

export interface LogsState {
  online: boolean;
  /** Whether the deploy panel, and so this log, is shown. */
  shown: boolean;
  view: LogView;
  filter: LogFilter;
  /** A read is in flight. */
  reading: boolean;
  /** The last read's typed refusal. */
  failure: DeployError | null;
  /** The last read that got no usable answer. */
  problem: RequestProblem | null;
}

export interface LogsController {
  current: () => LogsState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  setShown(shown: boolean): void;
  setFilter(next: Partial<LogFilter>): void;
  /** Reads again after a failed read. */
  retry(): void;
  /** Unregisters, releases the hold and stops every timer. For the
   * pipeline's close, when this controller is replaced. */
  dispose(): void;
}

const browserTimers: Timers = {
  setTimeout: (callback, ms) => globalThis.setTimeout(callback, ms),
  clearTimeout: (handle) =>
    globalThis.clearTimeout(handle as ReturnType<typeof setTimeout>),
};

const problemOf = (
  result: Exclude<AgentResult<unknown, DeployError>, { kind: 'ok' | 'error' }>,
): RequestProblem =>
  result.kind === 'failed'
    ? { kind: 'failed', status: result.status }
    : { kind: result.kind };

export function createLogsController(
  client: AgentClient | null,
  location: PipelineLocation,
  monitor: ConnectionMonitor | null,
  pipelineId: string,
  options: { timers?: Timers } = {},
): LogsController {
  const timers = options.timers ?? browserTimers;
  let state: LogsState = {
    online: false,
    shown: false,
    view: emptyView,
    filter: noFilter,
    reading: false,
    failure: null,
    problem: null,
  };
  const listeners = new Set<() => void>();
  let disposed = false;
  let active = false;
  let unregister: (() => void) | null = null;
  /** The one subscription hold, while there is one. */
  let release: (() => void) | null = null;
  /** Bumped by every request and every leaving; an answer whose number
   * is not the current one is dropped. */
  let requestSequence = 0;
  let inFlight = false;
  let cooling = false;
  let coolingTimer: unknown = null;
  let quietTimer: unknown = null;
  /** The next quiet check reads whatever it counted. */
  let quietReads = false;
  /** Live lines counted since the last quiet check. */
  let counted = 0;
  let due = false;
  let blocked = false;

  const set = (next: Partial<LogsState>) => {
    let changed = false;
    for (const key of Object.keys(next) as (keyof LogsState)[]) {
      if (next[key] !== state[key]) changed = true;
    }
    if (!changed) return;
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  const where = (): PipelineLocation =>
    location.directory === undefined
      ? { root: location.root }
      : { root: location.root, directory: location.directory };

  const clearTimers = () => {
    if (coolingTimer !== null) timers.clearTimeout(coolingTimer);
    if (quietTimer !== null) timers.clearTimeout(quietTimer);
    coolingTimer = null;
    quietTimer = null;
    cooling = false;
    quietReads = false;
    counted = 0;
    due = false;
  };

  const armQuiet = () => {
    if (quietTimer !== null) timers.clearTimeout(quietTimer);
    quietTimer = timers.setTimeout(() => {
      quietTimer = null;
      if (quietReads || counted >= logPublishCap) due = true;
      quietReads = false;
      counted = 0;
      pump();
    }, quietMs);
  };

  const pump = () => {
    if (!active || client === null || inFlight || cooling || blocked) return;
    if (!due && !needsSnapshot(state.view)) return;
    due = false;
    inFlight = true;
    const asked = state.view.generation;
    const n = ++requestSequence;
    cooling = true;
    coolingTimer = timers.setTimeout(() => {
      coolingTimer = null;
      cooling = false;
      pump();
    }, coolingMs);
    set({ reading: true });
    void client
      .deployLogs(where())
      .then((result) => {
        if (n !== requestSequence) return;
        inFlight = false;
        if (result.kind === 'ok') {
          set({
            view: applySnapshot(state.view, result.value, asked),
            reading: false,
            failure: null,
            problem: null,
          });
          pump();
        } else if (result.kind === 'error') {
          blocked = true;
          set({ reading: false, failure: result.error, problem: null });
        } else {
          blocked = true;
          set({ reading: false, failure: null, problem: problemOf(result) });
        }
      })
      .catch(() => {
        if (n !== requestSequence) return;
        inFlight = false;
        blocked = true;
        set({
          reading: false,
          failure: null,
          problem: { kind: 'unreachable' },
        });
      });
  };

  const onMessage = (message: ChannelMessage) => {
    if (!active || message.pipelineId !== pipelineId) return;
    if (message.kind !== 'log') return;
    const event = parseLogEvent(message);
    blocked = false;
    if (event === null) {
      due = true;
      pump();
      return;
    }
    set({ view: applyLogEvent(state.view, event) });
    if (event.event === 'lines') counted += event.lines.length;
    armQuiet();
    pump();
  };

  const activate = () => {
    active = true;
    unregister = monitor?.onMessage(onMessage) ?? null;
    if (release === null && monitor !== null) {
      release = monitor.watch(pipelineId);
    }
    blocked = false;
    if (!state.view.unread) set({ view: { ...state.view, unread: true } });
    // This check always reads: it covers a line published between the
    // first read and the subscription taking effect.
    quietReads = true;
    armQuiet();
    pump();
  };

  /** Leaves active. The view stays, so the last lines stay readable. */
  const deactivate = () => {
    active = false;
    unregister?.();
    unregister = null;
    clearTimers();
    requestSequence++;
    inFlight = false;
    set({ reading: false });
  };

  const releaseHold = () => {
    release?.();
    release = null;
  };

  /** Moves to whatever the state now says: active or not. */
  const settle = () => {
    const want = state.online && state.shown && !disposed;
    if (want && !active) activate();
    else if (!want && active) deactivate();
  };

  return {
    current: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setOnline(online) {
      // A dispose followed by online again (the shell's effect cleanup
      // and re-run) brings the controller back, as the deploy
      // controller does.
      if (online && disposed) disposed = false;
      set({ online });
      // The agent going away keeps the hold: the monitor subscribes it
      // again on reconnect.
      settle();
    },
    setShown(shown) {
      set({ shown });
      settle();
      if (!shown) releaseHold();
    },
    setFilter(next) {
      const filter = { ...state.filter, ...next };
      if (
        filter.search === state.filter.search &&
        filter.severity === state.filter.severity &&
        filter.hideUnknown === state.filter.hideUnknown
      ) {
        return;
      }
      set({ filter });
    },
    retry() {
      if (!active) return;
      blocked = false;
      due = true;
      pump();
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      settle();
      releaseHold();
    },
  };
}
