// The deploy controller and channel payload (#32, slice 2): the
// controller through the real typed client against a stand-in agent
// (fakeAgent) and a fake monitor of its own, so event application,
// sequence handling, status reconciliation and the busy/cancel flows
// are held without a DOM or a socket.

import { describe, expect, it } from 'vitest';

import type { ChannelMessage } from '@kpv/schema';

import { fakeAgent, json, type FakeAgent } from '../picker/fake-agent.ts';
import type {
  ChannelMessageHandler,
  ConnectionMonitor,
  ConnectionState,
} from '../connection/monitor.ts';
import { parseDeployEvent } from './channel.ts';
import { createDeployController, type DeployController } from './controller.ts';

const location = { root: '/home/user/code', directory: 'orders' };

const cleanReport = {
  steps: [
    { step: 'prerequisites', status: 'ok' },
    { step: 'validation', status: 'ok' },
    { step: 'environment', status: 'ok' },
    { step: 'generate', status: 'ok' },
    { step: 'up', status: 'ok', output: 'fake-up-ok\n' },
    { step: 'cleanup', status: 'skipped' },
  ],
  findings: [],
};

const cancelledReport = {
  steps: [
    { step: 'prerequisites', status: 'ok' },
    { step: 'validation', status: 'ok' },
    { step: 'environment', status: 'ok' },
    { step: 'generate', status: 'ok' },
    { step: 'up', status: 'failed', output: 'build started\n' },
    { step: 'cleanup', status: 'ok' },
  ],
  findings: [],
  problem: { kind: 'upFailed', processKind: 'canceled' },
};

const stoppedReport = {
  steps: [{ step: 'down', status: 'ok', output: 'fake-down-ok\n' }],
  findings: [],
};

const recreatedReport = {
  steps: [
    { step: 'prerequisites', status: 'ok' },
    { step: 'validation', status: 'ok' },
    { step: 'environment', status: 'ok' },
    { step: 'generate', status: 'ok' },
    { step: 'down', status: 'ok', output: 'fake-down-ok\n' },
    { step: 'up', status: 'ok', output: 'fake-up-ok\n' },
    { step: 'cleanup', status: 'skipped' },
  ],
  findings: [],
};

class FakeMonitor implements ConnectionMonitor {
  handlers = new Set<ChannelMessageHandler>();
  sent: { command: string; pipelineId: string }[] = [];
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
  // Counts holders as the real monitor does, recording what it would
  // send on an open socket.
  watch = (pipelineId: string) => {
    this.watches.push(pipelineId);
    const held = this.held.get(pipelineId) ?? 0;
    this.held.set(pipelineId, held + 1);
    if (held === 0) this.sent.push({ command: 'subscribe', pipelineId });
    let released = false;
    return () => {
      if (released) return;
      released = true;
      this.releases.push(pipelineId);
      const left = (this.held.get(pipelineId) ?? 1) - 1;
      if (left > 0) {
        this.held.set(pipelineId, left);
        return;
      }
      this.held.delete(pipelineId);
      this.sent.push({ command: 'unsubscribe', pipelineId });
    };
  };
  emit(message: ChannelMessage) {
    for (const handler of this.handlers) handler(message);
  }
}

const message = (pipelineId: string, payload: unknown): ChannelMessage => ({
  kind: 'deploy',
  pipelineId,
  payload: payload as ChannelMessage['payload'],
});

function setup(): {
  agent: FakeAgent;
  monitor: FakeMonitor;
  controller: DeployController;
} {
  const agent = fakeAgent();
  const monitor = new FakeMonitor();
  const controller = createDeployController(
    agent.client,
    location,
    monitor,
    'orders',
  );
  return { agent, monitor, controller };
}

async function goOnline(
  agent: FakeAgent,
  controller: DeployController,
  statusBody: unknown = {
    running: false,
    tail: [],
    state: 'neverDeployed',
    derivedAt: '2026-12-19T00:00:00Z',
  },
) {
  controller.setOnline(true);
  agent.next('GET', '/api/pipelines/deploy').answer(json(200, statusBody));
  await agent.settle();
}

const stepStatus = (controller: DeployController, step: string) =>
  controller.current().steps.find((row) => row.step === step)?.status;

/** The rows as step:status, in the order they are shown. */
const rows = (controller: DeployController) =>
  controller.current().steps.map((row) => `${row.step}:${row.status}`);

/** Sends one run's events: started, then each step:status in turn, all
 * numbered. Answers how to send its finished event. */
const narrate = (monitor: FakeMonitor, ...steps: string[]) => {
  let seq = 1;
  const emit = (payload: Record<string, unknown>) =>
    monitor.emit(message('orders', { deployId: 'd1', seq: seq++, ...payload }));
  const send = (...more: string[]) => {
    for (const word of more) {
      const [step, status] = word.split(':');
      emit({ event: 'step', step, status });
    }
  };
  emit({ event: 'started' });
  send(...steps);
  return {
    send,
    finish: (report: unknown) => emit({ event: 'finished', report }),
  };
};

describe('parseDeployEvent', () => {
  it('accepts each event kind and refuses malformed payloads whole', () => {
    const ok = (payload: unknown) =>
      parseDeployEvent(message('orders', payload));
    expect(ok({ event: 'started', deployId: 'd1', seq: 1 })).toEqual({
      event: 'started',
      deployId: 'd1',
      seq: 1,
    });
    expect(
      ok({ event: 'finished', deployId: 'd1', seq: 2, report: cleanReport }),
    ).toMatchObject({ event: 'finished', report: cleanReport });
    expect(
      ok({
        event: 'step',
        deployId: 'd1',
        seq: 2,
        step: 'up',
        status: 'bogus',
      }),
    ).toBeNull();
    expect(
      ok({
        event: 'step',
        deployId: 'd1',
        seq: 2,
        step: 'bogus',
        status: 'ok',
      }),
    ).toBeNull();
    expect(
      ok({ event: 'output', deployId: 'd1', seq: 2, step: 'up', lines: ['x'] }),
    ).toBeNull();
    expect(
      ok({
        event: 'output',
        deployId: 'd1',
        seq: 2,
        step: 'up',
        stream: 'stdout',
        lines: [],
      }),
    ).toBeNull();
    expect(ok({ event: 'finished', deployId: 'd1', seq: 2 })).toBeNull();
    expect(
      ok({
        event: 'finished',
        deployId: 'd1',
        seq: 2,
        report: { steps: [], findings: [] },
      }),
    ).not.toBeNull();
    expect(ok({ event: 'started', deployId: 'd1', seq: 0 })).toBeNull();
    expect(ok({ event: 'mystery', deployId: 'd1', seq: 1 })).toBeNull();
    expect(
      parseDeployEvent({
        kind: 'log',
        pipelineId: 'orders',
        payload: { event: 'started', deployId: 'd1', seq: 1 },
      }),
    ).toBeNull();
  });
});

describe('the deploy controller', () => {
  it('subscribes and reconciles a running status on becoming online', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller, {
      running: true,
      deployId: 'deploy-9',
      step: 'up',
      tail: ['one', 'two'],
      state: 'unknown',
      derivedAt: '2026-12-19T00:00:00Z',
    });
    expect(monitor.sent).toEqual([
      { command: 'subscribe', pipelineId: 'orders' },
    ]);
    const state = controller.current();
    expect(state.running).toBe(true);
    expect(state.deployId).toBe('deploy-9');
    expect(state.currentStep).toBe('up');
    expect(state.tail).toEqual(['one', 'two']);
    expect(stepStatus(controller, 'generate')).toBe('ok');
    expect(stepStatus(controller, 'up')).toBe('running');
    expect(stepStatus(controller, 'cleanup')).toBe('skipped');
  });

  it('applies events in seq order, drops duplicates and other pipelines, tolerates gaps, ignores malformed payloads', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    const emit = (pipelineId: string, payload: unknown) =>
      monitor.emit(message(pipelineId, payload));

    emit('orders', { event: 'started', deployId: 'd1', seq: 1 });
    emit('orders', {
      event: 'step',
      deployId: 'd1',
      seq: 2,
      step: 'up',
      status: 'running',
    });
    emit('orders', {
      event: 'output',
      deployId: 'd1',
      seq: 3,
      step: 'up',
      stream: 'stdout',
      lines: ['x'],
    });
    // A duplicate at the same seq, for this deploy, is dropped.
    emit('orders', {
      event: 'output',
      deployId: 'd1',
      seq: 3,
      step: 'up',
      stream: 'stdout',
      lines: ['dup'],
    });
    // A gap is tolerated.
    emit('orders', {
      event: 'output',
      deployId: 'd1',
      seq: 7,
      step: 'up',
      stream: 'stderr',
      lines: ['after-gap'],
    });
    // Malformed (finished without a report) applies nothing.
    emit('orders', { event: 'finished', deployId: 'd1', seq: 8 });
    // Another pipeline's deploy is not this controller's.
    emit('billing', { event: 'started', deployId: 'd2', seq: 1 });
    expect(controller.current().running).toBe(true);
    expect(controller.current().tail).toEqual(['x', 'after-gap']);
    expect(controller.current().seq).toBe(7);

    emit('orders', {
      event: 'finished',
      deployId: 'd1',
      seq: 9,
      report: cleanReport,
    });
    const state = controller.current();
    expect(state.running).toBe(false);
    expect(state.report).toEqual(cleanReport);
    expect(stepStatus(controller, 'up')).toBe('ok');
    expect(state.currentStep).toBeNull();
  });

  it('starts a deploy once, ignores a second click while running, and applies the POST report', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    controller.deploy();
    const post = agent.next('POST', '/api/pipelines/deploy');
    expect(post.body).toEqual(location);
    monitor.emit(
      message('orders', { event: 'started', deployId: 'd1', seq: 1 }),
    );
    const sentBefore = agent.sent.length;
    controller.deploy();
    expect(agent.sent).toHaveLength(sentBefore);
    post.answer(json(200, cleanReport));
    await agent.settle();
    expect(controller.current().running).toBe(false);
    expect(controller.current().report).toEqual(cleanReport);
  });

  it('answers busy by reconciling from the status query', async () => {
    const { agent, controller } = setup();
    await goOnline(agent, controller);
    controller.deploy();
    agent.next('POST', '/api/pipelines/deploy').answer(
      json(409, {
        error: 'busy',
        message: 'a deploy is already running for this pipeline',
      }),
    );
    await agent.settle();
    expect(controller.current().failure?.error).toBe('busy');
    agent.next('GET', '/api/pipelines/deploy').answer(
      json(200, {
        running: true,
        deployId: 'd9',
        step: 'generate',
        tail: [],
        state: 'unknown',
        derivedAt: '2026-12-19T00:00:00Z',
      }),
    );
    await agent.settle();
    expect(controller.current().running).toBe(true);
    expect(controller.current().currentStep).toBe('generate');
  });

  it('sends nothing while offline', async () => {
    const { agent, controller } = setup();
    controller.deploy();
    controller.cancel();
    await agent.settle();
    expect(agent.sent).toEqual([]);
  });

  it('cancels without claiming anything until the finished event arrives', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    monitor.emit(
      message('orders', { event: 'started', deployId: 'd1', seq: 1 }),
    );
    monitor.emit(
      message('orders', {
        event: 'step',
        deployId: 'd1',
        seq: 2,
        step: 'up',
        status: 'running',
      }),
    );
    controller.cancel();
    const post = agent.next('POST', '/api/pipelines/deploy/cancel');
    expect(post.body).toEqual(location);
    post.answer(
      json(200, {
        running: true,
        deployId: 'd1',
        step: 'up',
        tail: [],
        state: 'unknown',
        derivedAt: '2026-12-19T00:00:00Z',
      }),
    );
    await agent.settle();
    // Still running, still no report: the cancel's effect is not shown.
    expect(controller.current().running).toBe(true);
    expect(controller.current().cancelling).toBe(true);
    expect(controller.current().report).toBeNull();
    const sentBefore = agent.sent.length;
    controller.cancel();
    expect(agent.sent).toHaveLength(sentBefore);

    monitor.emit(
      message('orders', {
        event: 'finished',
        deployId: 'd1',
        seq: 3,
        report: cancelledReport,
      }),
    );
    expect(controller.current().running).toBe(false);
    expect(controller.current().cancelling).toBe(false);
    expect(controller.current().report).toEqual(cancelledReport);
    expect(stepStatus(controller, 'up')).toBe('failed');
  });

  it('unsubscribes and unregisters on dispose, and sends nothing after', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    controller.dispose();
    expect(monitor.sent).toContainEqual({
      command: 'unsubscribe',
      pipelineId: 'orders',
    });
    expect(monitor.handlers.size).toBe(0);
    monitor.emit(
      message('orders', { event: 'started', deployId: 'd1', seq: 1 }),
    );
    expect(controller.current().running).toBe(false);
  });

  it('keeps its one hold through a disconnect and reconnect', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    controller.setOnline(false);
    await goOnline(agent, controller);
    expect(monitor.watches).toEqual(['orders']);
    expect(monitor.releases).toEqual([]);
    expect(monitor.sent).toEqual([
      { command: 'subscribe', pipelineId: 'orders' },
    ]);
    controller.dispose();
    expect(monitor.releases).toEqual(['orders']);
    // Online again after a dispose takes the hold again.
    await goOnline(agent, controller);
    expect(monitor.watches).toEqual(['orders', 'orders']);
    expect(monitor.held.get('orders')).toBe(1);
  });
});

describe('the step rows follow the operation', () => {
  it('shows a stop as its one down row', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    const run = narrate(monitor, 'down:running');
    expect(rows(controller)).toEqual(['down:running']);
    expect(controller.current().currentStep).toBe('down');
    run.send('down:ok');
    expect(rows(controller)).toEqual(['down:ok']);
    run.finish(stoppedReport);
    expect(rows(controller)).toEqual(['down:ok']);
    expect(controller.current().report).toEqual(stoppedReport);
  });

  it('puts a recreate’s down row before its up', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    const run = narrate(
      monitor,
      'prerequisites:ok',
      'validation:ok',
      'environment:ok',
      'generate:ok',
    );
    expect(rows(controller)).toHaveLength(6);
    run.send('down:running');
    expect(rows(controller)).toEqual([
      'prerequisites:ok',
      'validation:ok',
      'environment:ok',
      'generate:ok',
      'down:running',
      'up:skipped',
      'cleanup:skipped',
    ]);
    run.send('down:ok', 'up:running');
    expect(rows(controller).slice(4)).toEqual([
      'down:ok',
      'up:running',
      'cleanup:skipped',
    ]);
    run.finish(recreatedReport);
    expect(rows(controller)).toEqual(
      recreatedReport.steps.map(({ step, status }) => `${step}:${status}`),
    );
  });

  it('keeps the failed row of a recreate that stopped before its down', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    narrate(
      monitor,
      'prerequisites:ok',
      'validation:failed',
      'environment:skipped',
      'generate:skipped',
      'down:skipped',
      'up:skipped',
      'cleanup:skipped',
    );
    expect(rows(controller)).toEqual([
      'prerequisites:ok',
      'validation:failed',
      'environment:skipped',
      'generate:skipped',
      'down:skipped',
      'up:skipped',
      'cleanup:skipped',
    ]);
  });

  it('never shows a down row for a plain deploy', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    const deployRows = cleanReport.steps.map(({ step }) => step);
    const shown = () => controller.current().steps.map(({ step }) => step);
    expect(shown()).toEqual(deployRows);
    const run = narrate(monitor);
    for (const { step, status } of cleanReport.steps) {
      if (status === 'ok') run.send(`${step}:running`);
      run.send(`${step}:${status}`);
      expect(shown()).toEqual(deployRows);
    }
    run.finish(cleanReport);
    expect(shown()).toEqual(deployRows);
  });

  it('reads a running status at down as a stop until an up event shows a recreate', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller, {
      running: true,
      deployId: 'd1',
      step: 'down',
      tail: [],
      state: 'running',
      derivedAt: '2026-12-19T00:00:00Z',
    });
    expect(rows(controller)).toEqual(['down:running']);
    const step = (seq: number, name: string, status: string) =>
      monitor.emit(
        message('orders', {
          event: 'step',
          deployId: 'd1',
          seq,
          step: name,
          status,
        }),
      );
    step(11, 'down', 'ok');
    expect(rows(controller)).toEqual(['down:ok']);
    step(12, 'up', 'running');
    expect(rows(controller)).toEqual([
      'prerequisites:ok',
      'validation:ok',
      'environment:ok',
      'generate:ok',
      'down:ok',
      'up:running',
      'cleanup:skipped',
    ]);
  });

  it('shows a finished stop from the status query', async () => {
    const { agent, controller } = setup();
    await goOnline(agent, controller, {
      running: false,
      deployId: 'd1',
      tail: ['fake-down-ok'],
      report: stoppedReport,
      state: 'stopped',
      derivedAt: '2026-12-19T00:00:00Z',
    });
    expect(rows(controller)).toEqual(['down:ok']);
    expect(controller.current().report).toEqual(stoppedReport);
    expect(controller.current().tail).toEqual(['fake-down-ok']);
  });
});

describe('a stop and a recreate (#33)', () => {
  const operations = [
    ['stop', '/api/pipelines/down', stoppedReport],
    ['recreate', '/api/pipelines/recreate', recreatedReport],
  ] as const;
  const idle = {
    running: false,
    tail: [],
    state: 'running',
    derivedAt: '2026-12-19T00:00:00Z',
  };

  it.each(operations)(
    '%s sends once and applies its report',
    async (operation, path, report) => {
      const { agent, controller } = setup();
      await goOnline(agent, controller);
      controller[operation]();
      const post = agent.next('POST', path);
      expect(post.body).toEqual(location);
      expect(agent.pending()).toHaveLength(1);
      post.answer(json(200, report));
      await agent.settle();
      expect(agent.pending()).toEqual([]);
      expect(controller.current().running).toBe(false);
      expect(controller.current().report).toEqual(report);
      expect(rows(controller)).toEqual(
        report.steps.map(({ step, status }) => `${step}:${status}`),
      );
    },
  );

  it('sends nothing while offline', async () => {
    const { agent, controller } = setup();
    controller.stop();
    controller.recreate();
    await agent.settle();
    expect(agent.sent).toEqual([]);
  });

  it('sends no second operation while one is starting or running', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    const sendAll = () => {
      controller.deploy();
      controller.stop();
      controller.recreate();
    };
    controller.stop();
    const sentBefore = agent.sent.length;
    sendAll();
    expect(agent.sent).toHaveLength(sentBefore);
    const run = narrate(monitor, 'down:running');
    sendAll();
    expect(agent.sent).toHaveLength(sentBefore);
    run.finish(stoppedReport);
    agent.next('POST', '/api/pipelines/down').answer(json(200, stoppedReport));
    await agent.settle();
    controller.recreate();
    expect(agent.sent).toHaveLength(sentBefore + 1);
  });

  it.each(operations)(
    '%s answered busy reconciles from the status query',
    async (operation, path) => {
      const { agent, controller } = setup();
      await goOnline(agent, controller);
      controller[operation]();
      agent
        .next('POST', path)
        .answer(json(409, { error: 'busy', message: 'one is running' }));
      await agent.settle();
      expect(controller.current().failure?.error).toBe('busy');
      agent.next('GET', '/api/pipelines/deploy').answer(
        json(200, {
          ...idle,
          running: true,
          deployId: 'd9',
          step: 'generate',
        }),
      );
      await agent.settle();
      expect(controller.current().running).toBe(true);
      expect(controller.current().currentStep).toBe('generate');
    },
  );

  it('an answer after the finished event does not end another tab’s operation that has started since', async () => {
    const { agent, monitor, controller } = setup();
    await goOnline(agent, controller);
    controller.stop();
    const post = agent.next('POST', '/api/pipelines/down');
    narrate(monitor, 'down:running', 'down:ok').finish(stoppedReport);
    monitor.emit(
      message('orders', { event: 'started', deployId: 'd2', seq: 1 }),
    );
    monitor.emit(
      message('orders', {
        event: 'step',
        deployId: 'd2',
        seq: 2,
        step: 'prerequisites',
        status: 'running',
      }),
    );
    post.answer(json(200, stoppedReport));
    await agent.settle();
    const state = controller.current();
    expect(state.running).toBe(true);
    expect(state.deployId).toBe('d2');
    expect(state.currentStep).toBe('prerequisites');
    expect(state.report).toBeNull();
    // The request is over all the same: the next one is sent once idle.
    monitor.emit(
      message('orders', {
        event: 'finished',
        deployId: 'd2',
        seq: 3,
        report: cleanReport,
      }),
    );
    controller.stop();
    expect(agent.next('POST', '/api/pipelines/down').body).toEqual(location);
  });

  it('drops an answer from before a disconnect', async () => {
    const { agent, controller } = setup();
    await goOnline(agent, controller);
    controller.stop();
    const old = agent.next('POST', '/api/pipelines/down');
    controller.setOnline(false);
    await goOnline(agent, controller, idle);
    controller.recreate();
    const current = agent.next('POST', '/api/pipelines/recreate');
    old.answer(json(200, stoppedReport));
    await agent.settle();
    expect(controller.current().report).toBeNull();
    // Nor does it end the wait for the request sent since.
    const sentBefore = agent.sent.length;
    controller.stop();
    expect(agent.sent).toHaveLength(sentBefore);
    current.answer(json(200, recreatedReport));
    await agent.settle();
    expect(controller.current().report).toEqual(recreatedReport);
  });

  it('a call that throws ends as a problem, and the next click sends again', async () => {
    const agent = fakeAgent();
    let calls = 0;
    const controller = createDeployController(
      {
        ...agent.client,
        stopPipeline: (where) => {
          calls += 1;
          return calls === 1
            ? Promise.reject(new Error('unexpected'))
            : agent.client.stopPipeline(where);
        },
      },
      location,
      new FakeMonitor(),
      'orders',
    );
    await goOnline(agent, controller);
    controller.stop();
    await agent.settle();
    expect(controller.current().problem).toEqual({ kind: 'unreachable' });
    controller.stop();
    expect(calls).toBe(2);
    expect(controller.current().problem).toBeNull();
    agent.next('POST', '/api/pipelines/down').answer(json(200, stoppedReport));
    await agent.settle();
    expect(controller.current().report).toEqual(stoppedReport);
  });
});
