// The connection screen's state and every request it makes (#24), apart from
// React, so it is tested in Node against the real typed client.
//
//   - The list is read again on every refresh and after every change.
//   - A save sends only what connectionRequest builds from a valid form, and
//     clears the typed password and key from the form the moment the request
//     is sent, whatever comes back: the typed value is not kept here.
//   - A delete or rename that pipelines name, or that could not be checked,
//     comes back referenced; the report is shown and nothing is sent again
//     until the person confirms it.
//   - A request that is rejected, unanswered or not understood is a
//     connection problem, said in #8's words.
//   - A check (#25) asks the agent to try a connection as it is stored. An
//     answer that is out of date is never shown: each check has a token, and
//     its answer is applied only while the check stored for that name still
//     has it. A check, running or finished, is dropped when an edit or a
//     delete of its connection is sent, when a list arrives without the
//     connection or with another summary of it, and when the agent goes away.

import type {
  ConnectionSummary,
  ConnectionsError,
  ProbeResult,
} from '@kpv/schema';
import { connectionTopicSchema } from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';
import {
  connectionRequest,
  draftFromSummary,
  emptyConnectionDraft,
  refusalIssues,
  withoutTypedCredentials,
  type ConnectionDraft,
  type ConnectionField,
  type CredentialField,
} from './form.ts';

/** A delete or rename waiting for the person to confirm it. */
export interface PendingReport {
  action: 'delete' | 'rename';
  name: string;
  error: ConnectionsError;
  /** Credentials typed for the refused save, cleared, to type again. */
  retype: CredentialField[];
}

/** One check of a stored connection, about `topic` when one was typed. */
export type ConnectionCheck = { topic: string | null } & (
  | { kind: 'running' }
  /** The check ran, whether or not it succeeded. */
  | { kind: 'done'; result: ProbeResult }
  /** The agent refused it, so it never ran. */
  | { kind: 'refused'; error: ConnectionsError }
  | { kind: 'problem'; problem: RequestProblem }
);

export interface ConnectionsState {
  session: boolean;
  online: boolean;
  list: ConnectionSummary[] | null;
  loading: boolean;
  /** The last request's connection problem, until one succeeds. */
  problem: RequestProblem | null;
  /** The form, when it is open. */
  draft: ConnectionDraft | null;
  saving: boolean;
  /** The agent's refusal of the last save, by field. */
  refusal: Partial<Record<ConnectionField, string>>;
  /** A refusal that is about no field: not found, io. */
  failure: ConnectionsError | null;
  report: PendingReport | null;
  /**
   * The topic typed for a check, by connection name. A map and not an
   * object, as `checks` is: a connection may be named "constructor".
   */
  topics: ReadonlyMap<string, string>;
  /** The last check of each connection, by its name, until it is dropped. */
  checks: ReadonlyMap<string, ConnectionCheck>;
}

/** Why a connection cannot be checked now. */
export type CheckBlocker = 'offline' | 'saving' | 'running' | 'topic';

/** The first reason `name` cannot be checked now, `null` when it can. */
export function checkBlocker(
  state: ConnectionsState,
  name: string,
): CheckBlocker | null {
  if (!state.online) return 'offline';
  if (state.saving) return 'saving';
  if (state.checks.get(name)?.kind === 'running') return 'running';
  const topic = state.topics.get(name) ?? '';
  if (topic !== '' && !connectionTopicSchema.safeParse(topic).success) {
    return 'topic';
  }
  return null;
}

export interface ConnectionsActions {
  refresh(): void;
  startCreate(): void;
  startEdit(name: string): void;
  edit(field: ConnectionField, value: string): void;
  /** Marks a stored credential to be removed, or keeps it again. */
  toggleRemove(field: CredentialField): void;
  cancel(): void;
  save(): void;
  remove(name: string): void;
  confirm(): void;
  cancelReport(): void;
  /** Types the topic the next check of `name` asks about; '' asks none. */
  setTopic(name: string, value: string): void;
  /** Checks a stored connection, unless `checkBlocker` says why not. */
  test(name: string): void;
}

export interface ConnectionsController extends ConnectionsActions {
  current: () => ConnectionsState;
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

const typedCredentials = (draft: ConnectionDraft): CredentialField[] =>
  (['saslPassword', 'tlsClientKey'] as const).filter(
    (field) => draft[field] !== '',
  );

/** What a check's answer says, for the topic it was asked about. */
function checkOf(
  result: AgentResult<ProbeResult, ConnectionsError>,
  topic: string | null,
): ConnectionCheck {
  switch (result.kind) {
    case 'ok':
      return { topic, kind: 'done', result: result.value };
    case 'error':
      return { topic, kind: 'refused', error: result.error };
    case 'failed':
      return {
        topic,
        kind: 'problem',
        problem: { kind: 'failed', status: result.status },
      };
    default:
      return { topic, kind: 'problem', problem: { kind: result.kind } };
  }
}

/** Every field of a summary, so a new one cannot be left out unnoticed. */
const summaryFields = Object.keys({
  name: true,
  bootstrapServers: true,
  securityProtocol: true,
  saslMechanism: true,
  saslUsername: true,
  saslPasswordSet: true,
  tlsCaCertificate: true,
  tlsClientCertificate: true,
  tlsClientKeySet: true,
} satisfies Record<
  keyof ConnectionSummary,
  true
>) as (keyof ConnectionSummary)[];

const sameValue = (a: unknown, b: unknown): boolean =>
  Array.isArray(a) && Array.isArray(b)
    ? a.length === b.length && a.every((item, index) => item === b[index])
    : a === b;

const sameSummary = (a: ConnectionSummary, b: ConnectionSummary): boolean =>
  summaryFields.every((field) => sameValue(a[field], b[field]));

const withEntry = <V>(
  map: ReadonlyMap<string, V>,
  name: string,
  value: V,
): ReadonlyMap<string, V> => new Map(map).set(name, value);

const withoutNames = <V>(
  map: ReadonlyMap<string, V>,
  names: readonly string[],
): ReadonlyMap<string, V> =>
  names.some((name) => map.has(name))
    ? new Map([...map].filter(([name]) => !names.includes(name)))
    : map;

export function createConnectionsController(
  client: AgentClient | null,
): ConnectionsController {
  let state: ConnectionsState = {
    session: client !== null,
    online: false,
    list: null,
    loading: false,
    problem: null,
    draft: null,
    saving: false,
    refusal: {},
    failure: null,
    report: null,
    topics: new Map(),
    checks: new Map(),
  };
  const listeners = new Set<() => void>();
  const set = (next: Partial<ConnectionsState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  let readSequence = 0;
  /** Counts the checks sent, so no two ever have the same token. */
  let lastToken = 0;
  /** For each check in the state, its token and what it was started on. */
  const started = new Map<
    string,
    { token: number; summary: ConnectionSummary }
  >();

  /** The checks without those of `names`, whose answers now find nothing. */
  const dropChecks = (
    names: readonly string[],
  ): Pick<ConnectionsState, 'checks'> => {
    for (const name of names) started.delete(name);
    return { checks: withoutNames(state.checks, names) };
  };

  /** A list as it arrives, and what it no longer agrees with dropped. */
  const listArrived = (
    list: ConnectionSummary[],
  ): Pick<ConnectionsState, 'list' | 'topics' | 'checks'> => {
    const byName = new Map(list.map((summary) => [summary.name, summary]));
    const outdated = [...started]
      .filter(([name, check]) => {
        const now = byName.get(name);
        return now === undefined || !sameSummary(check.summary, now);
      })
      .map(([name]) => name);
    const gone = [...state.topics.keys()].filter((name) => !byName.has(name));
    return {
      list,
      topics: withoutNames(state.topics, gone),
      ...dropChecks(outdated),
    };
  };

  const refresh = () => {
    if (client === null || !state.online) return;
    const sequence = ++readSequence;
    set({ loading: true });
    void client.listConnections().then((result) => {
      if (sequence !== readSequence) return;
      if (result.kind === 'ok') {
        set({
          loading: false,
          problem: null,
          ...listArrived(result.value.connections),
        });
      } else if (result.kind === 'error') {
        set({ loading: false, failure: result.error, problem: null });
      } else {
        set({ loading: false, problem: problemOf(result) });
      }
    });
  };

  const save = (confirm: boolean) => {
    if (client === null || !state.online || state.saving) return;
    const draft = state.draft;
    if (draft === null) return;
    const built = connectionRequest(draft, confirm);
    if (built === null) return;
    const retype = typedCredentials(draft);
    const editing = draft.editing?.name;
    // The typed credentials leave the form as the request leaves the page.
    // The checks go as it is sent and not as it is answered: the agent may
    // apply an edit whose answer is lost, and a changed password does not
    // show in the list.
    set({
      ...(editing === undefined ? {} : dropChecks([editing, draft.name])),
      saving: true,
      draft: withoutTypedCredentials(draft),
      refusal: {},
      failure: null,
      report: null,
    });
    const sent =
      built.kind === 'create'
        ? client.createConnection(built.request)
        : client.updateConnection(built.request);
    void sent.then((result) => {
      if (result.kind === 'ok') {
        const renamed = editing !== undefined && editing !== draft.name;
        set({
          saving: false,
          draft: null,
          problem: null,
          ...(renamed ? { topics: withoutNames(state.topics, [editing]) } : {}),
        });
        refresh();
        return;
      }
      if (result.kind === 'error') {
        if (result.error.error === 'referenced') {
          set({
            saving: false,
            report: {
              action: 'rename',
              name: draft.editing?.name ?? draft.name,
              error: result.error,
              retype,
            },
          });
          return;
        }
        const refusal = refusalIssues(result.error);
        set({
          saving: false,
          refusal,
          failure: Object.keys(refusal).length === 0 ? result.error : null,
        });
        return;
      }
      set({ saving: false, problem: problemOf(result) });
    });
  };

  const remove = (name: string, confirm: boolean) => {
    if (client === null || !state.online || state.saving) return;
    set({
      saving: true,
      failure: null,
      report: null,
      ...dropChecks([name]),
    });
    void client
      .deleteConnection(confirm ? { name, confirm: true } : { name })
      .then((result) => {
        if (result.kind === 'ok') {
          const editing = state.draft?.editing?.name === name;
          set({
            saving: false,
            problem: null,
            ...listArrived(result.value.connections),
            ...(editing ? { draft: null } : {}),
          });
          return;
        }
        if (result.kind === 'error') {
          if (result.error.error === 'referenced') {
            set({
              saving: false,
              report: {
                action: 'delete',
                name,
                error: result.error,
                retype: [],
              },
            });
            return;
          }
          set({ saving: false, failure: result.error });
          refresh();
          return;
        }
        set({ saving: false, problem: problemOf(result) });
      });
  };

  const test = (name: string) => {
    if (client === null || checkBlocker(state, name) !== null) return;
    const summary = state.list?.find((entry) => entry.name === name);
    if (summary === undefined) return;
    const typed = state.topics.get(name) ?? '';
    const topic = typed === '' ? null : typed;
    const token = ++lastToken;
    started.set(name, { token, summary });
    set({ checks: withEntry(state.checks, name, { topic, kind: 'running' }) });
    void client
      .probeConnection(topic === null ? { name } : { name, topic })
      // A call that throws is an unanswered one, so the check ends.
      .catch(() => ({ kind: 'unreachable' as const }))
      .then((result) => {
        if (started.get(name)?.token !== token) return;
        const gone =
          result.kind === 'error' && result.error.error === 'notFound';
        set({
          checks: withEntry(state.checks, name, checkOf(result, topic)),
          // Said above the table too: the list read again drops the row.
          ...(gone ? { failure: result.error } : {}),
        });
        if (gone) refresh();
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
        set({ loading: false, ...dropChecks([...started.keys()]) });
      }
    },
    refresh,
    startCreate() {
      set({
        draft: emptyConnectionDraft(),
        refusal: {},
        failure: null,
        report: null,
      });
    },
    startEdit(name) {
      const summary = state.list?.find((entry) => entry.name === name);
      if (summary === undefined) return;
      set({
        draft: draftFromSummary(summary),
        refusal: {},
        failure: null,
        report: null,
      });
    },
    edit(field, value) {
      if (state.draft === null) return;
      const refusal = { ...state.refusal };
      delete refusal[field];
      const next: ConnectionDraft = { ...state.draft, [field]: value };
      if (field === 'saslPassword' || field === 'tlsClientKey') {
        next.remove = next.remove.filter((entry) => entry !== field);
      }
      set({ draft: next, refusal });
    },
    toggleRemove(field) {
      if (state.draft === null) return;
      const removing = state.draft.remove.includes(field);
      set({
        draft: {
          ...state.draft,
          [field]: '',
          remove: removing
            ? state.draft.remove.filter((entry) => entry !== field)
            : [...state.draft.remove, field],
        },
      });
    },
    cancel() {
      set({ draft: null, refusal: {}, failure: null, report: null });
    },
    save() {
      save(false);
    },
    remove(name) {
      remove(name, false);
    },
    confirm() {
      const report = state.report;
      if (report === null) return;
      if (report.action === 'delete') remove(report.name, true);
      else save(true);
    },
    cancelReport() {
      set({ report: null });
    },
    setTopic(name, value) {
      set({ topics: withEntry(state.topics, name, value) });
    },
    test,
  };
}
