// The code view's model (#15), apart from React and from Monaco, so all of it
// is tested without a DOM, as the panel forms' models are (panel/*-form.ts):
//
//   - the tree's state from one directory listing at a time (#91): which
//     entries appear, what each one may do, and the guard that a name the
//     agent listed never becomes a path outside the listing — a `../x`-shaped
//     or dot-led name is left out here, before any path is built from it
//   - the tabs: their order, which one is active, and where focus goes when
//     one closes
//   - what a tab says for each buffer state, reusing #14's buffer and its
//     words (blocks/source-buffer.ts) rather than a second copy, with
//     highlighting by the file's extension
//
// Whether a file is generated or reserved is read from the agent's answer
// (#87, #91), never decided from the path in the page.

import type {
  SourceFileEntryKind,
  SourceFiles,
  SourceFilesError,
} from '@kpv/schema';

import type { SourceBuffer } from '../blocks/source-buffer.ts';
import {
  codeWords,
  isUnsaved,
  problemWords,
  sourceRefusalWords,
} from '../blocks/source-buffer.ts';
import type { RequestProblem } from '../connection/describe.ts';

import { listingFailureWords } from './words.ts';

// Highlighting, by file extension.

/** The Monaco language a file's extension selects; anything else is plain. */
export type MonacoLanguage =
  | 'python'
  | 'typescript'
  | 'javascript'
  | 'go'
  | 'json'
  | 'yaml'
  | 'markdown'
  | 'plaintext';

const byExtension: Record<string, MonacoLanguage> = {
  py: 'python',
  ts: 'typescript',
  tsx: 'typescript',
  mts: 'typescript',
  cts: 'typescript',
  js: 'javascript',
  jsx: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  go: 'go',
  json: 'json',
  yaml: 'yaml',
  yml: 'yaml',
  md: 'markdown',
  markdown: 'markdown',
};

/** The highlighting for `path`, by its extension, case-insensitively. */
export function languageForPath(path: string): MonacoLanguage {
  const name = path.slice(path.lastIndexOf('/') + 1);
  const dot = name.lastIndexOf('.');
  if (dot <= 0) return 'plaintext';
  return byExtension[name.slice(dot + 1).toLowerCase()] ?? 'plaintext';
}

// Paths the view may build. A listing's entries are single names; joining one
// onto the listed directory is the only path building the tree ever does, and
// only a name that is one safe segment may be joined.

/**
 * Whether `name` is one segment a listing entry may carry into a path: not
 * empty, not dot-led (so not `.`, `..` or `.env`), and holding no separator
 * or NUL. Anything else (`../x`, `a/b`, `.env`) is left out of the tree here,
 * so it can never become a request.
 */
export function safeEntryName(name: string): boolean {
  return (
    name !== '' &&
    !name.startsWith('.') &&
    !name.includes('/') &&
    !name.includes('\\') &&
    !name.includes('\0')
  );
}

/** `name` inside `directory` ('' for the pipeline directory), or `null`. */
export function joinListed(directory: string, name: string): string | null {
  if (!safeEntryName(name)) return null;
  if (
    directory !== '' &&
    directory.split('/').some((segment) => !safeEntryName(segment))
  ) {
    return null;
  }
  return directory === '' ? name : `${directory}/${name}`;
}

/** The directory holding `path` ('' for a file at the top). */
export function parentPath(path: string): string {
  const at = path.lastIndexOf('/');
  return at < 0 ? '' : path.slice(0, at);
}

/** The last segment of `path`, for a tab's short label. */
export function baseName(path: string): string {
  return path.slice(path.lastIndexOf('/') + 1);
}

// The tree, one directory at a time.

/** What opening or expanding an entry does. */
export type EntryAction = 'open' | 'expand' | 'reserved' | 'none';

export interface TreeEntry {
  name: string;
  /** The full path inside the pipeline directory, built only from the listing. */
  path: string;
  kind: SourceFileEntryKind;
  size?: number;
  /** From the agent's answer (#91), never from the path in the page. */
  generated: boolean;
  /** pipeline.yaml at the top, from the agent's answer (#91). */
  reserved: boolean;
  action: EntryAction;
}

/** One directory's listing, as the tree shows it. */
export type DirectoryState =
  | { path: string; status: 'loading'; entries: readonly TreeEntry[] }
  | {
      path: string;
      status: 'loaded';
      entries: readonly TreeEntry[];
      truncated: boolean;
      hiddenCount: number;
    }
  | {
      path: string;
      status: 'failed';
      /** The kind's sentence, in place of the entries. */
      sentence: string;
    };

export const loadingDirectory = (path: string): DirectoryState => ({
  path,
  status: 'loading',
  entries: [],
});

/**
 * The tree's model of one listing the agent answered for `requestedPath`.
 * Entries whose name is not one safe segment are left out, so no path is ever
 * built from them; the rest keep the agent's order, kinds and marks.
 */
export function directoryFromListing(
  listing: SourceFiles,
  requestedPath: string,
): DirectoryState {
  const entries: TreeEntry[] = [];
  for (const entry of listing.entries) {
    const path = joinListed(requestedPath, entry.name);
    if (path === null) continue;
    const action: EntryAction = entry.reserved
      ? 'reserved'
      : entry.kind === 'file'
        ? 'open'
        : entry.kind === 'directory'
          ? 'expand'
          : 'none';
    entries.push({
      name: entry.name,
      path,
      kind: entry.kind,
      ...(entry.kind === 'file' && entry.size !== undefined
        ? { size: entry.size }
        : {}),
      generated: entry.generated,
      reserved: entry.reserved,
      action,
    });
  }
  return {
    path: requestedPath,
    status: 'loaded',
    entries,
    truncated: listing.truncated,
    hiddenCount: listing.hiddenCount,
  };
}

/** A directory that failed to list: the kind's sentence in its place. */
export function failedDirectory(
  path: string,
  failure: SourceFilesError | { problem: RequestProblem },
): DirectoryState {
  return {
    path,
    status: 'failed',
    sentence:
      'problem' in failure
        ? problemWords(failure.problem)
        : listingFailureWords(failure),
  };
}

/** Every entry every loaded directory currently lists, by full path. */
export function listedEntries(
  directories: Readonly<Record<string, DirectoryState>>,
): TreeEntry[] {
  const entries: TreeEntry[] = [];
  for (const directory of Object.values(directories)) {
    if (directory.status === 'loaded') entries.push(...directory.entries);
  }
  return entries;
}

// The tabs.

export interface TabsState {
  /** The open files, in the order they were opened. */
  order: readonly string[];
  active: string | null;
}

export const emptyTabs: TabsState = { order: [], active: null };

/**
 * Opens `path`: a new tab at the end, or a switch to the one already open.
 * `alreadyOpen` says which, so the caller can read the file only for a new
 * tab and read nothing for one already open.
 */
export function openTab(
  tabs: TabsState,
  path: string,
): { tabs: TabsState; alreadyOpen: boolean } {
  if (tabs.order.includes(path)) {
    return { tabs: { ...tabs, active: path }, alreadyOpen: true };
  }
  return {
    tabs: { order: [...tabs.order, path], active: path },
    alreadyOpen: false,
  };
}

/** Makes `path` the active tab, when it is open. */
export function activateTab(tabs: TabsState, path: string): TabsState {
  return tabs.order.includes(path) ? { ...tabs, active: path } : tabs;
}

/**
 * Closes `path`. Focus (the active tab) goes to the tab that took its place,
 * or to the one before it, or to none when it was the only one; closing a
 * tab that is not active leaves focus where it is.
 */
export function closeTab(tabs: TabsState, path: string): TabsState {
  const at = tabs.order.indexOf(path);
  if (at < 0) return tabs;
  const order = tabs.order.filter((open) => open !== path);
  const active =
    tabs.active === path ? (order[at] ?? order[at - 1] ?? null) : tabs.active;
  return { order, active };
}

// What a tab says, from #14's buffer for its path.

/** Everything one tab shows, from its buffer (#14) and the connection. */
export type CodeTabView =
  | { kind: 'loading'; path: string }
  | { kind: 'refused'; path: string; sentence: string }
  | {
      kind: 'editor';
      path: string;
      text: string;
      language: MonacoLanguage;
      generated: boolean;
      missing: boolean;
      unsaved: boolean;
      /** Why Save is disabled, or `null` when it is enabled. */
      saveBlocked: string | null;
      saving: boolean;
      /** The last save's failure, said. */
      notice: string | null;
      /** The last save found the file changed on disk. */
      changedOnDisk: boolean;
    };

/**
 * What the tab for `path` shows. The buffer is #14's, shared with the node
 * naming the same path, so its unsaved state, its save failure and its
 * generated and missing marks are the node's own; only the highlighting is
 * this view's, by extension.
 */
export function codeTabView(
  path: string,
  buffer: SourceBuffer | undefined,
  offline: string | null,
): CodeTabView {
  if (buffer === undefined || buffer.status === 'loading') {
    return { kind: 'loading', path };
  }
  if (buffer.status === 'refused') {
    return {
      kind: 'refused',
      path,
      sentence: sourceRefusalWords[buffer.error.error],
    };
  }
  if (buffer.status === 'problem') {
    return { kind: 'refused', path, sentence: problemWords(buffer.problem) };
  }
  const unsaved = isUnsaved(buffer);
  const failure = buffer.failure;
  return {
    kind: 'editor',
    path,
    text: buffer.text,
    language: languageForPath(path),
    generated: buffer.generated,
    missing: buffer.disk === null,
    unsaved,
    saveBlocked:
      offline !== null
        ? `Save unavailable: ${offline}`
        : buffer.saving
          ? codeWords.saving
          : !unsaved
            ? codeWords.nothingToSave
            : null,
    saving: buffer.saving,
    notice:
      failure === null
        ? null
        : failure.kind === 'changed'
          ? codeWords.changed
          : failure.kind === 'refused'
            ? sourceRefusalWords[failure.error.error]
            : problemWords(failure.problem),
    changedOnDisk: failure?.kind === 'changed',
  };
}
