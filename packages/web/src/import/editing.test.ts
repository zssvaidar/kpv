// Editing a drawn import (#97) against the real typed client and a stand-in
// agent: the exact requests each outcome sends (the graph, the review and
// the conflicts read again as the planner's table says), the settings an
// edit sends, one edit at a time, stale answers dropped, which stage the
// selection means after the text moved, a redraw during an edit, and
// nothing sent offline.

import { describe, expect, it } from 'vitest';

import type { ConflictReport, ImportGraph, WorkcopyReview } from '@kpv/schema';

import { fakeAgent, json, type FakeAgent } from '../picker/fake-agent.ts';
import type { ImportedPipeline } from './controller.ts';
import { checkMapped } from './controller.ts';
import { createImportEditing, editSettings } from './editing.ts';

const where = { root: '/home/user/code', directory: 'orders' };
const entry = { ...where, entryPoint: 'main.go' };
const revision = 'a'.repeat(32);
const hashA = 'a'.repeat(64);
const hashB = 'b'.repeat(64);
const hashC = 'c'.repeat(64);

/** A mapped Go pipeline as the agent sends it: no default filled in. */
const rawPipeline = (destinations: string[]) => ({
  language: 'go',
  blocks: [
    {
      block: { type: 'kafkaSource', id: 'kafkaSource-1', topic: 'orders' },
      range: { start: 0, end: 15 },
    },
    ...destinations.map((topic, index) => ({
      block: {
        type: 'kafkaDestination',
        id: `kafkaDestination-${index + 1}`,
        topic,
      },
      range: { start: 20 + 30 * index, end: 40 + 30 * index },
    })),
  ],
  warnings: [],
});

const graphOf = (
  sha256: string,
  destinations: string[] = ['paid.v2'],
  staged: ImportGraph['staged'] = 'none',
  note?: string,
): ImportGraph => ({
  language: 'go',
  entryPoint: 'main.go',
  pipeline: rawPipeline(destinations),
  sha256,
  staged,
  ...(note === undefined ? {} : { note }),
});

function importedOf(graph: ImportGraph): ImportedPipeline {
  const pipeline = checkMapped(graph);
  if (pipeline === null) throw new Error('the graph does not parse');
  return {
    location: where,
    entryPoint: 'main.go',
    language: 'go',
    pipeline,
    graph,
  };
}

const reviewOf = (): WorkcopyReview => ({
  ...where,
  revision,
  files: [
    {
      path: 'main.go',
      change: 'modified',
      state: 'ready',
      baseText: 'a\n',
      stagedText: 'b\n',
    },
  ],
  unreadable: false,
  snapshots: [],
});

const clean = (): ConflictReport => ({ ...where, files: [], blocked: false });

const blocking: ConflictReport = {
  ...where,
  files: [
    {
      path: 'main.go',
      state: 'parsed',
      sha256: hashA,
      findings: [
        {
          outcome: 'conflict',
          reliability: 'reliable',
          reason: 'keptGraph',
          message: 'm',
          blockId: 'kafkaDestination-1',
          graph: { topic: 'paid.v3' },
          source: { topic: 'paid.v4' },
        },
      ],
      messages: [],
    },
  ],
  blocked: true,
};

/** The requests sent since `mark`, as method and path. */
const sentSince = (agent: FakeAgent, mark: number) =>
  agent.sent.slice(mark).map((request) => `${request.method} ${request.path}`);

/** A drawn import, online, its review and conflicts read once. */
async function started(graph: ImportGraph = graphOf(hashA)) {
  const agent = fakeAgent();
  const editing = createImportEditing(agent.client, importedOf(graph));
  editing.setOnline(true);
  agent.next('GET', '/api/workcopies/review').answer(json(200, reviewOf()));
  agent.next('GET', '/api/pipelines/conflicts').answer(json(200, clean()));
  await agent.settle();
  return { agent, editing, mark: agent.sent.length };
}

/** Selects the first destination and sends its topic as `topic`. */
function changeDestination(
  editing: ReturnType<typeof createImportEditing>,
  topic = 'paid.v3',
) {
  editing.select('kafkaDestination-1');
  editing.typeTopic(topic);
  editing.changeTopic();
}

describe('editing a drawn import', () => {
  it('draws nothing again when it first comes online: the graph was just drawn', async () => {
    const { agent } = await started();
    expect(sentSince(agent, 0)).toEqual([
      'GET /api/workcopies/review',
      'GET /api/pipelines/conflicts',
    ]);
  });

  it('draws an edit answer, keeps its selection and reads the review and the conflicts', async () => {
    const { agent, editing, mark } = await started();
    changeDestination(editing);
    const edit = agent.next('POST', '/api/imports/edit');
    expect(edit.body).toEqual({
      ...entry,
      sha256: hashA,
      action: 'edit',
      blockId: 'kafkaDestination-1',
      settings: { topic: 'paid.v3' },
    });
    const answer = graphOf(hashB, ['paid.v3'], 'staged');
    edit.answer(json(200, answer));
    await agent.settle();
    expect(editing.current().graph).toEqual(answer);
    expect(editing.current().pipeline.blocks[1]?.block).toMatchObject({
      topic: 'paid.v3',
    });
    expect(editing.current().selected).toBe('kafkaDestination-1');
    expect(editing.current().topic).toBeNull();
    expect(editing.current().failure).toBeNull();
    expect(sentSince(agent, mark)).toEqual([
      'POST /api/imports/edit',
      'GET /api/workcopies/review',
      'GET /api/pipelines/conflicts',
    ]);
  });

  it('builds the settings from the answer as sent, never from the parsed pipeline with its defaults', async () => {
    const { agent, editing } = await started();
    // The parsed block carries defaults the raw answer does not.
    const parsed = editing.current().pipeline.blocks[1]?.block ?? {};
    expect(Object.keys(parsed)).toContain('acks');
    const raw = (editing.current().graph.pipeline as ReturnType<
      typeof rawPipeline
    >).blocks[1]?.block;
    expect(raw).not.toHaveProperty('acks');
    changeDestination(editing, 'paid.v9');
    expect(
      (agent.next('POST', '/api/imports/edit').body as { settings: object })
        .settings,
    ).toEqual({ topic: 'paid.v9' });
  });

  it('keeps every other setting of the block as the agent sent it', () => {
    const graph: ImportGraph = {
      ...graphOf(hashA),
      pipeline: {
        language: 'go',
        blocks: [
          {
            block: {
              type: 'kafkaDestination',
              id: 'kafkaDestination-1',
              topic: 'paid.v2',
              connection: 'local',
              acks: 'all',
            },
            range: { start: 0, end: 10 },
          },
        ],
        warnings: [],
      },
    };
    expect(editSettings(graph, 'kafkaDestination-1', 'paid.v3')).toEqual({
      topic: 'paid.v3',
      connection: 'local',
      acks: 'all',
    });
    expect(editSettings(graph, 'kafkaDestination-2', 'x')).toBeNull();
  });

  it('opens the conflict panel on the report a conflict refusal carries, draws the graph and reads the review', async () => {
    const { agent, editing, mark } = await started();
    changeDestination(editing);
    agent
      .next('POST', '/api/imports/edit')
      .answer(
        json(409, { error: 'conflict', message: 'm', report: blocking }),
      );
    await agent.settle();
    expect(editing.current().failure).toEqual({ kind: 'conflict' });
    expect(editing.conflicts.current()).toMatchObject({
      open: true,
      refused: 'edit',
      report: blocking,
    });
    expect(agent.next('POST', '/api/imports/graph').body).toEqual(entry);
    expect(sentSince(agent, mark)).toEqual([
      'POST /api/imports/edit',
      'POST /api/imports/graph',
      'GET /api/workcopies/review',
    ]);
  });

  it('draws the graph again after changed, clears what was meant on the old text, and keeps saying why', async () => {
    const { agent, editing, mark } = await started();
    changeDestination(editing);
    agent
      .next('POST', '/api/imports/edit')
      .answer(json(409, { error: 'changed', message: 'm' }));
    await agent.settle();
    expect(sentSince(agent, mark)).toEqual([
      'POST /api/imports/edit',
      'POST /api/imports/graph',
      'GET /api/workcopies/review',
      'GET /api/pipelines/conflicts',
    ]);
    agent
      .next('POST', '/api/imports/graph')
      .answer(json(200, graphOf(hashB, ['moved'])));
    await agent.settle();
    expect(editing.current().graph.sha256).toBe(hashB);
    expect(editing.current().selected).toBeNull();
    expect(editing.current().topic).toBeNull();
    expect(editing.current().failure).toEqual({
      kind: 'error',
      error: { error: 'changed', message: 'm' },
    });
  });

  it('draws the graph again and reads both after an edit that got no usable answer', async () => {
    const { agent, editing, mark } = await started();
    changeDestination(editing);
    agent.next('POST', '/api/imports/edit').drop();
    await agent.settle();
    expect(editing.current().failure).toEqual({
      kind: 'problem',
      problem: { kind: 'unreachable' },
    });
    expect(sentSince(agent, mark)).toEqual([
      'POST /api/imports/edit',
      'POST /api/imports/graph',
      'GET /api/workcopies/review',
      'GET /api/pipelines/conflicts',
    ]);
  });

  it('reads nothing again after any other refusal, and keeps the graph and the selection', async () => {
    const { agent, editing, mark } = await started();
    changeDestination(editing);
    const refused = {
      error: 'refused',
      message: 'm',
      refusal: { reason: 'setting', message: 'Only the topic can change.' },
    };
    agent.next('POST', '/api/imports/edit').answer(json(422, refused));
    await agent.settle();
    expect(editing.current().failure).toEqual({
      kind: 'error',
      error: refused,
    });
    expect(editing.current().graph.sha256).toBe(hashA);
    expect(editing.current().selected).toBe('kafkaDestination-1');
    expect(sentSince(agent, mark)).toEqual(['POST /api/imports/edit']);
    // The next action clears it.
    editing.typeTopic('paid.v4');
    expect(editing.current().failure).toBeNull();
  });

  it('draws the graph again and reads the conflicts after an apply wrote files', async () => {
    const { agent, editing, mark } = await started();
    editing.review.apply();
    agent.next('POST', '/api/workcopies/apply').answer(
      json(200, {
        ...where,
        snapshot: '20261122T101500Z-0a1b2c3d',
        complete: true,
        files: [{ path: 'main.go', result: 'written' }],
      }),
    );
    await agent.settle();
    expect(sentSince(agent, mark).sort()).toEqual(
      [
        'POST /api/workcopies/apply',
        'POST /api/imports/graph',
        'GET /api/pipelines/conflicts',
        'GET /api/workcopies/review',
      ].sort(),
    );
  });

  it('draws the graph again and reads the conflicts after a discard', async () => {
    const { agent, editing, mark } = await started();
    editing.review.discard();
    agent
      .next('POST', '/api/workcopies/discard')
      .answer(json(200, { ...where, discarded: 1 }));
    await agent.settle();
    expect(sentSince(agent, mark).sort()).toEqual(
      [
        'POST /api/workcopies/discard',
        'POST /api/imports/graph',
        'GET /api/pipelines/conflicts',
        'GET /api/workcopies/review',
      ].sort(),
    );
  });

  it('draws the graph again and reads the review after a resolve that answered', async () => {
    const { agent, editing, mark } = await started();
    editing.conflicts.resolve('main.go', 'kafkaDestination-1', 'keepGraph');
    agent
      .next('POST', '/api/pipelines/conflicts/resolve')
      .answer(json(200, { resolved: 1, report: clean() }));
    await agent.settle();
    expect(sentSince(agent, mark)).toEqual([
      'POST /api/pipelines/conflicts/resolve',
      'POST /api/imports/graph',
      'GET /api/workcopies/review',
    ]);
  });

  it('draws the graph again and reads the review after a resolve that got no usable answer', async () => {
    const { agent, editing, mark } = await started();
    editing.conflicts.resolve('main.go', 'kafkaDestination-1', 'keepSource');
    agent.next('POST', '/api/pipelines/conflicts/resolve').drop();
    await agent.settle();
    expect(sentSince(agent, mark).sort()).toEqual(
      [
        'POST /api/pipelines/conflicts/resolve',
        'GET /api/pipelines/conflicts',
        'POST /api/imports/graph',
        'GET /api/workcopies/review',
      ].sort(),
    );
  });

  it('reads the graph, the review and the conflicts when the person asks', async () => {
    const { agent, editing, mark } = await started();
    editing.redraw();
    expect(sentSince(agent, mark)).toEqual([
      'POST /api/imports/graph',
      'GET /api/workcopies/review',
      'GET /api/pipelines/conflicts',
    ]);
  });

  it('draws the graph again when it is back online after a disconnect', async () => {
    const { agent, editing, mark } = await started();
    editing.setOnline(false);
    editing.setOnline(true);
    expect(sentSince(agent, mark).sort()).toEqual(
      [
        'GET /api/workcopies/review',
        'GET /api/pipelines/conflicts',
        'POST /api/imports/graph',
      ].sort(),
    );
  });

  it('sends one edit for a double click, and nothing else while it runs', async () => {
    const { agent, editing, mark } = await started();
    changeDestination(editing);
    editing.changeTopic();
    editing.typeInsertTopic('audit');
    editing.insert();
    expect(editing.current().busy).toBe('edit');
    expect(sentSince(agent, mark)).toEqual(['POST /api/imports/edit']);
  });

  it('drops a graph answer older than the latest request', async () => {
    const { agent, editing } = await started();
    editing.redraw();
    editing.redraw();
    const [first, second] = agent
      .pending()
      .filter((request) => request.path === '/api/imports/graph');
    second?.answer(json(200, graphOf(hashB)));
    await agent.settle();
    first?.answer(json(200, graphOf(hashC)));
    await agent.settle();
    expect(editing.current().graph.sha256).toBe(hashB);
    expect(editing.current().reading).toBe(false);
  });

  it('drops an edit answer from before a disconnect', async () => {
    const { agent, editing } = await started();
    changeDestination(editing);
    const edit = agent.next('POST', '/api/imports/edit');
    editing.setOnline(false);
    expect(editing.current().busy).toBeNull();
    editing.setOnline(true);
    edit.answer(json(200, graphOf(hashB, ['paid.v3'], 'staged')));
    await agent.settle();
    expect(editing.current().graph.sha256).toBe(hashA);
  });

  it('clears the selection and the typed topic when a graph of another text is drawn, and keeps them for the same text', async () => {
    const { agent, editing } = await started();
    editing.select('kafkaDestination-1');
    editing.typeTopic('typed');
    editing.redraw();
    agent
      .next('POST', '/api/imports/graph')
      .answer(json(200, graphOf(hashA)));
    await agent.settle();
    expect(editing.current().selected).toBe('kafkaDestination-1');
    expect(editing.current().topic).toBe('typed');
    editing.redraw();
    agent
      .next('POST', '/api/imports/graph')
      .answer(json(200, graphOf(hashB, ['paid.v2', 'audit'])));
    await agent.settle();
    expect(editing.current().selected).toBeNull();
    expect(editing.current().topic).toBeNull();
  });

  it('empties the typed topic after an insert, shows its note until the next action, and clears the selection', async () => {
    const { agent, editing } = await started();
    editing.select('kafkaDestination-1');
    editing.typeInsertTopic('audit');
    editing.insert();
    const insert = agent.next('POST', '/api/imports/edit');
    expect(insert.body).toEqual({
      ...entry,
      sha256: hashA,
      action: 'insert',
      type: 'kafkaDestination',
      settings: { topic: 'audit' },
    });
    insert.answer(
      json(
        200,
        graphOf(hashB, ['paid.v2', 'audit'], 'staged', 'A copy of the last.'),
      ),
    );
    await agent.settle();
    expect(editing.current().insertTopic).toBe('');
    expect(editing.current().note).toBe('A copy of the last.');
    expect(editing.current().selected).toBeNull();
    editing.select('kafkaDestination-2');
    expect(editing.current().note).toBeNull();
  });

  it('sends a delete of the selected block with its id alone', async () => {
    const { agent, editing } = await started(graphOf(hashA, ['a', 'b']));
    editing.select('kafkaDestination-2');
    editing.remove();
    expect(agent.next('POST', '/api/imports/edit').body).toEqual({
      ...entry,
      sha256: hashA,
      action: 'delete',
      blockId: 'kafkaDestination-2',
    });
  });

  it('never sends the delete of a Go Kafka source', async () => {
    const { agent, editing, mark } = await started();
    editing.select('kafkaSource-1');
    editing.remove();
    expect(sentSince(agent, mark)).toEqual([]);
  });

  it('selects only a block the drawn pipeline holds', async () => {
    const { editing } = await started();
    editing.select('kafkaDestination-9');
    expect(editing.current().selected).toBeNull();
  });

  it('waits for the running edit before a redraw the person asked for', async () => {
    const { agent, editing, mark } = await started();
    changeDestination(editing);
    editing.redraw();
    expect(sentSince(agent, mark)).toEqual(['POST /api/imports/edit']);
    agent
      .next('POST', '/api/imports/edit')
      .answer(json(200, graphOf(hashB, ['paid.v3'], 'staged')));
    await agent.settle();
    expect(sentSince(agent, mark)).toEqual([
      'POST /api/imports/edit',
      'POST /api/imports/graph',
      'GET /api/workcopies/review',
      'GET /api/pipelines/conflicts',
    ]);
  });

  it('sends nothing offline', async () => {
    const { agent, editing, mark } = await started();
    editing.setOnline(false);
    changeDestination(editing);
    editing.typeInsertTopic('audit');
    editing.insert();
    editing.select('kafkaDestination-1');
    editing.remove();
    editing.redraw();
    expect(sentSince(agent, mark)).toEqual([]);
  });
});
