// The replay stage inspector's owning state (#30). Its input is one of the
// pipeline's saved message sets, by name: the person opens the section,
// chooses a set and presses Run. It reaches the agent only through the
// ReplayAgent it is given (agent.ts, over the one client), never itself.
//
// Run executes the pipeline's own code on this computer, so a replay is sent
// only by run(), which only the Run button calls. Showing the section,
// choosing a set, coming online and reading the list never send one, and
// nothing is chosen for the person, not even a single set.
//
// It holds the last good result across a failed run or a dropped
// connection, replaces it only on an ok answer, and clamps the selection
// and the per-side render caps. Results and messages stay here, in memory:
// never stored, logged or written to the console.

import type {
  MessagesSetSummary,
  ReplayError,
  ReplayResult,
  StoredMessage,
} from '@kpv/schema';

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

/** What reading the pipeline's saved message sets answered. */
export type ReplaySets =
  | { kind: 'ok'; sets: MessagesSetSummary[] }
  | { kind: 'problem'; sentence: string };

/**
 * What one replay answered. `inputs` are the set's messages when the page
 * could tell they are the ones the replay read, else null.
 */
export type ReplayRun =
  | { kind: 'ok'; result: ReplayResult; inputs: StoredMessage[] | null }
  | { kind: 'refused'; error: ReplayError }
  | { kind: 'problem'; sentence: string };

/** How the controller reaches the agent: agent.ts, over the one client. */
export interface ReplayAgent {
  listSets(): Promise<ReplaySets>;
  run(setName: string): Promise<ReplayRun>;
}

export interface ReplayState {
  online: boolean;
  /** Whether the section is shown. */
  open: boolean;
  /** The saved sets by name and count; null until a read answered. */
  sets: MessagesSetSummary[] | null;
  /** Why the last read of the sets failed, while it is shown. */
  setsFailure: string | null;
  /** The set the person chose, or null. */
  setName: string | null;
  /** The last result a run answered (kept across later failures and drops). */
  result: ReplayResult | null;
  /** The set that result came from. */
  resultSet: string | null;
  /** The set's messages for that result, so key and headers match it. */
  inputsForResult: StoredMessage[] | null;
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
  /** Opens the section and reads the sets. */
  show(): void;
  /** Closes the section, keeping everything. */
  hide(): void;
  /** Reads the sets, only while online and open. */
  readSets(): void;
  /** Chooses a set by name; a name not in `sets` is ignored. */
  chooseSet(name: string | null): void;
  /** Sends one replay of the chosen set when runUnavailable is null. */
  run(): void;
  stepStage(delta: 1 | -1): void;
  stepMessage(delta: 1 | -1): void;
  selectStage(index: number): void;
  expand(side: Side): void;
}

type Unavailability = Pick<
  ReplayState,
  'online' | 'running' | 'sets' | 'setName'
>;

/** Why Run cannot send, first match wins, or null when it can. */
const unavailableFor = (state: Unavailability): string | null => {
  if (!state.online) return replayControlWords.offlineReason;
  if (state.running) return replayControlWords.inFlight;
  if (state.sets === null) return replayControlWords.setsNotRead;
  if (state.sets.length === 0) return replayControlWords.noSets;
  if (state.setName === null) return replayControlWords.noneChosen;
  return null;
};

const hasSet = (sets: MessagesSetSummary[] | null, name: string): boolean =>
  sets !== null && sets.some((set) => set.name === name);

export function createReplayController(agent: ReplayAgent): ReplayController {
  const initial = {
    online: false,
    running: false,
    sets: null,
    setName: null,
  };
  let state: ReplayState = {
    ...initial,
    open: false,
    setsFailure: null,
    result: null,
    resultSet: null,
    inputsForResult: null,
    failure: null,
    selection: { message: 0, stage: 0 },
    runUnavailable: unavailableFor(initial),
    renderCap: {},
  };
  // Each read of the sets gets a number; its answer is applied only while
  // it is still the newest, so a later read or a disconnect drops it.
  let readSequence = 0;
  const listeners = new Set<() => void>();
  const set = (next: Partial<ReplayState>) => {
    const merged = { ...state, ...next };
    merged.runUnavailable = unavailableFor(merged);
    state = merged;
    for (const listener of listeners) listener();
  };
  const currentSelection = (): Selection =>
    state.result === null
      ? state.selection
      : clamp(state.result, state.selection);

  const readSets = () => {
    if (!state.online || !state.open) return;
    const n = ++readSequence;
    const apply = (answer: ReplaySets) => {
      if (n !== readSequence) return;
      if (answer.kind === 'ok') {
        set({
          sets: answer.sets,
          setsFailure: null,
          setName:
            state.setName !== null && hasSet(answer.sets, state.setName)
              ? state.setName
              : null,
        });
      } else {
        set({ setsFailure: answer.sentence });
      }
    };
    void Promise.resolve()
      .then(() => agent.listSets())
      .then(apply)
      .catch(() => {
        apply({ kind: 'problem', sentence: replayControlWords.setsThrew });
      });
  };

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
      readSequence++;
      set({ online });
      if (online) readSets();
    },
    show() {
      set({ open: true });
      readSets();
    },
    hide() {
      set({ open: false });
    },
    readSets,
    chooseSet(name) {
      if (name === null) {
        if (state.setName !== null) set({ setName: null });
        return;
      }
      if (!hasSet(state.sets, name) || name === state.setName) return;
      set({ setName: name });
    },
    run() {
      const name = state.setName;
      if (state.runUnavailable !== null || name === null) return;
      set({ running: true, failure: null });
      // A run's answer is kept even when the connection dropped meanwhile:
      // it is still the result of the run that was sent.
      const finish = (outcome: ReplayRun) => {
        if (outcome.kind === 'ok') {
          set({
            running: false,
            result: outcome.result,
            resultSet: name,
            inputsForResult: outcome.inputs,
            selection: initialSelection(outcome.result),
            renderCap: {},
            failure: null,
          });
        } else if (outcome.kind === 'refused') {
          set({ running: false, failure: replayErrorSentence(outcome.error) });
          // notFound also means the set is not there any more.
          if (outcome.error.error === 'notFound') readSets();
        } else {
          set({ running: false, failure: outcome.sentence });
        }
      };
      void Promise.resolve()
        .then(() => agent.run(name))
        .then(finish)
        .catch(() => {
          set({ running: false, failure: replayControlWords.runThrew });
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
