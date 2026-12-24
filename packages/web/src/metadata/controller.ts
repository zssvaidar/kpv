// The sampled messages section's owning state (#31): one sample request,
// through the one client, for one opened pipeline. It sends only when the
// person asks with Sample, once per ask; showing the section, hiding it and
// coming online send nothing, and nothing samples on its own. What a sample
// answered stays here, in memory: it is never stored, logged or written to
// the console.

import type { SampleError, SampleRequest, SampleResult } from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { RequestProblem } from '../connection/describe.ts';

export interface SampleState {
  online: boolean;
  /** Whether the section is shown. */
  open: boolean;
  connection: string;
  topic: string;
  /** The count as typed; blank leaves it out of the request. */
  count: string;
  busy: boolean;
  /** The last sample the agent took. */
  result: SampleResult | null;
  /** Which connection and topic `result` came from. */
  sampled: { connection: string; topic: string } | null;
  /** The index of the selected message in `result`. */
  selected: number | null;
  /** The last sample the agent refused, and why. */
  failure: SampleError | null;
  /** A request that got no usable answer. */
  problem: RequestProblem | null;
}

export interface SampleController {
  current: () => SampleState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  show(): void;
  hide(): void;
  setConnection(connection: string): void;
  setTopic(topic: string): void;
  setCount(count: string): void;
  /** Sends one sample request when canSample allows it. */
  sample(): void;
  /** Selects a message of the result; an index outside it is ignored. */
  select(index: number): void;
}

const countPattern = /^[0-9]+$/;

/** The count as a number, `undefined` for blank, or `null` when it is bad. */
const parsedCount = (count: string): number | undefined | null => {
  const text = count.trim();
  if (text === '') return undefined;
  if (!countPattern.test(text)) return null;
  const value = Number(text);
  return value >= 1 && value <= 100 ? value : null;
};

/** Whether a sample can be sent: the one rule the button and the action use. */
export const canSample = (state: SampleState): boolean =>
  state.online &&
  !state.busy &&
  state.connection.trim() !== '' &&
  state.topic.trim() !== '' &&
  parsedCount(state.count) !== null;

const problemOf = (
  result: Exclude<AgentResult<unknown, SampleError>, { kind: 'ok' | 'error' }>,
): RequestProblem =>
  result.kind === 'failed'
    ? { kind: 'failed', status: result.status }
    : { kind: result.kind };

export function createSampleController(
  client: AgentClient | null,
  initial: { connection: string; topic: string },
): SampleController {
  let state: SampleState = {
    online: false,
    open: false,
    connection: initial.connection,
    topic: initial.topic,
    count: '',
    busy: false,
    result: null,
    sampled: null,
    selected: null,
    failure: null,
    problem: null,
  };
  let sequence = 0;
  const listeners = new Set<() => void>();
  const set = (next: Partial<SampleState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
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
      set({ online, busy: false });
    },
    show() {
      set({ open: true });
    },
    hide() {
      set({ open: false });
    },
    setConnection(connection) {
      set({ connection });
    },
    setTopic(topic) {
      set({ topic });
    },
    setCount(count) {
      set({ count });
    },
    sample() {
      if (client === null || !canSample(state)) return;
      const count = parsedCount(state.count);
      const asked = { connection: state.connection, topic: state.topic };
      const request: SampleRequest = {
        name: asked.connection,
        topic: asked.topic,
      };
      if (count !== undefined && count !== null) request.count = count;
      const n = ++sequence;
      set({ busy: true, failure: null, problem: null });
      void client.sampleConnection(request).then((result) => {
        if (n !== sequence) return;
        if (result.kind === 'ok') {
          set({
            busy: false,
            result: result.value,
            sampled: asked,
            selected: null,
          });
        } else if (result.kind === 'error') {
          set({ busy: false, failure: result.error });
        } else {
          set({ busy: false, problem: problemOf(result) });
        }
      });
    },
    select(index) {
      const messages = state.result?.messages ?? [];
      if (!Number.isInteger(index) || index < 0 || index >= messages.length)
        return;
      set({ selected: index });
    },
  };
}
