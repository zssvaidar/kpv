// The connection screen's controller against a stand-in agent: the real
// typed client with an injected fetch (picker/fake-agent.ts).

import { describe, expect, it } from 'vitest';

import type { ConnectionSummary, ProbeResult } from '@kpv/schema';

import { fakeAgent, json, rejection } from '../picker/fake-agent.ts';
import { checkBlocker, createConnectionsController } from './controller.ts';

const summary: ConnectionSummary = {
  name: 'eu',
  bootstrapServers: ['broker:9093'],
  securityProtocol: 'SASL_PLAINTEXT',
  saslMechanism: 'PLAIN',
  saslUsername: 'svc',
  saslPasswordSet: true,
  tlsClientKeySet: false,
};

async function online(connections: ConnectionSummary[] = [summary]) {
  const agent = fakeAgent();
  const controller = createConnectionsController(agent.client);
  controller.setOnline(true);
  agent.next('GET', '/api/connections').answer(json(200, { connections }));
  await agent.settle();
  return { agent, controller };
}

const referenced = {
  error: 'referenced',
  message: 'pipelines name this connection',
  references: [
    {
      root: '/home/u/code',
      directory: 'orders',
      pipelineId: 'orders',
      block: 'source',
    },
  ],
  unchecked: [{ root: '/home/u/code', directory: 'broken', reason: 'parse' }],
};

describe('the connections controller', () => {
  it('lists the connections when it goes online, and nothing before', async () => {
    const agent = fakeAgent();
    const controller = createConnectionsController(agent.client);
    expect(agent.sent).toHaveLength(0);
    controller.setOnline(true);
    agent
      .next('GET', '/api/connections')
      .answer(json(200, { connections: [summary] }));
    await agent.settle();
    expect(controller.current().list).toEqual([summary]);
  });

  it('reads a rejection as a connection problem', async () => {
    const agent = fakeAgent();
    const controller = createConnectionsController(agent.client);
    controller.setOnline(true);
    agent.next('GET', '/api/connections').answer(rejection());
    await agent.settle();
    expect(controller.current().problem).toEqual({ kind: 'rejected' });
  });

  it('creates from a valid form, and clears the typed password the moment it is sent', async () => {
    const { agent, controller } = await online();
    controller.startCreate();
    controller.edit('name', 'local');
    controller.edit('bootstrapServers', 'localhost:9092');
    controller.edit('securityProtocol', 'SASL_PLAINTEXT');
    controller.edit('saslMechanism', 'PLAIN');
    controller.edit('saslUsername', 'u');
    controller.edit('saslPassword', 'typed-secret');
    controller.save();
    // Sent, and already gone from the state.
    expect(controller.current().draft?.saslPassword).toBe('');
    expect(JSON.stringify(controller.current())).not.toContain('typed-secret');
    const request = agent.next('POST', '/api/connections');
    expect(request.body).toMatchObject({
      name: 'local',
      saslPassword: 'typed-secret',
    });
    request.answer(json(200, { ...summary, name: 'local' }));
    await agent.settle();
    expect(controller.current().draft).toBeNull();
    agent.next('GET', '/api/connections');
  });

  it('sends nothing for an invalid form', async () => {
    const { agent, controller } = await online();
    controller.startCreate();
    controller.edit('name', 'my cluster');
    controller.save();
    expect(agent.pending()).toHaveLength(0);
    expect(controller.current().draft?.name).toBe('my cluster');
  });

  it('shows a refusal on the field it names and keeps what was typed but the credentials', async () => {
    const { agent, controller } = await online();
    controller.startCreate();
    controller.edit('name', 'local');
    controller.edit('bootstrapServers', 'localhost:9092');
    controller.edit('securityProtocol', 'SSL');
    controller.edit('tlsClientCertificate', 'not really a certificate');
    controller.edit('tlsClientKey', 'typed key');
    controller.save();
    agent.next('POST', '/api/connections').answer(
      json(400, {
        error: 'invalid',
        message: 'm',
        problems: [
          {
            pointer: '/tlsClientCertificate',
            message: 'this is not PEM text holding one or more certificates',
          },
        ],
      }),
    );
    await agent.settle();
    const state = controller.current();
    expect(state.refusal.tlsClientCertificate).toContain('PEM');
    expect(state.draft?.tlsClientCertificate).toBe('not really a certificate');
    expect(state.draft?.name).toBe('local');
    expect(state.draft?.tlsClientKey).toBe('');
    // Editing the field clears the refusal on it.
    controller.edit('tlsClientCertificate', 'another');
    expect(controller.current().refusal.tlsClientCertificate).toBeUndefined();
  });

  it('shows a duplicate name on the name', async () => {
    const { agent, controller } = await online();
    controller.startCreate();
    controller.edit('name', 'EU');
    controller.edit('bootstrapServers', 'b:1');
    controller.edit('securityProtocol', 'PLAINTEXT');
    controller.save();
    agent
      .next('POST', '/api/connections')
      .answer(json(409, { error: 'duplicateName', message: 'taken' }));
    await agent.settle();
    expect(controller.current().refusal.name).toBe('taken');
  });

  it('edits without the stored password and keeps it', async () => {
    const { agent, controller } = await online();
    controller.startEdit('eu');
    expect(controller.current().draft?.saslPassword).toBe('');
    controller.edit('saslUsername', 'other');
    controller.save();
    const request = agent.next('PUT', '/api/connections');
    expect(request.body).toEqual({
      current: 'eu',
      name: 'eu',
      bootstrapServers: ['broker:9093'],
      securityProtocol: 'SASL_PLAINTEXT',
      saslMechanism: 'PLAIN',
      saslUsername: 'other',
    });
  });

  it('shows the report of a referenced rename and sends the confirmation only when asked', async () => {
    const { agent, controller } = await online();
    controller.startEdit('eu');
    controller.edit('name', 'eu-west');
    controller.save();
    agent.next('PUT', '/api/connections').answer(json(409, referenced));
    await agent.settle();
    const report = controller.current().report;
    expect(report?.action).toBe('rename');
    expect(report?.error.references).toHaveLength(1);
    expect(agent.pending()).toHaveLength(0);
    controller.confirm();
    const confirmed = agent.next('PUT', '/api/connections');
    expect(confirmed.body).toMatchObject({
      current: 'eu',
      name: 'eu-west',
      confirm: true,
    });
  });

  it('deletes with no report when nothing names the connection', async () => {
    const { agent, controller } = await online();
    controller.remove('eu');
    const request = agent.next('DELETE', '/api/connections');
    expect(request.body).toEqual({ name: 'eu' });
    request.answer(json(200, { connections: [] }));
    await agent.settle();
    expect(controller.current().list).toEqual([]);
    expect(controller.current().report).toBeNull();
  });

  it('asks before deleting a referenced connection, and can be left alone', async () => {
    const { agent, controller } = await online();
    controller.remove('eu');
    agent.next('DELETE', '/api/connections').answer(json(409, referenced));
    await agent.settle();
    expect(controller.current().report?.action).toBe('delete');
    controller.cancelReport();
    expect(controller.current().report).toBeNull();
    expect(agent.pending()).toHaveLength(0);
    controller.remove('eu');
    agent.next('DELETE', '/api/connections').answer(json(409, referenced));
    await agent.settle();
    controller.confirm();
    expect(agent.next('DELETE', '/api/connections').body).toEqual({
      name: 'eu',
      confirm: true,
    });
  });
});

const probePath = '/api/connections/probe';

const passed: ProbeResult = {
  reachable: true,
  authenticated: true,
  checkedWith: 'the first client',
};
const failed: ProbeResult = {
  reachable: true,
  authenticated: false,
  failure: { kind: 'auth', message: 'The broker rejected it.' },
  checkedWith: 'the second client',
};

describe('an answer that is out of date', () => {
  it('is not shown when an edit was sent while the check ran', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    const check = agent.next('POST', probePath);
    controller.startEdit('eu');
    controller.edit('bootstrapServers', 'other:9093');
    controller.save();
    expect(controller.current().checks.size).toBe(0);
    check.answer(json(200, passed));
    await agent.settle();
    expect(controller.current().checks.size).toBe(0);
  });

  it('is dropped by an edit that changes only the password', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    agent.next('POST', probePath).answer(json(200, passed));
    await agent.settle();
    expect(controller.current().checks.get('eu')?.kind).toBe('done');
    controller.startEdit('eu');
    controller.edit('saslPassword', 'another');
    controller.save();
    agent.next('PUT', '/api/connections').answer(json(200, summary));
    await agent.settle();
    // The list is the same as before, so only the edit itself can tell.
    agent
      .next('GET', '/api/connections')
      .answer(json(200, { connections: [summary] }));
    await agent.settle();
    expect(controller.current().checks.size).toBe(0);
  });

  it('is dropped by an edit whose own answer is lost', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    const check = agent.next('POST', probePath);
    controller.startEdit('eu');
    controller.edit('saslPassword', 'another');
    controller.save();
    agent.next('PUT', '/api/connections').drop();
    await agent.settle();
    expect(controller.current().problem).toEqual({ kind: 'unreachable' });
    check.answer(json(200, passed));
    await agent.settle();
    expect(controller.current().checks.size).toBe(0);
  });

  it('appears under neither name after a rename', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    const check = agent.next('POST', probePath);
    controller.startEdit('eu');
    controller.edit('name', 'eu-west');
    controller.save();
    const renamed = { ...summary, name: 'eu-west' };
    agent.next('PUT', '/api/connections').answer(json(200, renamed));
    await agent.settle();
    agent
      .next('GET', '/api/connections')
      .answer(json(200, { connections: [renamed] }));
    await agent.settle();
    check.answer(json(200, passed));
    await agent.settle();
    expect(controller.current().list).toEqual([renamed]);
    expect(controller.current().checks.size).toBe(0);
  });

  it('does not appear on a new connection with the name of a deleted one', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    const check = agent.next('POST', probePath);
    controller.remove('eu');
    agent
      .next('DELETE', '/api/connections')
      .answer(json(200, { connections: [] }));
    await agent.settle();
    controller.startCreate();
    controller.edit('name', 'eu');
    controller.edit('bootstrapServers', 'broker:9093');
    controller.edit('securityProtocol', 'SASL_PLAINTEXT');
    controller.edit('saslMechanism', 'PLAIN');
    controller.edit('saslUsername', 'svc');
    controller.edit('saslPassword', 'another');
    controller.save();
    agent.next('POST', '/api/connections').answer(json(200, summary));
    await agent.settle();
    agent
      .next('GET', '/api/connections')
      .answer(json(200, { connections: [summary] }));
    await agent.settle();
    controller.test('eu');
    check.answer(json(200, passed));
    await agent.settle();
    // The second connection's own check still runs, untouched.
    expect(controller.current().checks.get('eu')).toEqual({
      topic: null,
      kind: 'running',
    });
  });

  it('does not replace the result of a second check answered before it', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    const first = agent.next('POST', probePath);
    controller.startEdit('eu');
    controller.edit('saslPassword', 'another');
    controller.save();
    agent.next('PUT', '/api/connections').answer(json(200, summary));
    await agent.settle();
    agent
      .next('GET', '/api/connections')
      .answer(json(200, { connections: [summary] }));
    await agent.settle();
    controller.test('eu');
    const second = agent
      .pending()
      .find((request) => request.path === probePath && request !== first);
    second?.answer(json(200, failed));
    await agent.settle();
    first.answer(json(200, passed));
    await agent.settle();
    expect(controller.current().checks.get('eu')).toEqual({
      topic: null,
      kind: 'done',
      result: failed,
    });
  });

  it('is dropped by a list with another bootstrap server, and kept by an equal list', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    agent.next('POST', probePath).answer(json(200, passed));
    await agent.settle();
    const listed = async (connections: ConnectionSummary[]) => {
      controller.refresh();
      agent.next('GET', '/api/connections').answer(json(200, { connections }));
      await agent.settle();
    };
    await listed([{ ...summary, bootstrapServers: ['broker:9093'] }]);
    expect(controller.current().checks.get('eu')?.kind).toBe('done');
    await listed([{ ...summary, bootstrapServers: ['other:9093'] }]);
    expect(controller.current().checks.size).toBe(0);
  });

  it('is dropped when the agent goes away, and stays dropped when it is back', async () => {
    const us = { ...summary, name: 'us' };
    const { agent, controller } = await online([summary, us]);
    controller.test('eu');
    agent.next('POST', probePath).answer(json(200, passed));
    await agent.settle();
    controller.test('us');
    const running = agent.next('POST', probePath);
    expect(controller.current().checks.size).toBe(2);
    controller.setOnline(false);
    expect(controller.current().checks.size).toBe(0);
    controller.setOnline(true);
    agent
      .next('GET', '/api/connections')
      .answer(json(200, { connections: [summary, us] }));
    running.answer(json(200, passed));
    await agent.settle();
    expect(controller.current().checks.size).toBe(0);
  });

  it('is never taken for the answer of another connection checked beside it', async () => {
    const us = { ...summary, name: 'us' };
    const { agent, controller } = await online([summary, us]);
    controller.test('eu');
    const eu = agent.next('POST', probePath);
    controller.test('us');
    const other = agent.pending().find((request) => request !== eu);
    expect(other?.body).toEqual({ name: 'us' });
    other?.answer(json(200, failed));
    await agent.settle();
    expect(controller.current().checks.get('eu')?.kind).toBe('running');
    eu.answer(json(200, passed));
    await agent.settle();
    expect(controller.current().checks.get('eu')).toMatchObject({
      result: passed,
    });
    expect(controller.current().checks.get('us')).toMatchObject({
      result: failed,
    });
  });
});

describe('checking a connection', () => {
  it('sends nothing for a second check while one runs', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    expect(checkBlocker(controller.current(), 'eu')).toBe('running');
    controller.test('eu');
    expect(agent.pending()).toHaveLength(1);
  });

  it('ends a check whose call throws as unanswered, and can check again', async () => {
    const agent = fakeAgent();
    const controller = createConnectionsController({
      ...agent.client,
      probeConnection: () => Promise.reject(new Error('unexpected')),
    });
    controller.setOnline(true);
    agent
      .next('GET', '/api/connections')
      .answer(json(200, { connections: [summary] }));
    await agent.settle();
    controller.test('eu');
    expect(checkBlocker(controller.current(), 'eu')).toBe('running');
    await agent.settle();
    expect(controller.current().checks.get('eu')).toEqual({
      topic: null,
      kind: 'problem',
      problem: { kind: 'unreachable' },
    });
    expect(checkBlocker(controller.current(), 'eu')).toBeNull();
  });

  it('sends nothing for a name the list does not hold, or while offline', async () => {
    const { agent, controller } = await online();
    controller.test('nowhere');
    controller.setOnline(false);
    expect(checkBlocker(controller.current(), 'eu')).toBe('offline');
    controller.test('eu');
    expect(agent.pending()).toHaveLength(0);
    expect(controller.current().checks.size).toBe(0);
  });

  it('sends the topic typed, and names it in the check', async () => {
    const { agent, controller } = await online();
    controller.setTopic('eu', 'orders.created');
    controller.test('eu');
    expect(agent.next('POST', probePath).body).toEqual({
      name: 'eu',
      topic: 'orders.created',
    });
    expect(controller.current().checks.get('eu')).toEqual({
      topic: 'orders.created',
      kind: 'running',
    });
    // Typing another topic keeps the check, which names the one it is about.
    controller.setTopic('eu', 'billing');
    expect(controller.current().checks.get('eu')?.topic).toBe('orders.created');
  });

  it('leaves an empty topic out', async () => {
    const { agent, controller } = await online();
    controller.setTopic('eu', 'orders');
    controller.setTopic('eu', '');
    controller.test('eu');
    expect(agent.next('POST', probePath).body).toEqual({ name: 'eu' });
  });

  it('is blocked by a topic the schema refuses', async () => {
    const { agent, controller } = await online();
    controller.setTopic('eu', 'my topic');
    expect(checkBlocker(controller.current(), 'eu')).toBe('topic');
    controller.test('eu');
    expect(agent.pending()).toHaveLength(0);
  });

  it('is blocked while a change is being saved', async () => {
    const { agent, controller } = await online();
    controller.remove('eu');
    expect(checkBlocker(controller.current(), 'eu')).toBe('saving');
    controller.test('eu');
    expect(agent.pending().map((request) => request.method)).toEqual([
      'DELETE',
    ]);
  });

  it.each([
    [400, { error: 'invalid', message: 'm' }],
    [
      503,
      {
        error: 'prerequisites',
        message: 'm',
        sentences: ['Docker is not installed.'],
      },
    ],
    [500, { error: 'io', message: 'm' }],
  ])(
    'keeps a refusal with %i on the check, and changes nothing else',
    async (status, error) => {
      const { agent, controller } = await online();
      const { problem, saving, draft, report, failure } = controller.current();
      controller.test('eu');
      agent.next('POST', probePath).answer(json(status, error));
      await agent.settle();
      expect(controller.current().checks.get('eu')).toEqual({
        topic: null,
        kind: 'refused',
        error,
      });
      expect(controller.current()).toMatchObject({
        problem,
        saving,
        draft,
        report,
        failure,
      });
      expect(agent.pending()).toHaveLength(0);
    },
  );

  it.each([
    ['a rejection', { kind: 'rejected' }, rejection],
    ['no answer', { kind: 'unreachable' }, null],
    [
      'an answer not understood',
      { kind: 'failed', status: 500 },
      () => json(500, {}),
    ],
  ] as const)(
    "keeps %s on the check, not as the list's problem",
    async (_, problem, answer) => {
      const { agent, controller } = await online();
      controller.test('eu');
      const request = agent.next('POST', probePath);
      if (answer === null) request.drop();
      else request.answer(answer());
      await agent.settle();
      expect(controller.current().checks.get('eu')).toEqual({
        topic: null,
        kind: 'problem',
        problem,
      });
      expect(controller.current().problem).toBeNull();
    },
  );

  it('reads the list again when the connection is not there, and keeps the reason', async () => {
    const { agent, controller } = await online();
    controller.setTopic('eu', 'orders');
    controller.test('eu');
    const error = { error: 'notFound', message: 'no such connection' };
    agent.next('POST', probePath).answer(json(404, error));
    await agent.settle();
    expect(controller.current().checks.get('eu')).toEqual({
      topic: 'orders',
      kind: 'refused',
      error,
    });
    agent
      .next('GET', '/api/connections')
      .answer(json(200, { connections: [] }));
    await agent.settle();
    expect(controller.current()).toMatchObject({ list: [], failure: error });
    expect(controller.current().checks.size).toBe(0);
    expect(controller.current().topics.size).toBe(0);
  });

  it('works for a connection named "constructor"', async () => {
    const { agent, controller } = await online([
      { ...summary, name: 'constructor' },
    ]);
    expect(checkBlocker(controller.current(), 'constructor')).toBeNull();
    controller.test('constructor');
    const request = agent.next('POST', probePath);
    expect(request.body).toEqual({ name: 'constructor' });
    request.answer(json(200, passed));
    await agent.settle();
    expect(controller.current().checks.get('constructor')).toEqual({
      topic: null,
      kind: 'done',
      result: passed,
    });
  });

  it('removes the old result while a new check runs', async () => {
    const { agent, controller } = await online();
    controller.test('eu');
    agent.next('POST', probePath).answer(json(200, passed));
    await agent.settle();
    controller.test('eu');
    expect(controller.current().checks.get('eu')).toEqual({
      topic: null,
      kind: 'running',
    });
  });
});
