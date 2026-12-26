import { describe, expect, it } from 'vitest';

import type { AgentClient, AgentResult } from '../api/client.ts';
import { createBackoff } from './backoff.ts';
import {
  createConnectionMonitor,
  type ConnectionState,
  type Timers,
} from './monitor.ts';

// A WebSocket that does what the test tells it to.
class FakeSocket extends EventTarget {
  closed = false;
  readyState = 1;
  sent: string[] = [];
  receive(data: string) {
    this.dispatchEvent(new MessageEvent('message', { data }));
  }
  send(data: string) {
    this.sent.push(data);
  }
  open() {
    this.dispatchEvent(new Event('open'));
  }
  drop() {
    this.dispatchEvent(new Event('error'));
    this.dispatchEvent(new Event('close'));
  }
  close() {
    this.closed = true;
  }
}

// Timers that run only when the test says, and remember what was asked.
function manualTimers() {
  const pending: { callback: () => void; ms: number; id: number }[] = [];
  let next = 0;
  const timers: Timers = {
    setTimeout(callback, ms) {
      next += 1;
      pending.push({ callback, ms, id: next });
      return next;
    },
    clearTimeout(handle) {
      const index = pending.findIndex((p) => p.id === handle);
      if (index >= 0) pending.splice(index, 1);
    },
  };
  return {
    timers,
    pending,
    fire() {
      const timer = pending.shift();
      if (timer === undefined) throw new Error('no timer pending');
      timer.callback();
      return timer.ms;
    },
  };
}

function setup(probes: AgentResult<null>[]) {
  const sockets: FakeSocket[] = [];
  let probed = 0;
  const client: AgentClient = {
    probe: () => {
      probed += 1;
      return Promise.resolve(probes.shift() ?? { kind: 'unreachable' });
    },
    listDirectories: () => Promise.reject(new Error('not used')),
    listRoots: () => Promise.reject(new Error('not used')),
    authorizeRoot: () => Promise.reject(new Error('not used')),
    revokeRoot: () => Promise.reject(new Error('not used')),
    listPipelines: () => Promise.reject(new Error('not used')),
    savePipeline: () => Promise.reject(new Error('not used')),
    openPipeline: () => Promise.reject(new Error('not used')),
    createPipeline: () => Promise.reject(new Error('not used')),
    readSource: () => Promise.reject(new Error('not used')),
    writeSource: () => Promise.reject(new Error('not used')),
    listSourceFiles: () => Promise.reject(new Error('not used')),
    listImportable: () => Promise.reject(new Error('not used')),
    detectImport: () => Promise.reject(new Error('not used')),
    importEntryPoint: () => Promise.reject(new Error('not used')),
    importGraph: () => Promise.reject(new Error('not used')),
    editImport: () => Promise.reject(new Error('not used')),
    listConnections: () => Promise.reject(new Error('not used')),
    listConnectionNames: () => Promise.reject(new Error('not used')),
    createConnection: () => Promise.reject(new Error('not used')),
    updateConnection: () => Promise.reject(new Error('not used')),
    deleteConnection: () => Promise.reject(new Error('not used')),
    probeConnection: () => Promise.reject(new Error('not used')),
    sampleConnection: () => Promise.reject(new Error('not used')),
    listMessageSets: () => Promise.reject(new Error('not used')),
    readMessageSet: () => Promise.reject(new Error('not used')),
    saveMessageSet: () => Promise.reject(new Error('not used')),
    deleteMessageSet: () => Promise.reject(new Error('not used')),
    replayPipeline: () => Promise.reject(new Error('not used')),
    listWorkcopies: () => Promise.reject(new Error('not used')),
    reviewWorkcopy: () => Promise.reject(new Error('not used')),
    applyWorkcopy: () => Promise.reject(new Error('not used')),
    restoreSnapshot: () => Promise.reject(new Error('not used')),
    discardWorkcopy: () => Promise.reject(new Error('not used')),
    removeSnapshot: () => Promise.reject(new Error('not used')),
    previewGenerated: () => Promise.reject(new Error('not used')),
    resolveGenerated: () => Promise.reject(new Error('not used')),
    queryConflicts: () => Promise.reject(new Error('not used')),
    resolveConflicts: () => Promise.reject(new Error('not used')),
    deployPipeline: () => Promise.reject(new Error('not used')),
    stopPipeline: () => Promise.reject(new Error('not used')),
    recreatePipeline: () => Promise.reject(new Error('not used')),
    deployStatus: () => Promise.reject(new Error('not used')),
    deployLogs: () => Promise.reject(new Error('not used')),
    cancelDeploy: () => Promise.reject(new Error('not used')),
    openChannel: () => {
      const socket = new FakeSocket();
      sockets.push(socket);
      return socket as unknown as WebSocket;
    },
  };
  const clock = manualTimers();
  const monitor = createConnectionMonitor(client, {
    timers: clock.timers,
    backoff: createBackoff({
      initialMs: 100,
      maxMs: 1000,
      random: () => 0.999999,
    }),
  });
  const seen: ConnectionState[] = [];
  monitor.subscribe(() => seen.push(monitor.current()));
  return { monitor, sockets, clock, seen, probes: () => probed };
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 0));

describe('createConnectionMonitor', () => {
  it('is connected once the channel opens', () => {
    const { monitor, sockets } = setup([]);
    expect(monitor.current()).toEqual({ status: 'connecting' });
    monitor.start();
    sockets[0]?.open();
    expect(monitor.current()).toEqual({ status: 'connected' });
  });

  it('reads a drop with nothing answering as unreachable, and reconnects', async () => {
    const { monitor, sockets, clock } = setup([{ kind: 'unreachable' }]);
    monitor.start();
    sockets[0]?.open();
    sockets[0]?.drop();
    await settle();
    expect(monitor.current()).toEqual({
      status: 'unreachable',
      retryInMs: 100,
    });
    expect(clock.fire()).toBe(100);
    expect(sockets).toHaveLength(2);
    sockets[1]?.open();
    expect(monitor.current()).toEqual({ status: 'connected' });
  });

  it('backs off on repeated failures, up to the bound and no further', async () => {
    const { monitor, sockets, clock } = setup([]);
    monitor.start();
    const delays: number[] = [];
    for (let attempt = 0; attempt < 12; attempt += 1) {
      sockets.at(-1)?.drop();
      await settle();
      delays.push(clock.fire());
    }
    expect(delays).toEqual([
      100, 200, 400, 800, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000,
    ]);
    expect(Math.max(...delays)).toBeLessThanOrEqual(1000);
  });

  it('starts the backoff over once a connection succeeds', async () => {
    const { monitor, sockets, clock } = setup([]);
    monitor.start();
    sockets[0]?.drop();
    await settle();
    clock.fire();
    sockets[1]?.drop();
    await settle();
    expect(clock.fire()).toBe(200);
    sockets[2]?.open();
    sockets[2]?.drop();
    await settle();
    expect(clock.fire()).toBe(100);
  });

  it('reads a drop the agent answers with the rejection as unauthenticated, and stops', async () => {
    const { monitor, sockets, clock } = setup([{ kind: 'rejected' }]);
    monitor.start();
    sockets[0]?.drop();
    await settle();
    expect(monitor.current()).toEqual({
      status: 'unauthenticated',
      reason: 'rejected',
    });
    // Waiting will not make a stale token valid, so nothing is scheduled.
    expect(clock.pending).toHaveLength(0);
  });

  it('tells a refusing agent from an absent one', async () => {
    const refused = setup([{ kind: 'rejected' }]);
    const absent = setup([{ kind: 'unreachable' }]);
    for (const s of [refused, absent]) {
      s.monitor.start();
      s.sockets[0]?.drop();
    }
    await settle();
    expect(refused.monitor.current().status).toBe('unauthenticated');
    expect(absent.monitor.current().status).toBe('unreachable');
  });

  it('reads another answer as failed, and keeps trying', async () => {
    const { monitor, sockets, clock } = setup([
      { kind: 'failed', status: 500 },
    ]);
    monitor.start();
    sockets[0]?.drop();
    await settle();
    expect(monitor.current()).toEqual({
      status: 'failed',
      httpStatus: 500,
      retryInMs: 100,
    });
    expect(clock.pending).toHaveLength(1);
  });

  it('reconnects when only the channel dropped and the agent is fine', async () => {
    const { monitor, sockets, clock } = setup([{ kind: 'ok', value: null }]);
    monitor.start();
    sockets[0]?.open();
    sockets[0]?.drop();
    await settle();
    expect(monitor.current()).toEqual({ status: 'connecting', retryInMs: 100 });
    clock.fire();
    expect(monitor.current()).toEqual({ status: 'connecting' });
  });

  it('with no token is unauthenticated from the start and asks the agent nothing', () => {
    const monitor = createConnectionMonitor(null);
    monitor.start();
    expect(monitor.current()).toEqual({
      status: 'unauthenticated',
      reason: 'missing-token',
    });
  });

  it('stops: closes the channel and cancels the pending reconnect', async () => {
    const { monitor, sockets, clock, probes } = setup([]);
    monitor.start();
    sockets[0]?.drop();
    await settle();
    expect(clock.pending).toHaveLength(1);
    monitor.stop();
    expect(clock.pending).toHaveLength(0);

    const second = setup([]);
    second.monitor.start();
    second.monitor.stop();
    expect(second.sockets[0]?.closed).toBe(true);
    second.sockets[0]?.drop();
    await settle();
    expect(second.probes()).toBe(0);
    expect(probes()).toBe(1);
  });

  it('delivers channel messages to registered handlers, and watch writes the subscribe on the open socket', () => {
    const { monitor, sockets } = setup([]);
    const seen: unknown[] = [];
    const off = monitor.onMessage((message) => seen.push(message));
    monitor.start();
    sockets[0]?.open();
    monitor.watch('orders');
    expect(sockets[0]?.sent).toEqual([
      JSON.stringify({ command: 'subscribe', pipelineId: 'orders' }),
    ]);
    const frame = JSON.stringify({
      kind: 'deploy',
      pipelineId: 'orders',
      payload: { event: 'started', deployId: 'd1', seq: 1 },
    });
    sockets[0]?.receive(frame);
    expect(seen).toEqual([JSON.parse(frame) as unknown]);
    off();
    sockets[0]?.receive(frame);
    expect(seen).toHaveLength(1);
  });

  it('ignores a frame that is not JSON and a handler that throws, without touching liveness', () => {
    const { monitor, sockets } = setup([]);
    const seen: unknown[] = [];
    monitor.onMessage(() => {
      throw new Error('a broken handler');
    });
    monitor.onMessage((message) => seen.push(message));
    monitor.start();
    sockets[0]?.open();
    sockets[0]?.receive('not json at all');
    const frame = JSON.stringify({
      kind: 'subscribed',
      pipelineId: 'orders',
      payload: {},
    });
    sockets[0]?.receive(frame);
    expect(seen).toEqual([JSON.parse(frame) as unknown]);
    expect(monitor.current()).toEqual({ status: 'connected' });
  });

  it('sends nothing with no open socket', () => {
    const { monitor, sockets } = setup([]);
    const before = monitor.watch('orders');
    monitor.start();
    // The socket exists but has not opened: readyState is not OPEN yet
    // in a real socket; the fake reports open, so close it again.
    sockets[0]?.close();
    if (sockets[0] !== undefined) sockets[0].readyState = 3;
    monitor.watch('billing');
    before();
    expect(sockets[0]?.sent).toEqual([]);
  });

  const subscribe = (pipelineId: string) =>
    JSON.stringify({ command: 'subscribe', pipelineId });
  const unsubscribe = (pipelineId: string) =>
    JSON.stringify({ command: 'unsubscribe', pipelineId });

  it('sends one subscribe for two holders, and unsubscribes after the second release', () => {
    const { monitor, sockets } = setup([]);
    monitor.start();
    sockets[0]?.open();
    const first = monitor.watch('orders');
    const second = monitor.watch('orders');
    expect(sockets[0]?.sent).toEqual([subscribe('orders')]);
    first();
    expect(sockets[0]?.sent).toEqual([subscribe('orders')]);
    second();
    expect(sockets[0]?.sent).toEqual([
      subscribe('orders'),
      unsubscribe('orders'),
    ]);
  });

  it('counts a release called twice once', () => {
    const { monitor, sockets } = setup([]);
    monitor.start();
    sockets[0]?.open();
    const first = monitor.watch('orders');
    const second = monitor.watch('orders');
    first();
    first();
    expect(sockets[0]?.sent).toEqual([subscribe('orders')]);
    second();
    second();
    expect(sockets[0]?.sent).toEqual([
      subscribe('orders'),
      unsubscribe('orders'),
    ]);
  });

  it('subscribes every held id again on a reconnect, before listeners see connected', async () => {
    const { monitor, sockets, clock } = setup([{ kind: 'unreachable' }]);
    monitor.start();
    sockets[0]?.open();
    monitor.watch('orders');
    monitor.watch('billing');
    sockets[0]?.drop();
    await settle();
    clock.fire();
    const atConnected: string[][] = [];
    monitor.subscribe(() => {
      if (monitor.current().status === 'connected') {
        atConnected.push([...(sockets[1]?.sent ?? [])]);
      }
    });
    sockets[1]?.open();
    expect(sockets[1]?.sent).toEqual([
      subscribe('orders'),
      subscribe('billing'),
    ]);
    expect(atConnected).toEqual([[subscribe('orders'), subscribe('billing')]]);
  });

  it('sends a watch taken while disconnected when the socket opens', () => {
    const { monitor, sockets } = setup([]);
    monitor.watch('orders');
    monitor.start();
    expect(sockets[0]?.sent).toEqual([]);
    sockets[0]?.open();
    expect(sockets[0]?.sent).toEqual([subscribe('orders')]);
  });

  it('does not subscribe on open an id released while disconnected', async () => {
    const { monitor, sockets, clock } = setup([{ kind: 'unreachable' }]);
    monitor.start();
    sockets[0]?.open();
    const release = monitor.watch('orders');
    monitor.watch('billing');
    sockets[0]?.drop();
    await settle();
    release();
    clock.fire();
    sockets[1]?.open();
    expect(sockets[1]?.sent).toEqual([subscribe('billing')]);
  });
});
