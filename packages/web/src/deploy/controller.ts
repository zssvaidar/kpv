// The deploy view's owning state (#32, slice 2): every request it makes,
// through the one client, for one opened pipeline, and every deploy
// channel event its monitor registration receives. It mirrors the
// generated controller (`generated/controller.ts`): per opened entry,
// `setOnline`, and a sequence guard on its requests. It sends nothing
// while offline, starts nothing while a deploy, stop or recreate runs
// (the agent's busy answer is the backstop, not the guard), and
// subscribes on becoming online, reconciling from the status query
// because the channel has no replay. Its subscription is one hold on
// the monitor's `watch`: taken on becoming online, kept through a
// disconnect (the monitor subscribes again on reconnect), released on
// dispose.

import type {
  ChannelMessage,
  DeployError,
  DeployReport,
  DeployStatus,
  DeployStepName,
  PipelineLocation,
} from '@kpv/schema';

import type { AgentClient, AgentResult } from '../api/client.ts';
import type { ConnectionMonitor } from '../connection/monitor.ts';
import type { RequestProblem } from '../connection/describe.ts';
import {
  deployStepOrder,
  parseDeployEvent,
  recreateStepOrder,
  type DeployEvent,
  type DeployStepState,
} from './channel.ts';

/** The newest tail lines kept for display, the service's bound (200):
 * a live stream longer than that shows its last lines, as the status
 * query's tail and the report's output do. */
const tailBound = 200;

export interface DeployState {
  online: boolean;
  /** Whether the panel is shown. */
  open: boolean;
  running: boolean;
  /** A cancel was sent and its finished event has not arrived yet. The
   * button disables on it; nothing claims "cancelled" until finished. */
  cancelling: boolean;
  deployId: string | null;
  /** The last deploy-event seq applied for deployId; duplicates at or
   * below it are dropped, gaps tolerated. */
  seq: number;
  /** The rows of the operation that ran or runs: a deploy's six, a
   * stop's one, or a recreate's seven. */
  steps: { step: DeployStepName; status: DeployStepState }[];
  currentStep: DeployStepName | null;
  tail: string[];
  /** The last finished report, from the finished event, the POST
   * answer, or the status query — identical in shape. */
  report: DeployReport | null;
  /** The last refused request's typed error. */
  failure: DeployError | null;
  /** A request that got no usable answer. */
  problem: RequestProblem | null;
}

export interface DeployController {
  current: () => DeployState;
  subscribe: (listener: () => void) => () => void;
  setOnline(online: boolean): void;
  show(): void;
  hide(): void;
  /** Starts the deploy. Sends nothing while offline or running. */
  deploy(): void;
  /** Stops the pipeline (#33), under deploy's guards. Whether there is
   * anything to stop is the panel's to know, not this controller's. */
  stop(): void;
  /** Stops the pipeline and starts it again from its files (#33), under
   * deploy's guards. The question before it is the panel's. */
  recreate(): void;
  /** Cancels the running operation. Its effect shows only when the
   * finished event arrives. */
  cancel(): void;
  /** Unregisters from the monitor and releases its subscription hold.
   * For the pipeline's close, when this controller is replaced. */
  dispose(): void;
}

const problemOf = (
  result: Exclude<AgentResult<unknown, DeployError>, { kind: 'ok' | 'error' }>,
): RequestProblem =>
  result.kind === 'failed'
    ? { kind: 'failed', status: result.status }
    : { kind: result.kind };

const skippedSteps = (): DeployState['steps'] =>
  deployStepOrder.map((step) => ({ step, status: 'skipped' as const }));

const stepsFromReport = (report: DeployReport): DeployState['steps'] =>
  report.steps.map(({ step, status }) => ({ step, status }));

/**
 * The rows after one step event. No event says which operation runs, so
 * the down step tells them apart: rows start as a deploy's six, a down
 * before anything else ran is a stop, and a down after other steps is a
 * recreate's. A single down row taken from the status query may be
 * either; another step's event shows it was a recreate, whose steps
 * before the down had all succeeded.
 */
const stepsAfter = (
  rows: DeployState['steps'],
  step: DeployStepName,
  status: DeployStepState,
): DeployState['steps'] => {
  if (rows.some((row) => row.step === step)) {
    return rows.map((row) => (row.step === step ? { step, status } : row));
  }
  if (step === 'down') {
    if (rows.every((row) => row.status === 'skipped')) {
      return [{ step, status }];
    }
    return rows.flatMap((row) =>
      row.step === 'up' ? [{ step, status }, row] : [row],
    );
  }
  const only = rows.length === 1 ? rows[0] : undefined;
  if (only?.step !== 'down') return rows;
  const downAt = recreateStepOrder.indexOf('down');
  return recreateStepOrder.map((name, index) => {
    if (name === step) return { step, status };
    if (name === 'down') return only;
    return { step: name, status: index < downAt ? 'ok' : 'skipped' };
  });
};

/** The rows of a running status: the steps before the current one ran. A
 * status at the down step is shown as a stop's one row, because it does
 * not say whether a stop or a recreate runs. */
const stepsFromStatus = (
  current: DeployStepName | null,
): DeployState['steps'] => {
  if (current === 'down') return [{ step: 'down', status: 'running' }];
  const at = current === null ? -1 : deployStepOrder.indexOf(current);
  return deployStepOrder.map((step, index) => ({
    step,
    status: index < at ? 'ok' : index === at ? 'running' : 'skipped',
  }));
};

export function createDeployController(
  client: AgentClient | null,
  location: PipelineLocation,
  monitor: ConnectionMonitor | null,
  pipelineId: string,
): DeployController {
  let state: DeployState = {
    online: false,
    open: false,
    running: false,
    cancelling: false,
    deployId: null,
    seq: 0,
    steps: skippedSteps(),
    currentStep: null,
    tail: [],
    report: null,
    failure: null,
    problem: null,
  };
  let requestSequence = 0;
  let starting = false;
  /** The current deploy, stop or recreate request; an answer to any
   * other is dropped. */
  let operationSequence = 0;
  /** How many finished events were applied. */
  let finishedCount = 0;
  let disposed = false;
  const listeners = new Set<() => void>();
  const set = (next: Partial<DeployState>) => {
    state = { ...state, ...next };
    for (const listener of listeners) listener();
  };
  const where = (): PipelineLocation =>
    location.directory === undefined
      ? { root: location.root }
      : { root: location.root, directory: location.directory };

  const applyEvent = (event: DeployEvent) => {
    switch (event.event) {
      case 'started':
        set({
          running: true,
          cancelling: false,
          deployId: event.deployId,
          seq: event.seq,
          steps: skippedSteps(),
          currentStep: null,
          tail: [],
          report: null,
          failure: null,
        });
        return;
      case 'step':
        set({
          seq: event.seq,
          running: true,
          steps: stepsAfter(state.steps, event.step, event.status),
          currentStep:
            event.status === 'running' ? event.step : state.currentStep,
        });
        return;
      case 'output':
        set({
          seq: event.seq,
          running: true,
          tail: [...state.tail, ...event.lines].slice(-tailBound),
        });
        return;
      case 'finished':
        finishedCount++;
        set({
          seq: event.seq,
          running: false,
          cancelling: false,
          currentStep: null,
          steps: stepsFromReport(event.report),
          report: event.report,
        });
        return;
    }
  };

  const onMessage = (message: ChannelMessage) => {
    if (disposed || message.pipelineId !== pipelineId) return;
    const event = parseDeployEvent(message);
    if (event === null) return;
    if (event.deployId !== state.deployId) {
      // A run this controller is not tracking: adopt a started, or any
      // event while idle (a reconcile raced the subscribe), and ignore
      // the rest of a run that is not ours to narrate.
      if (event.event !== 'started' && state.deployId !== null) return;
      if (event.event !== 'started') {
        set({ deployId: event.deployId, seq: 0 });
      }
    }
    if (event.deployId === state.deployId && event.seq <= state.seq) return;
    applyEvent(event);
  };
  let unregister = monitor?.onMessage(onMessage) ?? null;
  /** The one subscription hold, while there is one. */
  let release: (() => void) | null = null;
  const hold = () => {
    if (release === null && monitor !== null) {
      release = monitor.watch(pipelineId);
    }
  };

  const reconcile = (status: DeployStatus) => {
    if (status.running) {
      const current = status.step ?? null;
      set({
        running: true,
        deployId: status.deployId ?? state.deployId,
        // The live seq continues from here; events at or below what we
        // last applied for this same deploy still drop.
        seq: status.deployId === state.deployId ? state.seq : 0,
        currentStep: current,
        steps: stepsFromStatus(current),
        tail: status.tail.slice(-tailBound),
        report: null,
      });
      return;
    }
    if (status.report !== undefined) {
      set({
        running: false,
        cancelling: false,
        deployId: status.deployId ?? state.deployId,
        currentStep: null,
        steps: stepsFromReport(status.report),
        tail: status.tail.slice(-tailBound),
        report: status.report,
      });
      return;
    }
    if (!state.running) {
      set({
        running: false,
        report: null,
        tail: status.tail.slice(-tailBound),
      });
    }
  };

  const fetchStatus = () => {
    if (client === null || !state.online) return;
    const n = ++requestSequence;
    void client.deployStatus(where()).then((result) => {
      if (n !== requestSequence || disposed) return;
      if (result.kind === 'ok') {
        reconcile(result.value);
      } else if (result.kind === 'error') {
        set({ failure: result.error, problem: null });
      } else {
        set({ problem: problemOf(result) });
      }
    });
  };

  /** Forgets the request in flight: its answer is dropped, and the next
   * status query says what is true. */
  const forgetOperation = () => {
    operationSequence++;
    starting = false;
  };

  /** Sends one operation. A deploy, a stop and a recreate differ only in
   * the call: one runs at a time, and each answers a report. */
  const operate = (
    send: (
      agent: AgentClient,
    ) => Promise<AgentResult<DeployReport, DeployError>>,
  ) => {
    if (client === null || !state.online || state.running || starting) return;
    starting = true;
    const n = ++operationSequence;
    const finishedBefore = finishedCount;
    set({ failure: null, problem: null });
    void send(client)
      .then((result) => {
        if (n !== operationSequence) return;
        starting = false;
        if (result.kind === 'ok') {
          // The finished event had this same report, and another tab's
          // operation may be running by now.
          if (finishedCount !== finishedBefore) return;
          set({
            running: false,
            cancelling: false,
            currentStep: null,
            steps: stepsFromReport(result.value),
            report: result.value,
          });
        } else if (result.kind === 'error') {
          set({ failure: result.error });
          if (result.error.error === 'busy') {
            // Another tab's operation is the running one: reconcile.
            fetchStatus();
          }
        } else {
          set({ problem: problemOf(result) });
        }
      })
      .catch(() => {
        if (n !== operationSequence) return;
        starting = false;
        set({ problem: { kind: 'unreachable' } });
      });
  };

  return {
    current: () => state,
    subscribe(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    setOnline(online) {
      // A dispose followed by online again (the shell's effect cleanup
      // and re-run) re-registers: dispose is the pipeline-close signal,
      // becoming online is the statement that this controller lives.
      if (online && disposed) {
        disposed = false;
        unregister = monitor?.onMessage(onMessage) ?? null;
        hold();
        fetchStatus();
        return;
      }
      if (online === state.online) return;
      requestSequence++;
      forgetOperation();
      set({ online, problem: null });
      if (online) {
        hold();
        fetchStatus();
      }
    },
    show() {
      set({ open: true });
      fetchStatus();
    },
    hide() {
      set({ open: false });
    },
    deploy() {
      operate((agent) => agent.deployPipeline(where()));
    },
    stop() {
      operate((agent) => agent.stopPipeline(where()));
    },
    recreate() {
      operate((agent) => agent.recreatePipeline(where()));
    },
    cancel() {
      if (
        client === null ||
        !state.online ||
        !state.running ||
        state.cancelling
      )
        return;
      set({ cancelling: true, failure: null, problem: null });
      void client.cancelDeploy(where()).then((result) => {
        if (disposed) return;
        if (result.kind === 'ok') {
          // Nothing claimed yet: the finished event confirms.
          return;
        }
        set({ cancelling: false });
        if (result.kind === 'error') {
          set({ failure: result.error });
          if (result.error.error === 'notFound') fetchStatus();
        } else {
          set({ problem: problemOf(result) });
        }
      });
    },
    dispose() {
      if (disposed) return;
      disposed = true;
      requestSequence++;
      forgetOperation();
      unregister?.();
      release?.();
      release = null;
    },
  };
}
