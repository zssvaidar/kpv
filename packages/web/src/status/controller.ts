// The runtime status views (#35, slice 2): one controller per session
// that owns the status of every pipeline the page shows, the list's
// entries or the one opened. For each target it takes a hold on the
// monitor's `watch`, then asks the status query once, because the
// channel has no replay and a status message is sent only on change.
// After that only pushes change a view: there are no timers and no
// repeated queries.
//
// Bounds: the agent closes a connection above 64 subscriptions, so at
// most `watchLimit` targets are watched and the rest say so; at most
// `queryLimit` queries are in flight, the rest wait in order. Targets
// that share an id (`duplicate`) cannot be told apart on the channel,
// so they are neither watched nor queried.

import type { DeployError, PipelineLocation } from '@kpv/schema';

import type { AgentClient } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';
import type { ConnectionMonitor } from '../connection/monitor.ts';
import { parseStatus, type RuntimeStatus } from './channel.ts';

export interface StatusTarget {
  location: PipelineLocation;
  pipelineId: string;
  duplicate: boolean;
}

export type StatusView =
  | { kind: 'known'; status: RuntimeStatus }
  | { kind: 'checking' }
  | { kind: 'disconnected' }
  | { kind: 'duplicate' }
  | { kind: 'notWatched' }
  | { kind: 'unreadable' }
  | { kind: 'refused'; error: DeployError }
  | { kind: 'problem'; problem: RequestProblem };

export type StatusViews = ReadonlyMap<string, StatusView>;

/** The most targets watched at once; the agent allows 64 subscriptions. */
export const watchLimit = 32;

/** The most status queries in flight at once. */
export const queryLimit = 4;

/** The key a target's view is kept under: its root, directory and id. */
export const statusKey = (location: PipelineLocation, pipelineId: string) =>
  [location.root, location.directory ?? '', pipelineId].join('\u0000');

export interface StatusController {
  current: () => StatusViews;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  /** Makes these targets the whole set, in the order they are shown. */
  setTargets(targets: readonly StatusTarget[]): void;
}

interface Entry {
  target: StatusTarget;
  /** The monitor hold's release while watched, else null. */
  release: (() => void) | null;
  /** Where this entry's query is. */
  query: 'none' | 'waiting' | 'inFlight';
  /** Bumped to drop the answer of a query already sent. */
  ticket: number;
}

const only = (status: RuntimeStatus): RuntimeStatus => {
  const kept: RuntimeStatus = {
    state: status.state,
    derivedAt: status.derivedAt,
  };
  if (status.reason !== undefined) kept.reason = status.reason;
  if (status.exitCode !== undefined) kept.exitCode = status.exitCode;
  return kept;
};

const sameView = (a: StatusView | undefined, b: StatusView): boolean => {
  if (a === undefined || a.kind !== b.kind) return false;
  switch (b.kind) {
    case 'known': {
      const s = (a as typeof b).status;
      return (
        s.state === b.status.state &&
        s.reason === b.status.reason &&
        s.exitCode === b.status.exitCode &&
        s.derivedAt === b.status.derivedAt
      );
    }
    case 'refused':
      return (a as typeof b).error === b.error;
    case 'problem':
      return (a as typeof b).problem === b.problem;
    default:
      return true;
  }
};

export function createStatusController(
  client: AgentClient | null,
  monitor: ConnectionMonitor,
): StatusController {
  let views: Map<string, StatusView> = new Map();
  /** A copy of `views` being changed, until the change is published. */
  let draft: Map<string, StatusView> | null = null;
  const listeners = new Set<() => void>();
  const entries = new Map<string, Entry>();
  let online = false;
  /** Keys waiting for a query slot, in order. */
  let queue: string[] = [];
  let inFlight = 0;
  /** Bumped by a disconnect, so answers from before it free nothing. */
  let epoch = 0;
  let unregister: (() => void) | null = null;

  const setView = (key: string, view: StatusView) => {
    const from = draft ?? views;
    if (sameView(from.get(key), view)) return;
    draft ??= new Map(views);
    draft.set(key, view);
  };
  const dropView = (key: string) => {
    if (!(draft ?? views).has(key)) return;
    draft ??= new Map(views);
    draft.delete(key);
  };
  const publish = () => {
    if (draft === null) return;
    views = draft;
    draft = null;
    for (const listener of listeners) listener();
  };

  const cancelQuery = (entry: Entry) => {
    entry.ticket += 1;
    entry.query = 'none';
  };

  const send = (key: string, entry: Entry) => {
    if (client === null) return;
    inFlight += 1;
    entry.query = 'inFlight';
    const ticket = entry.ticket;
    const sentIn = epoch;
    // A call that throws is an unanswered one, so its slot is freed.
    const answer = client
      .deployStatus(entry.target.location)
      .catch(() => ({ kind: 'unreachable' as const }));
    void answer.then((result) => {
      // A disconnect since freed every slot and dropped this answer.
      if (sentIn !== epoch) return;
      inFlight -= 1;
      if (entries.get(key) === entry && entry.ticket === ticket) {
        entry.query = 'none';
        if (result.kind === 'ok') {
          setView(key, { kind: 'known', status: only(result.value) });
        } else if (result.kind === 'error') {
          setView(key, { kind: 'refused', error: result.error });
        } else {
          setView(key, {
            kind: 'problem',
            problem:
              result.kind === 'failed'
                ? { kind: 'failed', status: result.status }
                : { kind: result.kind },
          });
        }
      }
      pump();
      publish();
    });
  };

  const pump = () => {
    while (inFlight < queryLimit && queue.length > 0) {
      const key = queue.shift() as string;
      const entry = entries.get(key);
      if (entry === undefined || entry.query !== 'waiting') continue;
      send(key, entry);
    }
  };

  const query = (key: string, entry: Entry) => {
    if (client === null || !online || entry.query !== 'none') return;
    entry.query = 'waiting';
    queue.push(key);
  };

  /** Watches an entry, then shows it checking and queries it. */
  const watch = (key: string, entry: Entry) => {
    entry.release ??= monitor.watch(entry.target.pipelineId);
    if (online) {
      setView(key, { kind: 'checking' });
      query(key, entry);
    } else {
      setView(key, { kind: 'disconnected' });
    }
  };

  const unwatch = (entry: Entry) => {
    entry.release?.();
    entry.release = null;
    cancelQuery(entry);
  };

  const onMessage: Parameters<ConnectionMonitor['onMessage']>[0] = (
    message,
  ) => {
    if (!online) return;
    const status = parseStatus(message);
    if (status === null) return;
    for (const [key, entry] of entries) {
      if (entry.release === null) continue;
      if (entry.target.pipelineId !== message.pipelineId) continue;
      // A push is at least as new as any answer still to come.
      cancelQuery(entry);
      setView(
        key,
        status === 'unreadable'
          ? { kind: 'unreadable' }
          : { kind: 'known', status: only(status) },
      );
    }
    publish();
  };

  return {
    current: () => views,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setOnline(next) {
      if (next === online) return;
      online = next;
      if (!online) {
        epoch += 1;
        inFlight = 0;
        queue = [];
        for (const [key, entry] of entries) {
          cancelQuery(entry);
          if (entry.release !== null) setView(key, { kind: 'disconnected' });
        }
      } else {
        for (const [key, entry] of entries) {
          if (entry.release === null) continue;
          setView(key, { kind: 'checking' });
          query(key, entry);
        }
        pump();
      }
      publish();
    },
    setTargets(targets) {
      const wanted = new Map<string, StatusTarget>();
      for (const target of targets) {
        const key = statusKey(target.location, target.pipelineId);
        if (!wanted.has(key)) wanted.set(key, target);
      }
      for (const [key, entry] of entries) {
        if (wanted.has(key)) continue;
        unwatch(entry);
        entries.delete(key);
        dropView(key);
      }
      let watched = 0;
      for (const [key, target] of wanted) {
        let entry = entries.get(key);
        if (entry === undefined) {
          entry = { target, release: null, query: 'none', ticket: 0 };
          entries.set(key, entry);
        } else {
          entry.target = target;
        }
        if (target.duplicate) {
          unwatch(entry);
          setView(key, { kind: 'duplicate' });
          continue;
        }
        watched += 1;
        if (watched > watchLimit) {
          unwatch(entry);
          setView(key, { kind: 'notWatched' });
          continue;
        }
        if (entry.release === null) {
          watch(key, entry);
          continue;
        }
        const view = (draft ?? views).get(key);
        if (online && (view?.kind === 'refused' || view?.kind === 'problem')) {
          setView(key, { kind: 'checking' });
          query(key, entry);
        }
      }
      pump();
      if (entries.size > 0 && unregister === null) {
        unregister = monitor.onMessage(onMessage);
      } else if (entries.size === 0 && unregister !== null) {
        unregister();
        unregister = null;
      }
      publish();
    },
  };
}
