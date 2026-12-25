// The full-file code view (#15): the opened pipeline directory as a tree,
// read one directory at a time through the code controller (#91), beside the
// open files as tabs, each in Monaco over #14's shared buffer for its path.
//
// Presentational in the established sense: it sends nothing to the agent
// itself. The tree controller owns every listing and the guard on which
// paths may be sent, and the shell's sources controller owns every read and
// write of a file's text; this draws their state, reports clicks, and asks
// through the shell before discarding typed code. A step's own node editor
// and a tab for the same path show the one buffer, so typing in either shows
// in the other.

import './code.css';

import { useEffect, useRef, useState, useSyncExternalStore } from 'react';

import type { ReactNode } from 'react';

import { codeWords } from '../blocks/source-buffer.ts';
import type { SourcesController } from '../shell/sources.ts';

import type { CodeTreeController } from './controller.ts';
import { MonacoEditor } from './MonacoEditor.tsx';
import type { DirectoryState, TreeEntry } from './model.ts';
import { baseName, codeTabView } from './model.ts';
import {
  entryKindWords,
  hiddenCountWords,
  reservedMark,
  treeWords,
} from './words.ts';

export function CodeView(props: {
  tree: CodeTreeController;
  sources: SourcesController;
  /** The connection state's words while a save cannot be sent, else null. */
  offline: string | null;
  /** Asks before the typed code in `path` is discarded; the shell owns it. */
  confirmDiscard: (path: string) => boolean;
  /** Whether the code view is on show now, rather than hidden behind the graph. */
  visible: boolean;
}) {
  const { tree, sources, offline, confirmDiscard, visible } = props;
  const current = useSyncExternalStore(
    tree.subscribe,
    () => tree.current(),
    () => tree.current(),
  );
  const sourceState = useSyncExternalStore(
    sources.subscribe,
    () => sources.current(),
    () => sources.current(),
  );
  const directories = current.directories;
  const tabs = current.tabs;
  const buffers = sourceState.buffers;
  const unsaved = sourceState.unsaved;
  const [reservedPath, setReservedPath] = useState<string | null>(null);

  // The pipeline directory is listed when the view first opens, and no
  // other directory until it is expanded.
  useEffect(() => {
    tree.expand('');
  }, [tree]);

  // A buffer a tab holds that no step names any more, or that was dropped,
  // is read again through the shared buffer, so no tab sits on loading.
  useEffect(() => {
    for (const path of tabs.order) {
      if (buffers[path] === undefined) sources.load([path]);
    }
  }, [sources, tabs.order, buffers]);

  // A save that created its file (the buffer's disk appeared) lists that
  // file's directory again, when the directory is shown, so the tree shows
  // the new file. A save that changed a file lists nothing.
  const wasMissing = useRef<Record<string, boolean>>({});
  useEffect(() => {
    for (const path of tabs.order) {
      const buffer = buffers[path];
      if (buffer?.status !== 'loaded') continue;
      const missing = buffer.disk === null;
      if (wasMissing.current[path] === true && !missing) {
        tree.refreshParentOf(path);
      }
      wasMissing.current[path] = missing;
    }
  }, [tree, tabs.order, buffers]);

  const openEntry = (entry: TreeEntry) => {
    tree.openTab(entry.path);
  };

  const closeTab = (path: string) => {
    const dirty = unsaved.includes(path);
    if (dirty && !confirmDiscard(path)) return;
    tree.closeTab(path, dirty);
  };

  const directoryView = (path: string, depth: number): ReactNode => {
    const directory: DirectoryState | undefined = directories[path];
    if (directory === undefined) return null;
    if (directory.status === 'loading') {
      return (
        <p className="code-tree-message" role="status">
          {treeWords.loading}
        </p>
      );
    }
    if (directory.status === 'failed') {
      return (
        <p className="code-tree-message" role="alert">
          {directory.sentence}
        </p>
      );
    }
    return (
      <>
        <ul className="code-tree-entries">
          {directory.entries.map((entry) => (
            <li key={entry.path} className="code-tree-item">
              <TreeEntryView
                entry={entry}
                expanded={
                  entry.action === 'expand' &&
                  current.expanded.includes(entry.path)
                }
                open={tabs.order.includes(entry.path)}
                onExpand={() => tree.toggle(entry.path)}
                onOpen={() => openEntry(entry)}
                onReserved={() => setReservedPath(entry.path)}
              />
              {entry.action === 'expand' &&
              current.expanded.includes(entry.path)
                ? directoryView(entry.path, depth + 1)
                : null}
            </li>
          ))}
        </ul>
        {directory.truncated ? (
          <p className="code-tree-message">{treeWords.truncated}</p>
        ) : null}
        {directory.hiddenCount > 0 ? (
          <p className="code-tree-message">
            {hiddenCountWords(directory.hiddenCount)}
          </p>
        ) : null}
      </>
    );
  };

  const active = tabs.active;

  return (
    <section className="code-view" aria-label="Code view">
      <div className="code-tree">
        <div className="code-tree-head">
          <h2>{treeWords.heading}</h2>
          <button
            type="button"
            className="code-refresh"
            disabled={offline !== null}
            onClick={() => tree.refresh()}
          >
            {treeWords.refresh}
          </button>
        </div>
        {reservedPath === null ? null : (
          <p className="code-tree-message" role="status">
            <code>{baseName(reservedPath)}</code> is{' '}
            {reservedMark(baseName(reservedPath))}: {treeWords.reserved}
          </p>
        )}
        {directoryView('', 0)}
      </div>
      <div className="code-main">
        <div className="code-tabs" role="tablist" aria-label="Open files">
          {tabs.order.map((path) => (
            <span key={path} className="code-tab">
              <button
                type="button"
                role="tab"
                id={`code-tab-${pathId(path)}`}
                aria-selected={path === active}
                className="code-tab-name"
                onClick={() => tree.activateTab(path)}
              >
                <code title={path}>{baseName(path)}</code>
                {unsaved.includes(path) ? (
                  <span
                    className="code-tab-dirty"
                    role="img"
                    aria-label={codeWords.unsaved}
                    title={codeWords.unsaved}
                  >
                    ●
                  </span>
                ) : null}
              </button>
              <button
                type="button"
                className="code-tab-close"
                aria-label={treeWords.closeTab(path)}
                onClick={() => closeTab(path)}
              >
                ×
              </button>
            </span>
          ))}
        </div>
        {tabs.order.length === 0 ? (
          <p className="code-message">{treeWords.noFileOpen}</p>
        ) : null}
        {tabs.order.map((path) => {
          const view = codeTabView(path, buffers[path], offline);
          const shown = path === active;
          return (
            <div
              key={path}
              className="code-pane"
              role="tabpanel"
              aria-labelledby={`code-tab-${pathId(path)}`}
              hidden={!shown || undefined}
            >
              <p className="code-pane-path">
                <code title={path}>{path}</code>
                {unsaved.includes(path) ? (
                  <span className="code-unsaved">{codeWords.unsaved}</span>
                ) : null}
              </p>
              {view.kind === 'loading' ? (
                <p className="code-message">{codeWords.loading}</p>
              ) : null}
              {view.kind === 'refused' ? (
                <>
                  <p className="code-message" role="alert">
                    {view.sentence}
                  </p>
                  <button
                    type="button"
                    onClick={() => {
                      if (
                        unsaved.includes(path) ? confirmDiscard(path) : true
                      ) {
                        sources.reload(path);
                      }
                    }}
                  >
                    Reload
                  </button>
                </>
              ) : null}
              {view.kind === 'editor' ? (
                <>
                  {view.generated ? (
                    <p className="code-message">{codeWords.generated}</p>
                  ) : null}
                  {view.missing ? (
                    <p className="code-message">{codeWords.missing}</p>
                  ) : null}
                  {view.notice === null ? null : (
                    <p className="code-message" role="alert">
                      {view.notice}
                    </p>
                  )}
                  <MonacoEditor
                    path={path}
                    text={view.text}
                    language={view.language}
                    readOnly={view.generated}
                    visible={visible && shown}
                    label={`Code in ${path}`}
                    onChange={(text) => sources.edit(path, text)}
                    onSave={() => sources.save(path)}
                  />
                  <div className="code-actions">
                    {view.generated ? null : (
                      <button
                        type="button"
                        disabled={view.saveBlocked !== null}
                        aria-describedby={
                          view.saveBlocked === null
                            ? undefined
                            : `code-save-reason-${pathId(path)}`
                        }
                        onClick={() => sources.save(path)}
                      >
                        {view.missing ? 'Create file' : 'Save'}
                      </button>
                    )}
                    <button
                      type="button"
                      disabled={view.saving}
                      onClick={() => {
                        const dirty = unsaved.includes(path);
                        if (dirty && !confirmDiscard(path)) return;
                        sources.reload(path);
                      }}
                    >
                      Reload
                    </button>
                    {view.generated || view.saveBlocked === null ? null : (
                      <span
                        className="code-reason"
                        id={`code-save-reason-${pathId(path)}`}
                      >
                        {view.saveBlocked}
                      </span>
                    )}
                  </div>
                </>
              ) : null}
            </div>
          );
        })}
      </div>
    </section>
  );
}

// The part of a tab or save-reason id that names `path`, made so distinct
// paths never share an id: letters and digits stand for themselves, and
// every other character stands for its code point in hex between hyphens
// (`/` is `-2f-`, `-` is `-2d-`, `.` is `-2e-`), so `src/a.py` and
// `src-a.py` differ. A hyphen in the result can only have come from such
// an encoding — a literal hyphen is encoded itself — so the encoding
// reads back one character at a time. The result holds only letters,
// digits and hyphens, is the same on every render, and is a valid id
// after the prefixes the callers put before it.
function pathId(path: string): string {
  let id = '';
  for (const char of path) {
    id += /[A-Za-z0-9]/.test(char)
      ? char
      : `-${char.codePointAt(0)?.toString(16) ?? ''}-`;
  }
  return id;
}

function TreeEntryView(props: {
  entry: TreeEntry;
  expanded: boolean;
  open: boolean;
  onExpand: () => void;
  onOpen: () => void;
  onReserved: () => void;
}) {
  const { entry, expanded, open } = props;
  const marks = (
    <>
      <span className="code-entry-kind">{entryKindWords[entry.kind]}</span>
      {entry.generated ? (
        <span className="code-entry-mark">{treeWords.generated}</span>
      ) : null}
      {entry.reserved ? (
        <span className="code-entry-mark">{reservedMark(entry.name)}</span>
      ) : null}
      {entry.kind === 'file' && entry.size !== undefined ? (
        <span className="code-entry-size">{entry.size} bytes</span>
      ) : null}
    </>
  );
  if (entry.action === 'expand') {
    return (
      <button
        type="button"
        className="code-entry"
        aria-expanded={expanded}
        onClick={props.onExpand}
      >
        <span className="code-entry-name">{entry.name}</span>
        {marks}
      </button>
    );
  }
  if (entry.action === 'open') {
    return (
      <button
        type="button"
        className="code-entry"
        aria-current={open ? 'true' : undefined}
        onClick={props.onOpen}
      >
        <span className="code-entry-name">{entry.name}</span>
        {marks}
      </button>
    );
  }
  if (entry.action === 'reserved') {
    return (
      <button type="button" className="code-entry" onClick={props.onReserved}>
        <span className="code-entry-name">{entry.name}</span>
        {marks}
      </button>
    );
  }
  return (
    <span className="code-entry code-entry-static">
      <span className="code-entry-name">{entry.name}</span>
      {marks}
    </span>
  );
}
