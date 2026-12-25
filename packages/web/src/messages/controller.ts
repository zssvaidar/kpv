// The message editor's owning state (#28): the saved sets of one pipeline,
// the one set being edited, and every request about them, through the one
// client. Nothing is saved unless the person asks, and nothing here is
// stored, logged or written to the console.
//
// How a save is guarded
//
//   - The agent's hash covers the whole messages file, not one set, so a
//     change to any set refuses a save. `base` is the hash the draft was
//     read or checked at, and the only one a save sends: no request but
//     check() moves it to a hash this page did not write itself.
//   - That the file moved on is derived (`stale`), never stored: the list's
//     hash is not `base`. A refused save only reads the list again.
//   - check() settles it, by reading the list and the set and comparing what
//     is on disk with `baseline`. It never touches the draft.
//   - A save of an existing name replaces that set without saying so, so a
//     name another set has is refused here, against the list.
//
// A new set started before the list was ever read has no hash yet: it takes
// the first list's, which is where its name is first checked.

import type {
  MessagesError,
  MessagesErrorKind,
  MessagesList,
  PipelineLocation,
  SampledMessage,
} from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';
import {
  draftFromSample,
  draftFromStored,
  messageIssues,
  newMessage,
  sameSet,
  storedFromDraft,
  validSetName,
  type MessageDraft,
  type PasteNote,
  type SetDraft,
} from './model.ts';

export type MessagesBusy =
  'listing' | 'opening' | 'saving' | 'deleting' | 'checking';

/** What check() found of the open set, once the draft can be saved again. */
export type MessagesNotice = 'othersChanged' | 'setChanged' | 'setGone';

export interface MessagesState {
  online: boolean;
  /** Whether the section is shown. */
  open: boolean;
  /** The saved sets as last read, or as this page last wrote them. */
  list: MessagesList | null;
  draft: SetDraft | null;
  /** The saved name the draft came from; `null` for a new set. */
  origin: string | null;
  /** What is on disk for it; `null` for a new set. */
  baseline: SetDraft | null;
  /** The file hash the draft was read at; `null` for no file. */
  base: string | null;
  /** The one request running. */
  busy: MessagesBusy | null;
  notice: MessagesNotice | null;
  /** The notes of the last paste into this draft. */
  pasted: PasteNote[] | null;
  /** The last request the agent refused, and why. */
  failure: MessagesError | null;
  /** A request that got no usable answer. */
  problem: RequestProblem | null;
}

export type SaveBlocker =
  | 'offline'
  | 'busy'
  | 'noList'
  | 'stale'
  | 'name'
  | 'nameTaken'
  | 'issues'
  | 'unchanged';

export interface MessagesController {
  current: () => MessagesState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  /** Shows the section and reads the list. */
  show(): void;
  /** Hides the section; the draft stays. */
  hide(): void;
  /** Drops the draft for a new set; the caller asks first. */
  newSet(): void;
  /** Reads a saved set into the draft; the caller asks first. */
  openSet(name: string): void;
  /** Drops the draft; the caller asks first. */
  closeSet(): void;
  setName(name: string): void;
  /** Changes the message at the index; one outside the set is ignored. */
  editMessage(
    index: number,
    change: (draft: MessageDraft) => MessageDraft,
  ): void;
  addMessage(): void;
  removeMessage(index: number): void;
  /** Saves the draft when saveBlocker allows it. */
  save(): void;
  /** Reads what is on disk again and settles a stale draft against it. */
  check(): void;
  /** Puts the draft back to what is on disk; the caller asks first. */
  discardEdits(): void;
  /** Deletes a saved set; the caller asks first. */
  deleteSet(name: string): void;
  /** Adds a sampled message to the open set, or to a new one. */
  paste(sample: SampledMessage): void;
}

const listHash = (list: MessagesList | null): string | null =>
  list?.present === true ? (list.sha256 ?? null) : null;

const holds = (list: MessagesList | null, name: string): boolean =>
  list?.sets.some((set) => set.name === name) === true;

/** Whether the draft holds anything that is not on disk. */
export const unsaved = (state: MessagesState): boolean =>
  state.draft !== null &&
  (state.baseline === null || !sameSet(state.draft, state.baseline));

/** Whether the file changed since the draft was read or checked. */
export const stale = (state: MessagesState): boolean =>
  state.draft !== null &&
  state.list !== null &&
  listHash(state.list) !== state.base;

/**
 * Whether the draft may be dropped or replaced now: not while a request that
 * is about it is still to be answered. The buttons and the actions use it.
 */
export const canLeaveSet = (state: MessagesState): boolean =>
  state.busy === null || state.busy === 'listing';

/** Why the draft cannot be saved now: the one rule the button and save() use. */
export const saveBlocker = (state: MessagesState): SaveBlocker | null => {
  const { draft, list } = state;
  if (!state.online) return 'offline';
  if (state.busy !== null) return 'busy';
  if (list === null) return 'noList';
  if (stale(state)) return 'stale';
  if (draft === null) return 'unchanged';
  if (!validSetName(draft.name)) return 'name';
  if (draft.name !== state.origin && holds(list, draft.name)) {
    return 'nameTaken';
  }
  if (draft.messages.some((message) => messageIssues(message).length > 0)) {
    return 'issues';
  }
  return unsaved(state) ? null : 'unchanged';
};

/** The refusals that mean the list on screen is no longer what is on disk. */
const outdated: readonly MessagesErrorKind[] = [
  'changed',
  'exists',
  'notFound',
];

type Refused = Exclude<AgentResult<unknown, MessagesError>, { kind: 'ok' }>;

const refusal = (
  result: Refused,
): Pick<MessagesState, 'failure' | 'problem'> => {
  if (result.kind === 'error') return { failure: result.error, problem: null };
  return {
    failure: null,
    problem:
      result.kind === 'failed'
        ? { kind: 'failed', status: result.status }
        : { kind: result.kind },
  };
};

const noDraft = {
  draft: null,
  origin: null,
  baseline: null,
  base: null,
  notice: null,
  pasted: null,
} as const;

const quiet = { failure: null, problem: null } as const;

export function createMessagesController(
  client: AgentClient | null,
  location: PipelineLocation,
): MessagesController {
  let state: MessagesState = {
    online: false,
    open: false,
    list: null,
    ...noDraft,
    busy: null,
    ...quiet,
  };
  let sequence = 0;
  const listeners = new Set<() => void>();
  const set = (next: Partial<MessagesState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };

  // Sends the one request running and hands on its answer, unless a
  // disconnect or a later request made it a late one.
  const run = <T>(
    busy: MessagesBusy,
    request: () => Promise<AgentResult<T, MessagesError>>,
    answered: (result: AgentResult<T, MessagesError>) => void,
  ) => {
    const n = ++sequence;
    set({ busy });
    void request().then((result) => {
      if (n === sequence) answered(result);
    });
  };

  const readList = () => {
    if (client === null || !state.online || state.busy !== null) return;
    run(
      'listing',
      () => client.listMessageSets(location),
      (result) => {
        if (result.kind !== 'ok') {
          set({ busy: null, ...refusal(result) });
          return;
        }
        const first =
          state.list === null && state.draft !== null && state.origin === null;
        set({
          busy: null,
          list: result.value,
          ...(first ? { base: listHash(result.value) } : {}),
        });
      },
    );
  };

  // What was asked was refused: say so and, when that means the list is no
  // longer what is on disk, read it again, so a draft that is now stale says
  // so by itself.
  const refused = (result: Refused) => {
    set({ busy: null, ...refusal(result) });
    if (result.kind === 'error' && outdated.includes(result.error.error)) {
      readList();
    }
  };

  // The draft as the person may change it now, or null.
  const editable = (): SetDraft | null =>
    state.busy === 'opening' ? null : state.draft;

  const startSet = (messages: MessageDraft[]) => ({
    ...noDraft,
    draft: { name: '', messages },
    base: listHash(state.list),
  });

  return {
    current: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setOnline(online) {
      if (online === state.online) return;
      sequence++;
      if (!online) {
        set({ online, busy: null });
        return;
      }
      set({ online, busy: null, ...quiet });
      if (state.open || state.draft !== null) readList();
    },
    show() {
      set({ open: true, ...quiet });
      readList();
    },
    hide() {
      set({ open: false });
    },
    newSet() {
      if (!canLeaveSet(state)) return;
      set({ ...startSet([newMessage()]), ...quiet });
    },
    openSet(name) {
      if (client === null || !state.online || state.busy !== null) return;
      set(quiet);
      run(
        'opening',
        () => client.readMessageSet({ ...location, name }),
        (result) => {
          if (result.kind !== 'ok') {
            refused(result);
            return;
          }
          const read: SetDraft = {
            name: result.value.name,
            messages: result.value.messages.map(draftFromStored),
          };
          set({
            ...noDraft,
            busy: null,
            draft: read,
            baseline: read,
            origin: read.name,
            base: result.value.sha256,
          });
          if (listHash(state.list) !== state.base) readList();
        },
      );
    },
    closeSet() {
      if (!canLeaveSet(state)) return;
      set({ ...noDraft, ...quiet });
    },
    setName(name) {
      const draft = editable();
      if (draft !== null) set({ draft: { ...draft, name } });
    },
    editMessage(index, change) {
      const draft = editable();
      const message = draft?.messages[index];
      if (draft === null || message === undefined) return;
      const messages = draft.messages.with(index, change(message));
      set({ draft: { ...draft, messages } });
    },
    addMessage() {
      const draft = editable();
      if (draft === null) return;
      const messages = [...draft.messages, newMessage()];
      set({ draft: { ...draft, messages } });
    },
    removeMessage(index) {
      const draft = editable();
      if (draft === null) return;
      const messages = draft.messages.filter((_, at) => at !== index);
      set({ draft: { ...draft, messages } });
    },
    save() {
      const sent = state.draft;
      if (client === null || sent === null || saveBlocker(state) !== null) {
        return;
      }
      const { base } = state;
      const write = {
        ...location,
        name: sent.name,
        messages: sent.messages.map(storedFromDraft),
      };
      set(quiet);
      run(
        'saving',
        () =>
          client.saveMessageSet(
            base === null
              ? { ...write, expectedAbsent: true }
              : { ...write, expectedSha256: base },
          ),
        (result) => {
          if (result.kind !== 'ok') {
            refused(result);
            return;
          }
          const { sha256 } = result.value;
          const saved = { name: sent.name, count: sent.messages.length };
          const sets = state.list?.sets ?? [];
          set({
            busy: null,
            baseline: sent,
            origin: sent.name,
            base: sha256,
            notice: null,
            list: {
              present: true,
              sha256,
              sets: holds(state.list, sent.name)
                ? sets.map((held) => (held.name === sent.name ? saved : held))
                : [...sets, saved],
            },
          });
        },
      );
    },
    check() {
      if (client === null || !state.online || state.busy !== null) return;
      const { origin } = state;
      set({ problem: null });
      run(
        'checking',
        () => client.listMessageSets(location),
        (listed) => {
          if (listed.kind !== 'ok') {
            set({ busy: null, ...refusal(listed) });
            return;
          }
          const list = listed.value;
          const base = listHash(list);
          if (state.draft === null || origin === null) {
            set({
              busy: null,
              list,
              failure: null,
              ...(state.draft === null ? {} : { base, notice: null }),
            });
            return;
          }
          run(
            'checking',
            () => client.readMessageSet({ ...location, name: origin }),
            (read) => {
              const settled = { busy: null, list, base, failure: null };
              if (read.kind !== 'ok') {
                const gone =
                  read.kind === 'error' && read.error.error === 'notFound';
                if (!gone) {
                  set({ busy: null, ...refusal(read) });
                } else if (holds(list, origin)) {
                  // Deleted between the two reads: the list is out of date.
                  set({ busy: null });
                } else {
                  set({
                    ...settled,
                    origin: null,
                    baseline: null,
                    notice: 'setGone',
                  });
                }
                return;
              }
              if (read.value.sha256 !== base) {
                set({ busy: null });
                return;
              }
              const disk: SetDraft = {
                name: read.value.name,
                messages: read.value.messages.map(draftFromStored),
              };
              set(
                state.baseline !== null && sameSet(disk, state.baseline)
                  ? { ...settled, notice: 'othersChanged' }
                  : { ...settled, baseline: disk, notice: 'setChanged' },
              );
            },
          );
        },
      );
    },
    discardEdits() {
      if (state.baseline === null || !canLeaveSet(state)) return;
      set({ draft: state.baseline, pasted: null });
    },
    deleteSet(name) {
      const old = listHash(state.list);
      if (
        client === null ||
        !state.online ||
        state.busy !== null ||
        old === null
      ) {
        return;
      }
      set(quiet);
      run(
        'deleting',
        () =>
          client.deleteMessageSet({ ...location, name, expectedSha256: old }),
        (result) => {
          if (result.kind !== 'ok') {
            refused(result);
            return;
          }
          const { sha256 } = result.value;
          const sets = state.list?.sets ?? [];
          set({
            busy: null,
            list: {
              present: true,
              sha256,
              sets: sets.filter((held) => held.name !== name),
            },
            ...(state.origin === name
              ? noDraft
              : state.draft !== null && state.base === old
                ? { base: sha256 }
                : {}),
          });
        },
      );
    },
    paste(sample) {
      if (state.busy === 'opening') return;
      const { draft: message, notes } = draftFromSample(sample);
      const shown = state.open;
      set({
        ...(state.draft === null
          ? startSet([message])
          : {
              draft: {
                ...state.draft,
                messages: [...state.draft.messages, message],
              },
            }),
        pasted: notes,
        open: true,
      });
      if (!shown) readList();
    },
  };
}
