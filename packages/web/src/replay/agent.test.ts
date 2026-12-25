// The replay inspector's agent (#30) over the real typed client with an
// injected fetch (picker/fake-agent.ts): the order of its requests, when it
// trusts the saved messages it read for keys and headers, and the sentence
// for every kind of failure.

import { describe, expect, it } from 'vitest';

import type { MessagesSet, ReplayResult } from '@kpv/schema';

import { problemWords } from '../blocks/source-buffer.ts';
import { messagesErrorSentence } from '../messages/words.ts';
import { fakeAgent, json, rejection } from '../picker/fake-agent.ts';
import { createReplayAgent } from './agent.ts';

const where = { root: '/home/user/code/app', directory: 'billing' };
const sha = 'a'.repeat(64);
const setPath = '/api/pipelines/messages/set';
const listPath = '/api/pipelines/messages';
const replayPath = '/api/pipelines/replay';

const set: MessagesSet = {
  name: 'orders',
  messages: [
    { key: 'order-7', value: '{"id":7}', valueType: 'json', headers: [] },
    {
      key: null,
      value: '{"id":8}',
      valueType: 'json',
      headers: [{ name: 'trace', value: 'x' }],
    },
  ],
  sha256: sha,
};
const list = (sha256: string = sha) => ({
  present: true,
  sha256,
  sets: [{ name: 'orders', count: 2 }],
});
const result = (count = 2): ReplayResult => ({
  messages: Array.from({ length: count }, (_, index) => ({
    index,
    stages: [{ stepId: 's', stepType: 'transform', status: 'ok' }],
    outcome: 'ok',
  })),
  divergences: [],
});

/** Starts one run of the set and answers the set read with `first`. */
async function startedRun(first: Response) {
  const agent = fakeAgent();
  const replay = createReplayAgent(agent.client, where);
  const outcome = replay.run('orders');
  await agent.settle();
  expect(agent.pending()).toHaveLength(1);
  agent.next('GET', setPath).answer(first);
  await agent.settle();
  return { agent, outcome };
}

describe('the replay agent (#30)', () => {
  it('reads the set, then replays it, then lists the sets, one after the other', async () => {
    const { agent, outcome } = await startedRun(json(200, set));
    expect(agent.pending()).toHaveLength(1);
    const sent = agent.next('POST', replayPath);
    expect(sent.body).toEqual({ ...where, setName: 'orders' });
    sent.answer(json(200, result()));
    await agent.settle();
    expect(agent.pending()).toHaveLength(1);
    agent.next('GET', listPath).answer(json(200, list()));
    expect(await outcome).toEqual({
      kind: 'ok',
      result: result(),
      inputs: set.messages,
    });
    expect(agent.sent.map((r) => `${r.method} ${r.path}`)).toEqual([
      `GET ${setPath}`,
      `POST ${replayPath}`,
      `GET ${listPath}`,
    ]);
    expect(agent.sent[0]?.query.get('name')).toBe('orders');
    expect(agent.sent[0]?.query.get('directory')).toBe('billing');
    expect(agent.sent[2]?.query.get('root')).toBe(where.root);
  });

  it('gives no inputs when the file hash changed around the run', async () => {
    const { agent, outcome } = await startedRun(json(200, set));
    agent.next('POST', replayPath).answer(json(200, result()));
    await agent.settle();
    agent.next('GET', listPath).answer(json(200, list('b'.repeat(64))));
    expect(await outcome).toEqual({
      kind: 'ok',
      result: result(),
      inputs: null,
    });
  });

  it('still replays when the first read failed, with no inputs and no third request', async () => {
    const { agent, outcome } = await startedRun(
      json(404, { error: 'notFound', message: 'No such set.' }),
    );
    agent.next('POST', replayPath).answer(json(200, result()));
    expect(await outcome).toEqual({
      kind: 'ok',
      result: result(),
      inputs: null,
    });
    expect(agent.sent).toHaveLength(2);
  });

  it('gives no inputs when the last read failed', async () => {
    const { agent, outcome } = await startedRun(json(200, set));
    agent.next('POST', replayPath).answer(json(200, result()));
    await agent.settle();
    agent.next('GET', listPath).drop();
    expect(await outcome).toEqual({
      kind: 'ok',
      result: result(),
      inputs: null,
    });
  });

  it('gives no inputs when the counts differ', async () => {
    const { agent, outcome } = await startedRun(json(200, set));
    agent.next('POST', replayPath).answer(json(200, result(3)));
    await agent.settle();
    agent.next('GET', listPath).answer(json(200, list()));
    expect(await outcome).toEqual({
      kind: 'ok',
      result: result(3),
      inputs: null,
    });
  });

  it('sends no third request after a refusal, and says it as refused', async () => {
    const busy = { error: 'busy', message: 'Two replays are running.' };
    const { agent, outcome } = await startedRun(json(200, set));
    agent.next('POST', replayPath).answer(json(503, busy));
    expect(await outcome).toEqual({ kind: 'refused', error: busy });
    await agent.settle();
    expect(agent.sent).toHaveLength(2);
  });

  it('says every other replay problem in words', async () => {
    const cases: [Response | 'drop', string][] = [
      ['drop', problemWords({ kind: 'unreachable' })],
      [rejection(), problemWords({ kind: 'rejected' })],
      [
        new Response('boom', { status: 500 }),
        problemWords({ kind: 'failed', status: 500 }),
      ],
    ];
    for (const [answer, sentence] of cases) {
      const { agent, outcome } = await startedRun(json(200, set));
      const sent = agent.next('POST', replayPath);
      if (answer === 'drop') sent.drop();
      else sent.answer(answer);
      expect(await outcome).toEqual({ kind: 'problem', sentence });
      await agent.settle();
      expect(agent.sent).toHaveLength(2);
    }
  });

  it('lists the sets, and says a typed error or a problem in words', async () => {
    const agent = fakeAgent();
    const replay = createReplayAgent(agent.client, { root: where.root });
    const listed = replay.listSets();
    await agent.settle();
    const sent = agent.next('GET', listPath);
    expect([...sent.query]).toEqual([['root', where.root]]);
    sent.answer(json(200, list()));
    expect(await listed).toEqual({
      kind: 'ok',
      sets: [{ name: 'orders', count: 2 }],
    });
    const unreadable = {
      error: 'unreadable',
      message: 'The saved messages file could not be read.',
    } as const;
    const cases: [Response | 'drop', string][] = [
      [json(422, unreadable), messagesErrorSentence(unreadable)],
      ['drop', problemWords({ kind: 'unreachable' })],
      [rejection(), problemWords({ kind: 'rejected' })],
    ];
    for (const [answer, sentence] of cases) {
      const next = replay.listSets();
      await agent.settle();
      const held = agent.next('GET', listPath);
      if (answer === 'drop') held.drop();
      else held.answer(answer);
      expect(await next).toEqual({ kind: 'problem', sentence });
    }
  });

  it('says an unreachable agent when there is no client, and sends nothing', async () => {
    const replay = createReplayAgent(null, where);
    const sentence = problemWords({ kind: 'unreachable' });
    expect(await replay.listSets()).toEqual({ kind: 'problem', sentence });
    expect(await replay.run('orders')).toEqual({ kind: 'problem', sentence });
  });
});
