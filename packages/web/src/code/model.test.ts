import { describe, expect, it } from 'vitest';

import type { SourceFiles } from '@kpv/schema';

import {
  codeWords,
  edited,
  loadedSource,
  problemWords,
  sourceRefusalWords,
} from '../blocks/source-buffer.ts';
import { unavailableWords } from '../picker/words.ts';

import {
  activateTab,
  closeTab,
  codeTabView,
  directoryFromListing,
  emptyTabs,
  failedDirectory,
  joinListed,
  languageForPath,
  openTab,
  parentPath,
  safeEntryName,
} from './model.ts';
import { listingFailureWords, listingWords } from './words.ts';

const entry = (
  name: string,
  kind: 'file' | 'directory' | 'link' | 'other',
  extra: { generated?: boolean; reserved?: boolean; size?: number } = {},
) => ({
  name,
  kind,
  generated: extra.generated ?? false,
  reserved: extra.reserved ?? false,
  ...(kind === 'file' ? { size: extra.size ?? 3 } : {}),
});

const listing = (entries: ReturnType<typeof entry>[], extra = {}) =>
  ({
    root: '/home/user/code/app',
    directory: 'billing',
    entries,
    truncated: false,
    hiddenCount: 0,
    ...extra,
  }) as unknown as SourceFiles;

describe('highlighting by extension', () => {
  it('takes each listed extension, and plain text for anything else', () => {
    expect(languageForPath('a/b.py')).toBe('python');
    expect(languageForPath('mod.TS')).toBe('typescript');
    expect(languageForPath('mod.tsx')).toBe('typescript');
    expect(languageForPath('mod.js')).toBe('javascript');
    expect(languageForPath('main.go')).toBe('go');
    expect(languageForPath('data.json')).toBe('json');
    expect(languageForPath('pipe.yaml')).toBe('yaml');
    expect(languageForPath('pipe.yml')).toBe('yaml');
    expect(languageForPath('README.md')).toBe('markdown');
    expect(languageForPath('notes.txt')).toBe('plaintext');
    expect(languageForPath('Makefile')).toBe('plaintext');
    expect(languageForPath('.gitignore')).toBe('plaintext');
    expect(languageForPath('a.d/archive.tar.gz')).toBe('plaintext');
  });
});

describe('names a listing may carry into a path', () => {
  it('refuses empty, dot-led, separator and parent names', () => {
    for (const name of ['', '.', '..', '.env', '../x', 'a/b', 'a\\b', 'x\0y']) {
      expect(safeEntryName(name), name).toBe(false);
      expect(joinListed('', name)).toBeNull();
      expect(joinListed('src', name)).toBeNull();
    }
    expect(safeEntryName('a.py')).toBe(true);
    expect(safeEntryName('my-file_2.go')).toBe(true);
  });

  it('joins a safe name onto the listed directory, and nowhere else', () => {
    expect(joinListed('', 'a.py')).toBe('a.py');
    expect(joinListed('src', 'a.py')).toBe('src/a.py');
    expect(joinListed('src/nested', 'a.py')).toBe('src/nested/a.py');
    expect(joinListed('../x', 'a.py')).toBeNull();
    expect(joinListed('src/.hidden', 'a.py')).toBeNull();
  });

  it('finds a path parent for a refresh after a save creates it', () => {
    expect(parentPath('a.py')).toBe('');
    expect(parentPath('src/a.py')).toBe('src');
    expect(parentPath('src/deep/a.py')).toBe('src/deep');
  });
});

describe('the tree from one listing', () => {
  it('shows each entry by name and kind, with only the openable ones openable', () => {
    const directory = directoryFromListing(
      listing([
        entry('main.py', 'file'),
        entry('src', 'directory'),
        entry('linked.py', 'link'),
        entry('pipe', 'other'),
        entry('pipeline.yaml', 'file', { reserved: true }),
        entry('generated', 'directory', { generated: true }),
      ]),
      '',
    );
    expect(directory.status).toBe('loaded');
    if (directory.status !== 'loaded') return;
    expect(directory.entries.map((e) => [e.path, e.kind, e.action])).toEqual([
      ['main.py', 'file', 'open'],
      ['src', 'directory', 'expand'],
      ['linked.py', 'link', 'none'],
      ['pipe', 'other', 'none'],
      ['pipeline.yaml', 'file', 'reserved'],
      ['generated', 'directory', 'expand'],
    ]);
    expect(directory.entries[4]).toMatchObject({ reserved: true });
    expect(directory.entries[5]).toMatchObject({ generated: true });
  });

  it('marks generated and reserved from the answer, never from the name', () => {
    const directory = directoryFromListing(
      listing([
        entry('generated', 'directory'),
        entry('plain.py', 'file', { generated: true }),
        entry('PIPELINE.YAML', 'file'),
        entry('other.yaml', 'file', { reserved: true }),
      ]),
      '',
    );
    if (directory.status !== 'loaded') throw new Error('not loaded');
    expect(
      directory.entries.map((e) => [e.name, e.generated, e.reserved]),
    ).toEqual([
      ['generated', false, false],
      ['plain.py', true, false],
      ['PIPELINE.YAML', false, false],
      ['other.yaml', false, true],
    ]);
  });

  it('joins nested paths and keeps truncated and hiddenCount', () => {
    const directory = directoryFromListing(
      listing([entry('a.py', 'file')], { truncated: true, hiddenCount: 2 }),
      'src/deep',
    );
    expect(directory).toMatchObject({
      path: 'src/deep',
      status: 'loaded',
      truncated: true,
      hiddenCount: 2,
      entries: [{ path: 'src/deep/a.py' }],
    });
  });

  it('leaves names that are not one safe segment out of the tree entirely', () => {
    const directory = directoryFromListing(
      listing([
        entry('../x.py', 'file'),
        entry('..', 'directory'),
        entry('.env', 'file'),
        entry('a/b.py', 'file'),
        entry('', 'file'),
        entry('ok.py', 'file'),
      ]),
      '',
    );
    if (directory.status !== 'loaded') throw new Error('not loaded');
    expect(directory.entries.map((e) => e.path)).toEqual(['ok.py']);
  });
});

describe('a directory that fails to list', () => {
  it('says that kind sentence, each kind apart', () => {
    const kinds = Object.keys(listingWords) as (keyof typeof listingWords)[];
    const sentences = kinds.map((kind) =>
      failedDirectory('src', { error: kind, message: 'x' }),
    );
    for (const [i, kind] of kinds.entries()) {
      expect(sentences[i]).toMatchObject({
        status: 'failed',
        sentence: listingWords[kind],
      });
    }
    expect(
      new Set(sentences.map((s) => (s.status === 'failed' ? s.sentence : '')))
        .size,
    ).toBe(kinds.length);
  });

  it('adds an unavailable root reason in words', () => {
    const sentence = listingFailureWords({
      error: 'rootUnavailable',
      message: 'x',
      reason: 'notFound',
    });
    expect(sentence).toContain(listingWords.rootUnavailable);
    expect(sentence).toContain(unavailableWords.notFound);
  });
});

describe('the tabs', () => {
  it('opens in order, and switching to an open tab reads nothing new', () => {
    const first = openTab(emptyTabs, 'a.py');
    expect(first).toEqual({
      tabs: { order: ['a.py'], active: 'a.py' },
      alreadyOpen: false,
    });
    const second = openTab(first.tabs, 'b.py');
    expect(second.tabs).toEqual({ order: ['a.py', 'b.py'], active: 'b.py' });
    const again = openTab(second.tabs, 'a.py');
    expect(again).toEqual({
      tabs: { order: ['a.py', 'b.py'], active: 'a.py' },
      alreadyOpen: true,
    });
  });

  it('puts focus where a closed tab was, then before it, then nowhere', () => {
    const tabs = { order: ['a.py', 'b.py', 'c.py'], active: 'b.py' };
    expect(closeTab(tabs, 'b.py')).toEqual({
      order: ['a.py', 'c.py'],
      active: 'c.py',
    });
    expect(closeTab({ ...tabs, active: 'c.py' }, 'c.py')).toEqual({
      order: ['a.py', 'b.py'],
      active: 'b.py',
    });
    expect(closeTab({ order: ['a.py'], active: 'a.py' }, 'a.py')).toEqual({
      order: [],
      active: null,
    });
    // Closing a tab that is not active leaves focus alone.
    expect(closeTab(tabs, 'a.py').active).toBe('b.py');
    expect(closeTab(tabs, 'gone.py')).toBe(tabs);
  });

  it('activates only an open tab', () => {
    const tabs = { order: ['a.py'], active: null };
    expect(activateTab(tabs, 'a.py').active).toBe('a.py');
    expect(activateTab(tabs, 'b.py')).toBe(tabs);
  });
});

describe('what a tab says, from the shared buffer', () => {
  const loaded = (text: string, generated = false) =>
    loadedSource({ text, sha256: 'a'.repeat(64), generated });

  it('is loading with no buffer yet, and refused with the kind sentence and no editor', () => {
    expect(codeTabView('a.py', undefined, null)).toEqual({
      kind: 'loading',
      path: 'a.py',
    });
    expect(
      codeTabView(
        'a.py',
        { status: 'refused', error: { error: 'tooLarge', message: 'big' } },
        null,
      ),
    ).toEqual({
      kind: 'refused',
      path: 'a.py',
      sentence: sourceRefusalWords.tooLarge,
    });
    expect(
      codeTabView(
        'a.py',
        { status: 'problem', problem: { kind: 'unreachable' } },
        null,
      ),
    ).toMatchObject({
      kind: 'refused',
      sentence: problemWords({ kind: 'unreachable' }),
    });
  });

  it('shows the buffer, its unsaved state and its extension highlighting', () => {
    const dirty = edited(loaded('a\r\n'), 'b\n');
    expect(codeTabView('src/a.py', dirty, null)).toMatchObject({
      kind: 'editor',
      text: 'b\n',
      language: 'python',
      generated: false,
      missing: false,
      unsaved: true,
      saveBlocked: null,
    });
    expect(codeTabView('src/a.py', loaded('a\n'), null)).toMatchObject({
      unsaved: false,
      saveBlocked: codeWords.nothingToSave,
    });
  });

  it('marks a missing file and a generated one', () => {
    expect(codeTabView('steps/new.go', loadedSource(null), null)).toMatchObject(
      {
        kind: 'editor',
        missing: true,
        language: 'go',
        text: '',
        unsaved: false,
      },
    );
    expect(
      codeTabView('generated/main.py', loaded('x\n', true), null),
    ).toMatchObject({
      kind: 'editor',
      generated: true,
      unsaved: false,
    });
  });

  it('blocks Save while saving or disconnected, with the reason said', () => {
    const dirty = edited(loaded('a\n'), 'b\n');
    expect(codeTabView('a.py', { ...dirty, saving: true }, null)).toMatchObject(
      {
        saveBlocked: codeWords.saving,
      },
    );
    expect(codeTabView('a.py', dirty, 'Agent not reachable')).toMatchObject({
      saveBlocked: 'Save unavailable: Agent not reachable',
    });
  });

  it('says a changed save and any other refusal, keeping the typed text', () => {
    const changed = {
      ...edited(loaded('a\n'), 'mine\n'),
      failure: { kind: 'changed' } as const,
    };
    expect(codeTabView('a.py', changed, null)).toMatchObject({
      text: 'mine\n',
      notice: codeWords.changed,
      changedOnDisk: true,
    });
    const refused = {
      ...edited(loaded('a\n'), 'mine\n'),
      failure: {
        kind: 'refused',
        error: { error: 'generated', message: 'g' },
      } as const,
    };
    expect(codeTabView('a.py', refused, null)).toMatchObject({
      text: 'mine\n',
      notice: sourceRefusalWords.generated,
      changedOnDisk: false,
    });
  });
});
