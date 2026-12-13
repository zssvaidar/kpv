// The generated-files view's owning state (#70, slice 3): every request it
// makes, through the one client, for one opened pipeline. It mirrors the
// review controller (#43): it reads the preview when it is asked to (on
// becoming online, on show, and after a 200 report or a changed/invalid
// resolve answer), and sends a resolve only when the person submits from
// the panel. It sends nothing while offline or busy.

import type {
  GeneratedError,
  GeneratedPreview,
  GeneratedReport,
  PipelineLocation,
} from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';
import {
  pruneChoices,
  selectedChoices,
  toggledChoice,
  type ChoiceSelections,
} from './choices.ts';
import type { GeneratedPreviewFile } from '@kpv/schema';

export interface GeneratedState {
  online: boolean;
  /** Whether the panel is shown. */
  open: boolean;
  loading: boolean;
  preview: GeneratedPreview | null;
  /** Why the last read got no preview. */
  readFailure: GeneratedError | null;
  /** A request that got no usable answer. */
  problem: RequestProblem | null;
  busy: boolean;
  /** The person's discard/delete selections, by path; keep is omission. */
  choices: ChoiceSelections;
  /** The last resolve the agent refused, and why. */
  failure: GeneratedError | null;
  /** The last resolve's report, while it is shown. */
  report: GeneratedReport | null;
}

export interface GeneratedController {
  current: () => GeneratedState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  /** Reads the preview again. */
  load(): void;
  show(): void;
  hide(): void;
  /** Toggles one file's selection; sends nothing. */
  toggle(file: GeneratedPreviewFile): void;
  /** Sends the held selections against the preview they came from. */
  submit(): void;
}

const problemOf = (
  result: Exclude<
    AgentResult<unknown, GeneratedError>,
    { kind: 'ok' | 'error' }
  >,
): RequestProblem =>
  result.kind === 'failed'
    ? { kind: 'failed', status: result.status }
    : { kind: result.kind };

export function createGeneratedController(
  client: AgentClient | null,
  location: PipelineLocation,
): GeneratedController {
  let state: GeneratedState = {
    online: false,
    open: false,
    loading: false,
    preview: null,
    readFailure: null,
    problem: null,
    busy: false,
    choices: {},
    failure: null,
    report: null,
  };
  let sequence = 0;
  const listeners = new Set<() => void>();
  const set = (next: Partial<GeneratedState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  const where = (): PipelineLocation =>
    location.directory === undefined
      ? { root: location.root }
      : { root: location.root, directory: location.directory };

  const load = () => {
    if (client === null || !state.online) return;
    const n = ++sequence;
    set({ loading: true });
    void client.previewGenerated(where()).then((result) => {
      if (n !== sequence) return;
      if (result.kind === 'ok') {
        set({
          loading: false,
          preview: result.value,
          readFailure: null,
          problem: null,
          choices: pruneChoices(state.choices, result.value),
        });
      } else if (result.kind === 'error') {
        set({
          loading: false,
          preview: null,
          readFailure: result.error,
          problem: null,
          choices: {},
        });
      } else {
        set({ loading: false, problem: problemOf(result) });
      }
    });
  };

  return {
    current: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setOnline(online) {
      if (online === state.online) return;
      sequence++;
      set({ online, loading: false, busy: false });
      if (online) load();
    },
    load,
    show() {
      set({ open: true });
      load();
    },
    hide() {
      set({ open: false });
    },
    toggle(file) {
      set({ choices: toggledChoice(state.choices, file) });
    },
    submit() {
      if (client === null || !state.online || state.busy) return;
      const preview = state.preview;
      if (preview === null) return;
      const pipelineSha256 = preview.pipelineSha256;
      const choices = selectedChoices(preview, state.choices);
      const request =
        location.directory === undefined
          ? { root: location.root, pipelineSha256, choices }
          : {
              root: location.root,
              directory: location.directory,
              pipelineSha256,
              choices,
            };
      set({ busy: true, failure: null, problem: null, report: null });
      void client.resolveGenerated(request).then((result) => {
        if (result.kind === 'ok') {
          set({ busy: false, report: result.value, choices: {} });
          load();
        } else if (result.kind === 'error') {
          set({ busy: false, failure: result.error });
          if (result.error.error === 'changed') {
            set({ choices: {} });
            load();
          } else if (result.error.error === 'invalid') {
            load();
          }
        } else {
          set({ busy: false, problem: problemOf(result) });
        }
      });
    },
  };
}
