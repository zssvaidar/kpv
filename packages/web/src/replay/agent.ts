// The replay inspector's way to the agent (#30): the ReplayAgent the
// controller is given, over the one client. It lists the pipeline's saved
// message sets and replays one by name. A replay runs the pipeline's own
// code on this computer, so run() is called only by the controller's run(),
// which only the Run button calls. What it answers stays in memory: never
// stored, logged or written to the console.

import type { MessagesError, MessagesSet, PipelineLocation } from '@kpv/schema';

import type {
  AgentClient,
  AgentResult,
  ReplaySetRequest,
} from '../api/client.ts';
import { problemWords } from '../blocks/source-buffer.ts';
import type { RequestProblem } from '../connection/describe.ts';
import { messagesErrorSentence } from '../messages/words.ts';
import type { ReplayAgent, ReplayRun, ReplaySets } from './controller.ts';

/** The sentence for an answer that was neither ok nor the typed error. */
const problemSentence = (
  result: Exclude<AgentResult<unknown, unknown>, { kind: 'ok' | 'error' }>,
): string => {
  const problem: RequestProblem =
    result.kind === 'failed'
      ? { kind: 'failed', status: result.status }
      : { kind: result.kind };
  return problemWords(problem);
};

const unreachable = (): string => problemWords({ kind: 'unreachable' });

export function createReplayAgent(
  client: AgentClient | null,
  location: PipelineLocation,
): ReplayAgent {
  const where = (): PipelineLocation =>
    location.directory === undefined
      ? { root: location.root }
      : { root: location.root, directory: location.directory };

  return {
    async listSets(): Promise<ReplaySets> {
      if (client === null) return { kind: 'problem', sentence: unreachable() };
      const answer = await client.listMessageSets(where());
      if (answer.kind === 'ok') return { kind: 'ok', sets: answer.value.sets };
      if (answer.kind === 'error') {
        return {
          kind: 'problem',
          sentence: messagesErrorSentence(answer.error),
        };
      }
      return { kind: 'problem', sentence: problemSentence(answer) };
    },

    async run(setName): Promise<ReplayRun> {
      if (client === null) return { kind: 'problem', sentence: unreachable() };
      // The replay reads the saved messages file itself, so the page shows a
      // message's key and headers only when the file did not change around
      // the run: the set is read before it, the list after, and the file's
      // hash and the number of messages must match. Otherwise the keys shown
      // could belong to other messages than the ones replayed.
      const before: AgentResult<MessagesSet, MessagesError> =
        await client.readMessageSet({ ...where(), name: setName });
      const request: ReplaySetRequest = { ...where(), setName };
      const replay = await client.replayPipeline(request);
      if (replay.kind === 'error')
        return { kind: 'refused', error: replay.error };
      if (replay.kind !== 'ok') {
        return { kind: 'problem', sentence: problemSentence(replay) };
      }
      const result = replay.value;
      if (before.kind !== 'ok') return { kind: 'ok', result, inputs: null };
      const after = await client.listMessageSets(where());
      const unchanged =
        after.kind === 'ok' &&
        after.value.sha256 === before.value.sha256 &&
        before.value.messages.length === result.messages.length;
      return {
        kind: 'ok',
        result,
        inputs: unchanged ? before.value.messages : null,
      };
    },
  };
}
