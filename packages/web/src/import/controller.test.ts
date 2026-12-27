// The import flow's state against the real typed client and a stand-in
// agent (#96, slice C): the requests it sends and in what order, what it
// makes of every answer, and the three things it must never do — choose a
// candidate by itself, parse an answer the schema refuses, or send anything
// but the three read requests. Confirming asks for the entry point's graph
// (#97), which says what is staged.

import { describe, expect, it } from 'vitest';

import type { ImportDetection } from '@kpv/schema';

import { fakeAgent, json, rejection } from '../picker/fake-agent.ts';
import {
  createImportController,
  importableIn,
  offeredCandidates,
} from './controller.ts';
import {
  answerGraph,
  fixtureDetection,
  fixtureImportable,
  importFixtures,
} from './fixtures.ts';

const where = { root: '/home/user/code', directory: 'orders' };

async function listed() {
  const agent = fakeAgent();
  const controller = createImportController(agent.client);
  controller.setOnline(true);
  agent
    .next('GET', '/api/imports')
    .answer(json(200, fixtureImportable('roots with importable directories')));
  await agent.settle();
  return { agent, controller };
}

/** Starts the flow and answers its detection with the named fixture. */
async function detected(name: string) {
  const { agent, controller } = await listed();
  controller.start(where);
  const request = agent.next('GET', '/api/imports/detect');
  expect(request.query.get('root')).toBe(where.root);
  expect(request.query.get('directory')).toBe(where.directory);
  request.answer(json(200, fixtureDetection(name)));
  await agent.settle();
  return { agent, controller };
}

describe('the import controller', () => {
  it('reads the importable directories when it comes online, and again on refresh', async () => {
    const { agent, controller } = await listed();
    expect(controller.current().list?.roots).toHaveLength(2);
    expect(controller.current().loading).toBe(false);
    controller.refresh();
    expect(agent.next('GET', '/api/imports')).toBeDefined();
  });

  it('sends nothing at all while offline', () => {
    const agent = fakeAgent();
    const controller = createImportController(agent.client);
    controller.refresh();
    controller.start(where);
    expect(agent.sent).toHaveLength(0);
  });

  it('offers a root its listed importable directories, the root itself included', async () => {
    const { controller } = await listed();
    expect(importableIn(controller.current().list, '/home/user/code')).toEqual([
      { root: '/home/user/code' },
      { root: '/home/user/code', directory: 'orders' },
    ]);
    // A root that is itself a pipeline lists none, and a root the listing
    // does not hold has none either.
    expect(
      importableIn(controller.current().list, '/home/user/pipeline-root'),
    ).toEqual([]);
    expect(importableIn(controller.current().list, '/elsewhere')).toEqual([]);
  });

  it('offers no directory of an unavailable root', async () => {
    const agent = fakeAgent();
    const controller = createImportController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/imports')
      .answer(json(200, fixtureImportable('an unavailable root')));
    await agent.settle();
    expect(importableIn(controller.current().list, '/home/user/gone')).toEqual(
      [],
    );
  });

  it('detects the directory the person asked for, and chooses nothing', async () => {
    const { controller } = await detected('candidates found');
    const flow = controller.current().flow;
    expect(flow?.location).toEqual(where);
    expect(flow?.detecting).toBe(false);
    expect(flow?.detection?.outcome).toBe('found');
    // The ranking is the agent's, unchanged, and nothing is chosen.
    expect(
      offeredCandidates(flow?.detection ?? null).map((c) => c.path),
    ).toEqual(['main.py', 'src/worker.py']);
    expect(flow?.chosen).toBeNull();
    expect(controller.current().imported).toBeNull();
  });

  it('chooses nothing by itself even when there is one candidate', async () => {
    const agent = fakeAgent();
    const controller = createImportController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/imports')
      .answer(
        json(200, fixtureImportable('roots with importable directories')),
      );
    await agent.settle();
    const one: ImportDetection = {
      ...fixtureDetection('candidates found'),
      candidates: [fixtureDetection('candidates found').candidates[0]!],
    };
    controller.start(where);
    agent.next('GET', '/api/imports/detect').answer(json(200, one));
    await agent.settle();
    expect(
      offeredCandidates(controller.current().flow?.detection ?? null),
    ).toHaveLength(1);
    expect(controller.current().flow?.chosen).toBeNull();
    // Confirming without choosing sends nothing.
    controller.confirm();
    expect(agent.pending()).toHaveLength(0);
  });

  it.each(['no candidate', 'no supported language'])(
    'stops at the %s detection with its own sentence and offers no choice',
    async (name) => {
      const { agent, controller } = await detected(name);
      const flow = controller.current().flow;
      expect(flow?.detection?.message).toBeDefined();
      expect(offeredCandidates(flow?.detection ?? null)).toEqual([]);
      controller.confirm();
      expect(agent.pending()).toHaveLength(0);
      expect(controller.current().imported).toBeNull();
    },
  );

  it('imports the chosen entry point and keeps no other candidate', async () => {
    const { agent, controller } = await detected('candidates found');
    controller.choose('src/worker.py');
    expect(controller.current().flow?.chosen).toBe('src/worker.py');
    controller.confirm();
    const request = agent.next('POST', '/api/imports/graph');
    expect(request.body).toEqual({
      root: where.root,
      directory: where.directory,
      entryPoint: 'src/worker.py',
    });
    request.answer(json(200, answerGraph('a mapped python import')));
    await agent.settle();
    // The entry point drawn is the one the answer names, not the request's,
    // so the page never claims to have parsed a file the agent did not.
    const imported = controller.current().imported;
    expect(imported?.entryPoint).toBe('main.py');
    expect(imported?.language).toBe('python');
    // The graph as it came, its pipeline unparsed, for the edits (#97).
    expect(imported?.graph).toEqual(answerGraph('a mapped python import'));
    expect(imported?.pipeline.blocks.map((entry) => entry.block.type)).toEqual([
      'kafkaSource',
      'filter',
      'kafkaDestination',
    ]);
    expect(controller.current().flow?.failure).toBeNull();
  });

  it('refuses a path no candidate offers, sending nothing', async () => {
    const { agent, controller } = await detected('candidates found');
    controller.choose('../secret.py');
    expect(controller.current().flow?.chosen).toBeNull();
    controller.confirm();
    expect(agent.pending()).toHaveLength(0);
  });

  it('leaves the root out of the request when the root itself is imported', async () => {
    const { agent, controller } = await listed();
    controller.start({ root: '/home/user/code' });
    const detect = agent.next('GET', '/api/imports/detect');
    expect(detect.query.get('directory')).toBeNull();
    detect.answer(json(200, fixtureDetection('candidates found')));
    await agent.settle();
    controller.choose('main.py');
    controller.confirm();
    expect(agent.next('POST', '/api/imports/graph').body).toEqual({
      root: '/home/user/code',
      entryPoint: 'main.py',
    });
  });

  it.each(importFixtures.errors.valid)(
    'keeps the $name error as the typed failure, drawing nothing',
    async ({ body }) => {
      const { agent, controller } = await detected('candidates found');
      controller.choose('main.py');
      controller.confirm();
      agent.next('POST', '/api/imports/graph').answer(json(422, body));
      await agent.settle();
      expect(controller.current().flow?.failure).toEqual({
        kind: 'error',
        error: body,
      });
      expect(controller.current().imported).toBeNull();
    },
  );

  it('refuses a mapped pipeline the page schema check rejects, drawing nothing', async () => {
    const { agent, controller } = await detected('candidates found');
    controller.choose('main.py');
    controller.confirm();
    agent.next('POST', '/api/imports/graph').answer(
      json(200, {
        language: 'python',
        entryPoint: 'main.py',
        sha256: 'a'.repeat(64),
        staged: 'none',
        // A block of a type no graph block has: valid against the graph
        // answer's open `pipeline` object, refused by the mapped schema.
        pipeline: {
          language: 'python',
          blocks: [
            {
              block: { type: 'teleport', id: 'x' },
              range: { start: 0, end: 1 },
            },
          ],
          warnings: [],
        },
      }),
    );
    await agent.settle();
    expect(controller.current().flow?.failure).toEqual({ kind: 'invalid' });
    expect(controller.current().imported).toBeNull();
  });

  it('reads a rejection as a connection problem, not an import error', async () => {
    const { agent, controller } = await detected('candidates found');
    controller.choose('main.py');
    controller.confirm();
    agent.next('POST', '/api/imports/graph').answer(rejection());
    await agent.settle();
    expect(controller.current().flow?.failure).toEqual({
      kind: 'problem',
      problem: { kind: 'rejected' },
    });
  });

  it('reads no answer at all as the agent being gone', async () => {
    const { agent, controller } = await detected('candidates found');
    controller.choose('main.py');
    controller.confirm();
    agent.next('POST', '/api/imports/graph').drop();
    await agent.settle();
    expect(controller.current().flow?.failure).toEqual({
      kind: 'problem',
      problem: { kind: 'unreachable' },
    });
  });

  it('keeps nothing when the flow is left: the next import detects again', async () => {
    const { agent, controller } = await detected('candidates found');
    controller.choose('main.py');
    controller.confirm();
    agent
      .next('POST', '/api/imports/graph')
      .answer(json(200, answerGraph('a mapped python import')));
    await agent.settle();
    expect(controller.current().imported).not.toBeNull();
    controller.cancel();
    expect(controller.current().imported).toBeNull();
    expect(controller.current().flow).toBeNull();
    // Leaving reads the listing again, as the pipeline list does.
    agent
      .next('GET', '/api/imports')
      .answer(
        json(200, fixtureImportable('roots with importable directories')),
      );
    await agent.settle();
    controller.start(where);
    expect(agent.next('GET', '/api/imports/detect')).toBeDefined();
    expect(controller.current().flow?.detection).toBeNull();
    expect(controller.current().flow?.chosen).toBeNull();
  });

  it('applies only the latest detection, so a slow earlier one cannot land', async () => {
    const { agent, controller } = await listed();
    controller.start(where);
    const first = agent.next('GET', '/api/imports/detect');
    controller.start({ root: '/home/user/code' });
    const second = [...agent.pending()].filter(
      (request) => request.path === '/api/imports/detect',
    )[1];
    first.answer(json(200, fixtureDetection('no candidate')));
    second?.answer(json(200, fixtureDetection('candidates found')));
    await agent.settle();
    expect(controller.current().flow?.location).toEqual({
      root: '/home/user/code',
    });
    expect(controller.current().flow?.detection?.outcome).toBe('found');
  });

  it('sends only the three read requests of the import endpoints', async () => {
    const { agent, controller } = await detected('candidates found');
    controller.choose('main.py');
    controller.confirm();
    agent
      .next('POST', '/api/imports/graph')
      .answer(json(200, answerGraph('a mapped python import')));
    await agent.settle();
    expect(
      agent.sent.map((request) => `${request.method} ${request.path}`),
    ).toEqual([
      'GET /api/imports',
      'GET /api/imports/detect',
      'POST /api/imports/graph',
    ]);
  });
});
