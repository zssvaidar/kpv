// The deploy view's owning state (#32, slice 2): every request it makes,
// through the one client, for one opened pipeline, and every deploy
// channel event its monitor registration receives. It mirrors the
// generated controller (`generated/controller.ts`): per opened entry,
// `setOnline`, and a sequence guard on its requests. It sends nothing
// while offline, starts nothing while a deploy runs (the agent's busy
// answer is the backstop, not the guard), and subscribes on becoming
// online, reconciling from the status query because the channel has
// no replay. Its subscription is one hold on the monitor's `watch`:
// taken on becoming online, kept through a disconnect (the monitor
// subscribes again on reconnect), released on dispose.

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
  /** Cancels the running deploy. Its effect shows only when the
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
  deployStepOrder.map((step) => {
    const found = report.steps.find((candidate) => candidate.step === step);
    return { step, status: found?.status ?? 'skipped' };
  });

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
          steps: state.steps.map((row) =>
            row.step === event.step ? { ...row, status: event.status } : row,
          ),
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
      const at = current === null ? -1 : deployStepOrder.indexOf(current);
      set({
        running: true,
        deployId: status.deployId ?? state.deployId,
        // The live seq continues from here; events at or below what we
        // last applied for this same deploy still drop.
        seq: status.deployId === state.deployId ? state.seq : 0,
        currentStep: current,
        steps: deployStepOrder.map((step, index) => ({
          step,
          status:
            index < at
              ? ('ok' as const)
              : index === at
                ? ('running' as const)
                : ('skipped' as const),
        })),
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
      starting = false;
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
      if (client === null || !state.online || state.running || starting) return;
      starting = true;
      set({ failure: null, problem: null });
      void client.deployPipeline(where()).then((result) => {
        starting = false;
        if (disposed) return;
        if (result.kind === 'ok') {
          // The finished event may already have applied this report;
          // either way the report is final now.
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
            // Another tab's deploy is the running one: reconcile.
            fetchStatus();
          }
        } else {
          set({ problem: problemOf(result) });
        }
      });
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
      unregister?.();
      release?.();
      release = null;
    },
  };
}
