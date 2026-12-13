// The code view's owning state (#15): every listing request it makes, through
// the one client, for one opened pipeline, apart from React so it is tested in
// Node against the real typed client, as shell/sources.ts and
// review/controller.ts are.
//
//   - One directory at a time, through `listSourceFiles` (#91), and only when
//     a directory is expanded, when the person asks to refresh, or when a
//     save creates a file in a directory already shown. Nothing above the
//     pipeline directory is ever asked for: the root is the pipeline
//     directory itself, and every other path asked for is one a listing
//     currently holds as a directory.
//   - A file may be opened only when a listing currently holds it as a file,
//     or when a custom-code step names it. A name a later listing no longer
//     holds is not openable any more. `onOpen` is where the shell reads such
//     a file, through #14's shared buffer (shell/sources.ts); this owns no
//     second copy of any text.
import type { PipelineLocation } from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';
import type { DirectoryState, TabsState } from './model.ts';
import {
  activateTab,
  closeTab as closeTabModel,
  directoryFromListing,
  emptyTabs,
  failedDirectory,
  listedEntries,
  loadingDirectory,
  openTab as openTabModel,
  parentPath,
} from './model.ts';

export interface CodeTreeState {
  directories: Readonly<Record<string, DirectoryState>>;
  /** The directories the tree shows open, '' for the pipeline directory. */
  expanded: readonly string[];
  /** The paths the pipeline's custom-code steps name (sourcePaths). */
  stepPaths: readonly string[];
  tabs: TabsState;
}

export interface CodeTreeController {
  current: () => CodeTreeState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  /** The pipeline's custom-code paths, as its steps now name them. */
  setStepPaths(paths: readonly string[]): void;
  /** Shows a directory open, listing it if it is not listed yet. */
  expand(path: string): void;
  collapse(path: string): void;
  toggle(path: string): void;
  /** Lists the pipeline directory and every directory shown open, again. */
  refresh(): void;
  /** Lists one directory already listed again; an unlisted one is not. */
  refreshDirectory(path: string): void;
  /** Lists the directory holding `path` again, when it is shown. */
  refreshParentOf(path: string): void;
  /**
   * Whether `path` may be sent to the agent as a file: a listing currently
   * holds it as an openable file, or a step names it.
   */
  mayOpen(path: string): boolean;
  /**
   * Whether `path` may be sent as a directory: the pipeline directory
   * itself, or a directory a listing currently holds.
   */
  mayList(path: string): boolean;
  /**
   * Opens a tab for `path` when `mayOpen` allows it, reading it through
   * `onOpen` only for a tab that is not already open. Returns whether the
   * tab is open afterwards.
   */
  openTab(path: string): boolean;
  activateTab(path: string): void;
  /**
   * Closes a tab. When `discard` is true the caller has asked first, and the
   * buffer's typed text is dropped through `onDiscard`.
   */
  closeTab(path: string, discard: boolean): void;
}

const problemOf = (
  result: Exclude<AgentResult<unknown, never>, { kind: 'ok' | 'error' }>,
): RequestProblem =>
  result.kind === 'failed'
    ? { kind: 'failed', status: result.status }
    : { kind: result.kind };

export function createCodeTreeController(
  client: AgentClient | null,
  location: PipelineLocation,
  onOpen: (path: string) => void = () => undefined,
  onDiscard: (path: string) => void = () => undefined,
): CodeTreeController {
  let state: CodeTreeState = {
    directories: {},
    expanded: [],
    stepPaths: [],
    tabs: emptyTabs,
  };
  let online = false;
  const sequences = new Map<string, number>();
  const listeners = new Set<() => void>();

  const set = (next: Partial<CodeTreeState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  const nextSequence = (path: string) => {
    const n = (sequences.get(path) ?? 0) + 1;
    sequences.set(path, n);
    return n;
  };
  const where = (path: string) => {
    const base =
      location.directory === undefined
        ? { root: location.root }
        : { root: location.root, directory: location.directory };
    return path === '' ? base : { ...base, path };
  };

  const mayList = (path: string): boolean =>
    path === '' ||
    listedEntries(state.directories).some(
      (entry) => entry.action === 'expand' && entry.path === path,
    );
  const mayOpen = (path: string): boolean =>
    state.stepPaths.includes(path) ||
    listedEntries(state.directories).some(
      (entry) => entry.action === 'open' && entry.path === path,
    );

  const requestDirectory = (path: string) => {
    if (client === null || !online) return;
    const n = nextSequence(path);
    set({
      directories: { ...state.directories, [path]: loadingDirectory(path) },
    });
    void client.listSourceFiles(where(path)).then((result) => {
      if (sequences.get(path) !== n) return;
      const directory =
        result.kind === 'ok'
          ? directoryFromListing(result.value, path)
          : result.kind === 'error'
            ? failedDirectory(path, result.error)
            : failedDirectory(path, { problem: problemOf(result) });
      set({ directories: { ...state.directories, [path]: directory } });
    });
  };

  const requestWanted = () => {
    for (const path of state.expanded) {
      if (state.directories[path] === undefined) requestDirectory(path);
    }
  };

  const expand = (path: string) => {
    if (!mayList(path)) return;
    if (!state.expanded.includes(path)) {
      set({ expanded: [...state.expanded, path] });
    }
    const directory = state.directories[path];
    if (directory === undefined) requestDirectory(path);
    else if (directory.status === 'failed') requestDirectory(path);
  };
  const collapse = (path: string) => {
    if (state.expanded.includes(path)) {
      set({ expanded: state.expanded.filter((open) => open !== path) });
    }
  };
  const refreshDirectory = (path: string) => {
    if (state.directories[path]?.status !== 'loaded') return;
    if (!mayList(path)) return;
    requestDirectory(path);
  };

  return {
    current: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setOnline(now) {
      if (now === online) return;
      online = now;
      if (online) {
        requestWanted();
        return;
      }
      // An answer still to come is for a connection that is gone: a listing
      // in flight is dropped, to be asked for again when one is back.
      const directories = { ...state.directories };
      for (const path of Object.keys(directories)) {
        nextSequence(path);
        if (directories[path]?.status === 'loading') delete directories[path];
      }
      set({ directories });
    },
    setStepPaths(paths) {
      const stepPaths = [...new Set(paths)];
      const same =
        stepPaths.length === state.stepPaths.length &&
        stepPaths.every((path, i) => state.stepPaths[i] === path);
      if (!same) set({ stepPaths });
    },
    expand,
    collapse,
    toggle(path) {
      if (state.expanded.includes(path)) collapse(path);
      else expand(path);
    },
    refresh() {
      // The pipeline directory, and every directory shown open that a
      // listing still holds. A directory nothing lists any more is not
      // asked for again.
      const wanted = [
        '',
        ...state.expanded.filter((path) => path !== '' && mayList(path)),
      ];
      // After an expand that never got an answer, the root may not be in
      // expanded yet in a test's first refresh; the root is always shown.
      set({ expanded: wanted });
      for (const path of wanted) requestDirectory(path);
    },
    refreshDirectory,
    refreshParentOf(path) {
      refreshDirectory(parentPath(path));
    },
    mayOpen,
    mayList,
    openTab(path) {
      if (!mayOpen(path)) return false;
      const opened = openTabModel(state.tabs, path);
      set({ tabs: opened.tabs });
      if (!opened.alreadyOpen) onOpen(path);
      return true;
    },
    activateTab(path) {
      const tabs = activateTab(state.tabs, path);
      if (tabs !== state.tabs) set({ tabs });
    },
    closeTab(path, discard) {
      const tabs = closeTabModel(state.tabs, path);
      if (tabs === state.tabs) return;
      set({ tabs });
      if (discard) onDiscard(path);
    },
  };
}
