// The runtime status module (#35, slice 2) without a DOM: the payload
// narrowed against the shared fixtures, every view's badge and line
// rendered to a string, and the controller through the real typed client
// against a stand-in agent (fakeAgent) and a fake monitor that records
// the holds it is given.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it, vi } from 'vitest';

import type { ChannelMessage, RuntimeState, StatusReason } from '@kpv/schema';

import shared from '../../../../schema/fixtures/channel-messages.json';
import type {
  ChannelMessageHandler,
  ConnectionMonitor,
  ConnectionState,
} from '../connection/monitor.ts';
import { fakeAgent, json, type FakeAgent } from '../picker/fake-agent.ts';
import { parseStatus, type RuntimeStatus } from './channel.ts';
import {
  createStatusController,
  queryLimit,
  statusKey,
  watchLimit,
  type StatusTarget,
  type StatusView,
} from './controller.ts';
import { StatusBadge, StatusLine } from './StatusBadge.tsx';
import { checkedAt, reasonWords, statusSentence } from './words.ts';

// What a person reads, without the markup: React escapes quotes in text.
const text = (html: string) =>
  html
    .replace(/<!-- -->/g, '')
    .replace(/<[^>]*>/g, '')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'");

class FakeMonitor implements ConnectionMonitor {
  handlers = new Set<ChannelMessageHandler>();
  /** Every watch and release, in order. */
  log: string[] = [];
  held = new Map<string, number>();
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
  watch = (pipelineId: string) => {
    this.log.push(`watch ${pipelineId}`);
    this.held.set(pipelineId, (this.held.get(pipelineId) ?? 0) + 1);
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.log.push(`release ${pipelineId}`);
      const left = (this.held.get(pipelineId) ?? 1) - 1;
      if (left > 0) this.held.set(pipelineId, left);
      else this.held.delete(pipelineId);
    };
  };
  emit(message: ChannelMessage) {
    for (const handler of this.handlers) handler(message);
  }
}

const statusMessage = (
  pipelineId: string,
  payload: unknown,
): ChannelMessage => ({
  kind: 'status',
  pipelineId,
  payload: payload as ChannelMessage['payload'],
});

const root = '/home/user/code';
const target = (
  id: string,
  duplicate = false,
  directory: string | undefined = id,
): StatusTarget => ({
  location: directory === undefined ? { root } : { root, directory },
  pipelineId: id,
  duplicate,
});
const keyOf = (t: StatusTarget) => statusKey(t.location, t.pipelineId);

const deployBody = (status: Partial<RuntimeStatus> = {}) => ({
  running: false,
  tail: [],
  state: 'running',
  derivedAt: '2026-12-19T10:00:00Z',
  ...status,
});

function setup(): {
  agent: FakeAgent;
  monitor: FakeMonitor;
  controller: ReturnType<typeof createStatusController>;
  statusRequests: () => number;
} {
  const agent = fakeAgent();
  const monitor = new FakeMonitor();
  const controller = createStatusController(agent.client, monitor);
  return {
    agent,
    monitor,
    controller,
    statusRequests: () =>
      agent.sent.filter((r) => r.path === '/api/pipelines/deploy').length,
  };
}

const known = (status: Partial<RuntimeStatus> & { state: RuntimeState }) =>
  ({
    kind: 'known',
    status: { derivedAt: '2026-12-19T10:00:00Z', ...status },
  }) as StatusView;

describe('parseStatus', () => {
  it('reads every valid shared status payload and refuses every invalid one', () => {
    for (const c of shared.statusPayloads.valid) {
      expect(parseStatus(statusMessage('orders', c.body)), c.name).toEqual(
        c.body,
      );
    }
    for (const c of shared.statusPayloads.invalid) {
      expect(parseStatus(statusMessage('orders', c.body)), c.name).toBe(
        'unreadable',
      );
    }
  });

  it('is null for another kind of message', () => {
    expect(
      parseStatus({
        kind: 'deploy',
        pipelineId: 'orders',
        payload: { state: 'running', derivedAt: '2026-12-19T10:00:00Z' },
      }),
    ).toBeNull();
  });
});

describe('the status badge and line', () => {
  const states: RuntimeState[] = [
    'neverDeployed',
    'stopped',
    'running',
    'restarting',
    'failed',
    'unknown',
  ];
  const otherViews: StatusView[] = [
    { kind: 'checking' },
    { kind: 'disconnected' },
    { kind: 'duplicate' },
    { kind: 'notWatched' },
    { kind: 'unreadable' },
    {
      kind: 'refused',
      error: {
        error: 'notFound',
        message: 'there is no pipeline in this directory',
      },
    },
    { kind: 'problem', problem: { kind: 'unreachable' } },
  ];
  const badge = (view: StatusView, offline: string | null = null) =>
    renderToStaticMarkup(<StatusBadge view={view} offline={offline} />);
  const line = (view: StatusView, offline: string | null = null) =>
    renderToStaticMarkup(<StatusLine view={view} offline={offline} />);

  it('draws each state as its word, and only a known running says Running', () => {
    const labels = new Set<string>();
    for (const state of states) {
      const html = badge(known({ state }));
      expect(html).toContain('class="status-badge"');
      expect(html).toContain(`data-state="${state}"`);
      labels.add(text(html));
      expect(text(html) === 'Running').toBe(state === 'running');
      expect(text(line(known({ state }))).startsWith('Running.')).toBe(
        state === 'running',
      );
    }
    expect(labels.size).toBe(states.length);
    for (const view of otherViews) {
      expect(text(badge(view))).toBe('Unknown');
      expect(badge(view)).toContain('data-state="unknown"');
      expect(text(line(view))).not.toContain('Running');
      expect(text(line(view)).startsWith('Unknown: ')).toBe(true);
    }
  });

  it('gives every other view kind its own sentence', () => {
    const sentences = otherViews.map((view) =>
      text(line(view, 'Agent not reachable')),
    );
    expect(new Set(sentences).size).toBe(otherViews.length);
    expect(sentences[1]).toBe(
      'Unknown: no connection to the agent (Agent not reachable).',
    );
    expect(text(line({ kind: 'disconnected' }))).toBe(
      'Unknown: no connection to the agent.',
    );
    expect(sentences[3]).toContain(`first ${watchLimit} pipelines`);
    expect(sentences[5]).toBe(
      'Unknown: there is no pipeline in this directory',
    );
    expect(sentences[6]).toContain('Nothing answered');
  });

  it('tells exit 0 from exit 137, a stopped exit from no container, and never deployed from stopped', () => {
    const oom = statusSentence(known({ state: 'failed', exitCode: 0 }), null);
    const exited = statusSentence(
      known({ state: 'failed', exitCode: 137 }),
      null,
    );
    expect(oom).toBe('Failed: a container ran out of memory (exit code 0).');
    expect(exited).toBe('Failed: a container exited with code 137.');
    const stoppedExit = statusSentence(
      known({ state: 'stopped', exitCode: 0 }),
      null,
    );
    const stoppedDown = statusSentence(known({ state: 'stopped' }), null);
    expect(stoppedExit).toBe('Stopped: its container exited with code 0.');
    expect(stoppedDown).toBe(
      'Stopped: it was deployed before and has no container now.',
    );
    const never = statusSentence(known({ state: 'neverDeployed' }), null);
    expect(never).not.toBe(stoppedDown);
    expect(text(badge(known({ state: 'neverDeployed' })))).not.toBe(
      text(badge(known({ state: 'stopped' }))),
    );
  });

  it('shows each reason as its sentence', () => {
    for (const reason of Object.keys(reasonWords) as StatusReason[]) {
      const html = line(known({ state: 'unknown', reason }));
      expect(text(html)).toContain(`Unknown. ${reasonWords[reason]}`);
      expect(badge(known({ state: 'unknown', reason }))).toContain(
        `title="Unknown. ${reasonWords[reason].replace(/'/g, '&#x27;')}"`,
      );
    }
    expect(statusSentence(known({ state: 'unknown' }), null)).toBe(
      'Unknown: its containers are in no state that says running or stopped.',
    );
  });

  it('says when a known status was derived, in UTC, and nothing of the kind otherwise', () => {
    const html = line(known({ state: 'running' }));
    expect(html).toContain('<time dateTime="2026-12-19T10:00:00Z">');
    expect(text(html)).toBe('Running. As of 2026-12-19 10:00:00 UTC');
    expect(html).toContain('role="status"');
    expect(line({ kind: 'checking' })).not.toContain('<time');
    expect(text(line({ kind: 'checking' }))).not.toContain('As of');
    expect(checkedAt('2026-12-25T11:00:00.678+01:00')).toBe(
      '2026-12-25 10:00:00 UTC',
    );
    expect(checkedAt('not a time')).toBe('not a time');
  });
});

describe('the status controller', () => {
  it('watches before it queries, and applies the answer', async () => {
    const { agent, monitor, controller } = setup();
    controller.setOnline(true);
    const orders = target('orders');
    const watch = monitor.watch;
    const sentAtWatch: number[] = [];
    monitor.watch = (id) => {
      sentAtWatch.push(agent.sent.length);
      return watch(id);
    };
    controller.setTargets([orders]);
    expect(sentAtWatch).toEqual([0]);
    expect(agent.sent).toHaveLength(1);
    expect(monitor.log).toEqual(['watch orders']);
    expect(controller.current().get(keyOf(orders))).toEqual({
      kind: 'checking',
    });
    const request = agent.next('GET', '/api/pipelines/deploy');
    expect(request.query.get('root')).toBe(root);
    expect(request.query.get('directory')).toBe('orders');
    request.answer(json(200, deployBody({ state: 'failed', exitCode: 137 })));
    await agent.settle();
    expect(controller.current().get(keyOf(orders))).toEqual({
      kind: 'known',
      status: {
        state: 'failed',
        exitCode: 137,
        derivedAt: '2026-12-19T10:00:00Z',
      },
    });
  });

  it('lets a push during a query win over its answer', async () => {
    const { agent, monitor, controller } = setup();
    controller.setOnline(true);
    const orders = target('orders');
    controller.setTargets([orders]);
    monitor.emit(
      statusMessage('orders', {
        state: 'stopped',
        derivedAt: '2026-12-19T10:00:05Z',
      }),
    );
    agent
      .next('GET', '/api/pipelines/deploy')
      .answer(json(200, deployBody({ state: 'running' })));
    await agent.settle();
    expect(controller.current().get(keyOf(orders))).toEqual(
      known({ state: 'stopped', derivedAt: '2026-12-19T10:00:05Z' }),
    );
  });

  it('changes nothing on a push for another id', async () => {
    const { agent, monitor, controller } = setup();
    controller.setOnline(true);
    const orders = target('orders');
    controller.setTargets([orders]);
    agent.next('GET', '/api/pipelines/deploy').answer(json(200, deployBody()));
    await agent.settle();
    const before = controller.current();
    monitor.emit(
      statusMessage('Orders', {
        state: 'failed',
        exitCode: 1,
        derivedAt: '2026-12-19T10:00:05Z',
      }),
    );
    expect(controller.current()).toBe(before);
  });

  it('shows unknown on an unreadable push after running', async () => {
    const { agent, monitor, controller } = setup();
    controller.setOnline(true);
    const orders = target('orders');
    controller.setTargets([orders]);
    agent.next('GET', '/api/pipelines/deploy').answer(json(200, deployBody()));
    await agent.settle();
    monitor.emit(statusMessage('orders', { state: 'paused' }));
    const view = controller.current().get(keyOf(orders));
    expect(view).toEqual({ kind: 'unreadable' });
    expect(
      text(
        renderToStaticMarkup(
          <StatusBadge view={view as StatusView} offline={null} />,
        ),
      ),
    ).toBe('Unknown');
  });

  it('shows disconnected on a disconnect, ignores a late answer, and queries each once on reconnect', async () => {
    const { agent, monitor, controller, statusRequests } = setup();
    controller.setOnline(true);
    const orders = target('orders');
    const billing = target('billing');
    controller.setTargets([orders, billing]);
    const late = agent.pending();
    controller.setOnline(false);
    expect(controller.current().get(keyOf(orders))).toEqual({
      kind: 'disconnected',
    });
    for (const request of late) request.answer(json(200, deployBody()));
    await agent.settle();
    expect(controller.current().get(keyOf(orders))).toEqual({
      kind: 'disconnected',
    });
    // Pushes while offline are ignored too.
    monitor.emit(statusMessage('orders', { state: 'running', derivedAt: 'x' }));
    expect(controller.current().get(keyOf(orders))).toEqual({
      kind: 'disconnected',
    });
    // The holds are kept.
    expect(monitor.log).toEqual(['watch orders', 'watch billing']);
    expect(statusRequests()).toBe(2);
    controller.setOnline(true);
    expect(statusRequests()).toBe(4);
    expect(controller.current().get(keyOf(billing))).toEqual({
      kind: 'checking',
    });
    controller.setOnline(true);
    expect(statusRequests()).toBe(4);
  });

  it('sends nothing for duplicates, which say so', () => {
    const { agent, monitor, controller } = setup();
    controller.setOnline(true);
    const a = target('orders', true, 'a');
    const b = target('orders', true, 'b');
    controller.setTargets([a, b]);
    expect(agent.sent).toHaveLength(0);
    expect(monitor.log).toEqual([]);
    expect(controller.current().get(keyOf(a))).toEqual({ kind: 'duplicate' });
    expect(controller.current().get(keyOf(b))).toEqual({ kind: 'duplicate' });
  });

  it('watches the first 32 of 40 targets, duplicates not counted', () => {
    const { monitor, controller } = setup();
    controller.setOnline(true);
    const targets = Array.from({ length: 40 }, (_, i) => target(`p${i}`));
    controller.setTargets([target('dup', true, 'd'), ...targets]);
    expect(monitor.held.size).toBe(watchLimit);
    expect(monitor.held.has('p31')).toBe(true);
    expect(
      controller.current().get(keyOf(targets[32] as StatusTarget)),
    ).toEqual({
      kind: 'notWatched',
    });
    // Dropping the first entry moves the 33rd into the watched set.
    controller.setTargets(targets.slice(1));
    expect(monitor.held.size).toBe(watchLimit);
    expect(monitor.held.has('p0')).toBe(false);
    expect(monitor.held.has('p32')).toBe(true);
  });

  it('keeps at most 4 of 10 queries in flight, also after a disconnect with late answers', async () => {
    const { agent, controller, statusRequests } = setup();
    controller.setOnline(true);
    const targets = Array.from({ length: 10 }, (_, i) => target(`p${i}`));
    controller.setTargets(targets);
    expect(agent.pending()).toHaveLength(queryLimit);
    agent.pending()[0]?.answer(json(200, deployBody()));
    await agent.settle();
    expect(agent.pending()).toHaveLength(queryLimit);
    expect(statusRequests()).toBe(5);
    const late = agent.pending();
    controller.setOnline(false);
    controller.setOnline(true);
    // The disconnect freed every slot and emptied the queue: the new
    // round sends 4, and the 4 late ones from before free nothing.
    expect(statusRequests()).toBe(9);
    for (const request of late) request.answer(json(200, deployBody()));
    await agent.settle();
    expect(agent.pending()).toHaveLength(queryLimit);
    let most = 0;
    while (agent.pending().length > 0) {
      most = Math.max(most, agent.pending().length);
      agent.pending()[0]?.answer(json(200, deployBody()));
      await agent.settle();
    }
    expect(most).toBeLessThanOrEqual(queryLimit);
    expect(statusRequests()).toBe(9 + 6);
    for (const t of targets) {
      expect(controller.current().get(keyOf(t))?.kind).toBe('known');
    }
  });

  it('sends nothing for the same targets in new objects', async () => {
    const { agent, monitor, controller } = setup();
    controller.setOnline(true);
    controller.setTargets([target('orders'), target('billing')]);
    for (const request of agent.pending()) {
      request.answer(json(200, deployBody()));
    }
    await agent.settle();
    const before = controller.current();
    const sent = agent.sent.length;
    controller.setTargets([target('orders'), target('billing')]);
    expect(agent.sent).toHaveLength(sent);
    expect(monitor.log).toEqual(['watch orders', 'watch billing']);
    expect(controller.current()).toBe(before);
  });

  it('frees the slot of a query that throws, and shows it as unanswered', async () => {
    const agent = fakeAgent();
    let calls = 0;
    const controller = createStatusController(
      {
        ...agent.client,
        deployStatus: () => {
          calls += 1;
          return Promise.reject(new Error('unexpected'));
        },
      },
      new FakeMonitor(),
    );
    const targets = Array.from({ length: queryLimit + 1 }, (_, i) =>
      target(`p${i}`),
    );
    controller.setOnline(true);
    controller.setTargets(targets);
    expect(calls).toBe(queryLimit);
    await agent.settle();
    expect(calls).toBe(queryLimit + 1);
    for (const each of targets) {
      expect(controller.current().get(keyOf(each))).toEqual({
        kind: 'problem',
        problem: { kind: 'unreachable' },
      });
    }
  });

  it('releases a removed target and drops its view', () => {
    const { monitor, controller } = setup();
    controller.setOnline(true);
    const orders = target('orders');
    controller.setTargets([orders, target('billing')]);
    controller.setTargets([target('billing')]);
    expect(monitor.log).toEqual([
      'watch orders',
      'watch billing',
      'release orders',
    ]);
    expect(controller.current().has(keyOf(orders))).toBe(false);
    controller.setTargets([]);
    expect(monitor.held.size).toBe(0);
    expect(monitor.handlers.size).toBe(0);
  });

  it('retries a problem on the next setTargets', async () => {
    const { agent, controller, statusRequests } = setup();
    controller.setOnline(true);
    const orders = target('orders');
    controller.setTargets([orders]);
    agent.next('GET', '/api/pipelines/deploy').drop();
    await agent.settle();
    expect(controller.current().get(keyOf(orders))).toEqual({
      kind: 'problem',
      problem: { kind: 'unreachable' },
    });
    controller.setTargets([target('orders')]);
    expect(statusRequests()).toBe(2);
    expect(controller.current().get(keyOf(orders))).toEqual({
      kind: 'checking',
    });
  });

  it('sends no request over an hour of fake time', async () => {
    vi.useFakeTimers();
    try {
      const { agent, controller } = setup();
      controller.setOnline(true);
      controller.setTargets([target('orders')]);
      agent
        .next('GET', '/api/pipelines/deploy')
        .answer(json(200, deployBody()));
      await vi.advanceTimersByTimeAsync(10);
      const sent = agent.sent.length;
      await vi.advanceTimersByTimeAsync(60 * 60 * 1000);
      expect(agent.sent).toHaveLength(sent);
    } finally {
      vi.useRealTimers();
    }
  });
});
