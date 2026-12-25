// What the sampled messages section says (#31). The records are exhaustive
// over the generated enums, so a new error kind or outcome fails typecheck
// rather than rendering blank. These words describe a null key as "null",
// not as the replay inspector's "no key": here the key is a Kafka field
// shown as it came.

import type { SampleError, SampleErrorKind, SampleOutcome } from '@kpv/schema';

/** A title for each kind of sample the agent could not take. */
export const sampleErrorWords: Record<SampleErrorKind, string> = {
  invalid: 'The agent did not accept the sample request.',
  notFound: 'There is no connection with this name.',
  topicMissing: 'The topic does not exist on this cluster.',
  dns: 'A broker address could not be resolved.',
  tls: 'The TLS handshake with the broker failed.',
  auth: 'The broker refused the credentials.',
  advertisedListener:
    'The broker sent the client to an advertised address that could not be used.',
  timeout: 'The broker did not answer within the time limit.',
  busy: 'The agent is already taking as many samples as it allows at once.',
  io: 'The sample could not be taken for another reason.',
};

/** The title, the agent's message as given, and each problem it named. */
export const sampleErrorSentence = (error: SampleError): string => {
  const parts = [sampleErrorWords[error.error], error.message];
  for (const problem of error.problems ?? []) {
    parts.push(
      problem.pointer === ''
        ? problem.message
        : `${problem.pointer}: ${problem.message}`,
    );
  }
  return parts.join(' ');
};

/** How the wait for messages ended. */
export const outcomeWords: Record<SampleOutcome, string> = {
  count: 'The number of messages asked for arrived.',
  idle: 'No new message arrived for a while. Sampling starts at the latest end, so this does not mean the topic is empty.',
  timeout: 'The time limit passed, so the list may be partial.',
};

export const metadataWords = {
  section: 'Sampled messages',
  band: 'Kafka metadata',
  message: 'Message',
  partition: 'Partition',
  offset: 'Offset',
  timestamp: 'Timestamp',
  timestampType: '(type not reported)',
  key: 'Key',
  headers: 'Headers',
  noHeaders: 'No headers',
  nullKey: 'null',
  emptyKey: '(empty)',
  noValue: 'no value',
  base64: '(base64)',
  notDecoded: 'Binary values are shown as base64 and are not decoded.',
  connection: 'Connection',
  topic: 'Topic',
  count: 'Messages (1 to 100)',
  sample: 'Sample',
  sampling: 'Sampling\u2026',
  show: 'Sampled messages',
  hide: 'Hide',
  noMessages: 'No messages arrived.',
  noneSelected: 'Select a message to see its metadata.',
  use: 'Use in a message set',
} as const;
