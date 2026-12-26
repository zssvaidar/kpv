// Editing one drawn import (#97), apart from React, so it is tested in Node
// against the real typed client. One object per drawn import: it owns the
// graph as drawn, the selection, the typed topics and the edits, and it
// creates and owns the import's review controller and conflicts controller,
// which work for an import's location as they do for a pipeline's.
//
//   - Every edit is staged by the agent in the import's working copy;
//     nothing reaches the project before the person applies it in the
//     review. One edit runs at a time, and nothing is sent offline.
//   - Every edit names the `sha256` of the graph it was made on. A graph
//     drawn with another `sha256` clears the selection and the typed topic,
//     because block ids are ordinals (`kafkaDestination-2`) and the same id
//     can now be another stage. The one exception is the person's own
//     successful topic change, which keeps the selection.
//   - An edit's `settings` are taken from the block in the graph answer as
//     the agent sent it, never from the parsed pipeline: the mapped-pipeline
//     schema fills in defaults a mapped block does not carry, and the agent
//     refuses any setting added, left out or changed but the topic.
//   - After each outcome the graph, the review and the conflicts are read
//     again as the table in the planner's spec says: an edit's answer is
//     the new graph; a conflict refusal opens the conflict panel on its
//     report; `changed` or no usable answer draws the graph again; an apply,
//     a restore, a discard and a resolve draw it again too.
//   - A redraw asked for while an edit runs waits for its answer. An answer
//     older than the latest request, or from before a disconnect, is
//     dropped.

import type {
  ConflictReport,
  ImportEditError,
  ImportEditRequest,
  ImportGraph,
  MappedPipeline,
  PipelineLocation,
} from '@kpv/schema';

import {
  isConflictRefusal,
  isImportEditError,
  type AgentClient,
  type AgentResult,
} from '../api/client.ts';
import {
  createConflictsController,
  type ConflictsController,
} from '../conflicts/controller.ts';
import type { RequestProblem } from '../connection/describe.ts';
import {
  createReviewController,
  type ReviewController,
} from '../review/controller.ts';
import type { ImportedPipeline } from './controller.ts';
import { checkMapped } from './controller.ts';
import {
  changeTopicOffer,
  insertOffer,
  removeOffer,
  selectedBlock,
  type OfferContext,
} from './offers.ts';

/** Why the last edit or read got no graph. */
export type ImportEditFailure =
  /** The agent's own answer: changed, refused with its refusal, ... */
  | { kind: 'error'; error: ImportEditError }
  /** The conflict gate: the file does not parse or has a conflict. */
  | { kind: 'conflict' }
  /** The agent sent a mapped pipeline the page's schema check refused. */
  | { kind: 'invalid' }
  /** The request itself: rejected, unanswered or not understood. */
  | { kind: 'problem'; problem: RequestProblem };

export type ImportEditKind = 'edit' | 'insert' | 'delete';

export interface ImportEditingState {
  online: boolean;
  /** The graph as the agent sent it. */
  graph: ImportGraph;
  /** Its pipeline parsed, which is what is drawn. */
  pipeline: MappedPipeline;
  /** The selected block's id. */
  selected: string | null;
  /** The topic typed for the selected block, null while untouched. */
  topic: string | null;
  /** The topic typed for a new Kafka destination. */
  insertTopic: string;
  /** The edit still unanswered. */
  busy: ImportEditKind | null;
  /** A graph read is in flight. */
  reading: boolean;
  /** The last edit or read that got no graph, until the next action. */
  failure: ImportEditFailure | null;
  /** The last edit's note (after an insert), until the next action. */
  note: string | null;
}

export interface ImportEditingActions {
  select(id: string | null): void;
  typeTopic(topic: string): void;
  typeInsertTopic(topic: string): void;
  /** Stages the typed topic for the selected Kafka block. */
  changeTopic(): void;
  /** Stages a new Kafka destination with the typed topic. */
  insert(): void;
  /** Stages deleting the selected block. */
  remove(): void;
  /** Reads the graph, the review and the conflicts again. */
  redraw(): void;
}

export interface ImportEditing extends ImportEditingActions {
  current: () => ImportEditingState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  /** The import's staged changes, applied or discarded there. */
  review: ReviewController;
  /** The import's conflicts, resolved there. */
  conflicts: ConflictsController;
}

/** What to read again after an outcome. */
interface Reads {
  graph: boolean;
  review: boolean;
  conflicts: boolean;
}

const nothing: Reads = { graph: false, review: false, conflicts: false };
const merge = (a: Reads, b: Reads): Reads => ({
  graph: a.graph || b.graph,
  review: a.review || b.review,
  conflicts: a.conflicts || b.conflicts,
});

const problemOf = (
  result: Exclude<AgentResult<unknown, unknown>, { kind: 'ok' | 'error' }>,
): RequestProblem =>
  result.kind === 'failed'
    ? { kind: 'failed', status: result.status }
    : { kind: result.kind };

/**
 * The settings an edit sends: every setting of the block in the graph as
 * the agent sent it, without `id` and `type`, with only the topic replaced.
 * Null when that answer holds no such block.
 */
export function editSettings(
  graph: ImportGraph,
  blockId: string,
  topic: string,
): Record<string, unknown> | null {
  const blocks = (graph.pipeline as { blocks?: unknown }).blocks;
  if (!Array.isArray(blocks)) return null;
  for (const entry of blocks as unknown[]) {
    if (typeof entry !== 'object' || entry === null) continue;
    const block = (entry as { block?: unknown }).block;
    if (typeof block !== 'object' || block === null) continue;
    const record = block as Record<string, unknown>;
    if (record.id !== blockId) continue;
    return Object.fromEntries([
      ...Object.entries(record).filter(
        ([key]) => key !== 'id' && key !== 'type',
      ),
      ['topic', topic],
    ]);
  }
  return null;
}

export function createImportEditing(
  client: AgentClient | null,
  imported: ImportedPipeline,
): ImportEditing {
  let state: ImportEditingState = {
    online: false,
    graph: imported.graph,
    pipeline: imported.pipeline,
    selected: null,
    topic: null,
    insertTopic: '',
    busy: null,
    reading: false,
    failure: null,
    note: null,
  };
  const listeners = new Set<() => void>();
  const set = (next: Partial<ImportEditingState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  // Every request raises `sequence`, every disconnect `epoch`; an answer is
  // applied only while both are still what its request took.
  let sequence = 0;
  let epoch = 0;
  let wasOnline = false;
  // Whether the failure shown is a read's, which a later read that answers
  // clears; an edit's stays until the person's next action.
  let readFailed = false;
  // What was asked for while an edit ran, done once it is answered.
  let pending: Reads = nothing;

  const location: PipelineLocation = imported.location;
  const entry = () =>
    location.directory === undefined
      ? { root: location.root, entryPoint: imported.entryPoint }
      : {
          root: location.root,
          directory: location.directory,
          entryPoint: imported.entryPoint,
        };

  /** Draws a graph; another text clears what was meant on the old one. */
  const draw = (
    graph: ImportGraph,
    pipeline: MappedPipeline,
    keep: boolean,
  ) => {
    const moved = graph.sha256 !== state.graph.sha256;
    set({
      graph,
      pipeline,
      ...(keep
        ? { topic: null }
        : moved
          ? { selected: null, topic: null }
          : {}),
    });
  };

  const readGraph = () => {
    if (client === null || !state.online) return;
    const n = ++sequence;
    const e = epoch;
    set({ reading: true });
    void client.importGraph(entry()).then((result) => {
      if (n !== sequence || e !== epoch) return;
      set({ reading: false });
      if (result.kind === 'ok') {
        const mapped = checkMapped(result.value);
        if (mapped === null) {
          readFailed = true;
          set({ failure: { kind: 'invalid' } });
          return;
        }
        draw(result.value, mapped, false);
        if (readFailed) {
          readFailed = false;
          set({ failure: null });
        }
        return;
      }
      readFailed = true;
      set({
        failure:
          result.kind === 'error'
            ? { kind: 'error', error: result.error }
            : { kind: 'problem', problem: problemOf(result) },
      });
    });
  };

  /**
   * Draws the graph again and reads the review and the conflicts, each as
   * asked; while an edit runs, once it is answered.
   */
  const refresh = (reads: Reads) => {
    if (state.busy !== null) {
      pending = merge(pending, reads);
      return;
    }
    if (reads.graph) readGraph();
    if (reads.review) reviewController.load();
    if (reads.conflicts) conflictsController.load();
  };
  const redrawWith = (review: boolean, conflicts: boolean) =>
    refresh({ graph: true, review, conflicts });

  const reviewController = createReviewController(
    client,
    location,
    // An apply or restore wrote files: the review reads itself again.
    () => redrawWith(false, true),
    (report: ConflictReport) => conflictsController.refusedBy('apply', report),
    () => redrawWith(false, true),
  );
  const conflictsController = createConflictsController(
    client,
    location,
    // A resolve in an import stages a new text itself.
    () => redrawWith(true, false),
  );

  /** A person's action: what the last one said is no longer shown. */
  const act = (next: Partial<ImportEditingState> = {}) => {
    readFailed = false;
    set({ failure: null, note: null, ...next });
  };

  const context = (): OfferContext => ({
    staged: state.graph.staged,
    language: state.graph.language,
    offline: state.online ? null : 'offline',
    busy: state.busy !== null,
  });

  const send = (
    kind: ImportEditKind,
    edit: Pick<ImportEditRequest, 'blockId' | 'type' | 'settings'>,
  ) => {
    if (client === null || !state.online || state.busy !== null) return;
    const n = ++sequence;
    const e = epoch;
    const request: ImportEditRequest = {
      ...entry(),
      sha256: state.graph.sha256,
      action: kind,
      ...edit,
    };
    act({ busy: kind, reading: false });
    void client.editImport(request).then((result) => {
      if (e !== epoch || n !== sequence) return;
      set({ busy: null });
      // What to read again after this outcome.
      const everything: Reads = { graph: true, review: true, conflicts: true };
      let after: Reads = nothing;
      if (result.kind === 'ok') {
        const mapped = checkMapped(result.value);
        if (mapped === null) {
          set({ failure: { kind: 'invalid' } });
          after = everything;
        } else {
          draw(result.value, mapped, kind === 'edit');
          set({
            note: result.value.note ?? null,
            ...(kind === 'insert' ? { insertTopic: '' } : {}),
          });
          after = { graph: false, review: true, conflicts: true };
        }
      } else if (result.kind === 'error') {
        const error = result.error;
        if (isConflictRefusal(error)) {
          set({ failure: { kind: 'conflict' } });
          conflictsController.refusedBy('edit', error.report);
          after = { graph: true, review: true, conflicts: false };
        } else if (isImportEditError(error)) {
          set({ failure: { kind: 'error', error } });
          if (error.error === 'changed') after = everything;
        } else {
          set({
            failure: {
              kind: 'problem',
              problem: { kind: 'failed', status: result.status },
            },
          });
          after = everything;
        }
      } else {
        set({ failure: { kind: 'problem', problem: problemOf(result) } });
        after = everything;
      }
      const waiting = pending;
      pending = nothing;
      refresh(merge(after, waiting));
    });
  };

  return {
    current: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    review: reviewController,
    conflicts: conflictsController,
    setOnline(online) {
      reviewController.setOnline(online);
      conflictsController.setOnline(online);
      if (online === state.online) return;
      if (!online) {
        epoch++;
        pending = nothing;
        set({ online, busy: null, reading: false });
        return;
      }
      set({ online });
      // The first time the graph was just drawn; after a disconnect it is
      // drawn again. The review and the conflicts read themselves.
      if (wasOnline) redrawWith(false, false);
      wasOnline = true;
    },
    select(id) {
      const found = selectedBlock(state.pipeline, id);
      act({ selected: found === null ? null : id, topic: null });
    },
    typeTopic(topic) {
      act({ topic });
    },
    typeInsertTopic(topic) {
      act({ insertTopic: topic });
    },
    changeTopic() {
      const block = selectedBlock(state.pipeline, state.selected);
      const topic = state.topic;
      if (block === null || topic === null) return;
      if (!changeTopicOffer(context(), block, topic).enabled) return;
      const settings = editSettings(state.graph, block.id, topic);
      if (settings === null) return;
      send('edit', { blockId: block.id, settings });
    },
    insert() {
      const topic = state.insertTopic;
      if (!insertOffer(context(), state.pipeline, topic).enabled) return;
      send('insert', { type: 'kafkaDestination', settings: { topic } });
    },
    remove() {
      const block = selectedBlock(state.pipeline, state.selected);
      if (block === null) return;
      if (!removeOffer(context(), block).enabled) return;
      send('delete', { blockId: block.id });
    },
    redraw() {
      act();
      redrawWith(true, true);
    },
  };
}
