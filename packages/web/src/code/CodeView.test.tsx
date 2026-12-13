import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import { codeWords, sourceRefusalWords } from '../blocks/source-buffer.ts';
import { fakeAgent, json } from '../picker/fake-agent.ts';
import { createSourcesController } from '../shell/sources.ts';

import { CodeView } from './CodeView.tsx';
import css from './code.css?raw';
import { createCodeTreeController } from './controller.ts';
import { listingWords, treeWords } from './words.ts';

const location = { root: '/home/user/code/app', directory: 'billing' };
const hash = 'a'.repeat(64);

const entry = (
  name: string,
  kind: 'file' | 'directory' | 'link' | 'other',
  extra: { generated?: boolean; reserved?: boolean } = {},
) => ({
  name,
  kind,
  generated: extra.generated ?? false,
  reserved: extra.reserved ?? false,
  ...(kind === 'file' ? { size: 12 } : {}),
});

const listingBody = (
  path: string | undefined,
  entries: ReturnType<typeof entry>[],
  extra: { truncated?: boolean; hiddenCount?: number } = {},
) => ({
  ...location,
  ...(path === undefined ? {} : { path }),
  entries,
  truncated: extra.truncated ?? false,
  hiddenCount: extra.hiddenCount ?? 0,
});

// What a person reads, without the markup.
const text = (html: string) =>
  html
    .replace(/<[^>]*>/g, ' ')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'");

async function setup(opts: { offline?: string } = {}) {
  const agent = fakeAgent();
  const sources = createSourcesController(agent.client, location);
  sources.setOnline(true);
  const tree = createCodeTreeController(
    agent.client,
    location,
    (path) => sources.load([path]),
    (path) => sources.reload(path),
  );
  tree.setOnline(true);
  tree.expand('');
  agent
    .next('GET', '/api/pipelines/files')
    .answer(
      json(
        200,
        listingBody(
          undefined,
          [
            entry('main.py', 'file'),
            entry('src', 'directory'),
            entry('generated', 'directory', { generated: true }),
            entry('linked.py', 'link'),
            entry('pipe', 'other'),
            entry('pipeline.yaml', 'file', { reserved: true }),
            entry('../escape.py', 'file'),
          ],
          { truncated: true, hiddenCount: 2 },
        ),
      ),
    );
  await agent.settle();
  return { agent, sources, tree, offline: opts.offline ?? null };
}

const draw = (ready: Awaited<ReturnType<typeof setup>>) =>
  renderToStaticMarkup(
    <CodeView
      tree={ready.tree}
      sources={ready.sources}
      offline={ready.offline}
      confirmDiscard={() => true}
      visible
    />,
  );

async function openFile(
  ready: Awaited<ReturnType<typeof setup>>,
  path: string,
  body: Parameters<typeof json>[1],
  status = 200,
) {
  expect(ready.tree.openTab(path)).toBe(true);
  ready.agent.next('GET', '/api/pipelines/source').answer(json(status, body));
  await ready.agent.settle();
}

const sourceBody = (path: string, text: string, generated = false) => ({
  ...location,
  path,
  text,
  sha256: hash,
  generated,
});

describe('the tree', () => {
  it('shows name and kind for every entry, openable ones as buttons only', async () => {
    const ready = await setup();
    const html = draw(ready);
    expect(html).toContain('code-tree');
    expect(text(html)).toContain('main.py');
    expect(text(html)).toContain('file');
    expect(text(html)).toContain('directory');
    expect(text(html)).toContain(treeWords.generated);
    // A link and an other are shown as those kinds, with no button to open them.
    expect(text(html)).toContain('linked.py');
    expect(text(html)).toContain('link');
    expect(text(html)).toContain('pipe');
    expect(html).toMatch(
      /<button[^>]*class="code-entry"[^>]*>\s*<span class="code-entry-name">main\.py/,
    );
    expect(html).not.toMatch(
      /<button[^>]*>\s*<span class="code-entry-name">linked\.py/,
    );
    expect(html).not.toContain('escape');
  });

  it('marks pipeline.yaml as the graph file, from the answer', async () => {
    const ready = await setup();
    const html = draw(ready);
    expect(text(html)).toContain(treeWords.graphFile);
    expect(text(html)).toContain('pipeline.yaml');
  });

  it('says a truncated directory is not every entry, and how many were left out', async () => {
    const ready = await setup();
    const html = draw(ready);
    expect(text(html)).toContain(treeWords.truncated);
    expect(text(html)).toContain('2 entries were left out');
  });

  it('shows a failed subdirectory sentence in its place, the rest usable', async () => {
    const ready = await setup();
    ready.tree.expand('src');
    ready.agent
      .next('GET', '/api/pipelines/files')
      .answer(json(422, { error: 'unreadable', message: 'no' }));
    await ready.agent.settle();
    const html = draw(ready);
    expect(text(html)).toContain(listingWords.unreadable);
    expect(text(html)).toContain('main.py');
  });

  it('expands a directory to its entries when it is open', async () => {
    const ready = await setup();
    ready.tree.expand('src');
    ready.agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody('src', [entry('a.go', 'file')])));
    await ready.agent.settle();
    const html = draw(ready);
    expect(text(html)).toContain('a.go');
    expect(html).toContain('aria-expanded="true"');
  });
});

describe('the tabs', () => {
  it('opens a file in a tab with its editor host, dirty mark and Save', async () => {
    const ready = await setup();
    await openFile(ready, 'main.py', sourceBody('main.py', 'print(1)\n'));
    ready.sources.edit('main.py', 'print(2)\n');
    const html = draw(ready);
    expect(html).toContain('role="tablist"');
    expect(html).toContain('aria-selected="true"');
    expect(html).toContain('code-tab-dirty');
    expect(text(html)).toContain(codeWords.unsaved);
    expect(html).toContain('class="monaco-host"');
    expect(html).toContain('data-language="python"');
    expect(html).toMatch(/<button[^>]*>Save<\/button>/);
    // Rendered without a DOM, Monaco is not mounted: the host is empty and
    // the file's text is nowhere in the markup.
    expect(html).not.toContain('print(2)');
  });

  it('gives tabs whose paths differ only in a separator distinct ids, each panel labelled by its own tab', async () => {
    // Offline leaves both tabs' Save blocked, so the save-reason id family
    // (the same encoding) is in the markup too.
    const ready = await setup({ offline: 'Agent not reachable' });
    ready.tree.setStepPaths(['src/a.py', 'src-a.py']);
    await openFile(ready, 'src/a.py', sourceBody('src/a.py', 'a = 1\n'));
    await openFile(ready, 'src-a.py', sourceBody('src-a.py', 'a = 2\n'));
    const html = draw(ready);
    const values = (pattern: RegExp) =>
      [...html.matchAll(pattern)].map((match) => match[1] ?? '');
    const tabIds = values(/ id="(code-tab-[^"]*)"/g);
    const labelledBy = values(/aria-labelledby="(code-tab-[^"]*)"/g);
    expect(tabIds).toHaveLength(2);
    expect(new Set(tabIds).size).toBe(2);
    expect(labelledBy).toEqual(tabIds);
    const reasonIds = values(/ id="(code-save-reason-[^"]*)"/g);
    const describedBy = values(/aria-describedby="(code-save-reason-[^"]*)"/g);
    expect(reasonIds).toHaveLength(2);
    expect(new Set(reasonIds).size).toBe(2);
    expect(describedBy).toEqual(reasonIds);
    for (const id of [...tabIds, ...reasonIds]) {
      expect(id).toMatch(/^[A-Za-z0-9-]+$/);
    }
    // The ids are the same on a second render of this mounted view.
    const redrawn = draw(ready);
    expect(
      [...redrawn.matchAll(/ id="(code-tab-[^"]*)"/g)].map(
        (match) => match[1] ?? '',
      ),
    ).toEqual(tabIds);
  });

  it('shows highlighting by extension in the host', async () => {
    const ready = await setup();
    ready.tree.expand('src');
    ready.agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody('src', [entry('a.go', 'file')])));
    await ready.agent.settle();
    await openFile(ready, 'src/a.go', sourceBody('src/a.go', 'package a\n'));
    const html = draw(ready);
    expect(html).toContain('data-language="go"');
  });

  it('opens a generated file read-only with no Save control', async () => {
    const ready = await setup();
    ready.tree.expand('generated');
    ready.agent
      .next('GET', '/api/pipelines/files')
      .answer(
        json(
          200,
          listingBody('generated', [
            entry('out.py', 'file', { generated: true }),
          ]),
        ),
      );
    await ready.agent.settle();
    await openFile(
      ready,
      'generated/out.py',
      sourceBody('generated/out.py', 'x = 1\n', true),
    );
    const html = draw(ready);
    expect(text(html)).toContain(codeWords.generated);
    expect(html).toContain('data-readonly=""');
    expect(html).not.toMatch(/>Save<\/button>/);
    expect(html).not.toMatch(/>Create file<\/button>/);
  });

  it('shows a refused file sentence in its tab, with no editor', async () => {
    const ready = await setup();
    await openFile(
      ready,
      'main.py',
      { error: 'tooLarge', message: 'big' },
      422,
    );
    const html = draw(ready);
    expect(text(html)).toContain(sourceRefusalWords.tooLarge);
    expect(html).not.toContain('monaco-host');
    expect(html).toContain('>Reload</button>');
  });

  it('opens a missing step file as an empty editor marked not existing', async () => {
    const ready = await setup();
    ready.tree.setStepPaths(['steps/new.py']);
    await openFile(
      ready,
      'steps/new.py',
      { error: 'notFound', message: 'no' },
      404,
    );
    const html = draw(ready);
    expect(text(html)).toContain(codeWords.missing);
    expect(html).toContain('class="monaco-host"');
    expect(text(html)).toContain('Create file');
  });

  it('disables Save while disconnected, with the connection state as the reason', async () => {
    const ready = await setup({ offline: 'Agent not reachable' });
    await openFile(ready, 'main.py', sourceBody('main.py', 'a\n'));
    ready.sources.edit('main.py', 'b\n');
    const html = draw(ready);
    expect(html).toMatch(/<button[^>]*disabled=""[^>]*>Save<\/button>/);
    expect(text(html)).toContain('Save unavailable: Agent not reachable');
  });

  it('says the file changed on disk after a changed save', async () => {
    const ready = await setup();
    await openFile(ready, 'main.py', sourceBody('main.py', 'a\n'));
    ready.sources.edit('main.py', 'mine\n');
    ready.sources.save('main.py');
    ready.agent
      .next('PUT', '/api/pipelines/source')
      .answer(
        json(409, { error: 'changed', message: 'c', sha256: 'b'.repeat(64) }),
      );
    await ready.agent.settle();
    const html = draw(ready);
    expect(text(html)).toContain(codeWords.changed);
    expect(text(html)).toContain('Reload');
  });

  it('says no file is open when there are no tabs', async () => {
    const ready = await setup();
    const html = draw(ready);
    expect(text(html)).toContain(treeWords.noFileOpen);
  });
});

describe('light and dark schemes', () => {
  it('colours nothing itself: the stylesheet has no fixed colours to fail in either scheme', () => {
    expect(css).not.toMatch(/#[0-9a-fA-F]{3,8}\b/);
    expect(css).toContain('GrayText');
  });

  for (const scheme of ['light', 'dark'] as const) {
    it(`renders to a string in the ${scheme} scheme`, async () => {
      const ready = await setup();
      const html = renderToStaticMarkup(
        <div style={{ colorScheme: scheme }}>
          <CodeView
            tree={ready.tree}
            sources={ready.sources}
            offline={null}
            confirmDiscard={() => true}
            visible
          />
        </div>,
      );
      expect(html).toContain(`color-scheme:${scheme}`);
      expect(html).toContain('code-tree');
    });
  }
});
