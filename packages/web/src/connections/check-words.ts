// What the connection screen says about a check (#25): one record per kind,
// each exhaustive over the generated type, and the one place that decides
// whether a check succeeded. The agent's own sentence about a failure is
// shown as it is: it is fixed per kind and quotes no host, broker text or
// credential. Beside it, `networkExplanation` says what the check's own facts
// (#45) say about Docker's network: the advertised addresses, or whether this
// computer reaches a bootstrap address.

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

/** A host that is this computer from outside a container and the container
 * itself from inside. */
const loopbackHosts = new Set(['localhost', '127.0.0.1', '[::1]']);

/** The host of a host:port address, as it is written (an IPv6 host keeps
 * its brackets). */
const hostOf = (address: string): string => {
  const colon = address.lastIndexOf(':');
  return (colon === -1 ? address : address.slice(0, colon)).toLowerCase();
};

/** "A", "A and B", "A, B and C". */
const joinAddresses = (addresses: readonly string[]): string =>
  addresses.length <= 1
    ? addresses.join('')
    : `${addresses.slice(0, -1).join(', ')} and ${addresses[addresses.length - 1] ?? ''}`;

const advertiseAdvice =
  "An address can work from this computer and still not from a container. Make the broker advertise an address containers can reach, such as host.docker.internal, or on Linux use the pipeline's Host network mode if the address works from this computer.";

/**
 * What the check's own facts say about why Docker could not reach the
 * broker (#45), beside the agent's fixed sentence, which names no address.
 */
export function networkExplanation(result: ProbeResult): string[] {
  switch (result.failure?.kind) {
    case 'advertisedListener': {
      const addresses = result.advertised;
      if (addresses === undefined) {
        return [
          'The address the broker advertised could not be read.',
          advertiseAdvice,
        ];
      }
      const told =
        addresses.length === 1
          ? `The broker told the client to use ${joinAddresses(addresses)}, and a container cannot reach that address.`
          : `The broker told the client to use ${joinAddresses(addresses)}, and a container cannot reach those addresses.`;
      const loopback = addresses.some((address) =>
        loopbackHosts.has(hostOf(address)),
      );
      return [
        told,
        ...(loopback
          ? [
              'Inside a container, localhost is the container itself, not this computer.',
            ]
          : []),
        advertiseAdvice,
      ];
    }
    case 'dns':
    case 'timeout':
      // true proves only that something accepts connections there.
      if (result.reachableFromHost === true) {
        return [
          "This computer can connect to a bootstrap address, but a container cannot. The broker may listen only on this computer: make it reachable from Docker, or on Linux use the pipeline's Host network mode.",
        ];
      }
      if (result.reachableFromHost === false) {
        return [
          "This computer could not connect to a bootstrap address either, so the cause is not only Docker's network.",
        ];
      }
      return [];
    default:
      return [];
  }
}
