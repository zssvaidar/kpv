// The agent connection state, which the page always shows.
//
// The push channel is the liveness signal: while its WebSocket is open the
// agent is there and has accepted us. When it is not open -- it failed to
// open, or it dropped -- a WebSocket cannot say why: a refused handshake and
// an agent that is not running both end in the same close event. So a drop is
// followed by one plain request through the client, and that request's
// outcome is the state, because a request does say why (see api/client.ts):
//
//   - no answer at all: `unreachable`, and reconnecting with backoff.
//   - the uniform rejection: `unauthenticated`, and no reconnecting. The token
//     this page holds is not the agent's, and waiting will not change that;
//     re-opening the agent's startup URL will.
//   - any other answer: `failed`, the agent is there but not well, and
//     reconnecting with backoff.
//   - a healthy answer: the channel alone failed, so reconnecting with backoff.
//
// A page with no token at all -- the reload after the token was stripped from
// the URL -- is `unauthenticated` from the start and makes no request.

import type { ChannelMessage } from '@kpv/schema';

/**
 * The one thing a client may send on the channel, spelled here because
 * @kpv/schema's generated types carry only reachable definitions and
 * the command is one of the unreachable ones: subscribe or unsubscribe
 * one pipeline, nothing that reads, writes or starts anything. Only the
 * monitor sends it, through `watch`.
 */
interface ChannelCommand {
  command: 'subscribe' | 'unsubscribe';
  pipelineId: string;
}

import type { AgentClient } from '../api/client.ts';
import { createBackoff, type Backoff } from './backoff.ts';

export type ConnectionState =
  /** Opening the channel; `retryInMs` is set while waiting to try again. */
  | { status: 'connecting'; retryInMs?: number }
  | { status: 'connected' }
  /** The agent is refusing this page, or the page has no token to offer. */
  | { status: 'unauthenticated'; reason: 'missing-token' | 'rejected' }
  /** Nothing answered: the agent is not running, or not where it was. */
  | { status: 'unreachable'; retryInMs: number }
  /** The agent answered, but not with anything this page understands. */
  | { status: 'failed'; httpStatus: number; retryInMs: number };

/** Timers, so a test can run the backoff without waiting for it. */
export interface Timers {
  setTimeout(callback: () => void, ms: number): unknown;
  clearTimeout(handle: unknown): void;
}

/** A handler for one message the agent pushes on the channel (#32, slice 2). */
export type ChannelMessageHandler = (message: ChannelMessage) => void;

// `current` and `subscribe` are properties rather than methods because React's
// useSyncExternalStore is handed them detached from the monitor.
export interface ConnectionMonitor {
  /** The current state. */
  current: () => ConnectionState;
  /** Calls `listener` on every change; returns the unsubscribe. */
  subscribe: (listener: () => void) => () => void;
  /** Starts connecting. Calling it again does nothing. */
  start(): void;
  /** Closes the channel and stops reconnecting. */
  stop(): void;
  /**
   * Registers a handler for messages the agent pushes, and returns its
   * removal. The monitor stays the channel's only socket owner (#32,
   * slice 2): a deploy controller registers here instead of opening a
   * second socket, and a frame that is not JSON, or a handler that
   * throws, reaches nobody else — liveness is decided by the socket and
   * the probe, never by a payload.
   */
  onMessage: (handler: ChannelMessageHandler) => () => void;
  /**
   * Holds the channel subscription for one pipeline, and returns its
   * release. The agent keeps one set of subscriptions per socket, so
   * one unsubscribe would end that pipeline's messages for everything
   * on the page: the monitor is their one owner and counts holders.
   * The first holder sends subscribe if the socket is open; the last
   * release sends unsubscribe if it is; a release called twice counts
   * once. Every socket open subscribes each held id again before the
   * state becomes connected, so a listener that queries on connected
   * does so after the subscribe (the channel has no replay).
   */
  watch: (pipelineId: string) => () => void;
}

const browserTimers: Timers = {
  setTimeout: (callback, ms) => globalThis.setTimeout(callback, ms),
  clearTimeout: (handle) =>
    globalThis.clearTimeout(handle as ReturnType<typeof setTimeout>),
};

/**
 * Creates the monitor. `client` is `null` when the page has no token, which is
 * the one case that is decided without asking the agent.
 */
export function createConnectionMonitor(
  client: AgentClient | null,
  options: { timers?: Timers; backoff?: Backoff } = {},
): ConnectionMonitor {
  const timers = options.timers ?? browserTimers;
  const backoff = options.backoff ?? createBackoff();
  const listeners = new Set<() => void>();
  const messageHandlers = new Set<ChannelMessageHandler>();
  let state: ConnectionState =
    client === null
      ? { status: 'unauthenticated', reason: 'missing-token' }
      : { status: 'connecting' };
  let started = false;
  let stopped = false;
  let socket: WebSocket | null = null;
  let timer: unknown = null;
  /** Holders per pipeline id; an id is here only while held. */
  const holders = new Map<string, number>();

  // Writes one command on the open socket, if there is one. Sent while
  // disconnected it is dropped: the next open subscribes every held id.
  function send(command: ChannelCommand) {
    // readyState 1 is OPEN, spelled as the number because naming the
    // WebSocket global is what the lint rule reserves for client.ts's
    // one constructor.
    if (socket === null || socket.readyState !== 1) {
      return;
    }
    try {
      socket.send(JSON.stringify(command));
    } catch {
      // The close that follows a failed send is handled in connect.
    }
  }

  function set(next: ConnectionState) {
    state = next;
    for (const listener of listeners) {
      listener();
    }
  }

  function connect(agent: AgentClient) {
    timer = null;
    if (stopped) {
      return;
    }
    if (state.status !== 'connecting' || state.retryInMs !== undefined) {
      set({ status: 'connecting' });
    }
    const ws = agent.openChannel();
    socket = ws;
    ws.addEventListener('open', () => {
      if (socket !== ws || stopped) {
        return;
      }
      backoff.reset();
      // A new socket starts with no subscriptions.
      for (const pipelineId of holders.keys()) {
        send({ command: 'subscribe', pipelineId });
      }
      set({ status: 'connected' });
    });
    // Inbound messages go to whoever registered, this socket being the
    // only one. A frame that does not parse, or a handler that throws,
    // is dropped for that handler alone: the socket's own liveness
    // (open/close above) is untouched by payloads.
    ws.addEventListener('message', (event) => {
      if (socket !== ws || stopped) {
        return;
      }
      let message: ChannelMessage;
      try {
        message = JSON.parse(String(event.data)) as ChannelMessage;
      } catch {
        return;
      }
      for (const handler of messageHandlers) {
        try {
          handler(message);
        } catch {
          // One handler's failure reaches no other handler.
        }
      }
    });
    // An error is always followed by a close, so the close is the one place
    // a drop is handled.
    ws.addEventListener('close', () => {
      if (socket !== ws || stopped) {
        return;
      }
      socket = null;
      void diagnose(agent);
    });
  }

  async function diagnose(agent: AgentClient) {
    const result = await agent.probe();
    if (stopped) {
      return;
    }
    if (result.kind === 'rejected') {
      set({ status: 'unauthenticated', reason: 'rejected' });
      return;
    }
    const retryInMs = backoff.next();
    switch (result.kind) {
      case 'unreachable':
        set({ status: 'unreachable', retryInMs });
        break;
      case 'failed':
      case 'error':
        set({ status: 'failed', httpStatus: result.status, retryInMs });
        break;
      case 'ok':
        set({ status: 'connecting', retryInMs });
        break;
    }
    timer = timers.setTimeout(() => connect(agent), retryInMs);
  }

  return {
    current: () => state,
    subscribe: (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    start() {
      if (started || client === null) {
        return;
      }
      started = true;
      connect(client);
    },
    stop() {
      stopped = true;
      if (timer !== null) {
        timers.clearTimeout(timer);
        timer = null;
      }
      socket?.close();
      socket = null;
    },
    onMessage: (handler) => {
      messageHandlers.add(handler);
      return () => {
        messageHandlers.delete(handler);
      };
    },
    watch: (pipelineId) => {
      const held = holders.get(pipelineId) ?? 0;
      holders.set(pipelineId, held + 1);
      if (held === 0) {
        send({ command: 'subscribe', pipelineId });
      }
      let released = false;
      return () => {
        if (released) {
          return;
        }
        released = true;
        const left = (holders.get(pipelineId) ?? 1) - 1;
        if (left > 0) {
          holders.set(pipelineId, left);
          return;
        }
        holders.delete(pipelineId);
        send({ command: 'unsubscribe', pipelineId });
      };
    },
  };
}
