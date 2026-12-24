// The replay stage inspector's owning state (#30, slice 1): injected inputs
// only — it never reaches the agent itself. Slice 2 supplies the runner
// through client.ts's replay method (#29's route) and drives setOnline from
// the connection monitor. It holds the last good result across a failed run
// or a dropped connection, replaces it only on a 200 result, and clamps the
// selection and the per-side render caps.

import type { ReplayError, ReplayMessage, ReplayResult } from '@kpv/schema';

import { RENDER_LINES } from './diff.ts';
import {
  clamp,
  expandedCap,
  initialSelection,
  renderCapKey,
  selectStage as selectStageOf,
  stepMessage as stepMessageOf,
  stepStage as stepStageOf,
  type Selection,
  type Side,
} from './selection.ts';
import { replayControlWords, replayErrorSentence } from './words.ts';

export type ReplayRun =
  | { kind: 'ok'; result: ReplayResult }
  | { kind: 'refused'; error: ReplayError }
  | { kind: 'problem'; sentence: string };

/**
 * How the controller asks for a replay. Slice 2 implements this through the
 * typed client's replay request; the controller itself never fetches. Inputs
 * are the request's messages, in order, held by the host surface.
 */
export type ReplayRunner = (inputs: ReplayMessage[]) => Promise<ReplayRun>;

export interface ReplayState {
  online: boolean;
  /** The messages the host has supplied for the next run (empty by default). */
  inputs: ReplayMessage[];
  /** A name for the supplied input set, when the host has one. */
  setName: string | null;
  /** The last result a run answered (kept across later failures and drops). */
  result: ReplayResult | null;
  /** The inputs sent with that result, so key and headers match it. */
  inputsForResult: ReplayMessage[];
  running: boolean;
  /** The last refused or failed run's sentence, while it is shown. */
  failure: string | null;
  selection: Selection;
  /** Why Run is unavailable, or null when it may send. */
  runUnavailable: string | null;
  /** Render caps by renderCapKey(selection, side). */
  renderCap: Record<string, number>;
}

export interface ReplayController {
  current: () => ReplayState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  setInputs(inputs: ReplayMessage[], setName?: string | null): void;
  run(): void;
  stepStage(delta: 1 | -1): void;
  stepMessage(delta: 1 | -1): void;
  selectStage(index: number): void;
  expand(side: Side): void;
}

const unavailableFor = (
  online: boolean,
  inputs: ReplayMessage[],
  running: boolean,
): string | null => {
  if (!online) return replayControlWords.offlineReason;
  if (inputs.length === 0) return replayControlWords.noInputs;
  if (running) return replayControlWords.inFlight;
  return null;
};

export type ReplayControllerOptions = {
  inputs?: ReplayMessage[];
  setName?: string | null;
  /** Defaults to true; slice 2's shell pushes the monitor's state with setOnline. */
  online?: boolean;
};

export function createReplayController(
  runReplay: ReplayRunner,
  options?: ReplayControllerOptions,
): ReplayController {
  const initialInputs = options?.inputs ?? [];
  const initialOnline = options?.online ?? true;
  let state: ReplayState = {
    online: initialOnline,
    inputs: initialInputs,
    setName: options?.setName ?? null,
    result: null,
    inputsForResult: [],
    running: false,
    failure: null,
    selection: { message: 0, stage: 0 },
    runUnavailable: unavailableFor(initialOnline, initialInputs, false),
    renderCap: {},
  };
  const listeners = new Set<() => void>();
  const set = (next: Partial<ReplayState>) => {
    const merged = { ...state, ...next };
    merged.runUnavailable = unavailableFor(
      merged.online,
      merged.inputs,
      merged.running,
    );
    state = merged;
    for (const listener of listeners) listener();
  };
  const currentSelection = (): Selection =>
    state.result === null
      ? state.selection
      : clamp(state.result, state.selection);

  return {
    current: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    setOnline(online) {
      if (online === state.online) return;
      set({ online });
    },
    setInputs(inputs, setName) {
      set({
        inputs,
        setName: setName === undefined ? state.setName : setName,
      });
    },
    run() {
      if (state.running || !state.online || state.inputs.length === 0) {
        return;
      }
      const sent = [...state.inputs];
      set({ running: true, failure: null });
      const finish = (outcome: ReplayRun) => {
        if (outcome.kind === 'ok') {
          set({
            running: false,
            result: outcome.result,
            inputsForResult: sent,
            selection: initialSelection(outcome.result),
            renderCap: {},
            failure: null,
          });
        } else if (outcome.kind === 'refused') {
          set({ running: false, failure: replayErrorSentence(outcome.error) });
        } else {
          set({ running: false, failure: outcome.sentence });
        }
      };
      void Promise.resolve()
        .then(() => runReplay(sent))
        .then(finish)
        .catch(() => {
          set({
            running: false,
            failure: 'The replay request failed before an answer arrived.',
          });
        });
    },
    stepStage(delta) {
      const result = state.result;
      if (result === null) return;
      set({ selection: stepStageOf(result, state.selection, delta) });
    },
    stepMessage(delta) {
      const result = state.result;
      if (result === null) return;
      set({ selection: stepMessageOf(result, state.selection, delta) });
    },
    selectStage(index) {
      const result = state.result;
      if (result === null) return;
      set({ selection: selectStageOf(result, state.selection, index) });
    },
    expand(side) {
      const key = renderCapKey(currentSelection(), side);
      const cap = state.renderCap[key] ?? RENDER_LINES;
      const next = expandedCap(cap);
      if (next === cap) return;
      set({ renderCap: { ...state.renderCap, [key]: next } });
    },
  };
}
