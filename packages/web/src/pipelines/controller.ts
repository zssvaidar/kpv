// The pipeline list's state and every request it makes (#48), apart from
// React, so it is tested in Node against the real typed client.
//
//   - The list is read again on every refresh, and on every return to the
//     list screen, the way the agent reads the disk again on every call.
//     The latest read wins: an answer is applied only if no read was started
//     after it.
//   - Opening an entry sends only its root and directory, as the list gave
//     them. The answer's pipeline is parsed with schemaIssues (graph/edit.ts)
//     before anything is drawn; a document that fails there is shown as
//     unreadable with its problems, never drawn. The pipeline that is drawn
//     is the document as the agent sent it, not the parse output, so no
//     default is filled in.
//   - A request that is rejected, unanswered or not understood is a
//     connection problem, said in #8's words, and not a list error.
//   - Saving an opened pipeline (#78) sends the pipeline the graph has now
//     and the hash the open, or the last save, answered, so a pipeline.yaml
//     changed on disk since it was opened is never written over. What was
//     written becomes the baseline unsaved edits are judged against
//     (`saved`), which is the pipeline that was sent, not the one the graph
//     holds when the answer arrives: an edit made while the save was in
//     flight stays unsaved.

import type {
  ConflictError,
  ConflictReport,
  EnvTracking,
  Pipeline,
  PipelineDocument,
  PipelineList,
  PipelineLocation,
  PipelineProblem,
  PipelinesError,
} from '@kpv/schema';

import {
  isConflictRefusal,
  isPipelinesError,
  type AgentClient,
  type AgentResult,
} from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';
import { samePipeline, schemaIssues } from '../graph/edit.ts';
import {
  createRequest,
  emptyDraft,
  type CreateDraft,
  type CreateField,
} from './create-form.ts';

/** An opened pipeline, as the graph draws it. */
export interface OpenedPipeline {
  location: PipelineLocation;
  pipeline: Pipeline;
  sha256: string;
  /** Whether git tracks the pipeline's root .env (#73). */
  envTracking: EnvTracking;
}

/**
 * Why a save failed. `changed` is the agent's `changed` error with the hash
 * the file has now: pipeline.yaml was written since it was opened, and
 * nothing was written, which is its own sentence on the page. `conflict` is
 * the conflict gate's refusal while a tracked source file does not parse
 * (#44), with the report it came with: the object itself, so its identity
 * marks one refusal. `conflictError` is any other conflict answer.
 */
export type SaveFailure =
  | { kind: 'changed' }
  | { kind: 'error'; error: PipelinesError }
  | { kind: 'conflict'; report: ConflictReport }
  | { kind: 'conflictError'; error: ConflictError }
  | { kind: 'problem'; problem: RequestProblem };

/** Why an entry did not open. */
export type OpenFailure =
  /** The agent's own answer: gone, unreadable by now, root unavailable... */
  | { kind: 'error'; error: PipelinesError }
  /** The agent sent a document the page's schema check refused. */
  | { kind: 'invalid'; problems: PipelineProblem[] }
  /** The request itself: rejected, unanswered or not understood. */
  | { kind: 'problem'; problem: RequestProblem };

export interface PipelinesState {
  /** Whether the page has a session with the agent at all. */
  session: boolean;
  online: boolean;
  /** The last list read, `null` before the first. */
  list: PipelineList | null;
  listError: PipelinesError | null;
  /** A read is in flight. */
  loading: boolean;
  /** The last list read's connection problem, until one succeeds. */
  problem: RequestProblem | null;
  /** The entry being opened. */
  opening: PipelineLocation | null;
  opened: OpenedPipeline | null;
  /** Why the last open failed, shown in place of the graph. */
  openFailure: { location: PipelineLocation; failure: OpenFailure } | null;
  /** The create form, when it is open. */
  draft: CreateDraft | null;
  creating: boolean;
  createFailure: OpenFailure | null;
  /**
   * The opened pipeline as it was last written to disk, which an edit is
   * compared with to tell whether there is anything to save (#78). It is the
   * pipeline the open answered until a save writes another one, and `null`
   * when nothing is open.
   */
  saved: Pipeline | null;
  /** A save is in flight. */
  saving: boolean;
  /** Why the last save failed, until the next one is sent. */
  saveFailure: SaveFailure | null;
}

export interface PipelinesActions {
  refresh(): void;
  open(location: PipelineLocation): void;
  /** Back to the list from an opened pipeline or a failed open. */
  close(): void;
  startCreate(root?: string): void;
  edit(field: CreateField | 'root', value: string): void;
  cancelCreate(): void;
  submitCreate(): void;
  /**
   * Writes the opened pipeline's edits to its pipeline.yaml (#78). Does
   * nothing while there is no working connection, while a save is in flight,
   * or when nothing is open.
   */
  save(pipeline: Pipeline): void;
}

export interface PipelinesController extends PipelinesActions {
  current: () => PipelinesState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
}

/** The roots a pipeline can be created in: available, not themselves one. */
export function creatableRoots(list: PipelineList | null): string[] {
  if (list === null) return [];
  return list.roots
    .filter(
      (root) =>
        root.available &&
        !root.pipelines.some((entry) => entry.directory === undefined),
    )
    .map((root) => root.path);
}

/**
 * The pipeline a document holds, once the page's schema check accepts it, or
 * the problems it found by pointer.
 */
export function checkDocument(
  document: PipelineDocument,
):
  | { ok: true; pipeline: Pipeline }
  | { ok: false; problems: PipelineProblem[] } {
  const candidate = document.pipeline as unknown as Pipeline;
  const issues = schemaIssues(candidate);
  if (issues.length === 0) return { ok: true, pipeline: candidate };
  return {
    ok: false,
    problems: issues.map((issue) => ({
      pointer:
        issue.path.length === 0
          ? ''
          : `/${issue.path.map((part) => String(part)).join('/')}`,
      message: issue.message,
    })),
  };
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

/**
 * Whether a pipeline holds edits the opened pipeline's pipeline.yaml does
 * not: nothing is open, or it is the same document as what was last written.
 */
export function unsavedEdits(
  state: PipelinesState,
  pipeline: Pipeline | null,
): boolean {
  if (pipeline === null || state.saved === null) return false;
  return !samePipeline(pipeline, state.saved);
}

/** Whether two locations are the same entry. */
export const sameLocation = (a: PipelineLocation, b: PipelineLocation) =>
  a.root === b.root && a.directory === b.directory;

export function createPipelinesController(
  client: AgentClient | null,
): PipelinesController {
  let state: PipelinesState = {
    session: client !== null,
    online: false,
    list: null,
    listError: null,
    loading: false,
    problem: null,
    opening: null,
    opened: null,
    openFailure: null,
    draft: null,
    creating: false,
    createFailure: null,
    saved: null,
    saving: false,
    saveFailure: null,
  };
  const listeners = new Set<() => void>();
  const set = (next: Partial<PipelinesState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  let readSequence = 0;
  let openSequence = 0;
  let saveSequence = 0;

  const refresh = () => {
    if (client === null || !state.online) return;
    const sequence = ++readSequence;
    set({ loading: true });
    void client.listPipelines().then((result) => {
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

  const settleDocument = (
    location: PipelineLocation,
    result: AgentResult<PipelineDocument, PipelinesError>,
  ): { opened: OpenedPipeline } | { failure: OpenFailure } => {
    if (result.kind === 'ok') {
      const checked = checkDocument(result.value);
      if (checked.ok) {
        return {
          opened: {
            location,
            pipeline: checked.pipeline,
            sha256: result.value.sha256,
            envTracking: result.value.envTracking,
          },
        };
      }
      return { failure: { kind: 'invalid', problems: checked.problems } };
    }
    if (result.kind === 'error') {
      return { failure: { kind: 'error', error: result.error } };
    }
    const problem = problemOf(result) ?? { kind: 'unreachable' as const };
    return { failure: { kind: 'problem', problem } };
  };

  const open = (location: PipelineLocation) => {
    if (client === null || !state.online) return;
    const sequence = ++openSequence;
    set({ opening: location, openFailure: null, opened: null });
    void client.openPipeline(location).then((result) => {
      if (sequence !== openSequence) return;
      const settled = settleDocument(location, result);
      if ('opened' in settled) {
        set({
          opening: null,
          opened: settled.opened,
          openFailure: null,
          saved: settled.opened.pipeline,
          saving: false,
          saveFailure: null,
        });
      } else {
        set({
          opening: null,
          opened: null,
          openFailure: { location, failure: settled.failure },
          saved: null,
          saving: false,
          saveFailure: null,
        });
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
      set({ online });
      if (online) refresh();
      else {
        readSequence++;
        openSequence++;
        // A save still to come is for a connection that is gone: it is left
        // unsent as far as the page knows, with the edits kept and still
        // unsaved.
        saveSequence++;
        set({ loading: false, opening: null, saving: false });
      }
    },
    refresh,
    open,
    close() {
      openSequence++;
      saveSequence++;
      set({
        opened: null,
        openFailure: null,
        opening: null,
        saved: null,
        saving: false,
        saveFailure: null,
      });
      refresh();
    },
    startCreate(root) {
      const roots = creatableRoots(state.list);
      const chosen =
        root !== undefined && roots.includes(root)
          ? root
          : roots.length === 1
            ? (roots[0] ?? '')
            : '';
      set({ draft: emptyDraft(chosen), createFailure: null });
    },
    edit(field, value) {
      if (state.draft === null) return;
      set({ draft: { ...state.draft, [field]: value } });
    },
    cancelCreate() {
      set({ draft: null, createFailure: null });
    },
    save(pipeline) {
      const entry = state.opened;
      if (client === null || !state.online || state.saving || entry === null) {
        return;
      }
      const sequence = ++saveSequence;
      set({ saving: true, saveFailure: null });
      const request = {
        ...(entry.location.directory === undefined
          ? { root: entry.location.root }
          : {
              root: entry.location.root,
              directory: entry.location.directory,
            }),
        pipeline,
        expectedSha256: entry.sha256,
      };
      void client.savePipeline(request).then((result) => {
        if (sequence !== saveSequence) return;
        const current = state.opened;
        if (current === null) return;
        if (result.kind === 'ok') {
          set({
            saving: false,
            saveFailure: null,
            // What was sent is what is on disk now, with its new hash; an
            // edit made since stays unsaved against it.
            saved: pipeline,
            opened: { ...current, sha256: result.value.sha256 },
          });
          return;
        }
        if (result.kind === 'error') {
          // Nothing was written: `saved` and the hash stay, so the edits
          // stay unsaved.
          const error = result.error;
          set({
            saving: false,
            saveFailure: isPipelinesError(error)
              ? error.error === 'changed'
                ? { kind: 'changed' }
                : { kind: 'error', error }
              : isConflictRefusal(error)
                ? { kind: 'conflict', report: error.report }
                : { kind: 'conflictError', error },
          });
          return;
        }
        const problem = problemOf(result) ?? { kind: 'unreachable' as const };
        set({ saving: false, saveFailure: { kind: 'problem', problem } });
      });
    },
    submitCreate() {
      if (client === null || !state.online || state.creating) return;
      if (state.draft === null) return;
      const request = createRequest(state.draft, creatableRoots(state.list));
      if (request === null) return;
      set({ creating: true, createFailure: null });
      void client.createPipeline(request).then((result) => {
        const location: PipelineLocation =
          result.kind === 'ok' && result.value.directory !== undefined
            ? { root: result.value.root, directory: result.value.directory }
            : { root: request.root };
        const settled = settleDocument(location, result);
        if ('opened' in settled) {
          openSequence++;
          saveSequence++;
          set({
            creating: false,
            draft: null,
            opened: settled.opened,
            openFailure: null,
            saved: settled.opened.pipeline,
            saving: false,
            saveFailure: null,
          });
        } else {
          set({ creating: false, createFailure: settled.failure });
        }
        refresh();
      });
    },
  };
}
