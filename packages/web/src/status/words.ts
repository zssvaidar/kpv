// What the runtime status says (#35, slice 2): a label and tone for every
// state, a sentence for every reason and every view. The records are
// exhaustive over the generated enums and the switch over the view kinds,
// so a new value fails typecheck rather than rendering blank. The word
// carries the meaning; a badge's colour only repeats it.

import type { RuntimeState, StatusReason } from '@kpv/schema';

import { describeRequestProblem } from '../connection/describe.ts';
import type { RuntimeStatus } from './channel.ts';
import { watchLimit, type StatusView } from './controller.ts';

export type StatusTone = 'ok' | 'pending' | 'down' | 'idle' | 'unknown';

export const stateWords: Record<
  RuntimeState,
  { label: string; tone: StatusTone }
> = {
  neverDeployed: { label: 'Never deployed', tone: 'idle' },
  stopped: { label: 'Stopped', tone: 'idle' },
  running: { label: 'Running', tone: 'ok' },
  restarting: { label: 'Restarting', tone: 'pending' },
  failed: { label: 'Failed', tone: 'down' },
  unknown: { label: 'Unknown', tone: 'unknown' },
};

/** Why the state is unknown because Docker could not be reached. */
export const reasonWords: Record<StatusReason, string> = {
  notInstalled: 'Docker is not installed.',
  daemonUnreachable: 'The Docker daemon did not answer.',
  permissionDenied: 'The agent is not allowed to use Docker.',
  failed: 'Docker could not be checked.',
  timedOut: 'Docker did not answer in time.',
  unsupported: 'Checking Docker is not supported on this system.',
};

/** The state a view shows: the status's own when known, else unknown. */
export const viewState = (view: StatusView): RuntimeState =>
  view.kind === 'known' ? view.status.state : 'unknown';

function knownSentence(status: RuntimeStatus): string {
  const { state, exitCode, reason } = status;
  switch (state) {
    case 'running':
      return 'Running.';
    case 'restarting':
      return 'Restarting.';
    case 'neverDeployed':
      return 'Never deployed.';
    case 'failed':
      if (exitCode === undefined) return 'Failed.';
      if (exitCode === 0) {
        return 'Failed: a container ran out of memory (exit code 0).';
      }
      return `Failed: a container exited with code ${exitCode}.`;
    case 'stopped':
      return exitCode === undefined
        ? 'Stopped: it was deployed before and has no container now.'
        : `Stopped: its container exited with code ${exitCode}.`;
    case 'unknown':
      return reason === undefined
        ? 'Unknown: its containers are in no state that says running or stopped.'
        : `Unknown. ${reasonWords[reason]}`;
  }
}

/**
 * The sentence for a view. `offline` is the connection's label while
 * disconnected, else null.
 */
export function statusSentence(
  view: StatusView,
  offline: string | null,
): string {
  switch (view.kind) {
    case 'known':
      return knownSentence(view.status);
    case 'checking':
      return 'Unknown: not checked yet.';
    case 'disconnected':
      return offline === null
        ? 'Unknown: no connection to the agent.'
        : `Unknown: no connection to the agent (${offline}).`;
    case 'duplicate':
      return 'Unknown: another pipeline has this id, so its status cannot be told apart.';
    case 'notWatched':
      return `Unknown: only the first ${watchLimit} pipelines in the list are watched. Open this one to see its status.`;
    case 'unreadable':
      return 'Unknown: the agent sent a status this page does not understand.';
    case 'refused':
      return `Unknown: ${view.error.message}`;
    case 'problem':
      return `Unknown: ${describeRequestProblem(view.problem).detail}`;
  }
}

const pad = (n: number, width = 2) => String(n).padStart(width, '0');

/**
 * When a status was derived, in whole seconds and always UTC, built from
 * UTC parts and never the locale. A value that does not parse comes back
 * as it is.
 */
export function checkedAt(derivedAt: string): string {
  const time = new Date(derivedAt);
  if (Number.isNaN(time.getTime())) return derivedAt;
  return (
    `${pad(time.getUTCFullYear(), 4)}-${pad(time.getUTCMonth() + 1)}-${pad(time.getUTCDate())} ` +
    `${pad(time.getUTCHours())}:${pad(time.getUTCMinutes())}:${pad(time.getUTCSeconds())} UTC`
  );
}
