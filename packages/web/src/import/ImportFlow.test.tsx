// The import flow as a person meets it (#96, slice C): the real shell,
// rendered at each step of the real controller driven through the real
// typed client against a stand-in agent. Every step of the flow is the
// surface itself — the list offering an import, the ranked candidates with
// nothing chosen, the drawn result with its opaque blocks and warnings, the
// disabled editing controls with their reason, and each refusal sentence.
//
// This harness has no DOM (packages/web/CLAUDE.md), so what a click does is
// driven through the controller the rendered control calls, not by
// dispatching an event, and the graph is held by the markup React Flow
// renders. Real click-through and graph interaction are named in the PR body
// for a hand check instead.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type { ImportError, ImportErrorKind } from '@kpv/schema';

import { fakeAgent, json } from '../picker/fake-agent.ts';
import { createPipelinesController } from '../pipelines/controller.ts';
import { fixtureList } from '../pipelines/fixtures.ts';
import { Shell } from '../shell/App.tsx';
import type { ImportController } from './controller.ts';
import { createImportController } from './controller.ts';
import { fixtureAnswer, fixtureDetection, importFixtures } from './fixtures.ts';
import { ImportedView, ImportFlowView } from './ImportFlow.tsx';
import { readOnlyProps } from './ImportedGraph.tsx';
import {
  importErrorTitles,
  importErrorWords,
  importWarningWords,
  importWords,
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
  agent.next('POST', '/api/imports').answer(json(200, fixtureAnswer(answer)));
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

  it('disables every editing control and says why, in place', async () => {
    const context = await shell();
    await drawn(context, 'a mapped python import');
    const html = context.render();
    const controls = html.split('class="edit-controls import-read-only"')[1];
    expect(controls).toBeDefined();
    const area = controls?.slice(0, controls.indexOf('</div>'));
    // Every control in the group is disabled, and so is each fieldset.
    const buttons = [...(area ?? '').matchAll(/<button[^>]*>/g)].map(
      (match) => match[0],
    );
    expect(buttons.length).toBeGreaterThan(0);
    expect(buttons.every((button) => button.includes('disabled'))).toBe(true);
    expect(
      [...(area ?? '').matchAll(/<fieldset[^>]*>/g)].every((match) =>
        match[0].includes('disabled'),
      ),
    ).toBe(true);
    // The reason is said beside them and tied to them.
    expect(text(html)).toContain(importWords.readOnly);
    expect(html).toContain('aria-describedby=');
    // And no node of the graph is draggable; they are only selectable.
    const nodeClasses = [
      ...html.matchAll(/class="(react-flow__node [^"]*)"/g),
    ].map((match) => match[1] ?? '');
    expect(nodeClasses.length).toBe(3);
    expect(nodeClasses.every((names) => !names.includes('draggable'))).toBe(
      true,
    );
    expect(readOnlyProps).toMatchObject({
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
    expect(text(html)).toContain(importWords.readOnly);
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
    context.agent.next('POST', '/api/imports').answer(json(422, error));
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

describe('the imported view on its own', () => {
  it('renders a mapped pipeline without a shell or an agent', () => {
    const answer = fixtureAnswer('a mapped python import');
    const html = renderToStaticMarkup(
      <ImportedView
        imported={{
          location: where,
          entryPoint: answer.entryPoint,
          language: answer.language,
          pipeline: {
            language: 'python',
            blocks: [],
            warnings: [{ message: 'nothing was recognized' }],
          },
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
    expect(text(html)).toContain('nothing was recognized');
    expect(text(html)).toContain(importWords.readOnly);
  });
});
