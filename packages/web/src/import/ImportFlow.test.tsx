// The import flow as a person meets it (#96, slice C): the real shell,
// rendered at each step of the real controller driven through the real
// typed client against a stand-in agent. Every step of the flow is the
// surface itself — the list offering an import, the ranked candidates with
// nothing chosen, the drawn result with its opaque blocks and warnings, the
// controls that edit it (#97) with the reason a control is disabled, and
// each refusal sentence.
//
// This harness has no DOM (packages/web/CLAUDE.md), so what a click does is
// driven through the controller the rendered control calls, not by
// dispatching an event, and the graph is held by the markup React Flow
// renders. Real click-through and graph interaction are named in the PR body
// for a hand check instead.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type {
  ImportEditError,
  ImportEditRefusalReason,
  ImportError,
  ImportErrorKind,
  ImportGraph,
} from '@kpv/schema';

import { fakeAgent, json } from '../picker/fake-agent.ts';
import { createPipelinesController } from '../pipelines/controller.ts';
import { fixtureList } from '../pipelines/fixtures.ts';
import { Shell } from '../shell/App.tsx';
import { controlWords } from '../review/controls.ts';
import type { ImportController, ImportedPipeline } from './controller.ts';
import { checkMapped, createImportController } from './controller.ts';
import type { ImportEditFailure, ImportEditingState } from './editing.ts';
import { createImportEditing } from './editing.ts';
import {
  answerGraph,
  fixtureDetection,
  fixtureGraph,
  importFixtures,
} from './fixtures.ts';
import { ImportedView, ImportFlowView } from './ImportFlow.tsx';
import { importedGraphProps } from './ImportedGraph.tsx';
import {
  importEditErrorWords,
  importEditWords,
  importErrorTitles,
  importErrorWords,
  importRefusalTitles,
  importWarningWords,
  importWords,
  offerWords,
} from './words.ts';

/** What a person reads, without the markup. */
const text = (html: string) =>
  html
    .replace(/<[^>]*>/g, ' ')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'")
    .replace(/&amp;/g, '&')
    .replace(/\s+/g, ' ');

/** The listing of the roots the pipeline list fixture holds. */
const listing = {
  roots: [
    {
      // The root whose pipelines the list shows: one subdirectory of it
      // holds no pipeline.yaml, so only that one is importable.
      path: '/home/user/code/app',
      available: true,
      truncated: false,
      skippedLinks: 0,
      directories: [{ directory: 'legacy-worker' }],
    },
    {
      // A root that is itself a pipeline: nothing importable in it.
      path: '/home/user/code/single',
      available: true,
      truncated: false,
      skippedLinks: 0,
      directories: [],
    },
  ],
};

const where = { root: '/home/user/code/app', directory: 'legacy-worker' };

/** The shell with both controllers, on the pipeline list. */
async function shell() {
  const agent = fakeAgent();
  const pipelines = createPipelinesController(agent.client);
  const imports = createImportController(agent.client);
  pipelines.setOnline(true);
  imports.setOnline(true);
  agent
    .next('GET', '/api/pipelines')
    .answer(json(200, fixtureList('every-state')));
  agent.next('GET', '/api/imports').answer(json(200, listing));
  await agent.settle();
  const render = () =>
    renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={pipelines}
        imports={imports}
      />,
    );
  return { agent, pipelines, imports, render };
}

/** Takes the flow to a drawn import of the named answer fixture. */
async function drawn(
  context: { agent: ReturnType<typeof fakeAgent>; imports: ImportController },
  answer: string,
  candidate = 'main.py',
) {
  const { agent, imports } = context;
  imports.start(where);
  agent
    .next('GET', '/api/imports/detect')
    .answer(json(200, fixtureDetection('candidates found')));
  await agent.settle();
  imports.choose(candidate);
  imports.confirm();
  agent
    .next('POST', '/api/imports/graph')
    .answer(json(200, answerGraph(answer)));
  await agent.settle();
}

describe('the pipeline list offering an import', () => {
  it('offers Import for a directory holding no pipeline.yaml, beside the pipelines it lists', async () => {
    const { render } = await shell();
    const html = render();
    expect(html).toContain('aria-label="Directories that can be imported"');
    expect(html).toContain('legacy-worker');
    const offer = html
      .split('<li class="import-offer"')
      .find((part) => part.includes('legacy-worker'));
    expect(offer).toBeDefined();
    expect(offer).toContain(`>${importWords.offer}</button>`);
  });

  it('offers a directory that already holds one only the list Open, never an import', async () => {
    const { render } = await shell();
    const html = render();
    // billing is a listed pipeline of the same root: it is in the entries
    // with Open, and in no import offer.
    const entries = html.split('<li class="pipeline-entry"');
    expect(entries.some((part) => part.includes('billing'))).toBe(true);
    const offers = html
      .split('<ul class="import-offers"')
      .slice(1)
      .map((part) => part.slice(0, part.indexOf('</ul>')));
    expect(offers).toHaveLength(1);
    expect(offers[0]).toContain('legacy-worker');
    expect(offers[0]).not.toContain('billing');
  });

  it('reads the importable directories again when the list is refreshed', async () => {
    const { agent, pipelines, imports } = await shell();
    // The list's Refresh reads both halves: the pipelines and the
    // importable directories.
    pipelines.refresh();
    imports.refresh();
    expect(agent.next('GET', '/api/pipelines')).toBeDefined();
    expect(agent.next('GET', '/api/imports')).toBeDefined();
  });

  it('offers nothing in a root that is itself a pipeline', async () => {
    const { render } = await shell();
    const root = render()
      .split('<section class="pipeline-root"')
      .find((part) => part.includes('/home/user/code/single'));
    expect(root).toBeDefined();
    expect(root).not.toContain('import-offer');
  });

  it('offers no import while there is no working connection', async () => {
    const { imports, pipelines } = await shell();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'unreachable', retryInMs: 1000 }}
        client={null}
        pipelines={pipelines}
        imports={imports}
      />,
    );
    expect(html).not.toContain('import-offer');
  });
});

describe('choosing the entry point', () => {
  it('shows the language, the ranked candidates and every reason, with nothing chosen', async () => {
    const context = await shell();
    context.imports.start(where);
    context.agent
      .next('GET', '/api/imports/detect')
      .answer(json(200, fixtureDetection('candidates found')));
    await context.agent.settle();
    const html = context.render();
    const reading = text(html);
    expect(html).toContain('aria-labelledby="import-heading"');
    expect(reading).toContain(importWords.heading);
    expect(reading).toContain('Python');
    expect(reading).toContain('requirements.txt');
    // Both candidates, in the agent's ranking.
    const ranked = [
      ...html.matchAll(/data-rank="(\d+)"[^>]*data-chosen="[^"]*"/g),
    ];
    expect(ranked).toHaveLength(2);
    expect(html.indexOf('main.py')).toBeLessThan(html.indexOf('src/worker.py'));
    // Every reason the agent gave, as it gave it.
    for (const reason of fixtureDetection('candidates found').candidates[0]!
      .reasons) {
      expect(reading).toContain(reason);
    }
    // Nothing is chosen and nothing can be imported yet.
    expect(html).not.toContain('checked=""');
    expect(html).toContain('data-chosen="false"');
    expect(html).not.toContain('data-chosen="true"');
    expect(reading).toContain(importWords.choose);
    const submit = html.split('class="import-submit"')[1]?.slice(0, 120);
    expect(submit).toContain('disabled');
  });

  it('shows one candidate too, and still asks for it to be chosen', async () => {
    const context = await shell();
    const one = fixtureDetection('candidates found');
    context.imports.start(where);
    context.agent
      .next('GET', '/api/imports/detect')
      .answer(json(200, { ...one, candidates: [one.candidates[0]!] }));
    await context.agent.settle();
    const html = context.render();
    expect(text(html)).toContain(importWords.chooseOne);
    expect(html).not.toContain('data-chosen="true"');
    expect(html.split('class="import-submit"')[1]?.slice(0, 120)).toContain(
      'disabled',
    );
  });

  it('marks the candidate the person chose, and only then offers the import', async () => {
    const context = await shell();
    context.imports.start(where);
    context.agent
      .next('GET', '/api/imports/detect')
      .answer(json(200, fixtureDetection('candidates found')));
    await context.agent.settle();
    context.imports.choose('src/worker.py');
    const html = context.render();
    const chosen = html
      .split('<label class="import-candidate"')
      .find((part) => part.includes('data-chosen="true"'));
    expect(chosen).toContain('src/worker.py');
    expect(html.split('class="import-submit"')[1]?.slice(0, 120)).not.toContain(
      'disabled',
    );
    expect(text(html)).toContain(importWords.submit);
  });

  it.each([
    ['no candidate', 'noCandidate'] as const,
    ['no supported language', 'noSupportedLanguage'] as const,
  ])(
    'says the %s outcome in its own sentence and offers no choice',
    async (name, outcome) => {
      const context = await shell();
      const detection = fixtureDetection(name);
      context.imports.start(where);
      context.agent
        .next('GET', '/api/imports/detect')
        .answer(json(200, detection));
      await context.agent.settle();
      const html = context.render();
      expect(html).toContain(`data-outcome="${outcome}"`);
      expect(text(html)).toContain(importErrorTitles[outcome]);
      expect(text(html)).toContain(detection.message ?? '');
      expect(html).not.toContain('import-candidates');
      expect(html).not.toContain('import-submit');
      expect(text(html)).toContain(importWords.back);
    },
  );

  it('says what the walk skipped, and that it stopped at its limit', async () => {
    const context = await shell();
    context.imports.start(where);
    context.agent
      .next('GET', '/api/imports/detect')
      .answer(json(200, fixtureDetection('no supported language')));
    await context.agent.settle();
    const reading = text(context.render());
    expect(reading).toContain(importWords.stopped);
    expect(reading).toContain('src/Main.java');
    expect(reading).toContain(importWarningWords.unreadable);
  });
});

describe('the drawn import', () => {
  it('draws every mapped block in the graph, in source order', async () => {
    const context = await shell();
    await drawn(context, 'a mapped python import');
    const html = context.render();
    expect(html).toContain('data-imported="true"');
    const types = [
      ...html.matchAll(/class="block-node" data-type="([^"]+)"/g),
    ].map((match) => match[1]);
    expect(types).toEqual(['kafkaSource', 'filter', 'kafkaDestination']);
    expect(text(html)).toContain(importWords.drawn('main.py', 'python'));
  });

  it('draws code no parser recognized as the dashed opaque blocks, and says so', async () => {
    const context = await shell();
    await drawn(context, 'a mapped go import with opaque code');
    const html = context.render();
    const types = [
      ...html.matchAll(/class="block-node" data-type="([^"]+)"/g),
    ].map((match) => match[1]);
    expect(types).toEqual(['unsupportedCode', 'unsupportedCode']);
    expect(text(html)).toContain(importWords.opaqueNote);
    // The node's own words for the type, so nothing of the file is silent.
    expect(text(html)).toContain('Unsupported code');
  });

  it("shows the parser's and the mapping's warnings with their ranges", async () => {
    const context = await shell();
    await drawn(context, 'a mapped go import with opaque code');
    const reading = text(context.render());
    expect(reading).toContain(importWords.mappedWarningsLabel);
    expect(reading).toContain('from the parser');
    expect(reading).toContain('bytes 0 to 9');
  });

  it('draws nothing but the warnings for a file no parser could read', async () => {
    const context = await shell();
    await drawn(context, 'an unparseable import');
    const html = context.render();
    expect(html).not.toContain('class="block-node"');
    expect(text(html)).toContain(importWords.noBlocks);
    expect(text(html)).toContain('Unexpected token (line 3)');
  });

  it('offers the controls that edit it, and disables what cannot be written back with the reason tied to it', async () => {
    const context = await shell();
    await drawn(context, 'a mapped python import');
    const html = context.render();
    const controls = html.split(
      'class="edit-controls import-edit-controls"',
    )[1];
    expect(controls).toBeDefined();
    // Said once at the top: edits are staged, and the project changes only
    // when they are applied.
    expect(text(html)).toContain(importEditWords.staging);
    // With nothing selected, one line says to select a block.
    expect(text(html)).toContain(importEditWords.selectBlock);
    // The other step types and Move: shown, disabled, one reason, tied.
    const other = html.split('class="import-not-written"')[1] ?? '';
    const otherArea = other.slice(0, other.indexOf('</fieldset>'));
    const buttons = [...otherArea.matchAll(/<button[^>]*>/g)].map(
      (match) => match[0],
    );
    expect(buttons).toHaveLength(6);
    expect(buttons.every((button) => button.includes('disabled'))).toBe(true);
    expect(
      buttons.every((button) => button.includes('aria-describedby=')),
    ).toBe(true);
    expect(text(otherArea)).toContain(offerWords.notWrittenBack);
    // And no node of the graph is draggable; they are only selectable.
    const nodeClasses = [
      ...html.matchAll(/class="(react-flow__node [^"]*)"/g),
    ].map((match) => match[1] ?? '');
    expect(nodeClasses.length).toBe(3);
    expect(nodeClasses.every((names) => !names.includes('draggable'))).toBe(
      true,
    );
    expect(importedGraphProps).toMatchObject({
      nodesDraggable: false,
      nodesConnectable: false,
      edgesReconnectable: false,
      deleteKeyCode: null,
      connectOnClick: false,
    });
  });

  it('stays drawn while disconnected, below the words saying why', async () => {
    const context = await shell();
    await drawn(context, 'a mapped python import');
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'unreachable', retryInMs: 1000 }}
        client={null}
        pipelines={context.pipelines}
        imports={context.imports}
      />,
    );
    expect(html).toContain('data-state="unreachable"');
    expect(html).toContain('imported-pipeline');
    expect(text(html)).toContain(importEditWords.staging);
    // Its controls say why they cannot be used: the connection state.
    expect(text(html)).toContain(
      controlWords.unavailable('Agent not reachable'),
    );
  });

  it('offers a way back that keeps nothing of the import', async () => {
    const context = await shell();
    await drawn(context, 'a mapped python import');
    expect(text(context.render())).toContain(importWords.back);
    context.imports.cancel();
    context.agent.next('GET', '/api/imports').answer(json(200, listing));
    await context.agent.settle();
    const html = context.render();
    expect(html).not.toContain('imported-pipeline');
    expect(html).toContain('import-offer');
  });
});

describe('an import that stopped', () => {
  const kinds: ImportErrorKind[] = [
    'parseFailed',
    'tooLarge',
    'notText',
    'alreadyPipeline',
    'notCandidate',
    'unavailable',
    'rootUnavailable',
  ];

  it.each(kinds)('says the %s sentence and draws nothing', async (kind) => {
    const context = await shell();
    context.imports.start(where);
    context.agent
      .next('GET', '/api/imports/detect')
      .answer(json(200, fixtureDetection('candidates found')));
    await context.agent.settle();
    context.imports.choose('main.py');
    context.imports.confirm();
    const error: ImportError = {
      error: kind,
      message: kind === 'unavailable' ? 'python3 is not installed.' : 'refused',
      ...(kind === 'rootUnavailable' ? { reason: 'notFound' as const } : {}),
    };
    context.agent.next('POST', '/api/imports/graph').answer(json(422, error));
    await context.agent.settle();
    const html = context.render();
    expect(html).toContain(`data-error="${kind}"`);
    expect(text(html)).toContain(importErrorTitles[kind]);
    expect(text(html)).toContain(importErrorWords[kind]);
    // Nothing is drawn: no graph, and no claim that anything was imported.
    expect(html).not.toContain('class="block-node"');
    expect(html).not.toContain('imported-pipeline');
    if (kind === 'unavailable') {
      // The one kind whose own sentence is the agent's: shown as it arrived.
      expect(text(html)).toContain('python3 is not installed.');
    }
  });

  it.each(importFixtures.errors.valid)(
    'has words for the $name error the agent can answer',
    ({ body }) => {
      const html = renderToStaticMarkup(
        <ImportFlowView
          state={{
            session: true,
            online: true,
            list: null,
            loading: false,
            listError: null,
            problem: null,
            flow: {
              location: where,
              detecting: false,
              detection: null,
              chosen: null,
              importing: false,
              failure: { kind: 'error', error: body },
            },
            imported: null,
          }}
          actions={{
            refresh: () => undefined,
            start: () => undefined,
            choose: () => undefined,
            confirm: () => undefined,
            cancel: () => undefined,
          }}
        />,
      );
      expect(text(html)).toContain(importErrorTitles[body.error]);
      expect(text(html)).toContain(importErrorWords[body.error]);
    },
  );
});

const noActions = {
  refresh: () => undefined,
  start: () => undefined,
  choose: () => undefined,
  confirm: () => undefined,
  cancel: () => undefined,
};

/** A drawn import of a graph, as the import controller hands it over. */
function importedOf(graph: ImportGraph): ImportedPipeline {
  const pipeline = checkMapped(graph);
  if (pipeline === null) throw new Error('the graph does not parse');
  return {
    location: where,
    entryPoint: graph.entryPoint,
    language: graph.language,
    pipeline,
    graph,
  };
}

/** The drawn import of a graph, its editing state changed as given. */
function view(
  graph: ImportGraph,
  change: Partial<ImportEditingState> = {},
  offline: string | null = null,
) {
  const imported = importedOf(graph);
  const editing = createImportEditing(null, imported);
  return renderToStaticMarkup(
    <ImportedView
      imported={imported}
      actions={noActions}
      editing={{ ...editing.current(), ...change }}
      editActions={editing}
      offline={offline}
    />,
  );
}

/** The opening tag of the button with this data-action. */
const button = (html: string, action: string) =>
  html.match(new RegExp(`<button[^>]*data-action="${action}"[^>]*>`))?.[0] ??
  '';

describe('the imported view on its own', () => {
  it('renders a mapped pipeline without a shell or an agent', () => {
    const answer = answerGraph('a mapped python import');
    const html = view({
      ...answer,
      pipeline: {
        language: 'python',
        blocks: [],
        warnings: [{ message: 'nothing was recognized' }],
      },
    });
    expect(text(html)).toContain('nothing was recognized');
    expect(text(html)).toContain(importEditWords.staging);
  });
});

describe('editing the drawn import (#97)', () => {
  const graph = fixtureGraph('nothing staged');

  it('names the selected block, lists its settings and makes only the topic an input', () => {
    const html = view(graph, { selected: 'kafkaDestination-1' });
    // Only the selected block's own fieldset: the new destination's topic
    // input is in the next one.
    const block =
      html.split('class="import-block"')[1]?.split('</fieldset>')[0] ?? '';
    expect(text(block)).toContain('kafkaDestination-1');
    expect(text(block)).toContain('Kafka destination');
    // One input, labelled Topic, holding the block's topic.
    const inputs = [...block.matchAll(/<input[^>]*>/g)];
    expect(inputs).toHaveLength(1);
    expect(inputs[0]?.[0]).toContain('value="paid.v2"');
    expect(text(block)).toContain(importEditWords.topicLabel);
    // The other settings are listed, not editable.
    expect(block).toContain('class="import-settings"');
    expect(text(block)).toContain('acks');
  });

  it('enables changing a typed, different topic and deleting a destination', () => {
    const html = view(graph, {
      selected: 'kafkaDestination-1',
      topic: 'paid.v3',
    });
    expect(button(html, 'change-topic')).not.toContain('disabled');
    expect(button(html, 'delete')).not.toContain('disabled');
    expect(button(html, 'delete')).not.toContain('aria-describedby');
  });

  it('disables changing an untouched topic, with the reason tied to it', () => {
    const html = view(graph, { selected: 'kafkaDestination-1' });
    const change = button(html, 'change-topic');
    expect(change).toContain('disabled');
    const id = change.match(/aria-describedby="([^"]+)"/)?.[1];
    expect(id).toBeDefined();
    expect(html).toContain(`id="${id ?? ''}"`);
    expect(text(html)).toContain(offerWords.noTopic);
  });

  it('never offers deleting a Go Kafka source, and says why', () => {
    const html = view(graph, { selected: 'kafkaSource-1' });
    expect(button(html, 'delete')).toContain('disabled');
    expect(text(html)).toContain(offerWords.goSource);
  });

  it('says why a step cannot have its topic changed', () => {
    const html = view(
      { ...answerGraph('a mapped python import') },
      { selected: 'filter-1' },
    );
    expect(button(html, 'change-topic')).toContain('disabled');
    expect(text(html)).toContain(offerWords.notKafka);
    expect(button(html, 'delete')).not.toContain('disabled');
  });

  it('says why an unsupported-code block cannot be changed, without its text', () => {
    const opaque = answerGraph('a mapped go import with opaque code');
    const first = checkMapped(opaque)?.blocks[0]?.block;
    expect(first?.type).toBe('unsupportedCode');
    const html = view(opaque, { selected: first?.id ?? null });
    expect(text(html)).toContain(importEditWords.opaque);
    expect(button(html, 'delete')).toContain('disabled');
    expect(text(html)).toContain(offerWords.opaque);
    if (first?.type === 'unsupportedCode') {
      expect(html).not.toContain(first.sourceText);
    }
  });

  it('enables adding a destination once a topic is typed, and says why before', () => {
    const before = view(graph);
    expect(button(before, 'insert')).toContain('disabled');
    expect(text(before)).toContain(offerWords.noInsertTopic);
    const after = view(graph, { insertTopic: 'audit' });
    expect(button(after, 'insert')).not.toContain('disabled');
  });

  it('disables every control while offline or while an edit runs, with that reason', () => {
    const offline = view(
      graph,
      { selected: 'kafkaDestination-1', topic: 'x', insertTopic: 'y' },
      'Agent not reachable',
    );
    for (const action of ['change-topic', 'delete', 'insert']) {
      expect(button(offline, action)).toContain('disabled');
    }
    expect(text(offline)).toContain(
      controlWords.unavailable('Agent not reachable'),
    );
    const busy = view(graph, {
      selected: 'kafkaDestination-1',
      topic: 'x',
      insertTopic: 'y',
      busy: 'edit',
    });
    for (const action of ['change-topic', 'delete', 'insert']) {
      expect(button(busy, action)).toContain('disabled');
    }
    expect(text(busy)).toContain(controlWords.busy);
  });

  it('says the graph shows the staged change', () => {
    const html = view(fixtureGraph('a staged graph'));
    expect(text(html)).toContain(importEditWords.staged);
  });

  it('says an outdated staged change shows the project version, the two ways out, and offers no edit', () => {
    const html = view(fixtureGraph('an outdated staged text'), {
      selected: 'kafkaDestination-1',
      topic: 'paid.v3',
      insertTopic: 'audit',
    });
    expect(text(html)).toContain(importEditWords.outdated);
    for (const action of ['change-topic', 'delete', 'insert']) {
      expect(button(html, action)).toContain('disabled');
    }
    expect(text(html)).toContain(offerWords.outdated);
  });

  it('shows the note after an insert', () => {
    const inserted = fixtureGraph('after an insert');
    const html = view(inserted, { note: inserted.note ?? null });
    expect(html).toContain('class="import-note"');
    expect(text(html)).toContain(inserted.note ?? 'missing note');
  });

  const refused = (reason: ImportEditRefusalReason): ImportEditError => ({
    error: 'refused',
    message: 'refused',
    refusal: { reason, message: `The agent's sentence for ${reason}.` },
  });
  const reasons = Object.keys(importRefusalTitles) as ImportEditRefusalReason[];

  it.each(reasons)(
    'shows a %s refusal under its own title with the agent sentence',
    (reason) => {
      const html = view(graph, {
        failure: { kind: 'error', error: refused(reason) },
      });
      expect(html).toContain(`data-reason="${reason}"`);
      expect(text(html)).toContain(importRefusalTitles[reason]);
      expect(text(html)).toContain(`The agent's sentence for ${reason}.`);
      expect(text(html)).toContain(importEditErrorWords.refused);
    },
  );

  it('lists what the changed file would read as, never an opaque block text', () => {
    const fixture = importFixtures.editErrors.valid.find(
      (entry) => entry.name === 'refused with the new text mapped',
    )?.body;
    expect(fixture?.refusal?.pipeline).toBeDefined();
    const withOpaque: ImportEditError = {
      error: 'refused',
      message: 'refused',
      refusal: {
        reason: 'mapsBack',
        message: 'does not read back',
        pipeline: {
          language: 'go',
          blocks: [
            ...((fixture?.refusal?.pipeline as { blocks: unknown[] })
              .blocks as object[]),
            {
              block: {
                type: 'unsupportedCode',
                id: 'unsupportedCode-1',
                sourceText: 'func helper() { secret() }',
              },
              range: { start: 41, end: 67 },
            },
          ],
          warnings: [{ message: 'one region was not recognized' }],
        },
      },
    };
    const html = view(graph, {
      failure: { kind: 'error', error: withOpaque },
    });
    const listed = html.split('class="import-would-read"')[1] ?? '';
    expect(text(html)).toContain(importEditWords.wouldRead);
    expect(text(listed)).toContain('kafkaSource-1');
    expect(text(listed)).toContain('orders');
    expect(text(listed)).toContain('kafkaDestination-1');
    expect(text(listed)).toContain('paid.v2');
    expect(text(listed)).toContain('unsupportedCode-1');
    expect(text(listed)).toContain('one region was not recognized');
    expect(html).not.toContain('secret()');
  });

  it('lists nothing for a refused pipeline the page schema check rejects', () => {
    const html = view(graph, {
      failure: {
        kind: 'error',
        error: {
          error: 'refused',
          message: 'refused',
          refusal: {
            reason: 'mapsBack',
            message: 'does not read back',
            pipeline: { language: 'go', blocks: [{ block: { type: 'x' } }] },
          },
        },
      },
    });
    expect(html).not.toContain('import-would-read');
  });

  it('says a changed answer means the graph was drawn again and the edit has to be made again', () => {
    const html = view(graph, {
      failure: {
        kind: 'error',
        error: { error: 'changed', message: 'm' },
      },
    });
    expect(text(html)).toContain(importEditErrorWords.changed);
    expect(text(html)).toContain(importEditWords.changed);
  });

  const failures: [string, ImportEditFailure, string][] = [
    ['conflict', { kind: 'conflict' }, importEditWords.conflict],
    ['invalid', { kind: 'invalid' }, importEditWords.invalid],
    [
      'tooMany',
      { kind: 'error', error: { error: 'tooMany', message: 'm' } },
      importEditErrorWords.tooMany,
    ],
    [
      'a problem',
      { kind: 'problem', problem: { kind: 'unreachable' } },
      'Agent not reachable',
    ],
  ];

  it.each(failures)(
    'says the %s failure in its own sentence',
    (_name, failure, words) => {
      const html = view(graph, { failure });
      expect(text(html)).toContain(words);
    },
  );

  it('says nothing was staged for every edit error kind', () => {
    for (const sentence of Object.values(importEditErrorWords)) {
      expect(sentence).toMatch(/nothing was staged|could not be staged/);
    }
  });
});
