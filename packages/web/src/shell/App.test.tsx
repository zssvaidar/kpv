import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type { DeployReport } from '@kpv/schema';

import { reopenAdvice } from '../connection/describe.ts';
import { createConnectionMonitor } from '../connection/monitor.ts';
import { fakeAgent, json } from '../picker/fake-agent.ts';
import { createPipelinesController } from '../pipelines/controller.ts';
import { fixtureList, pipelinesFixtures } from '../pipelines/fixtures.ts';
import {
  pipelinesErrorTitles,
  saveWords,
  unreadableWords,
} from '../pipelines/words.ts';
import { codeWords } from '../blocks/source-buffer.ts';
import { graphFixtures } from '../graph/fixtures.ts';
import {
  App,
  discardQuestion,
  leaveQuestion,
  logsKey,
  messagesKey,
  Shell,
  showsList,
  statusTargets,
} from './App.tsx';
import { createGeneratedController } from '../generated/controller.ts';
import { createConflictsController } from '../conflicts/controller.ts';
import {
  conflictsWords,
  entryWords as conflictsEntry,
} from '../conflicts/words.ts';
import { generatedWords } from '../generated/words.ts';
import { createDeployController } from '../deploy/controller.ts';
import { deployWords, networkWords } from '../deploy/words.ts';
import { createLogsController } from '../deploy/logs-controller.ts';
import { logWords } from '../deploy/log-words.ts';
import { createSampleController } from '../metadata/controller.ts';
import { metadataWords } from '../metadata/words.ts';
import { createMessagesController } from '../messages/controller.ts';
import { discardSetQuestion, messagesWords } from '../messages/words.ts';
import { createReplayAgent } from '../replay/agent.ts';
import { createReplayController } from '../replay/controller.ts';
import { replayControlWords } from '../replay/words.ts';
import type { ConnectionMonitor } from '../connection/monitor.ts';
import { createReviewController } from '../review/controller.ts';
import { reviewWords } from '../review/words.ts';
import { createSourcesController } from './sources.ts';
import { createStatusController } from '../status/controller.ts';
import { createImportController } from '../import/controller.ts';
import { createImportEditing } from '../import/editing.ts';
import { answerGraph, fixtureDetection } from '../import/fixtures.ts';

// What a person reads, without the markup: React escapes quotes in text.
const text = (html: string) =>
  html
    .replace(/<[^>]*>/g, ' ')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'");

describe('Shell', () => {
  it('renders the three regions', () => {
    const html = renderToStaticMarkup(
      <Shell state={{ status: 'connected' }} client={null} />,
    );
    expect(html).toContain('aria-label="Graph area"');
    expect(html).toContain('aria-label="Side panel"');
    expect(html).toContain('aria-label="Bottom panel"');
  });

  it('shows the connection state in the status bar whatever it is', () => {
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'unreachable', retryInMs: 1000 }}
        client={null}
      />,
    );
    expect(html).toMatch(/role="status"[^>]*>Agent not reachable</);
  });

  it('says in the graph area why there is nothing, rather than showing it empty', () => {
    const refused = renderToStaticMarkup(
      <Shell
        state={{ status: 'unauthenticated', reason: 'rejected' }}
        client={null}
      />,
    );
    const absent = renderToStaticMarkup(
      <Shell
        state={{ status: 'unreachable', retryInMs: 1000 }}
        client={null}
      />,
    );
    expect(refused).toContain('data-state="unauthenticated"');
    expect(absent).toContain('data-state="unreachable"');
    expect(refused).not.toBe(absent);
  });
});

describe('the pipeline list as the entry screen', () => {
  async function listedController() {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    return { agent, controller };
  }

  it('shows the list in the graph area when connected and nothing is open', async () => {
    const { controller } = await listedController();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
      />,
    );
    expect(html).toContain('id="pipelines-heading"');
    expect(text(html)).toContain('/home/user/code/app');
    expect(html).toContain('id="directory-picker"');
    expect(html).not.toContain('react-flow');
  });

  it('draws an opened entry in the graph, with a way back to the list', async () => {
    const { agent, controller } = await listedController();
    controller.open({ root: '/home/user/code/app', directory: 'billing' });
    agent
      .next('GET', '/api/pipelines/open')
      .answer(json(200, pipelinesFixtures.documents.valid[0]?.body));
    await agent.settle();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
      />,
    );
    expect(html).toContain('react-flow');
    expect(text(html)).toContain('Back to the pipelines');
    expect(html).not.toContain('id="pipelines-heading"');
  });

  it('warns above the graph when git tracks the opened pipeline .env (#73)', async () => {
    const { agent, controller } = await listedController();
    const shown = async (name: string) => {
      controller.open({ root: '/home/user/code/app', directory: 'billing' });
      const body = pipelinesFixtures.documents.valid.find(
        (c) => c.name === name,
      )?.body;
      agent.next('GET', '/api/pipelines/open').answer(json(200, body));
      await agent.settle();
      return renderToStaticMarkup(
        <Shell
          state={{ status: 'connected' }}
          client={null}
          pipelines={controller}
        />,
      );
    };
    const tracked = await shown('env-tracked');
    expect(tracked).toContain('react-flow');
    expect(tracked).toContain('id="env-tracking-heading"');
    expect(text(tracked)).toContain('git rm --cached .env');
    const untracked = await shown('an-opened-pipeline');
    expect(untracked).toContain('react-flow');
    expect(untracked).not.toContain('env-tracking');
  });

  it('shows a failed open in place of the graph, and draws nothing', async () => {
    const { agent, controller } = await listedController();
    controller.open({ root: '/home/user/code/app', directory: 'hand-edited' });
    const unreadable = pipelinesFixtures.errors.valid.find(
      (c) => c.name === 'unreadable',
    )?.body;
    agent.next('GET', '/api/pipelines/open').answer(json(422, unreadable));
    await agent.settle();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
      />,
    );
    expect(html).toContain('aria-label="Pipeline not opened"');
    expect(html).not.toContain('react-flow');
    // No block is drawn; the status bar's way to the connection screen is
    // the only Kafka on the page.
    expect(html.replace('Kafka connections</button>', '')).not.toContain(
      'Kafka',
    );
  });
});

describe('an entry that can no longer be searched', () => {
  it('shows the unreadable words in place of the graph, not "No pipeline here"', async () => {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    controller.open({ root: '/home/user/code/app', directory: 'billing' });
    // What the agent answers for a directory chmod 644 after it was listed.
    agent.next('GET', '/api/pipelines/open').answer(
      json(422, {
        error: 'unreadable',
        message: "this pipeline's pipeline.yaml did not load",
        unreadable: { kind: 'unreadable', problems: [] },
      }),
    );
    await agent.settle();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
      />,
    );
    expect(html).toContain('aria-label="Pipeline not opened"');
    expect(text(html)).toContain(unreadableWords.unreadable);
    expect(text(html)).toContain(pipelinesErrorTitles.unreadable);
    expect(text(html)).not.toContain(pipelinesErrorTitles.notFound);
    expect(html).not.toContain('react-flow');
  });
});

describe('App', () => {
  it('after a reload with the token stripped, shows the authentication state and the way back', () => {
    // main.tsx with no token in the URL: no client, so a monitor that asks
    // the agent nothing.
    const html = renderToStaticMarkup(
      <App client={null} monitor={createConnectionMonitor(null)} />,
    );
    expect(html).toContain('data-state="unauthenticated"');
    expect(text(html)).toContain('Not authorized');
    expect(text(html)).toContain(reopenAdvice);
  });
});

describe('the way to the connection screen (#24)', () => {
  it('is in the status bar, and the screen takes the graph area, not the side panel', () => {
    const pipelinesHtml = renderToStaticMarkup(
      <Shell state={{ status: 'connected' }} client={null} />,
    );
    expect(pipelinesHtml).toMatch(
      /<header class="status-bar">.*Kafka connections<\/button><\/header>/s,
    );
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        screen="connections"
      />,
    );
    const graphArea =
      /<main class="graph-area"[^>]*>(.*)<\/main>/s.exec(html)?.[1] ?? '';
    const sidePanel =
      /<aside class="side-panel"[^>]*>(.*)<\/aside>/s.exec(html)?.[1] ?? '';
    expect(graphArea).toContain('Kafka connections</h1>');
    expect(sidePanel).not.toContain('Kafka connections');
  });

  it('is not shown while there is no working connection to the agent', () => {
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'unreachable', retryInMs: 1000 }}
        client={null}
        screen="connections"
      />,
    );
    expect(html).not.toContain('Kafka connections</h1>');
    expect(html).toContain('data-state="unreachable"');
  });
});

describe('the custom-code files (#14)', () => {
  // An opened entry whose pipeline has a custom-code step naming
  // src/discounts.go, its file read and then typed into.
  async function openedWithCode() {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    const location = { root: '/home/user/code/app', directory: 'billing' };
    controller.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: graphFixtures['every-block-type'],
      }),
    );
    await agent.settle();
    const sources = createSourcesController(agent.client, location);
    sources.setOnline(true);
    sources.load(['src/discounts.go']);
    agent.next('GET', '/api/pipelines/source').answer(
      json(200, {
        ...location,
        path: 'src/discounts.go',
        text: 'package discounts\n',
        sha256: 'a'.repeat(64),
        generated: false,
      }),
    );
    await agent.settle();
    sources.edit('src/discounts.go', 'package discounts // typed\n');
    return { controller, sources };
  }

  it('lists a block with unsaved code in the side panel like one with an unsaved form', async () => {
    const { controller, sources } = await openedWithCode();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
        sources={sources}
      />,
    );
    const sidePanel =
      /<aside class="side-panel"[^>]*>(.*)<\/aside>/s.exec(html)?.[1] ?? '';
    expect(sidePanel).toContain('data-unsaved="step:apply-discounts"');
    expect(text(sidePanel)).toContain('has unsaved code');
    expect(sidePanel).toContain('>Show</button>');
  });

  it('keeps an opened pipeline drawn while disconnected, below the connection state', async () => {
    const { controller, sources } = await openedWithCode();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'unreachable', retryInMs: 1000 }}
        client={null}
        pipelines={controller}
        sources={sources}
      />,
    );
    const graphArea =
      /<main class="graph-area"[^>]*>(.*)<\/main>/s.exec(html)?.[1] ?? '';
    expect(graphArea).toContain('data-state="unreachable"');
    expect(graphArea).toContain('react-flow');
  });

  it('offers the code view only to a pipeline opened from disk, never to a fixture (#15)', async () => {
    const { controller, sources } = await openedWithCode();
    const openedHtml = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
        sources={sources}
      />,
    );
    expect(openedHtml).toContain('class="pipeline-view-switch"');
    expect(text(openedHtml)).toContain('Graph');
    expect(openedHtml).toMatch(
      /<button[^>]*aria-pressed="true"[^>]*>Graph<\/button>/,
    );
    expect(openedHtml).toMatch(
      /<button[^>]*aria-pressed="false"[^>]*>Code<\/button>/,
    );
    // The custom-code step's node carries its open-in-code-view control.
    expect(text(openedHtml)).toContain('Open in code view');

    const fixtureHtml = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipeline={graphFixtures['every-block-type']}
      />,
    );
    expect(fixtureHtml).not.toContain('pipeline-view-switch');
    expect(text(fixtureHtml)).not.toContain('Open in code view');
  });

  it('draws a pipeline not opened from disk with no file to read, asking nothing', () => {
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipeline={graphFixtures['every-block-type']}
      />,
    );
    expect(text(html)).toContain(codeWords.noFile);
  });

  it('asks naming every file whose code would be discarded', () => {
    expect(discardQuestion(['src/a.py'])).toBe(
      'Discard the unsaved code in src/a.py? The file on disk stays as last saved.',
    );
    expect(discardQuestion(['src/a.py', 'src/b.py'])).toContain(
      'src/a.py, src/b.py',
    );
  });
});

describe('leaving a pipeline with anything unsaved (#78)', () => {
  it('asks nothing when there is nothing unsaved', () => {
    expect(leaveQuestion(false, [])).toBeNull();
  });

  it('asks about the pipeline, the code, or both in one question', () => {
    expect(leaveQuestion(true, [])).toBe(saveWords.discard);
    expect(leaveQuestion(false, ['src/a.py'])).toBe(
      discardQuestion(['src/a.py']),
    );
    const both = leaveQuestion(true, ['src/a.py', 'src/b.py']) ?? '';
    expect(both).toContain('the unsaved changes to this pipeline');
    expect(both).toContain('src/a.py, src/b.py');
    expect(both).toContain('pipeline.yaml and the files on disk stay');
  });

  it('asks about a message set alone, or after what is asked without it (#28)', () => {
    expect(leaveQuestion(false, [], true)).toBe(
      'Discard the unsaved changes to the message set? The saved sets stay as they are.',
    );
    expect(discardSetQuestion).toBe(leaveQuestion(false, [], true));
    const also = ' The unsaved changes to the message set are discarded too.';
    expect(leaveQuestion(true, [], true)).toBe(`${saveWords.discard}${also}`);
    for (const edits of [true, false]) {
      const without = leaveQuestion(edits, ['src/a.py']) ?? '';
      expect(leaveQuestion(edits, ['src/a.py'], true)).toBe(
        `${without}${also}`,
      );
      expect(leaveQuestion(edits, ['src/a.py'], false)).toBe(without);
    }
  });
});

describe('saving an opened pipeline (#78)', () => {
  async function opened(state: Parameters<typeof Shell>[0]['state']) {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    controller.open({ root: '/home/user/code/app', directory: 'billing' });
    agent
      .next('GET', '/api/pipelines/open')
      .answer(json(200, pipelinesFixtures.documents.valid[0]?.body));
    await agent.settle();
    return renderToStaticMarkup(
      <Shell state={state} client={null} pipelines={controller} />,
    );
  }

  it('shows the control and the unsaved state above the graph of an opened pipeline', async () => {
    const html = await opened({ status: 'connected' });
    const graphArea =
      /<main class="graph-area"[^>]*>(.*)<\/main>/s.exec(html)?.[1] ?? '';
    expect(graphArea).toContain('class="pipeline-save"');
    expect(graphArea).toContain('class="save-pipeline"');
    // Nothing was edited yet, so there is nothing to save.
    expect(graphArea).toContain('data-unsaved="false"');
    expect(text(graphArea)).toContain(saveWords.saved);
  });

  it('keeps the control while disconnected, disabled with the connection state as the reason', async () => {
    const html = await opened({ status: 'unreachable', retryInMs: 1000 });
    const graphArea =
      /<main class="graph-area"[^>]*>(.*)<\/main>/s.exec(html)?.[1] ?? '';
    expect(graphArea).toContain('class="pipeline-save"');
    expect(graphArea).toMatch(/<button[^>]*class="save-pipeline"[^>]*disabled/);
  });

  it('shows no save control with no pipeline open', () => {
    const html = renderToStaticMarkup(
      <Shell state={{ status: 'connected' }} client={null} />,
    );
    expect(html).not.toContain('class="pipeline-save"');
  });
});

describe('the staged changes of an opened pipeline (#43)', () => {
  async function openedWithReview(
    files: unknown[],
    open = false,
    extra: { unreadable?: boolean; snapshots?: unknown[] } = {},
  ) {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    const location = { root: '/home/user/code/app', directory: 'billing' };
    controller.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: graphFixtures['every-block-type'],
      }),
    );
    await agent.settle();
    const review = createReviewController(agent.client, location);
    review.setOnline(true);
    agent.next('GET', '/api/workcopies/review').answer(
      json(200, {
        ...location,
        ...(files.length === 0 ? {} : { revision: 'a'.repeat(32) }),
        files,
        unreadable: extra.unreadable ?? false,
        snapshots: extra.snapshots ?? [],
      }),
    );
    await agent.settle();
    if (open) review.show();
    const sources = createSourcesController(agent.client, location);
    return renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
        sources={sources}
        review={review}
      />,
    );
  }

  const staged = [
    {
      path: 'pipeline.yaml',
      change: 'modified',
      state: 'ready',
      baseText: 'id: a\n',
      stagedText: 'id: a\nname: A\n',
    },
    {
      path: 'src/discounts.go',
      change: 'modified',
      state: 'ready',
      baseText: 'package discounts\n',
      stagedText: 'package discounts // staged\n',
    },
  ];

  it('shows how many files are staged and a control that opens the review', async () => {
    const html = await openedWithReview(staged);
    expect(text(html)).toContain(reviewWords.staged(2));
    expect(html).toContain('Review staged changes');
    // The pipeline's own file is staged, so it says so.
    expect(text(html)).toContain(codeWords.staged);
    // The review itself is not drawn until it is opened.
    expect(html).not.toContain('class="review"');
  });

  it('shows neither with nothing staged', async () => {
    const html = await openedWithReview([]);
    expect(html).not.toContain('Review staged changes');
    expect(text(html)).not.toContain('staged');
  });

  it('draws the review once it is opened', async () => {
    const html = await openedWithReview(staged, true);
    expect(html).toContain('class="review"');
    expect(html).toContain('src/discounts.go');
    expect(html).toContain('data-kind="added"');
  });

  it('keeps the snapshots reachable after an apply left nothing staged', async () => {
    const snapshots = [
      {
        id: '20261122T101500Z-0a1b2c3d',
        taken: '2026-11-22T10:15:00Z',
        paths: ['src/discounts.go'],
      },
    ];
    const html = await openedWithReview([], false, { snapshots });
    expect(text(html)).toContain('1 snapshot');
    expect(html).toContain('Show snapshots');
    const opened = await openedWithReview([], true, { snapshots });
    expect(opened).toContain('2026-11-22 10:15:00 UTC');
    expect(opened).toContain('>Restore<');
    expect(opened).toContain('>Remove<');
  });

  it('says the staged changes could not be read, with nothing staged', async () => {
    const html = await openedWithReview([], false, { unreadable: true });
    expect(text(html)).toContain(reviewWords.unreadable);
    expect(html).toContain('Open the review');
  });
});

describe('the generated files of an opened pipeline (#70)', () => {
  async function openedWithGenerated(files: unknown[] | null, open = false) {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    const location = { root: '/home/user/code/app', directory: 'billing' };
    controller.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: graphFixtures['every-block-type'],
      }),
    );
    await agent.settle();
    const generated = createGeneratedController(agent.client, location);
    generated.setOnline(true);
    const read = agent.next('GET', '/api/pipelines/generated/preview');
    if (files === null) {
      read.answer(json(503, { error: 'unavailable', message: 'm' }));
    } else {
      read.answer(
        json(200, {
          ...location,
          pipelineSha256: 'a'.repeat(64),
          files,
        }),
      );
    }
    await agent.settle();
    if (open) generated.show();
    const sources = createSourcesController(agent.client, location);
    return renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
        sources={sources}
        generated={generated}
      />,
    );
  }

  const conflicted = [
    {
      path: 'main.py',
      status: 'modified',
      expectedSha256: 'b'.repeat(64),
      diskText: 'yours\n',
      generatedText: 'generated\n',
    },
  ];

  it('shows how many files are conflicted beside the staged summary, with a control that opens the panel', async () => {
    const html = await openedWithGenerated(conflicted);
    expect(text(html)).toContain(generatedWords.conflicts(1));
    expect(html).toContain('Review generated files');
    expect(html).not.toContain('class="generated"');
  });

  it('shows neither entry nor panel when clean', async () => {
    const html = await openedWithGenerated([]);
    expect(html).not.toContain('generated-summary');
    expect(html).not.toContain('Review generated files');
  });

  it('shows the entry when the read failed typed, so unavailable explains itself', async () => {
    const html = await openedWithGenerated(null);
    expect(html).toContain('generated-summary');
    expect(text(html)).toContain('No generator is wired');
    expect(html).toContain('Open generated files');
  });

  it('draws the panel above the graph once opened', async () => {
    const html = await openedWithGenerated(conflicted, true);
    expect(html).toContain('class="generated"');
    expect(html).toContain('main.py');
    expect(html).toContain('data-kind="removed"');
  });

  it('shows nothing for a fixture pipeline with no opened entry', () => {
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipeline={graphFixtures['every-block-type']}
      />,
    );
    expect(html).not.toContain('generated-summary');
    expect(html).not.toContain('generated/preview');
  });
});

describe('the conflicts of an opened pipeline (#44)', () => {
  const location = { root: '/home/user/code/app', directory: 'billing' };
  const blocked = {
    ...location,
    files: [
      {
        path: 'main.py',
        state: 'parsed',
        sha256: 'a'.repeat(64),
        findings: [
          {
            outcome: 'conflict',
            reliability: 'reliable',
            reason: 'keptGraph',
            message: 'm',
            blockId: 'filter-1',
            graph: { expression: 'a' },
            source: { expression: 'b' },
          },
        ],
        messages: [],
      },
    ],
    blocked: true,
  };
  const clean = { ...location, files: [], blocked: false };

  async function openedWithConflicts(
    report: unknown,
    options: { open?: boolean; connected?: boolean } = {},
  ) {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    controller.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: graphFixtures['every-block-type'],
      }),
    );
    await agent.settle();
    const conflicts = createConflictsController(agent.client, location);
    conflicts.setOnline(true);
    agent.next('GET', '/api/pipelines/conflicts').answer(json(200, report));
    await agent.settle();
    if (options.open === true) conflicts.show();
    const sources = createSourcesController(agent.client, location);
    return renderToStaticMarkup(
      <Shell
        state={
          options.connected === false
            ? { status: 'unreachable', retryInMs: 1000 }
            : { status: 'connected' }
        }
        client={null}
        pipelines={controller}
        sources={sources}
        conflicts={conflicts}
      />,
    );
  }

  it('shows how many conflicts there are and that apply is blocked, with a control that opens the panel', async () => {
    for (const connected of [true, false]) {
      const html = await openedWithConflicts(blocked, { connected });
      expect(html).toContain('class="conflicts-summary"');
      expect(text(html)).toContain(conflictsEntry.count(1));
      expect(text(html)).toContain(conflictsEntry.blocking);
      expect(html).toContain(conflictsEntry.resolve);
      expect(html).not.toContain('class="conflicts"');
    }
  });

  it('draws the panel before the review in both branches once opened', async () => {
    for (const connected of [true, false]) {
      const html = await openedWithConflicts(blocked, {
        open: true,
        connected,
      });
      expect(html).toContain('class="conflicts"');
      expect(html).toContain(conflictsWords.keepGraph);
      expect(html.indexOf('class="conflicts-summary"')).toBeLessThan(
        html.indexOf('class="conflicts"'),
      );
    }
  });

  it('shows neither summary nor panel for a clean report', async () => {
    const html = await openedWithConflicts(clean);
    expect(html).not.toContain('conflicts-summary');
    expect(html).not.toContain('class="conflicts"');
  });

  it('shows nothing for a fixture pipeline with no opened entry', () => {
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipeline={graphFixtures['every-block-type']}
      />,
    );
    expect(html).not.toContain('conflicts-summary');
    expect(html).not.toContain('class="conflicts"');
  });
});

describe('the deploy entry of an opened pipeline (#32)', () => {
  async function openedWithDeploy(
    running = false,
    report?: DeployReport,
    options: { show?: boolean } = {},
  ) {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    const location = { root: '/home/user/code/app', directory: 'billing' };
    controller.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: graphFixtures['every-block-type'],
      }),
    );
    await agent.settle();
    const monitor: ConnectionMonitor = {
      current: () => ({ status: 'connected' }),
      subscribe: () => () => undefined,
      start: () => undefined,
      stop: () => undefined,
      onMessage: () => () => undefined,
      watch: () => () => undefined,
    };
    const deploy = createDeployController(
      agent.client,
      location,
      monitor,
      graphFixtures['every-block-type']?.id ?? 'orders',
    );
    deploy.setOnline(true);
    agent.next('GET', '/api/pipelines/deploy').answer(
      json(
        200,
        running
          ? {
              running: true,
              deployId: 'd1',
              step: 'up',
              tail: [],
              state: 'unknown',
              derivedAt: '2026-12-19T00:00:00Z',
            }
          : {
              running: false,
              tail: [],
              state: 'neverDeployed',
              derivedAt: '2026-12-19T00:00:00Z',
              ...(report === undefined ? {} : { deployId: 'd0', report }),
            },
      ),
    );
    await agent.settle();
    if (options.show === true) deploy.show();
    const sources = createSourcesController(agent.client, location);
    return renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
        sources={sources}
        deploy={deploy}
        monitor={monitor}
      />,
    );
  }

  it('shows the deploy entry beside the other summaries for an opened pipeline', async () => {
    const html = await openedWithDeploy();
    expect(html).toContain('deploy-summary');
    expect(html).toContain(`>${deployWords.deploy}</button>`);
  });

  it('names the running step in the entry while a deploy runs', async () => {
    const html = await openedWithDeploy(true);
    expect(text(html)).toContain(deployWords.running('up'));
    expect(html).toContain(`>${deployWords.show}</button>`);
  });

  const refused: DeployReport = {
    steps: [
      { step: 'prerequisites', status: 'ok' },
      { step: 'validation', status: 'failed' },
    ],
    findings: [
      {
        level: 'warning',
        kind: 'syntaxUnchecked',
        blockId: 'apply-discounts',
        message:
          "this step's custom code was not checked, because its syntax check could not run",
      },
      {
        level: 'error',
        kind: 'requiredConfig',
        blockId: 'apply-discounts',
        message: 'this custom-code step names no entrypoint',
      },
      {
        level: 'error',
        kind: 'schema',
        message: 'the pipeline does not match the pipeline schema',
      },
    ],
    problem: { kind: 'validationFailed' },
  };

  it('counts what the last run found in the entry, with the panel closed (#36)', async () => {
    const html = await openedWithDeploy(false, refused);
    expect(text(html)).toContain('Last run: 2 errors, 1 warning');
    expect(html).toContain(`>${deployWords.deploy}</button>`);
  });

  it('counts no findings in the entry while a run is going (#36)', async () => {
    const html = await openedWithDeploy(true);
    expect(text(html)).not.toContain('Last run:');
  });

  it('draws the network mode control in the open panel, with the opened pipeline’s mode and nothing unsaved (#45)', async () => {
    const html = await openedWithDeploy(false, undefined, { show: true });
    const section =
      /<section class="deploy-network"[^>]*>(.*?)<\/section>/.exec(html)?.[1];
    expect(section).toBeDefined();
    expect(section).toContain(`>${networkWords.title}</h3>`);
    expect(section).toContain('<option value="host" selected="">');
    expect(section).not.toContain('<option value="docker" selected="">');
    expect(html).not.toContain('Not saved yet');
  });

  it('shows no deploy entry for a fixture pipeline with no opened entry', () => {
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipeline={graphFixtures['every-block-type']}
      />,
    );
    expect(html).not.toContain('deploy-summary');
  });
});

describe('the log entry of an opened pipeline (#34)', () => {
  async function openedWithLogs(disconnected = false) {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    const location = { root: '/home/user/code/app', directory: 'billing' };
    controller.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: graphFixtures['every-block-type'],
      }),
    );
    await agent.settle();
    const monitor: ConnectionMonitor = {
      current: () =>
        disconnected
          ? { status: 'unreachable', retryInMs: 1000 }
          : { status: 'connected' },
      subscribe: () => () => undefined,
      start: () => undefined,
      stop: () => undefined,
      onMessage: () => () => undefined,
      watch: () => () => undefined,
    };
    const deploy = createDeployController(
      agent.client,
      location,
      monitor,
      graphFixtures['every-block-type']?.id ?? 'orders',
    );
    // Opened while connected; the agent goes away afterwards.
    deploy.setOnline(true);
    agent.next('GET', '/api/pipelines/deploy').answer(
      json(200, {
        running: false,
        tail: [],
        state: 'neverDeployed',
        derivedAt: '2026-12-19T00:00:00Z',
      }),
    );
    await agent.settle();
    if (disconnected) deploy.setOnline(false);
    const logs = createLogsController(
      agent.client,
      location,
      monitor,
      graphFixtures['every-block-type']?.id ?? 'orders',
    );
    const sources = createSourcesController(agent.client, location);
    return { agent, controller, sources, deploy, logs, monitor };
  }

  it('shows Logs and controls beside Deploy and beside Show progress while one runs', async () => {
    const idle = await openedWithLogs();
    const idleHtml = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={idle.controller}
        sources={idle.sources}
        deploy={idle.deploy}
        logs={idle.logs}
        monitor={idle.monitor}
      />,
    );
    expect(idleHtml).toContain(`>${logWords.button}</button>`);
    expect(idleHtml).toContain(`>${deployWords.deploy}</button>`);

    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    const location = { root: '/home/user/code/app', directory: 'billing' };
    controller.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: graphFixtures['every-block-type'],
      }),
    );
    await agent.settle();
    const monitor: ConnectionMonitor = {
      current: () => ({ status: 'connected' }),
      subscribe: () => () => undefined,
      start: () => undefined,
      stop: () => undefined,
      onMessage: () => () => undefined,
      watch: () => () => undefined,
    };
    const deploy = createDeployController(
      agent.client,
      location,
      monitor,
      graphFixtures['every-block-type']?.id ?? 'orders',
    );
    deploy.setOnline(true);
    agent.next('GET', '/api/pipelines/deploy').answer(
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
    const logs = createLogsController(
      agent.client,
      location,
      monitor,
      graphFixtures['every-block-type']?.id ?? 'orders',
    );
    const runningHtml = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
        sources={createSourcesController(agent.client, location)}
        deploy={deploy}
        logs={logs}
        monitor={monitor}
      />,
    );
    expect(runningHtml).toContain(`>${deployWords.show}</button>`);
    expect(runningHtml).toContain(`>${logWords.button}</button>`);
  });

  it('shows none for a fixture pipeline', () => {
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipeline={graphFixtures['every-block-type']}
      />,
    );
    expect(html).not.toContain(`>${logWords.button}</button>`);
  });

  it('shows the section inside an open deploy panel, connected and disconnected', async () => {
    const opened = await openedWithLogs();
    opened.deploy.show();
    const connected = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={opened.controller}
        sources={opened.sources}
        deploy={opened.deploy}
        logs={opened.logs}
        monitor={opened.monitor}
      />,
    );
    expect(connected).toContain('log-section');
    expect(connected).toContain(logWords.title);

    const disc = await openedWithLogs(true);
    disc.deploy.show();
    const disconnected = renderToStaticMarkup(
      <Shell
        state={{ status: 'unreachable', retryInMs: 1000 }}
        client={null}
        pipelines={disc.controller}
        sources={disc.sources}
        deploy={disc.deploy}
        logs={disc.logs}
        monitor={disc.monitor}
      />,
    );
    expect(disconnected).toContain('log-section');
    expect(disconnected).toContain(logWords.title);
  });

  it('the key is equal before and after a Save of the same pipeline', () => {
    const opened = {
      location: { root: '/home/user/code/app', directory: 'billing' },
      pipeline: graphFixtures['every-block-type'],
      sha256: 'a'.repeat(64),
      envTracking: { state: 'notTracked' as const },
    };
    const saved = { ...opened, sha256: 'b'.repeat(64) };
    expect(logsKey(opened)).toEqual(logsKey(saved));
  });
});

describe('the sampled messages (#31)', () => {
  const withConnection = {
    ...graphFixtures['every-block-type'],
    source: {
      ...graphFixtures['every-block-type'].source,
      connection: 'local',
    },
  };

  async function openedPipelines() {
    const agent = fakeAgent();
    const controller = createPipelinesController(agent.client);
    controller.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    controller.open({ root: '/home/user/code/app', directory: 'billing' });
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: withConnection,
      }),
    );
    await agent.settle();
    return controller;
  }

  const footerOf = (html: string) =>
    /<footer class="bottom-panel"[^>]*>(.*)<\/footer>/s.exec(html)?.[1] ?? '';
  const graphAreaOf = (html: string) =>
    /<main class="graph-area"[^>]*>(.*)<\/main>/s.exec(html)?.[1] ?? '';

  it('has no entry on the pipeline list, nor for a fixture pipeline', () => {
    const list = renderToStaticMarkup(
      <Shell state={{ status: 'connected' }} client={null} />,
    );
    expect(list).not.toContain('sample-summary');
    const fixture = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipeline={graphFixtures['every-block-type']}
      />,
    );
    expect(fixture).not.toContain('sample-summary');
    expect(fixture).not.toContain('sampled-messages');
  });

  it('shows the entry for an opened pipeline, connected and disconnected', async () => {
    const controller = await openedPipelines();
    for (const state of [
      { status: 'connected' as const },
      { status: 'unreachable' as const, retryInMs: 1000 },
    ]) {
      const html = renderToStaticMarkup(
        <Shell state={state} client={null} pipelines={controller} />,
      );
      expect(graphAreaOf(html)).toContain(
        `<div class="sample-summary"><button type="button">${metadataWords.show}</button></div>`,
      );
      expect(html).not.toContain('sampled-messages');
    }
  });

  it('opens inside the footer, filled from the source, and the entry is gone', async () => {
    const controller = await openedPipelines();
    const samples = createSampleController(null, {
      connection: 'local',
      topic: withConnection.source.topic,
    });
    samples.show();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={controller}
        samples={samples}
      />,
    );
    const footer = footerOf(html);
    expect(footer).toContain('class="sampled-messages"');
    expect(footer).toContain(
      '<option value="local" selected="">local</option>',
    );
    expect(footer).toContain(`value="${withConnection.source.topic}"`);
    expect(graphAreaOf(html)).not.toContain('sampled-messages');
    expect(html).not.toContain('sample-summary');
    expect(footer).toContain('Agent: Connected');
  });

  it('makes a default controller for an opened pipeline and sends nothing', async () => {
    const agent = fakeAgent();
    const controller = await openedPipelines();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={agent.client}
        pipelines={controller}
      />,
    );
    expect(html).toContain('sample-summary');
    expect(agent.sent.filter((r) => r.path.includes('sample'))).toHaveLength(0);
  });

  it('disables Sample while disconnected and shows why, keeping an earlier result', async () => {
    const agent = fakeAgent();
    const controller = await openedPipelines();
    const samples = createSampleController(agent.client, {
      connection: 'local',
      topic: withConnection.source.topic,
    });
    samples.setOnline(true);
    samples.show();
    samples.sample();
    agent.next('POST', '/api/connections/sample').answer(
      json(200, {
        messages: [
          {
            key: 'order-7',
            value: '{}',
            headers: [],
            timestamp: '2026-03-04T05:06:07.089Z',
            partition: 0,
            offset: 3,
            truncated: false,
            valueBytes: 2,
          },
        ],
        outcome: 'count',
      }),
    );
    await agent.settle();
    samples.select(0);
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'unreachable', retryInMs: 1000 }}
        client={null}
        pipelines={controller}
        samples={samples}
      />,
    );
    const footer = footerOf(html);
    expect(footer).toMatch(
      new RegExp(
        `<button type="submit" disabled=""[^>]*>${metadataWords.sample}<`,
      ),
    );
    expect(footer).toContain('class="sampled-reason"');
    expect(footer).toContain('Agent not reachable');
    expect(footer).toContain('order-7');
    expect(footer).toContain('class="message-metadata"');
  });
});

describe('the message sets of an opened pipeline (#28)', () => {
  const where = { root: '/home/user/code/app', directory: 'billing' };

  async function openedPipelines() {
    const agent = fakeAgent();
    const pipelines = createPipelinesController(agent.client);
    pipelines.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    pipelines.open(where);
    agent
      .next('GET', '/api/pipelines/open')
      .answer(json(200, pipelinesFixtures.documents.valid[0]?.body));
    await agent.settle();
    return { agent, pipelines };
  }

  const part = (html: string, tag: 'main' | 'footer') =>
    new RegExp(`<${tag} [^>]*>(.*)</${tag}>`, 's').exec(html)?.[1] ?? '';
  const entry = `<div class="messages-summary"><button type="button">${messagesWords.show}</button></div>`;

  it('shows the entry connected and disconnected, and asks the agent nothing', async () => {
    const { pipelines } = await openedPipelines();
    const agent = fakeAgent();
    for (const state of [
      { status: 'connected' as const },
      { status: 'unreachable' as const, retryInMs: 1000 },
    ]) {
      const html = renderToStaticMarkup(
        <Shell state={state} client={agent.client} pipelines={pipelines} />,
      );
      expect(part(html, 'main')).toContain(entry);
      expect(html).not.toContain('messages-panel');
    }
    expect(agent.sent.filter((r) => r.path.includes('messages'))).toEqual([]);
  });

  it('has no entry on the pipeline list, nor for a fixture pipeline', () => {
    for (const pipeline of [null, graphFixtures['every-block-type']]) {
      const html = renderToStaticMarkup(
        <Shell
          state={{ status: 'connected' }}
          client={null}
          pipeline={pipeline}
        />,
      );
      expect(html).not.toContain('messages-summary');
      expect(html).not.toContain('messages-panel');
    }
  });

  it('opens inside the footer after the sampled messages, and the entry is gone', async () => {
    const { pipelines } = await openedPipelines();
    const messages = createMessagesController(null, where);
    messages.show();
    const samples = createSampleController(null, {
      connection: 'local',
      topic: 'orders',
    });
    samples.show();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={pipelines}
        samples={samples}
        messages={messages}
      />,
    );
    const footer = part(html, 'footer');
    const sampled = footer.indexOf('class="sampled-messages"');
    expect(sampled).toBeGreaterThan(-1);
    expect(footer.indexOf('class="messages-panel"')).toBeGreaterThan(sampled);
    expect(part(html, 'main')).not.toContain('messages-panel');
    expect(html).not.toContain('messages-summary');
  });

  it('offers a selected sample to a message set', async () => {
    const { pipelines } = await openedPipelines();
    const agent = fakeAgent();
    const samples = createSampleController(agent.client, {
      connection: 'local',
      topic: 'orders',
    });
    samples.setOnline(true);
    samples.show();
    samples.sample();
    agent.next('POST', '/api/connections/sample').answer(
      json(200, {
        messages: [
          {
            key: 'order-7',
            value: '{}',
            headers: [],
            timestamp: '2026-03-04T05:06:07.089Z',
            partition: 0,
            offset: 3,
            truncated: false,
            valueBytes: 2,
          },
        ],
        outcome: 'count',
      }),
    );
    await agent.settle();
    samples.select(0);
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={pipelines}
        samples={samples}
      />,
    );
    expect(part(html, 'footer')).toContain(metadataWords.use);
  });

  it('belongs to the location: a Save replaces the opened entry and leaves its key', async () => {
    const { agent, pipelines } = await openedPipelines();
    const before = pipelines.current().opened;
    if (before === null) throw new Error('not opened');
    expect(messagesKey(before)).toEqual([where.root, where.directory]);
    pipelines.save(before.pipeline);
    agent
      .next('PUT', '/api/pipelines')
      .answer(json(200, { ...where, sha256: 'b'.repeat(64) }));
    await agent.settle();
    const after = pipelines.current().opened;
    expect(after?.sha256).toBe('b'.repeat(64));
    expect(after).not.toBe(before);
    // Two strings, compared by value, as useMemo compares its dependencies.
    const [root, directory] = messagesKey(after);
    expect(Object.is(root, messagesKey(before)[0])).toBe(true);
    expect(Object.is(directory, messagesKey(before)[1])).toBe(true);
    // Another pipeline's differs, and going back to the list has none.
    expect(messagesKey({ ...before, location: { root: where.root } })).toEqual([
      where.root,
      undefined,
    ]);
    pipelines.close();
    expect(messagesKey(pipelines.current().opened)).toEqual([
      undefined,
      undefined,
    ]);
  });
});

describe('the replay inspector of an opened pipeline (#30)', () => {
  const where = { root: '/home/user/code/app', directory: 'billing' };

  async function openedPipelines() {
    const agent = fakeAgent();
    const pipelines = createPipelinesController(agent.client);
    pipelines.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    pipelines.open(where);
    agent
      .next('GET', '/api/pipelines/open')
      .answer(json(200, pipelinesFixtures.documents.valid[0]?.body));
    await agent.settle();
    return { agent, pipelines };
  }

  const part = (html: string, tag: 'main' | 'footer') =>
    new RegExp(`<${tag} [^>]*>(.*)</${tag}>`, 's').exec(html)?.[1] ?? '';
  const entry = `<div class="replay-summary"><button type="button">${replayControlWords.show}</button></div>`;
  const sha = 'a'.repeat(64);
  const list = {
    present: true,
    sha256: sha,
    sets: [{ name: 'orders', count: 1 }],
  };
  const set = {
    name: 'orders',
    messages: [
      { key: 'order-7', value: '{"id":7}', valueType: 'json', headers: [] },
    ],
    sha256: sha,
  };
  const result = {
    messages: [
      {
        index: 0,
        stages: [
          {
            stepId: 'reshape',
            stepType: 'transform',
            status: 'ok',
            input: { format: 'json', json: { id: 7 } },
            output: { format: 'json', json: { id: 7, kind: 'order' } },
          },
        ],
        outcome: 'ok',
      },
    ],
    divergences: [],
  };

  /** A controller over the fake agent, run once to a result. */
  async function ranReplay() {
    const agent = fakeAgent();
    const replay = createReplayController(
      createReplayAgent(agent.client, where),
    );
    replay.setOnline(true);
    replay.show();
    await agent.settle();
    agent.next('GET', '/api/pipelines/messages').answer(json(200, list));
    await agent.settle();
    replay.chooseSet('orders');
    replay.run();
    await agent.settle();
    agent.next('GET', '/api/pipelines/messages/set').answer(json(200, set));
    await agent.settle();
    agent.next('POST', '/api/pipelines/replay').answer(json(200, result));
    await agent.settle();
    agent.next('GET', '/api/pipelines/messages').answer(json(200, list));
    await agent.settle();
    return { agent, replay };
  }

  it('shows the entry connected and disconnected, and its default controller sends nothing', async () => {
    const { pipelines } = await openedPipelines();
    const agent = fakeAgent();
    for (const state of [
      { status: 'connected' as const },
      { status: 'unreachable' as const, retryInMs: 1000 },
    ]) {
      const html = renderToStaticMarkup(
        <Shell state={state} client={agent.client} pipelines={pipelines} />,
      );
      expect(part(html, 'main')).toContain(entry);
      expect(html).not.toContain('class="replay"');
    }
    await agent.settle();
    expect(agent.sent.filter((r) => r.path.includes('replay'))).toEqual([]);
    expect(agent.sent.filter((r) => r.path.includes('messages'))).toEqual([]);
  });

  it('has no entry and no panel on the pipeline list, nor for a fixture pipeline', () => {
    for (const pipeline of [null, graphFixtures['every-block-type']]) {
      const html = renderToStaticMarkup(
        <Shell
          state={{ status: 'connected' }}
          client={null}
          pipeline={pipeline}
        />,
      );
      expect(html).not.toContain('replay-summary');
      expect(html).not.toContain('class="replay"');
    }
  });

  it('opens inside the footer after the message editor, and the entry is gone', async () => {
    const { pipelines } = await openedPipelines();
    const messages = createMessagesController(null, where);
    messages.show();
    const replay = createReplayController(createReplayAgent(null, where));
    replay.show();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={pipelines}
        messages={messages}
        replay={replay}
      />,
    );
    const footer = part(html, 'footer');
    const editor = footer.indexOf('class="messages-panel"');
    expect(editor).toBeGreaterThan(-1);
    expect(footer.indexOf('class="replay"')).toBeGreaterThan(editor);
    expect(part(html, 'main')).not.toContain('class="replay"');
    expect(html).not.toContain('replay-summary');
  });

  it('shows a result with both fixed sentences, and keeps it disconnected with Run disabled', async () => {
    const { pipelines } = await openedPipelines();
    const { replay } = await ranReplay();
    expect(replay.current().result).not.toBeNull();
    const connected = part(
      renderToStaticMarkup(
        <Shell
          state={{ status: 'connected' }}
          client={null}
          pipelines={pipelines}
          replay={replay}
        />,
      ),
      'footer',
    );
    expect(connected).toContain(replayControlWords.usesSaved);
    expect(connected).toContain(
      replayControlWords.runsCode.replace("'", '&#x27;'),
    );
    expect(connected).toContain(replayControlWords.resultOf('orders'));
    expect(connected).toContain('data-step-id="reshape"');
    expect(connected).toContain('order-7');
    expect(connected).toMatch(
      /<button type="button" class="replay-run" aria-describedby="[^"]*">/,
    );
    const disconnected = part(
      renderToStaticMarkup(
        <Shell
          state={{ status: 'unreachable', retryInMs: 1000 }}
          client={null}
          pipelines={pipelines}
          replay={replay}
        />,
      ),
      'footer',
    );
    expect(disconnected).toContain('data-step-id="reshape"');
    expect(disconnected).toContain(replayControlWords.resultOf('orders'));
    expect(disconnected).toMatch(
      /<button type="button" class="replay-run" aria-disabled="true"[^>]*>/,
    );
    expect(disconnected).toMatch(
      /<span class="replay-reason" id="[^"]*">Agent not reachable<\/span>/,
    );
  });

  it('sends exactly one replay request, with the set name and the location, from run()', async () => {
    const { agent } = await ranReplay();
    const replays = agent.sent.filter(
      (r) => r.method === 'POST' && r.path === '/api/pipelines/replay',
    );
    expect(replays).toHaveLength(1);
    expect(replays[0]?.body).toEqual({ ...where, setName: 'orders' });
  });
});
describe('the runtime status of an opened pipeline (#35)', () => {
  const location = { root: '/home/user/code/single' };
  const pipelineId = graphFixtures['every-block-type']?.id ?? 'orders';

  function statusMonitor(): ConnectionMonitor & { holds: string[] } {
    const holds: string[] = [];
    return {
      holds,
      current: () => ({ status: 'connected' }),
      subscribe: () => () => undefined,
      start: () => undefined,
      stop: () => undefined,
      onMessage: () => () => undefined,
      watch: (id) => {
        holds.push(id);
        return () => {
          holds.splice(holds.indexOf(id), 1);
        };
      },
    };
  }

  async function opened() {
    const agent = fakeAgent();
    const pipelines = createPipelinesController(agent.client);
    pipelines.setOnline(true);
    agent
      .next('GET', '/api/pipelines')
      .answer(json(200, fixtureList('every-state')));
    await agent.settle();
    pipelines.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: graphFixtures['every-block-type'],
      }),
    );
    await agent.settle();
    const monitor = statusMonitor();
    const statuses = createStatusController(agent.client, monitor);
    statuses.setOnline(true);
    const listed = pipelines.current();
    statuses.setTargets(statusTargets(listed.opened, listed.list, true));
    const statusRequests = () =>
      agent.sent.filter((r) => r.path === '/api/pipelines/deploy').length;
    const render = (state: Parameters<typeof Shell>[0]['state']) =>
      renderToStaticMarkup(
        <Shell
          state={state}
          client={null}
          pipelines={pipelines}
          sources={createSourcesController(agent.client, location)}
          monitor={monitor}
          statuses={statuses}
        />,
      );
    return { agent, pipelines, monitor, statuses, statusRequests, render };
  }

  const answers = [
    {
      state: 'neverDeployed',
      label: 'Never deployed',
      line: 'Never deployed.',
    },
    {
      state: 'stopped',
      label: 'Stopped',
      line: 'Stopped: it was deployed before and has no container now.',
    },
    { state: 'running', label: 'Running', line: 'Running.' },
    { state: 'restarting', label: 'Restarting', line: 'Restarting.' },
    {
      state: 'failed',
      exitCode: 137,
      label: 'Failed',
      line: 'Failed: a container exited with code 137.',
    },
    {
      state: 'unknown',
      reason: 'timedOut',
      label: 'Unknown',
      line: 'Unknown. Docker did not answer in time.',
    },
  ];

  it('targets the opened entry with its row, and nothing without one', async () => {
    const { pipelines, monitor } = await opened();
    const listed = pipelines.current();
    expect(statusTargets(listed.opened, listed.list, true)).toEqual([
      { location, pipelineId, duplicate: false },
    ]);
    expect(monitor.holds).toEqual([pipelineId]);
    expect(statusTargets(null, listed.list, false)).toEqual([]);
    if (listed.opened !== null) {
      // No row in the list: not a duplicate.
      expect(statusTargets(listed.opened, null, true)[0]?.duplicate).toBe(
        false,
      );
      // The billing row shares its id with another.
      expect(
        statusTargets(
          {
            ...listed.opened,
            location: { root: '/home/user/code/app', directory: 'billing' },
          },
          listed.list,
          true,
        )[0]?.duplicate,
      ).toBe(true);
    }
  });

  for (const answer of answers) {
    it(`shows ${answer.state} on the graph and in the line`, async () => {
      const { agent, render } = await opened();
      const { label, line, ...status } = answer;
      agent.next('GET', '/api/pipelines/deploy').answer(
        json(200, {
          running: false,
          tail: [],
          derivedAt: '2026-12-19T10:00:00Z',
          ...status,
        }),
      );
      await agent.settle();
      const html = render({ status: 'connected' });
      const badges = [
        ...html.matchAll(
          /<span class="status-badge" data-state="([^"]+)"[^>]*>([^<]*)<\/span>/g,
        ),
      ];
      expect(badges.length).toBeGreaterThan(1);
      for (const badge of badges) {
        expect(badge[1]).toBe(answer.state);
        expect(badge[2]).toBe(label);
      }
      expect(html).toContain('class="block-status"');
      expect(text(html)).toContain(line);
      expect(html).toContain('class="status-summary"');
      expect(html).toContain(
        'As of <time dateTime="2026-12-19T10:00:00Z">2026-12-19 10:00:00 UTC</time>',
      );
    });
  }

  it('shows Unknown and the connection label, not Running, once disconnected', async () => {
    const { agent, statuses, render } = await opened();
    agent.next('GET', '/api/pipelines/deploy').answer(
      json(200, {
        running: false,
        tail: [],
        state: 'running',
        derivedAt: '2026-12-19T10:00:00Z',
      }),
    );
    await agent.settle();
    expect(render({ status: 'connected' })).toContain('data-state="running"');
    statuses.setOnline(false);
    const html = render({ status: 'unreachable', retryInMs: 1000 });
    expect(html).toContain('class="status-badge" data-state="unknown"');
    expect(html).not.toContain('data-state="running"');
    expect(html).not.toContain('>Running</span>');
    expect(text(html)).toContain(
      'Unknown: no connection to the agent (Agent not reachable).',
    );
    expect(text(html)).not.toContain('Running.');
  });

  it('sends no new query when a Save replaces the opened entry', async () => {
    const { pipelines, monitor, statuses, statusRequests } = await opened();
    expect(statusRequests()).toBe(1);
    const listed = pipelines.current();
    if (listed.opened === null) throw new Error('not opened');
    const before = statuses.current();
    const saved = { ...listed.opened, sha256: 'after-save' };
    statuses.setTargets(statusTargets(saved, listed.list, true));
    expect(statusRequests()).toBe(1);
    expect(monitor.holds).toEqual([pipelineId]);
    expect(statuses.current()).toBe(before);
  });

  it('shows neither badge nor line for a fixture pipeline', async () => {
    const { statuses } = await opened();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipeline={graphFixtures['every-block-type']}
        monitor={statusMonitor()}
        statuses={statuses}
      />,
    );
    expect(html).not.toContain('status-badge');
    expect(html).not.toContain('status-summary');
  });
});

describe('the runtime status in the pipeline list (#35)', () => {
  const list = fixtureList('every-state');
  const shown = {
    screen: 'pipelines' as const,
    importing: false,
    openFailure: false,
    fixture: false,
  };

  it('targets every readable entry in list order, with its duplicate', () => {
    expect(showsList(shown)).toBe(true);
    expect(statusTargets(null, list, true)).toEqual([
      {
        location: { root: '/home/user/code/app', directory: 'billing' },
        pipelineId: 'orders-to-billing',
        duplicate: true,
      },
      {
        location: { root: '/home/user/code/other', directory: 'copy' },
        pipelineId: 'Orders-To-Billing',
        duplicate: true,
      },
      {
        location: { root: '/home/user/code/single' },
        pipelineId: 'single',
        duplicate: false,
      },
    ]);
  });

  it('targets none on the connections screen, in an import, after a failed open or for a fixture', () => {
    for (const hidden of [
      { ...shown, screen: 'connections' as const },
      { ...shown, importing: true },
      { ...shown, openFailure: true },
      { ...shown, fixture: true },
    ]) {
      expect(showsList(hidden)).toBe(false);
      expect(statusTargets(null, list, showsList(hidden))).toEqual([]);
    }
  });

  it('keeps the hold and sends no query going from the list to one of its entries', async () => {
    const agent = fakeAgent();
    const pipelines = createPipelinesController(agent.client);
    pipelines.setOnline(true);
    agent.next('GET', '/api/pipelines').answer(json(200, list));
    await agent.settle();
    const holds: string[] = [];
    const monitor: ConnectionMonitor = {
      current: () => ({ status: 'connected' }),
      subscribe: () => () => undefined,
      start: () => undefined,
      stop: () => undefined,
      onMessage: () => () => undefined,
      watch: (id) => {
        holds.push(id);
        return () => {
          holds.splice(holds.indexOf(id), 1);
        };
      },
    };
    const statuses = createStatusController(agent.client, monitor);
    statuses.setOnline(true);
    statuses.setTargets(statusTargets(null, pipelines.current().list, true));
    expect(holds).toEqual(['single']);
    const statusRequests = () =>
      agent.sent.filter((r) => r.path === '/api/pipelines/deploy').length;
    expect(statusRequests()).toBe(1);
    const location = { root: '/home/user/code/single' };
    pipelines.open(location);
    const document = pipelinesFixtures.documents.valid[0]?.body;
    agent.next('GET', '/api/pipelines/open').answer(
      json(200, {
        ...(document as object),
        pipeline: { ...graphFixtures['every-block-type'], id: 'single' },
      }),
    );
    await agent.settle();
    const listed = pipelines.current();
    expect(listed.opened?.pipeline.id).toBe('single');
    statuses.setTargets(statusTargets(listed.opened, listed.list, true));
    expect(holds).toEqual(['single']);
    expect(statusRequests()).toBe(1);
  });

  it('hands the list the views, so each readable entry has a badge', async () => {
    const agent = fakeAgent();
    const pipelines = createPipelinesController(agent.client);
    pipelines.setOnline(true);
    agent.next('GET', '/api/pipelines').answer(json(200, list));
    await agent.settle();
    const monitor: ConnectionMonitor = {
      current: () => ({ status: 'connected' }),
      subscribe: () => () => undefined,
      start: () => undefined,
      stop: () => undefined,
      onMessage: () => () => undefined,
      watch: () => () => undefined,
    };
    const statuses = createStatusController(agent.client, monitor);
    statuses.setOnline(true);
    statuses.setTargets(statusTargets(null, list, true));
    agent.next('GET', '/api/pipelines/deploy').answer(
      json(200, {
        running: false,
        tail: [],
        state: 'running',
        derivedAt: '2026-12-19T10:00:00Z',
      }),
    );
    await agent.settle();
    const html = renderToStaticMarkup(
      <Shell
        state={{ status: 'connected' }}
        client={null}
        pipelines={pipelines}
        monitor={monitor}
        statuses={statuses}
      />,
    );
    expect(html.match(/class="status-badge"/g)).toHaveLength(3);
    expect(html).toContain('data-state="running"');
    expect(text(html)).toContain(
      'Unknown: another pipeline has this id, so its status cannot be told apart.',
    );
  });
});

describe('the staged changes and conflicts of an import (#97)', () => {
  const location = { root: '/home/user/code/app', directory: 'legacy-worker' };
  const staged = {
    ...location,
    revision: 'a'.repeat(32),
    files: [
      {
        path: 'main.py',
        change: 'modified',
        state: 'ready',
        baseText: 'a\n',
        stagedText: 'b\n',
      },
    ],
    unreadable: false,
    snapshots: [],
  };
  const blocked = {
    ...location,
    files: [
      {
        path: 'main.py',
        state: 'parsed',
        sha256: 'a'.repeat(64),
        findings: [
          {
            outcome: 'conflict',
            reliability: 'reliable',
            reason: 'keptGraph',
            message: 'm',
            blockId: 'kafkaDestination-1',
            graph: { topic: 'billing.v2' },
            source: { topic: 'billing.v3' },
          },
        ],
        messages: [],
      },
    ],
    blocked: true,
  };

  /** A drawn import with something staged and a blocking conflict. */
  async function drawnImport(options: { open?: boolean } = {}) {
    const agent = fakeAgent();
    const imports = createImportController(agent.client);
    imports.setOnline(true);
    agent.next('GET', '/api/imports').answer(json(200, { roots: [] }));
    await agent.settle();
    imports.start(location);
    agent
      .next('GET', '/api/imports/detect')
      .answer(json(200, fixtureDetection('candidates found')));
    await agent.settle();
    imports.choose('main.py');
    imports.confirm();
    agent
      .next('POST', '/api/imports/graph')
      .answer(json(200, answerGraph('a mapped python import')));
    await agent.settle();
    const imported = imports.current().imported;
    if (imported === null) throw new Error('nothing was drawn');
    const editing = createImportEditing(agent.client, imported);
    editing.setOnline(true);
    agent.next('GET', '/api/workcopies/review').answer(json(200, staged));
    agent.next('GET', '/api/pipelines/conflicts').answer(json(200, blocked));
    await agent.settle();
    if (options.open === true) {
      editing.review.show();
      editing.conflicts.show();
      agent.next('GET', '/api/workcopies/review').answer(json(200, staged));
      agent.next('GET', '/api/pipelines/conflicts').answer(json(200, blocked));
      await agent.settle();
    }
    const render = (connected = true) =>
      renderToStaticMarkup(
        <Shell
          state={
            connected
              ? { status: 'connected' }
              : { status: 'unreachable', retryInMs: 1000 }
          }
          client={null}
          imports={imports}
          importEditing={editing}
        />,
      );
    return { agent, editing, render };
  }

  it('shows the staged and the conflicts summaries above the graph, connected and not', async () => {
    const { render } = await drawnImport();
    for (const connected of [true, false]) {
      const html = render(connected);
      expect(html).toContain('class="staged-summary"');
      expect(text(html)).toContain(reviewWords.staged(1));
      expect(html).toContain('class="conflicts-summary"');
      expect(text(html)).toContain(conflictsEntry.count(1));
      expect(html.indexOf('class="conflicts-summary"')).toBeLessThan(
        html.indexOf('data-imported="true"'),
      );
    }
  });

  it('draws the conflicts panel before the review once opened, connected and not', async () => {
    const { render } = await drawnImport({ open: true });
    for (const connected of [true, false]) {
      const html = render(connected);
      expect(html).toContain('class="conflicts"');
      expect(html).toContain(conflictsWords.keepGraph);
      expect(text(html)).toContain(reviewWords.title);
      expect(html).toContain('class="review"');
      expect(html.indexOf('class="conflicts"')).toBeLessThan(
        html.indexOf('class="review"'),
      );
      expect(html.indexOf('class="conflicts"')).toBeLessThan(
        html.indexOf('data-imported="true"'),
      );
    }
  });

  it('opens no file from the conflicts panel: the path is plain text', async () => {
    const { render } = await drawnImport({ open: true });
    const html = render();
    expect(html).not.toContain('class="conflicts-open"');
    expect(html).toContain('<code>main.py</code>');
  });

  it('says nothing was staged when an edit was refused on conflicts', async () => {
    const { editing, render } = await drawnImport();
    editing.conflicts.refusedBy('edit', blocked as never);
    expect(text(render())).toContain(conflictsWords.refusedEdit);
  });

  it('shows none of what belongs to a pipeline', async () => {
    const { render } = await drawnImport({ open: true });
    const html = render();
    for (const name of [
      'pipeline-save',
      'generated-summary',
      'deploy-summary',
      'sample-summary',
      'messages-summary',
      'replay-summary',
    ]) {
      expect(html).not.toContain(`class="${name}"`);
    }
  });
});
