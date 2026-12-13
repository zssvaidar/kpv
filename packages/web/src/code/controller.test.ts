// The code view's owning state (#15): the tree's listings through the real
// typed client against a stand-in agent, and the guard that the view sends
// only paths a listing currently holds or a step named.

import { describe, expect, it } from 'vitest';

import { fakeAgent, json } from '../picker/fake-agent.ts';
import { createSourcesController } from '../shell/sources.ts';

import { createCodeTreeController } from './controller.ts';
import { codeTabView } from './model.ts';
import { listingWords } from './words.ts';

const location = { root: '/home/user/code/app', directory: 'billing' };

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

function started() {
  const agent = fakeAgent();
  const opened: string[] = [];
  const discarded: string[] = [];
  const tree = createCodeTreeController(
    agent.client,
    location,
    (path) => opened.push(path),
    (path) => discarded.push(path),
  );
  tree.setOnline(true);
  return { agent, tree, opened, discarded };
}

async function listedRoot() {
  const ready = started();
  ready.tree.expand('');
  ready.agent
    .next('GET', '/api/pipelines/files')
    .answer(
      json(
        200,
        listingBody(undefined, [
          entry('src', 'directory'),
          entry('main.py', 'file'),
        ]),
      ),
    );
  await ready.agent.settle();
  return ready;
}

describe('the tree listings', () => {
  it('lists the pipeline directory itself with no path, once, while online', async () => {
    const agent = fakeAgent();
    const tree = createCodeTreeController(agent.client, location);
    tree.expand('');
    expect(agent.sent).toHaveLength(0);
    tree.setOnline(true);
    expect(agent.sent).toHaveLength(1);
    expect(agent.sent[0]?.queryPath).toBeNull();
    expect(agent.sent[0]?.query.get('root')).toBe(location.root);
    expect(agent.sent[0]?.query.get('directory')).toBe(location.directory);
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody(undefined, [entry('main.py', 'file')])));
    await agent.settle();
    expect(tree.current().directories['']?.status).toBe('loaded');
    // Expanded again: nothing more is listed.
    tree.expand('');
    await agent.settle();
    expect(agent.sent).toHaveLength(1);
  });

  it('lists one directory at a time, only when it is expanded', async () => {
    const { agent, tree } = await listedRoot();
    // A directory no listing holds yet is not listed.
    tree.expand('elsewhere');
    expect(agent.sent).toHaveLength(1);
    tree.expand('src');
    expect(agent.sent).toHaveLength(2);
    expect(agent.sent[1]?.queryPath).toBe('src');
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody('src', [entry('a.py', 'file')])));
    await agent.settle();
    expect(tree.current().directories['src']).toMatchObject({
      status: 'loaded',
    });
    // Collapsing and expanding a listed directory lists nothing again.
    tree.collapse('src');
    tree.expand('src');
    await agent.settle();
    expect(agent.sent).toHaveLength(2);
  });

  it('refreshes the pipeline directory and the expanded ones, and no other', async () => {
    const { agent, tree } = await listedRoot();
    tree.expand('src');
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody('src', [entry('a.py', 'file')])));
    await agent.settle();
    tree.collapse('src');
    tree.refresh();
    const paths = agent.sent.slice(2).map((r) => r.queryPath);
    expect(paths).toEqual([null]);
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody(undefined, [entry('src', 'directory')])));
    await agent.settle();
    // A save creating a file lists its directory again, when it is shown
    // loaded, and refreshParentOf a collapsed-but-loaded directory too.
    tree.refreshParentOf('src/new.py');
    expect(agent.sent.at(-1)?.queryPath).toBe('src');
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody('src', [entry('new.py', 'file')])));
    await agent.settle();
    tree.refreshParentOf('top.py');
    expect(agent.sent.at(-1)?.queryPath).toBeNull();
  });

  it('shows a failed directory with its kind sentence and keeps the rest usable', async () => {
    const { agent, tree } = await listedRoot();
    tree.expand('src');
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(422, { error: 'unreadable', message: 'no' }));
    await agent.settle();
    expect(tree.current().directories['src']).toEqual({
      path: 'src',
      status: 'failed',
      sentence: listingWords.unreadable,
    });
    expect(tree.current().directories['']?.status).toBe('loaded');
    expect(tree.mayOpen('main.py')).toBe(true);
    // Expanding the failed directory again lists it again.
    tree.expand('src');
    expect(agent.sent.at(-1)?.queryPath).toBe('src');
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody('src', [entry('a.py', 'file')])));
    await agent.settle();
    expect(tree.current().directories['src']?.status).toBe('loaded');
  });

  it('sends nothing while offline, and lists the wanted directories when back', async () => {
    const { agent, tree } = await listedRoot();
    tree.expand('src');
    tree.setOnline(false);
    agent.next('GET', '/api/pipelines/files').drop();
    await agent.settle();
    expect(tree.current().directories['src']).toBeUndefined();
    const sent = agent.sent.length;
    tree.expand('src');
    tree.refresh();
    expect(agent.sent).toHaveLength(sent);
    tree.setOnline(true);
    // The root and the expanded directory are wanted again.
    const paths = agent.sent.slice(sent).map((r) => r.queryPath);
    expect(paths).toContain('src');
  });
});

describe('only listed paths, or a step named (#15 guard)', () => {
  it('never sends a path from a name that is not one safe segment', async () => {
    const { agent, tree, opened } = started();
    tree.expand('');
    agent
      .next('GET', '/api/pipelines/files')
      .answer(
        json(
          200,
          listingBody(undefined, [
            entry('ok.py', 'file'),
            entry('../x.py', 'file'),
            entry('..', 'directory'),
            entry('.env', 'file'),
            entry('a/b.py', 'file'),
            entry('src', 'directory'),
          ]),
        ),
      );
    await agent.settle();
    // The tree holds only the safe names.
    const root = tree.current().directories[''];
    expect(root?.status).toBe('loaded');
    if (root?.status === 'loaded') {
      expect(root.entries.map((e) => e.path)).toEqual(['ok.py', 'src']);
    }
    for (const path of ['../x.py', '..', '.env', 'a/b.py', '../x']) {
      expect(tree.mayOpen(path), path).toBe(false);
      expect(tree.openTab(path), path).toBe(false);
      expect(tree.mayList(path), path).toBe(false);
      tree.expand(path);
    }
    expect(opened).toEqual([]);
    // Nothing sent so far names anything outside the listing.
    for (const request of agent.sent) {
      expect(request.queryPath).toBeNull();
    }
    expect(tree.openTab('ok.py')).toBe(true);
    expect(opened).toEqual(['ok.py']);
  });

  it('stops opening a file a later listing no longer holds', async () => {
    const { agent, tree, opened } = await listedRoot();
    tree.expand('src');
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody('src', [entry('a.py', 'file')])));
    await agent.settle();
    expect(tree.mayOpen('src/a.py')).toBe(true);
    tree.refresh();
    // Answer the refresh: src still there, a.py gone.
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody(undefined, [entry('src', 'directory')])));
    agent
      .next('GET', '/api/pipelines/files')
      .answer(json(200, listingBody('src', [entry('b.py', 'file')])));
    await agent.settle();
    expect(tree.mayOpen('src/a.py')).toBe(false);
    expect(tree.openTab('src/a.py')).toBe(false);
    expect(opened).toEqual([]);
    expect(tree.mayOpen('src/b.py')).toBe(true);
    const listedPaths = agent.sent.map((r) => r.queryPath);
    expect(listedPaths.every((p) => p === null || p === 'src')).toBe(true);
  });

  it('opens a step named path that no listing holds, and reads it once', () => {
    const { tree, opened } = started();
    tree.setStepPaths(['steps/missing.py']);
    expect(tree.mayOpen('steps/missing.py')).toBe(true);
    expect(tree.openTab('steps/missing.py')).toBe(true);
    // Already open: a switch, and nothing is read again.
    expect(tree.openTab('steps/missing.py')).toBe(true);
    expect(opened).toEqual(['steps/missing.py']);
    expect(tree.current().tabs).toEqual({
      order: ['steps/missing.py'],
      active: 'steps/missing.py',
    });
  });

  it('does not open a file neither listed nor named by a step', async () => {
    const { tree, opened } = await listedRoot();
    expect(tree.openTab('src/a.py')).toBe(false);
    expect(tree.openTab('main.go')).toBe(false);
    expect(opened).toEqual([]);
    expect(tree.current().tabs.order).toEqual([]);
  });
});

describe('the tabs over the shared buffer (#14)', () => {
  it('reads through the sources controller, shares its typing, and discards by reload', async () => {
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
    tree.setStepPaths(['src/a.py']);
    expect(tree.openTab('src/a.py')).toBe(true);
    agent.next('GET', '/api/pipelines/source').answer(
      json(200, {
        ...location,
        path: 'src/a.py',
        text: 'a\n',
        sha256: 'a'.repeat(64),
        generated: false,
      }),
    );
    await agent.settle();
    // Typed in the tab (reported to the shared buffer): the node's buffer
    // and the tab both show it unsaved.
    sources.edit('src/a.py', 'typed\n');
    expect(
      codeTabView('src/a.py', sources.current().buffers['src/a.py'], null),
    ).toMatchObject({
      kind: 'editor',
      text: 'typed\n',
      unsaved: true,
    });
    expect(sources.current().unsaved).toEqual(['src/a.py']);
    // Closing with discard asked and confirmed drops the typed text by a
    // reload through the same controller, and the tab goes.
    tree.closeTab('src/a.py', true);
    expect(tree.current().tabs.order).toEqual([]);
    agent.next('GET', '/api/pipelines/source').answer(
      json(200, {
        ...location,
        path: 'src/a.py',
        text: 'a\n',
        sha256: 'a'.repeat(64),
        generated: false,
      }),
    );
    await agent.settle();
    expect(
      codeTabView('src/a.py', sources.current().buffers['src/a.py'], null),
    ).toMatchObject({
      text: 'a\n',
      unsaved: false,
    });
  });

  it('keeps tab order and moves focus on close, discarding only when told', () => {
    const { tree, discarded } = started();
    tree.setStepPaths(['a.py', 'b.py', 'c.py']);
    tree.openTab('a.py');
    tree.openTab('b.py');
    tree.openTab('c.py');
    tree.activateTab('b.py');
    tree.closeTab('b.py', false);
    expect(tree.current().tabs).toEqual({
      order: ['a.py', 'c.py'],
      active: 'c.py',
    });
    expect(discarded).toEqual([]);
    tree.closeTab('c.py', true);
    expect(discarded).toEqual(['c.py']);
    expect(tree.current().tabs.active).toBe('a.py');
  });
});
