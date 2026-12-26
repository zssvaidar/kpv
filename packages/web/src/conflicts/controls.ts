// What the conflict page offers (#44): whether an opened pipeline shows its
// summary, which choices a finding offers, and whether a choice can be sent
// now. Pure, so it is tested without a DOM.

import type {
  ConflictChoice,
  ConflictError,
  ConflictFinding,
  ConflictReport,
} from '@kpv/schema';

import { controlWords, type Control } from '../review/controls.ts';
import { entryWords } from './words.ts';

export interface ConflictsEntry {
  shown: boolean;
  /** How many findings are conflicts. */
  conflicts: number;
  /** Whether the report blocks the apply. */
  blocking: boolean;
  /** The control's words. */
  label: string;
}

/**
 * Read failures that say nothing worth a warning: a pipeline whose language
 * has no parser here has nothing to compare, and every such pipeline would
 * otherwise carry one.
 */
const quietFailures: ReadonlySet<ConflictError['error']> = new Set([
  'unavailable',
  'notFound',
]);

/**
 * Whether an opened pipeline offers the conflict page, and what its summary
 * says: shown when a file has a finding or is not parsed, when the report
 * blocks, or when the last read failed with a kind that is not quiet.
 */
export function conflictsEntry(
  report: ConflictReport | null,
  readFailure: ConflictError | null,
): ConflictsEntry {
  const files = report?.files ?? [];
  const conflicts = files.reduce(
    (count, file) =>
      count +
      file.findings.filter((finding) => finding.outcome === 'conflict').length,
    0,
  );
  const blocking = report?.blocked ?? false;
  const shown =
    files.some((file) => file.findings.length > 0 || file.state !== 'parsed') ||
    blocking ||
    (readFailure !== null && !quietFailures.has(readFailure.error));
  return {
    shown,
    conflicts,
    blocking,
    label: conflicts > 0 ? entryWords.resolve : entryWords.open,
  };
}

/**
 * The choices a finding offers: none but for a conflict about one stage;
 * only Keep the source when the tool holds no version of it, because the
 * agent refuses keepGraph there.
 */
export function offeredChoices(finding: ConflictFinding): ConflictChoice[] {
  if (finding.outcome !== 'conflict' || finding.blockId === undefined) {
    return [];
  }
  return finding.graph === undefined
    ? ['keepSource']
    : ['keepGraph', 'keepSource'];
}

const enabled: Control = { enabled: true, reason: null };

/** Whether a choice can be sent now, in the review's words when not. */
export function resolveControl(offline: string | null, busy: boolean): Control {
  if (offline !== null) {
    return { enabled: false, reason: controlWords.unavailable(offline) };
  }
  return busy ? { enabled: false, reason: controlWords.busy } : enabled;
}
