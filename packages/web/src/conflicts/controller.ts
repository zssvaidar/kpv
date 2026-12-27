// The conflict page's owning state (#44): every request it makes, through the
// one client, for one opened pipeline. It mirrors the review controller
// (#43): it reads the report when it is asked to (on becoming online, on
// show, on Check again, and after a refused or unanswered resolve), and sends
// a resolve only when the person chooses a version in the panel, one stage at
// a time. It sends nothing while offline or busy.
//
// "The graph" in a report is the version the agent holds for this session,
// not the graph drawn from pipeline.yaml: a resolve writes no project file.
//
// A refused apply, save or import edit (#43, #78, #97) carries the report it
// was refused on; `refusedBy` shows that report as it is, sending nothing.
// After a resolve that answered, or got no usable answer, it tells its owner
// (`onResolved`): in an import a resolve stages a new text, so the import's
// graph and review are read again (import/editing.ts).

import type {
  ConflictChoice,
  ConflictError,
  ConflictReport,
  PipelineLocation,
} from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';

/** One stage's choice, as the panel sends it. */
export interface ConflictTarget {
  path: string;
  blockId: string;
  choice: ConflictChoice;
}

/** What the agent refused because of a conflict. */
export type RefusedAction = 'apply' | 'save' | 'edit';

export interface ConflictsState {
  online: boolean;
  /** Whether the panel is shown. */
  open: boolean;
  loading: boolean;
  report: ConflictReport | null;
  /** Why the last read got no report. */
  readFailure: ConflictError | null;
  /** A request that got no usable answer. */
  problem: RequestProblem | null;
  /** The resolve still unanswered. */
  busy: ConflictTarget | null;
  /** The last resolve the agent refused, and why. */
  failure: ConflictError | null;
  /** The last resolve the agent answered with a report. */
  resolved: ConflictTarget | null;
  /**
   * The apply, save or import edit the conflict gate refused, while it
   * still blocks.
   */
  refused: RefusedAction | null;
}

export interface ConflictsController {
  current: () => ConflictsState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  /** Reads the report again; nothing while a resolve is running. */
  load(): void;
  show(): void;
  hide(): void;
  /**
   * Shows the report a refused apply, save or import edit came with. Sends
   * nothing; the same report object twice is one refusal.
   */
  refusedBy(action: RefusedAction, report: ConflictReport): void;
  /** Resolves one stage; the caller has asked first where it must. */
  resolve(path: string, blockId: string, choice: ConflictChoice): void;
}

const problemOf = (
  result: Exclude<
    AgentResult<unknown, ConflictError>,
    { kind: 'ok' | 'error' }
  >,
): RequestProblem =>
  result.kind === 'failed'
    ? { kind: 'failed', status: result.status }
    : { kind: result.kind };

export function createConflictsController(
  client: AgentClient | null,
  location: PipelineLocation,
  onResolved: () => void = () => undefined,
): ConflictsController {
  let state: ConflictsState = {
    online: false,
    open: false,
    loading: false,
    report: null,
    readFailure: null,
    problem: null,
    busy: null,
    failure: null,
    resolved: null,
    refused: null,
  };
  // Every read, resolve, refusal and connection change raises it; an answer
  // is applied only while it is still the one its request took.
  let sequence = 0;
  let lastRefusal: ConflictReport | null = null;
  const listeners = new Set<() => void>();
  const set = (next: Partial<ConflictsState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  const where = (): PipelineLocation =>
    location.directory === undefined
      ? { root: location.root }
      : { root: location.root, directory: location.directory };

  const load = () => {
    if (client === null || !state.online || state.busy !== null) return;
    const n = ++sequence;
    set({ loading: true });
    void client.queryConflicts(where()).then((result) => {
      if (n !== sequence) return;
      if (result.kind === 'ok') {
        set({
          loading: false,
          report: result.value,
          readFailure: null,
          problem: null,
          refused: result.value.blocked ? state.refused : null,
        });
      } else if (result.kind === 'error') {
        set({
          loading: false,
          report: null,
          readFailure: result.error,
          problem: null,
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
      set({ online, loading: false, busy: null });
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
    refusedBy(action, report) {
      if (report === lastRefusal) return;
      lastRefusal = report;
      sequence++;
      set({
        open: true,
        loading: false,
        busy: null,
        report,
        refused: action,
        readFailure: null,
        problem: null,
      });
    },
    resolve(path, blockId, choice) {
      if (client === null || !state.online || state.busy !== null) return;
      const n = ++sequence;
      const target: ConflictTarget = { path, blockId, choice };
      set({
        loading: false,
        busy: target,
        failure: null,
        problem: null,
        resolved: null,
      });
      const request = {
        ...where(),
        resolutions: [target] as [ConflictTarget],
      };
      void client.resolveConflicts(request).then((result) => {
        if (n !== sequence) return;
        if (result.kind === 'ok') {
          const report = result.value.report;
          set({
            busy: null,
            report,
            readFailure: null,
            resolved: target,
            refused: report.blocked ? state.refused : null,
          });
          onResolved();
          return;
        }
        if (result.kind === 'error') {
          set({ busy: null, failure: result.error });
          load();
        } else {
          // The resolve may have been applied: the report says what is true.
          set({ busy: null, problem: problemOf(result) });
          load();
          onResolved();
        }
      });
    },
  };
}
