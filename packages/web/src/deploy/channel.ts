// The deploy channel payload (#32, slice 2), narrowed: the channel
// envelope's payload is an open object by design (schema/
// channel.schema.json), and this is the one place its deploy shape is
// checked before any of it reaches state. A message that is not a
// well-formed deploy event — wrong kind, missing fields, a finished
// event whose report does not parse — is ignored whole, never partly
// applied.

import type {
  ChannelMessage,
  DeployReport,
  DeployStepName,
  DeployStepStatus,
} from '@kpv/schema';
import { deployReportSchema } from '@kpv/schema';

/** A deploy's steps in the order they run, as its report lists them. */
export const deployStepOrder: DeployStepName[] = [
  'prerequisites',
  'validation',
  'environment',
  'generate',
  'up',
  'cleanup',
];

/** A recreate's steps in the order they run: a deploy's with the down
 * before the up. It holds every step name, a stop's one step included. */
export const recreateStepOrder: DeployStepName[] = [
  'prerequisites',
  'validation',
  'environment',
  'generate',
  'down',
  'up',
  'cleanup',
];

/** A step's state while an operation runs: its report status, or running. */
export type DeployStepState = DeployStepStatus | 'running';

export type DeployEvent =
  | { event: 'started'; deployId: string; seq: number }
  | {
      event: 'step';
      deployId: string;
      seq: number;
      step: DeployStepName;
      status: DeployStepState;
    }
  | {
      event: 'output';
      deployId: string;
      seq: number;
      step: DeployStepName;
      stream: 'stdout' | 'stderr';
      lines: string[];
    }
  | { event: 'finished'; deployId: string; seq: number; report: DeployReport };

const stepStates: DeployStepState[] = ['running', 'ok', 'failed', 'skipped'];

const isStepName = (value: unknown): value is DeployStepName =>
  typeof value === 'string' && (recreateStepOrder as string[]).includes(value);

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === 'object' && value !== null && !Array.isArray(value);

/**
 * Parses one channel message as a deploy event, or null when it is not
 * one (another kind, or a malformed payload). Extra fields are
 * tolerated — the payload is open by design — but every field the
 * event kind needs must be present and right.
 */
export function parseDeployEvent(message: ChannelMessage): DeployEvent | null {
  if (message.kind !== 'deploy') return null;
  const payload = message.payload;
  if (!isRecord(payload)) return null;
  const { event, deployId, seq } = payload;
  if (typeof deployId !== 'string' || deployId === '') return null;
  if (typeof seq !== 'number' || !Number.isInteger(seq) || seq < 1) return null;
  switch (event) {
    case 'started':
      return { event, deployId, seq };
    case 'step': {
      if (!isStepName(payload.step)) return null;
      if (
        typeof payload.status !== 'string' ||
        !(stepStates as string[]).includes(payload.status)
      ) {
        return null;
      }
      return {
        event,
        deployId,
        seq,
        step: payload.step,
        status: payload.status as DeployStepState,
      };
    }
    case 'output': {
      if (!isStepName(payload.step)) return null;
      if (payload.stream !== 'stdout' && payload.stream !== 'stderr')
        return null;
      if (!Array.isArray(payload.lines) || payload.lines.length === 0)
        return null;
      if (!payload.lines.every((line) => typeof line === 'string')) return null;
      return {
        event,
        deployId,
        seq,
        step: payload.step,
        stream: payload.stream,
        lines: payload.lines,
      };
    }
    case 'finished': {
      const parsed = deployReportSchema.safeParse(payload.report);
      if (!parsed.success) return null;
      return {
        event,
        deployId,
        seq,
        report: parsed.data as unknown as DeployReport,
      };
    }
    default:
      return null;
  }
}
