// Monaco, loaded once, only when the code view first needs an editor
// (#15): this module is imported dynamically from MonacoEditor.tsx's effect,
// so Vite puts `monaco-editor` and its workers in their own chunk, the
// graph's first load carries none of it, and rendering to a string (which
// runs no effect) never touches it. Monaco's own loader is not used, so the
// page loads nothing from a CDN: the editor and the workers it asks for are
// bundled by Vite from the `monaco-editor` package.
//
// Its built-in TypeScript, JavaScript and JSON diagnostics are off here, so a
// file shows no squiggles for imports or types the browser cannot see;
// checking code is #36.

import editorWorker from 'monaco-editor/esm/vs/editor/editor.worker?worker';
import jsonWorker from 'monaco-editor/esm/vs/language/json/json.worker?worker';
import tsWorker from 'monaco-editor/esm/vs/language/typescript/ts.worker?worker';

export type Monaco = typeof import('monaco-editor');

let loaded: Promise<Monaco> | null = null;

function setUp(monaco: Monaco): Monaco {
  const environment = globalThis as {
    MonacoEnvironment?: {
      getWorker: (workerId: string, label: string) => Worker;
    };
  };
  environment.MonacoEnvironment = {
    getWorker(workerId, label) {
      void workerId;
      if (label === 'json') return new jsonWorker();
      if (label === 'typescript' || label === 'javascript') {
        return new tsWorker();
      }
      return new editorWorker();
    },
  };
  monaco.typescript.typescriptDefaults.setDiagnosticsOptions({
    noSemanticValidation: true,
    noSyntaxValidation: true,
  });
  monaco.typescript.javascriptDefaults.setDiagnosticsOptions({
    noSemanticValidation: true,
    noSyntaxValidation: true,
  });
  monaco.json.jsonDefaults.setDiagnosticsOptions({
    validate: false,
  });
  return monaco;
}

/** Monaco itself, asked for by the first editor that mounts. */
export function loadMonaco(): Promise<Monaco> {
  if (loaded === null) {
    loaded = import('monaco-editor').then(setUp);
  }
  return loaded;
}
