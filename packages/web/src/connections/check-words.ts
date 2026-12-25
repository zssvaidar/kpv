// What the connection screen says about a check (#25): one record per kind,
// each exhaustive over the generated type, and the one place that decides
// whether a check succeeded. The agent's own sentence about a failure is
// shown as it is: it is fixed per kind and quotes no host, broker text or
// credential.

import type {
  ConnectionsErrorKind,
  ProbeFailureKind,
  ProbeResult,
  ProbeTopicState,
} from '@kpv/schema';

import type { CheckBlocker } from './controller.ts';

/**
 * Whether a check that ran succeeded. Only a result that claims everything
 * it was asked for is 'ok'; one that claims neither success nor a failure is
 * 'failed', so success is never said by default.
 */
export function checkOutcome(
  result: ProbeResult,
  topic: string | null,
): 'ok' | 'failed' {
  return result.reachable &&
    result.authenticated &&
    result.failure === undefined &&
    (topic === null || result.topic === 'present')
    ? 'ok'
    : 'failed';
}

/** Why a connection cannot be checked now, beside its disabled button. */
export const blockerWords: Record<CheckBlocker, string> = {
  offline: 'The agent is not connected.',
  saving: 'A change is being saved.',
  running: 'This check is still running.',
  topic:
    'A topic is letters, digits, dots, underscores or hyphens, at most 249 characters.',
};

/** A failure's short title, above the agent's sentence. */
export const failureTitles: Record<ProbeFailureKind, string> = {
  dns: 'Host name not found',
  timeout: 'No broker answered',
  tls: 'TLS failed',
  auth: 'Sign-in rejected',
  advertisedListener: 'The advertised address cannot be reached',
  topicMissing: 'Topic not found',
  connectionValues: 'The connection cannot be used as saved',
};

/** A failed result that names no failure. */
export const unexplainedFailure = 'The check did not succeed.';

const couldNotRun = 'The check could not run.';

/** Why the agent did not run a check. */
export const refusalWords: Record<ConnectionsErrorKind, string> = {
  prerequisites: 'The check needs Docker, and it is not available.',
  notFound: 'There is no connection with this name any more.',
  invalid: couldNotRun,
  duplicateName: couldNotRun,
  referenced: couldNotRun,
  io: couldNotRun,
};

const topicStates: Record<ProbeTopicState, string> = {
  present: 'exists',
  missing: 'missing',
};

/** What is known of the topic a check was asked about. */
export const topicWords = (state: ProbeTopicState | undefined): string =>
  state === undefined ? 'not checked' : topicStates[state];
