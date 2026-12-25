// The container log controller (#34, slice 2): through the real typed
// client against a stand-in agent (fakeAgent), a fake monitor and
// timers that run only when the test moves the clock, so when it reads,
// what it keeps and what it drops are held without a DOM or a socket.

import { describe, expect, it } from 'vitest';

import type { ChannelMessage, LogLine } from '@kpv/schema';

import { fakeAgent, json, type FakeAgent } from '../picker/fake-agent.ts';
import type {
  ChannelMessageHandler,
  ConnectionMonitor,
  ConnectionState,
  Timers,
} from '../connection/monitor.ts';
import { logRows, noFilter } from './logs.ts';
import {
  createLogsController,
  type LogsController,
} from './logs-controller.ts';

const location = { root: '/home/user/code', directory: 'orders' };
const g1 = 'log-0000000000000001';
const g2 = 'log-0000000000000002';
const logsPath = '/api/pipelines/logs';

class FakeMonitor implements ConnectionMonitor {
  handlers = new Set<ChannelMessageHandler>();
  current: () => ConnectionState = () => ({ status: 'connected' });
  subscribe = () => () => undefined;
  start = () => undefined;
  stop = () => undefined;
  onMessage = (handler: ChannelMessageHandler) => {
    this.handlers.add(handler);
    return () => {
      this.handlers.delete(handler);
    };
  };
  /** Holds taken and releases called, per pipeline id. */
  watches: string[] = [];
  releases: string[] = [];
  held = new Map<string, number>();
  /** Called as each hold is taken, before it is counted. */
  onWatch: () => void = () => undefined;
  watch = (pipelineId: string) => {
    this.onWatch();
    this.watches.push(pipelineId);
    this.held.set(pipelineId, (this.held.get(pipelineId) ?? 0) + 1);
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.releases.push(pipelineId);
      const left = (this.held.get(pipelineId) ?? 1) - 1;
      if (left > 0) this.held.set(pipelineId, left);
      else this.held.delete(pipelineId);
    };
  };
  emit(message: ChannelMessage) {
    for (const handler of this.handlers) handler(message);
  }
}

// Timers that fire only when the test moves the clock, in due order.
function manualClock() {
  let now = 0;
  let next = 0;
  const pending: { id: number; at: number; callback: () => void }[] = [];
  const timers: Timers = {
    setTimeout(callback, ms) {
      next += 1;
      pending.push({ id: next, at: now + ms, callback });
      return next;
    },
    clearTimeout(handle) {
      const index = pending.findIndex((timer) => timer.id === handle);
      if (index >= 0) pending.splice(index, 1);
    },
  };
  return {
    timers,
    advance(ms: number) {
      const end = now + ms;
      for (;;) {
        let first: (typeof pending)[number] | undefined;
        for (const timer of pending) {
          if (timer.at > end) continue;
          if (
            first === undefined ||
            timer.at < first.at ||
            (timer.at === first.at && timer.id < first.id)
          ) {
            first = timer;
          }
        }
        if (first === undefined) break;
        pending.splice(pending.indexOf(first), 1);
        now = first.at;
        first.callback();
      }
      now = end;
    },
  };
}

const line = (seq: number, text = `line ${seq}`): LogLine => ({
  seq,
  stream: 'out',
  text,
});

const range = (from: number, to: number): LogLine[] =>
  Array.from({ length: to - from + 1 }, (_, index) => line(from + index));

const snapshot = (
  generation: string,
  lines: LogLine[],
  fields: { following?: boolean; ended?: string } = {},
) => {
  const first = lines[0];
  const last = lines[lines.length - 1];
  const following = fields.following ?? true;
  return {
    generation,
    following,
    ...(following ? {} : { ended: fields.ended ?? 'stopped' }),
    lastSeq: last?.seq ?? 0,
    ...(first === undefined ? {} : { firstSeq: first.seq }),
    droppedBefore: first === undefined ? 0 : first.seq - 1,
    lines,
  };
};

const logMessage = (pipelineId: string, payload: unknown): ChannelMessage => ({
  kind: 'log',
  pipelineId,
  payload: payload as ChannelMessage['payload'],
});

function setup(): {
  agent: FakeAgent;
  monitor: FakeMonitor;
  clock: ReturnType<typeof manualClock>;
  controller: LogsController;
  reads: () => number;
  answer: (body: unknown) => Promise<void>;
  emitLines: (generation: string, lines: LogLine[]) => void;
  seqs: () => number[];
} {
  const agent = fakeAgent();
  const monitor = new FakeMonitor();
  const clock = manualClock();
  const controller = createLogsController(
    agent.client,
    location,
    monitor,
    'orders',
    { timers: clock.timers },
  );
  return {
    agent,
    monitor,
    clock,
    controller,
    reads: () =>
      agent.sent.filter((request) => request.path === logsPath).length,
    async answer(body) {
      agent.next('GET', logsPath).answer(json(200, body));
      await agent.settle();
    },
    emitLines(generation, lines) {
      monitor.emit(logMessage('orders', { event: 'lines', generation, lines }));
    },
    seqs: () => controller.current().view.lines.map((entry) => entry.seq),
  };
}

const open = (controller: LogsController) => {
  controller.setOnline(true);
  controller.setShown(true);
};

/** Opened, the first read and the quiet check's read answered with
 * lines 1 and 2 of g1; the second read's cooling time is still running. */
async function ready() {
  const context = setup();
  open(context.controller);
  await context.answer(snapshot(g1, range(1, 2)));
  context.clock.advance(1000);
  await context.answer(snapshot(g1, range(1, 2)));
  expect(context.reads()).toBe(2);
  return context;
}

describe('the log controller', () => {
  it('sends nothing while closed or offline', async () => {
    const { agent, monitor, clock, controller, reads } = setup();
    controller.setOnline(true);
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(0);
    controller.setOnline(false);
    controller.setShown(true);
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(0);
    expect(monitor.watches).toEqual([]);
    expect(monitor.handlers.size).toBe(0);
    controller.setOnline(true);
    expect(reads()).toBe(1);
  });

  it('takes the hold before it sends the first read', () => {
    const { agent, monitor, controller, reads } = setup();
    const order: string[] = [];
    monitor.onWatch = () => {
      order.push(
        `watch with ${monitor.handlers.size} handler, ${agent.sent.length} reads`,
      );
    };
    open(controller);
    expect(order).toEqual(['watch with 1 handler, 0 reads']);
    expect(reads()).toBe(1);
    expect(controller.current().reading).toBe(true);
  });

  it('shows the backlog, then a live line after it', async () => {
    const { controller, answer, emitLines, seqs } = setup();
    open(controller);
    await answer(snapshot(g1, range(1, 2)));
    expect(seqs()).toEqual([1, 2]);
    expect(controller.current().reading).toBe(false);
    emitLines(g1, [line(3)]);
    expect(seqs()).toEqual([1, 2, 3]);
  });

  it('a line in both the answer and a live event appears once', async () => {
    const { controller, answer, emitLines, seqs } = setup();
    open(controller);
    emitLines(g1, [line(2)]);
    await answer(snapshot(g1, range(1, 2)));
    expect(seqs()).toEqual([1, 2]);
  });

  it('a live line that arrives while the read is in flight is kept', async () => {
    const { controller, answer, emitLines, seqs } = setup();
    open(controller);
    emitLines(g1, [line(3)]);
    await answer(snapshot(g1, range(1, 2)));
    expect(seqs()).toEqual([1, 2, 3]);
    expect(controller.current().view.lastSeq).toBe(3);
  });

  it('a gap causes one read, and the lines land in order', async () => {
    const { clock, agent, reads, answer, emitLines, seqs } = await ready();
    clock.advance(1000);
    emitLines(g1, [line(5)]);
    expect(reads()).toBe(3);
    await answer(snapshot(g1, range(1, 5)));
    expect(seqs()).toEqual([1, 2, 3, 4, 5]);
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(3);
  });

  it('ten gap events within a second cause one more read, not ten', async () => {
    const { clock, agent, reads, answer, emitLines, seqs } = await ready();
    for (let i = 0; i < 10; i++) {
      emitLines(g1, [line(4 + 2 * i)]);
      clock.advance(50);
    }
    expect(reads()).toBe(2);
    clock.advance(500);
    expect(reads()).toBe(3);
    await answer(snapshot(g1, range(1, 22)));
    expect(seqs()).toEqual(range(1, 22).map((entry) => entry.seq));
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(3);
  });

  it('a burst of 200 lines followed by silence causes one read; 199 lines cause none', async () => {
    const { clock, agent, reads, answer, emitLines } = await ready();
    clock.advance(1000);
    for (let from = 3; from <= 202; from += 50) {
      emitLines(g1, range(from, from + 49));
    }
    expect(reads()).toBe(2);
    clock.advance(1000);
    expect(reads()).toBe(3);
    await answer(snapshot(g1, range(1, 202)));
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(3);

    for (let from = 203; from <= 401; from += 50) {
      emitLines(g1, range(from, Math.min(from + 49, 401)));
    }
    clock.advance(1000);
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(3);
  });

  it('the read after becoming active finds a line no event announced', async () => {
    const { clock, controller, reads, answer, seqs } = setup();
    open(controller);
    await answer(snapshot(g1, range(1, 1)));
    expect(reads()).toBe(1);
    clock.advance(1000);
    expect(reads()).toBe(2);
    await answer(snapshot(g1, range(1, 2)));
    expect(seqs()).toEqual([1, 2]);
  });

  it('a reconnect reads again; lines from before are not repeated and lines from between appear', async () => {
    const { clock, monitor, controller, reads, answer, seqs } = await ready();
    clock.advance(1000);
    controller.setOnline(false);
    controller.setOnline(true);
    expect(reads()).toBe(3);
    expect(monitor.watches).toEqual(['orders']);
    expect(monitor.releases).toEqual([]);
    await answer(snapshot(g1, range(1, 4)));
    expect(seqs()).toEqual([1, 2, 3, 4]);
  });

  it('an answer from before a disconnect is dropped', async () => {
    const { controller, reads, answer, seqs } = setup();
    open(controller);
    controller.setOnline(false);
    expect(controller.current().reading).toBe(false);
    await answer(snapshot(g1, range(1, 1)));
    expect(seqs()).toEqual([]);
    controller.setOnline(true);
    expect(reads()).toBe(2);
    await answer(snapshot(g1, range(1, 2)));
    expect(seqs()).toEqual([1, 2]);
  });

  it('a new generation during a read: the old answer does not replace it, and the controller reads again', async () => {
    const { clock, controller, reads, answer, emitLines } = await ready();
    clock.advance(1000);
    emitLines(g1, [line(5)]);
    expect(reads()).toBe(3);
    emitLines(g2, [line(1, 'new run')]);
    await answer(snapshot(g1, range(1, 5)));
    expect(controller.current().view.generation).toBe(g2);
    expect(controller.current().view.lines).toEqual([line(1, 'new run')]);
    clock.advance(1000);
    expect(reads()).toBe(4);
    await answer(snapshot(g2, [line(1, 'new run'), line(2, 'next')]));
    const view = controller.current().view;
    expect(view.generation).toBe(g2);
    expect(view.lines.map((entry) => entry.text)).toEqual(['new run', 'next']);
  });

  it('ended stays with its lines, and the next generation starts a new run', async () => {
    const { monitor, controller, answer, emitLines, seqs, clock } =
      await ready();
    monitor.emit(
      logMessage('orders', {
        event: 'ended',
        generation: g1,
        seq: 2,
        reason: 'replaced',
      }),
    );
    expect(controller.current().view.ended).toBe('replaced');
    expect(seqs()).toEqual([1, 2]);
    emitLines(g2, [line(1, 'second run')]);
    clock.advance(1000);
    await answer(snapshot(g2, [line(1, 'second run')]));
    const view = controller.current().view;
    expect(view.generation).toBe(g2);
    expect(view.ended).toBeNull();
    expect(view.lines.map((entry) => entry.text)).toEqual(['second run']);
    expect(logRows(view, noFilter)[0]).toEqual({ kind: 'newRun' });
  });

  it('a failed read stops until an event or retry()', async () => {
    const { agent, clock, controller, reads, answer, emitLines } = setup();
    open(controller);
    agent
      .next('GET', logsPath)
      .answer(json(404, { error: 'notFound', message: 'no pipeline here' }));
    await agent.settle();
    expect(controller.current().failure?.error).toBe('notFound');
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(1);

    emitLines(g1, [line(1)]);
    expect(reads()).toBe(2);
    agent.next('GET', logsPath).drop();
    await agent.settle();
    expect(controller.current().problem).toEqual({ kind: 'unreachable' });
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(2);

    controller.retry();
    expect(reads()).toBe(3);
    await answer(snapshot(g1, range(1, 1)));
    expect(controller.current().failure).toBeNull();
    expect(controller.current().problem).toBeNull();
  });

  it('a log message it cannot read causes one read, at most one a second', async () => {
    const { monitor, agent, clock, reads, answer, seqs } = await ready();
    clock.advance(1000);
    const bad = logMessage('orders', {
      event: 'lines',
      generation: g1,
      lines: [],
    });
    for (let i = 0; i < 10; i++) monitor.emit(bad);
    expect(reads()).toBe(3);
    await answer(snapshot(g1, range(1, 3)));
    expect(seqs()).toEqual([1, 2, 3]);
    clock.advance(1000);
    expect(reads()).toBe(4);
    await answer(snapshot(g1, range(1, 3)));
    clock.advance(5000);
    await agent.settle();
    expect(reads()).toBe(4);
    monitor.emit(logMessage('billing', { event: 'lines' }));
    monitor.emit({ ...bad, kind: 'deploy' });
    expect(reads()).toBe(4);
  });

  it('a read that throws ends as a failed read, and retry() reads again', async () => {
    const agent = fakeAgent();
    const clock = manualClock();
    let calls = 0;
    const controller = createLogsController(
      {
        ...agent.client,
        deployLogs: (where) => {
          calls += 1;
          return calls === 1
            ? Promise.reject(new Error('unexpected'))
            : agent.client.deployLogs(where);
        },
      },
      location,
      new FakeMonitor(),
      'orders',
      { timers: clock.timers },
    );
    open(controller);
    await agent.settle();
    expect(controller.current().reading).toBe(false);
    expect(controller.current().problem).toEqual({ kind: 'unreachable' });
    clock.advance(5000);
    expect(calls).toBe(1);
    controller.retry();
    expect(calls).toBe(2);
    agent.next('GET', logsPath).answer(json(200, snapshot(g1, range(1, 1))));
    await agent.settle();
    expect(controller.current().problem).toBeNull();
    expect(controller.current().view.lines.map((entry) => entry.seq)).toEqual([
      1,
    ]);
  });

  it('closing the panel releases the hold once and keeps the lines; opening it reads again', async () => {
    const { monitor, controller, reads, seqs } = await ready();
    controller.setShown(false);
    controller.setShown(false);
    expect(monitor.releases).toEqual(['orders']);
    expect(monitor.handlers.size).toBe(0);
    expect(seqs()).toEqual([1, 2]);
    controller.setShown(true);
    expect(monitor.watches).toEqual(['orders', 'orders']);
    expect(monitor.held.get('orders')).toBe(1);
    expect(reads()).toBe(3);
  });

  it("another pipeline's events change nothing", async () => {
    const { monitor, controller, emitLines } = await ready();
    const before = controller.current();
    let notified = 0;
    controller.subscribe(() => {
      notified += 1;
    });
    monitor.emit(
      logMessage('billing', {
        event: 'lines',
        generation: g1,
        lines: [line(3)],
      }),
    );
    monitor.emit(
      logMessage('orders', { event: 'lines', generation: 'nope', lines: [] }),
    );
    emitLines(g1, []);
    expect(controller.current()).toBe(before);
    expect(notified).toBe(0);
  });

  it('dispose releases once, and online again after it works', async () => {
    const { monitor, controller, reads, emitLines, seqs } = await ready();
    controller.dispose();
    controller.dispose();
    expect(monitor.releases).toEqual(['orders']);
    expect(monitor.handlers.size).toBe(0);
    emitLines(g1, [line(3)]);
    expect(seqs()).toEqual([1, 2]);
    controller.setOnline(true);
    expect(monitor.watches).toEqual(['orders', 'orders']);
    expect(monitor.held.get('orders')).toBe(1);
    expect(reads()).toBe(3);
  });
});
