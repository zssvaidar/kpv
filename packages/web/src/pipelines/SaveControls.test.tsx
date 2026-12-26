// The save controls of an opened pipeline (#78), rendered to a string: what
// they say about unsaved edits, when Save can be activated, and the sentence
// for each refusal. The state comes from the real controller against the
// stand-in agent, so no shape here is hand-made.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type { Pipeline } from '@kpv/schema';
import { fakeAgent, json, rejection } from '../picker/fake-agent.ts';
import { createPipelinesController } from './controller.ts';
import { fixtureList, pipelinesFixtures } from './fixtures.ts';
import { SaveControls } from './SaveControls.tsx';
import { pipelinesErrorTitles, saveWords } from './words.ts';

const opened = pipelinesFixtures.documents.valid[0]?.body;
if (opened === undefined) throw new Error('no document fixture');
const location = { root: '/home/user/code/app', directory: 'billing' };

const text = (html: string) =>
  html
    .replace(/<[^>]*>/g, ' ')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'")
    .replace(/&#x2F;/g, '/');

async function openedController() {
  const agent = fakeAgent();
  const controller = createPipelinesController(agent.client);
  controller.setOnline(true);
  agent
    .next('GET', '/api/pipelines')
    .answer(json(200, fixtureList('every-state')));
  await agent.settle();
  controller.open(location);
  agent.next('GET', '/api/pipelines/open').answer(json(200, opened));
  await agent.settle();
  return { agent, controller };
}

const shown = (
  controller: ReturnType<typeof createPipelinesController>,
  pipeline: Pipeline,
  offline: string | null = null,
) =>
  renderToStaticMarkup(
    <SaveControls
      state={controller.current()}
      actions={controller}
      pipeline={pipeline}
      offline={offline}
    />,
  );

const edited = (pipeline: Pipeline): Pipeline => ({
  ...pipeline,
  name: 'Edited by hand',
});

describe('the save controls', () => {
  it('says there is nothing to save, with Save disabled, for the pipeline as opened', async () => {
    const { controller } = await openedController();
    const html = shown(controller, opened.pipeline as Pipeline);
    expect(html).toContain('data-unsaved="false"');
    expect(text(html)).toContain(saveWords.saved);
    expect(html).toMatch(/<button[^>]*class="save-pipeline"[^>]*disabled/);
  });

  it('says there are unsaved edits, with Save ready, once the graph differs', async () => {
    const { controller } = await openedController();
    const html = shown(controller, edited(opened.pipeline as Pipeline));
    expect(html).toContain('data-unsaved="true"');
    expect(text(html)).toContain(saveWords.unsaved);
    expect(html).not.toContain('disabled');
    expect(text(html)).toContain(saveWords.save);
  });

  it('disables Save while one is in flight, and says so', async () => {
    const { controller } = await openedController();
    const pipeline = edited(opened.pipeline as Pipeline);
    controller.save(pipeline);
    const html = shown(controller, pipeline);
    expect(text(html)).toContain(saveWords.saving);
    expect(html).toMatch(/<button[^>]*disabled/);
  });

  it('disables Save with no working connection and says why, only with edits to save', async () => {
    const { controller } = await openedController();
    const offline = 'Agent not reachable';
    const unsaved = shown(
      controller,
      edited(opened.pipeline as Pipeline),
      offline,
    );
    expect(unsaved).toMatch(/<button[^>]*disabled/);
    expect(text(unsaved)).toContain(saveWords.offline(offline));
    const clean = shown(controller, opened.pipeline as Pipeline, offline);
    expect(text(clean)).not.toContain(saveWords.offline(offline));
  });

  it('says a pipeline.yaml changed on disk since it was opened, in its own sentence', async () => {
    const { agent, controller } = await openedController();
    const pipeline = edited(opened.pipeline as Pipeline);
    controller.save(pipeline);
    agent.next('PUT', '/api/pipelines').answer(
      json(409, {
        error: 'changed',
        message: 'nothing was written',
        sha256: 'c'.repeat(64),
      }),
    );
    await agent.settle();
    const html = shown(controller, pipeline);
    expect(html).toContain('data-error="changed"');
    expect(text(html)).toContain(saveWords.changed);
    // The hash is never shown, and the edits are still there to save.
    expect(html).not.toContain('c'.repeat(64));
    expect(html).toContain('data-unsaved="true"');
  });

  it('says a save the conflict gate refused in its own sentence, with the edits still unsaved', async () => {
    const { agent, controller } = await openedController();
    const pipeline = edited(opened.pipeline as Pipeline);
    controller.save(pipeline);
    agent.next('PUT', '/api/pipelines').answer(
      json(409, {
        error: 'conflict',
        message: 'the agent sentence',
        report: {
          root: '/home/user/code/app',
          directory: 'billing',
          files: [
            {
              path: 'main.py',
              state: 'parseFailed',
              sha256: 'd'.repeat(64),
              findings: [],
              messages: ['unexpected token'],
            },
          ],
          blocked: true,
        },
      }),
    );
    await agent.settle();
    const html = shown(controller, pipeline);
    expect(html).toContain('data-error="conflict"');
    expect(text(html)).toContain(saveWords.conflict);
    expect(html).not.toContain('the agent sentence');
    expect(html).toContain('data-unsaved="true"');
    expect(html).not.toMatch(/<button[^>]*class="save-pipeline"[^>]*disabled/);
  });

  it("says another refusal in the agent's words for its kind", async () => {
    const { agent, controller } = await openedController();
    const pipeline = edited(opened.pipeline as Pipeline);
    controller.save(pipeline);
    agent
      .next('PUT', '/api/pipelines')
      .answer(json(413, { error: 'tooLarge', message: 'over 1 MiB' }));
    await agent.settle();
    const html = shown(controller, pipeline);
    expect(text(html)).toContain(pipelinesErrorTitles.tooLarge);
    expect(text(html)).toContain('over 1 MiB');
  });

  it('says an unanswered save in the connection words, not as a pipeline error', async () => {
    const { agent, controller } = await openedController();
    const pipeline = edited(opened.pipeline as Pipeline);
    controller.save(pipeline);
    agent.next('PUT', '/api/pipelines').answer(rejection());
    await agent.settle();
    const html = shown(controller, pipeline);
    expect(html).toContain('class="pipelines-problem"');
    expect(html).not.toContain('data-error=');
  });
});
