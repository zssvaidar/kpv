// One tab's Monaco editor (#15). Controlled like the in-node CodeMirror
// editor (#14): it shows the text it is handed — #14's shared buffer for the
// path — and reports each change up, and whoever owns the text (the shell's
// sources controller) hands the change back in. A change that came in from
// elsewhere (typed in the node naming the same file, or read again) is
// applied as one edit, so this editor's own history survives it as far as
// Monaco allows.
//
// Created in an effect, and only once Monaco itself has loaded through a
// dynamic import (code/monaco.ts), so rendering to a string gives only the
// empty host and the graph's first load carries none of Monaco. The editor
// stays mounted while its tab and the code view are hidden, which is what
// keeps its cursor, scroll and undo history across a switch back to the
// graph; `visible` only asks it to re-layout when it is shown again.

import { useEffect, useRef } from 'react';

import type { Monaco } from './monaco.ts';
import type { MonacoLanguage } from './model.ts';

export function MonacoEditor(props: {
  path: string;
  text: string;
  language: MonacoLanguage;
  readOnly: boolean;
  /** Whether the code view and this tab are on show now. */
  visible: boolean;
  /** The editor's accessible name. */
  label: string;
  onChange: (text: string) => void;
  onSave: () => void;
}) {
  const { path, text, language, readOnly, visible, label, onChange, onSave } =
    props;
  const host = useRef<HTMLDivElement>(null);
  const editor = useRef<ReturnType<Monaco['editor']['create']> | null>(null);
  const model = useRef<ReturnType<Monaco['editor']['createModel']> | null>(
    null,
  );
  const monacoRef = useRef<Monaco | null>(null);
  const applying = useRef(false);
  const report = useRef(onChange);
  const save = useRef(onSave);
  const initial = useRef({ text, language, readOnly, label });
  // What the props say now, for the moment Monaco finishes loading: the
  // editor is made with the mount-time text, and anything handed in while
  // the import was in flight is applied to it when it lands.
  const latest = useRef({ text, language, readOnly, label });
  latest.current = { text, language, readOnly, label };

  useEffect(() => {
    report.current = onChange;
  }, [onChange]);
  useEffect(() => {
    save.current = onSave;
  }, [onSave]);

  useEffect(() => {
    const parent = host.current;
    if (parent === null) return;
    let disposed = false;
    let subscription: { dispose(): void } | null = null;
    let themeListener: (() => void) | null = null;
    const first = initial.current;
    void import('./monaco.ts')
      .then((loadedModule) => loadedModule.loadMonaco())
      .then((monaco) => {
        if (disposed || host.current === null) return;
        monacoRef.current = monaco;
        const uri = monaco.Uri.from({
          scheme: 'kpv',
          path: `/${path.split('/').map(encodeURIComponent).join('/')}`,
        });
        const createdModel = monaco.editor.createModel(
          first.text,
          first.language,
          uri,
        );
        model.current = createdModel;
        const dark = window.matchMedia('(prefers-color-scheme: dark)');
        const theme = () => (dark.matches ? 'vs-dark' : 'vs');
        const created = monaco.editor.create(parent, {
          model: createdModel,
          theme: theme(),
          readOnly: first.readOnly,
          automaticLayout: true,
          minimap: { enabled: false },
          scrollBeyondLastLine: false,
          ariaLabel: first.label,
        });
        editor.current = created;
        const now = latest.current;
        if (createdModel.getValue() !== now.text) {
          createdModel.pushEditOperations(
            [],
            [
              {
                range: createdModel.getFullModelRange(),
                text: now.text,
                forceMoveMarkers: true,
              },
            ],
            () => null,
          );
        }
        if (createdModel.getLanguageId() !== now.language) {
          monaco.editor.setModelLanguage(createdModel, now.language);
        }
        if (now.readOnly !== first.readOnly) {
          created.updateOptions({ readOnly: now.readOnly });
        }
        const onTheme = () => {
          monaco.editor.setTheme(theme());
        };
        dark.addEventListener('change', onTheme);
        themeListener = () => dark.removeEventListener('change', onTheme);
        subscription = createdModel.onDidChangeContent(() => {
          if (applying.current) return;
          report.current(createdModel.getValue());
        });
        created.addCommand(
          monaco.KeyMod.CtrlCmd | monaco.KeyCode.KeyS,
          () => {
            save.current();
          },
          '',
        );
      });
    return () => {
      disposed = true;
      themeListener?.();
      subscription?.dispose();
      editor.current?.dispose();
      editor.current = null;
      model.current?.dispose();
      model.current = null;
    };
  }, [path]);

  // Text typed elsewhere, or read again: one edit, reported to no one.
  useEffect(() => {
    const current = model.current;
    if (current === null || current.getValue() === text) return;
    applying.current = true;
    try {
      current.pushEditOperations(
        [],
        [{ range: current.getFullModelRange(), text, forceMoveMarkers: true }],
        () => null,
      );
    } finally {
      applying.current = false;
    }
  }, [text]);

  useEffect(() => {
    const monaco = monacoRef.current;
    const current = model.current;
    if (monaco === null || current === null) return;
    if (current.getLanguageId() !== language) {
      monaco.editor.setModelLanguage(current, language);
    }
  }, [language]);

  useEffect(() => {
    editor.current?.updateOptions({ readOnly });
  }, [readOnly]);

  useEffect(() => {
    if (visible) editor.current?.layout();
  }, [visible]);

  return (
    <div
      ref={host}
      className="monaco-host"
      data-language={language}
      data-readonly={readOnly ? '' : undefined}
      onKeyDown={(event) => {
        // The platform save shortcut is this editor's, never the browser's
        // save dialog. Monaco binds it too once loaded; this covers the
        // moments before, and a second call saves nothing twice, because
        // the shell's save is already in flight or already saved.
        if (
          (event.ctrlKey || event.metaKey) &&
          event.key.toLowerCase() === 's'
        ) {
          event.preventDefault();
          save.current();
        }
      }}
    />
  );
}
