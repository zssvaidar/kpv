// The import flow's state and every request it makes (#96, slice C), apart
// from React, so it is tested in Node against the real typed client.
//
//   - The importable directories are read again on every refresh and on
//     every return to the list, the way the agent reads the disk again on
//     every call. The latest read wins.
//   - Importing a directory is three steps and two requests: the person
//     asks for a directory, which sends the detection; the detection's
//     candidates are shown ranked with their reasons and nothing is chosen
//     (`chosen` starts null, even when there is one candidate); choosing
//     one and confirming asks for that entry point's graph
//     (`POST /api/imports/graph`, #97). A detection whose outcome is not
//     `found` stops there with its own sentence and offers no choice.
//   - The graph is drawn from the text the import's working copy stages
//     for the entry point when one is staged, else from the project's own
//     text, and says which. The page keeps no model of its own: leaving
//     drops it, and starting the same import again re-detects, re-chooses
//     and asks for the graph again, which shows what is staged. No
//     pipeline.yaml is created.
//   - The answer's `pipeline` is parsed with the generated mapped-pipeline
//     schema before anything is drawn, as an opened pipeline's document is
//     parsed with the pipeline schema; one that fails is refused here and
//     nothing is drawn.
//   - A request that is rejected, unanswered or not understood is a
//     connection problem, said in #8's words, not an import error.
//   - Every request this sends reads: a listing, a detection and a graph.
//     Editing a drawn import, which stages and never writes the project,
//     is editing.ts's.

import type {
  ImportAnswer,
  ImportCandidate,
  ImportDetection,
  ImportEditError,
  ImportError,
  ImportGraph,
  ImportLanguage,
  ImportableList,
  MappedPipeline,
  PipelineLocation,
} from '@kpv/schema';
import { mappedPipelineSchema } from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';

/**
 * An imported pipeline, as the graph first draws it: the graph answer as it
 * came (its `pipeline` unparsed, which is what an edit's settings are built
 * from) and its pipeline parsed, which is what is drawn.
 */
export interface ImportedPipeline {
  location: PipelineLocation;
  entryPoint: string;
  language: ImportLanguage;
  pipeline: MappedPipeline;
  graph: ImportGraph;
}

/** Why an import did not happen. */
export type ImportFailure =
  /** The agent's own answer: too large, not text, could not be parsed... */
  | { kind: 'error'; error: ImportEditError }
  /** The agent sent a mapped pipeline the page's schema check refused. */
  | { kind: 'invalid' }
  /** The request itself: rejected, unanswered or not understood. */
  | { kind: 'problem'; problem: RequestProblem };

/** What the flow is doing for the directory being imported. */
export interface ImportFlowState {
  location: PipelineLocation;
  /** A detection is in flight. */
  detecting: boolean;
  /** The detection as it came back, `null` until it does. */
  detection: ImportDetection | null;
  /**
   * The candidate's path the person chose. Never set by an answer, however
   * few candidates it holds: nothing is chosen silently.
   */
  chosen: string | null;
  /** An import is in flight. */
  importing: boolean;
  /** Why the detection or the import did not happen. */
  failure: ImportFailure | null;
}

export interface ImportState {
  /** Whether the page has a session with the agent at all. */
  session: boolean;
  online: boolean;
  /** The last importable listing, `null` before the first. */
  list: ImportableList | null;
  /** A listing is in flight. */
  loading: boolean;
  /** The last listing's typed error, until one succeeds. */
  listError: ImportError | null;
  /** The last listing's connection problem, until one succeeds. */
  problem: RequestProblem | null;
  /** The directory being imported, with what the flow knows about it. */
  flow: ImportFlowState | null;
  /** The drawn import, `null` while nothing is drawn. */
  imported: ImportedPipeline | null;
}

export interface ImportActions {
  /** Reads the importable directories again. */
  refresh(): void;
  /** Starts the flow for one importable directory: sends the detection. */
  start(location: PipelineLocation): void;
  /** Chooses one candidate by its path; nothing is sent yet. */
  choose(path: string): void;
  /** Imports the chosen candidate. Sends nothing until one is chosen. */
  confirm(): void;
  /** Leaves the flow and whatever was drawn, keeping nothing. */
  cancel(): void;
}

export interface ImportController extends ImportActions {
  current: () => ImportState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
}

function problemOf<T, E>(result: AgentResult<T, E>): RequestProblem | null {
  switch (result.kind) {
    case 'rejected':
    case 'unreachable':
      return { kind: result.kind };
    case 'failed':
      return { kind: 'failed', status: result.status };
    default:
      return null;
  }
}

/** Whether two locations are the same directory. */
export const sameDirectory = (a: PipelineLocation, b: PipelineLocation) =>
  a.root === b.root && a.directory === b.directory;

/**
 * The importable directories of one root, as the listing holds them. A root
 * the listing does not hold, or one that is unavailable, has none: the
 * pipeline list then offers no import there.
 */
export function importableIn(
  list: ImportableList | null,
  root: string,
): PipelineLocation[] {
  const found = list?.roots.find((entry) => entry.path === root);
  if (found === undefined || !found.available) return [];
  return found.directories.map((directory) =>
    directory.directory === undefined
      ? { root }
      : { root, directory: directory.directory },
  );
}

/**
 * The candidates to offer, which is the detection's own ranking, unchanged.
 * Nothing is reordered and nothing is marked as the one to take.
 */
export function offeredCandidates(
  detection: ImportDetection | null,
): ImportCandidate[] {
  if (detection === null || detection.outcome !== 'found') return [];
  return detection.candidates;
}

/**
 * The mapped pipeline an answer carries, once the page's schema check
 * accepts it; `null` when it does not, which is drawn as a refusal rather
 * than as a graph.
 */
export function checkMapped(
  answer: ImportAnswer | ImportGraph,
): MappedPipeline | null {
  const parsed = mappedPipelineSchema.safeParse(answer.pipeline);
  return parsed.success ? (parsed.data as MappedPipeline) : null;
}

export function createImportController(
  client: AgentClient | null,
): ImportController {
  let state: ImportState = {
    session: client !== null,
    online: false,
    list: null,
    loading: false,
    listError: null,
    problem: null,
    flow: null,
    imported: null,
  };
  const listeners = new Set<() => void>();
  const set = (next: Partial<ImportState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  const setFlow = (next: Partial<ImportFlowState>) => {
    if (state.flow === null) return;
    set({ flow: { ...state.flow, ...next } });
  };
  let readSequence = 0;
  let flowSequence = 0;

  const refresh = () => {
    if (client === null || !state.online) return;
    const sequence = ++readSequence;
    set({ loading: true });
    void client.listImportable().then((result) => {
      if (sequence !== readSequence) return;
      if (result.kind === 'ok') {
        set({
          loading: false,
          list: result.value,
          listError: null,
          problem: null,
        });
      } else if (result.kind === 'error') {
        set({ loading: false, listError: result.error, problem: null });
      } else {
        set({ loading: false, problem: problemOf(result) });
      }
    });
  };

  const failureOf = <T>(
    result: Exclude<
      AgentResult<T, ImportError | ImportEditError>,
      { kind: 'ok' }
    >,
  ): ImportFailure => {
    if (result.kind === 'error') return { kind: 'error', error: result.error };
    const problem = problemOf(result) ?? { kind: 'unreachable' as const };
    return { kind: 'problem', problem };
  };

  return {
    current: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setOnline(online) {
      if (online === state.online) return;
      set({ online });
      if (online) refresh();
      else {
        readSequence++;
        flowSequence++;
        set({ loading: false });
        setFlow({ detecting: false, importing: false });
      }
    },
    refresh,
    start(location) {
      if (client === null || !state.online) return;
      const sequence = ++flowSequence;
      set({
        imported: null,
        flow: {
          location,
          detecting: true,
          detection: null,
          chosen: null,
          importing: false,
          failure: null,
        },
      });
      void client.detectImport(location).then((result) => {
        if (sequence !== flowSequence) return;
        if (result.kind === 'ok') {
          // The ranking is not a choice: `chosen` stays null, with one
          // candidate as with several.
          setFlow({ detecting: false, detection: result.value, chosen: null });
          return;
        }
        setFlow({ detecting: false, failure: failureOf(result) });
      });
    },
    choose(path) {
      const flow = state.flow;
      if (flow === null || flow.importing) return;
      const offered = offeredCandidates(flow.detection);
      if (!offered.some((candidate) => candidate.path === path)) return;
      setFlow({ chosen: path, failure: null });
    },
    confirm() {
      const flow = state.flow;
      if (client === null || !state.online || flow === null) return;
      if (flow.importing || flow.chosen === null) return;
      const entryPoint = flow.chosen;
      const sequence = ++flowSequence;
      setFlow({ importing: true, failure: null });
      void client
        .importGraph({ ...flow.location, entryPoint })
        .then((result) => {
          if (sequence !== flowSequence) return;
          if (result.kind !== 'ok') {
            setFlow({ importing: false, failure: failureOf(result) });
            return;
          }
          const mapped = checkMapped(result.value);
          if (mapped === null) {
            setFlow({ importing: false, failure: { kind: 'invalid' } });
            return;
          }
          setFlow({ importing: false, failure: null });
          set({
            imported: {
              location: flow.location,
              entryPoint: result.value.entryPoint,
              language: result.value.language,
              pipeline: mapped,
              graph: result.value,
            },
          });
        });
    },
    cancel() {
      flowSequence++;
      set({ flow: null, imported: null });
      refresh();
    },
  };
}
