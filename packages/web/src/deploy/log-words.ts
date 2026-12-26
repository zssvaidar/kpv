// The container log viewer's words (#34, slice 2): one place for the
// titles, labels and messages the log section shows. The records are
// exhaustive over the generated enums, so a new reason or severity fails
// typecheck rather than rendering blank.

import type { DeployErrorKind, LogEndedReason } from '@kpv/schema';

import type { LogSeverity } from './logs.ts';
import { deployErrorWords } from './words.ts';

/** The title and controls of the log section, and the label of the button
 * that opens the closed panel, where Stop and Recreate are too (#33). */
export const logWords = {
  title: 'Container log',
  button: 'Logs and controls',
  searchLabel: 'Search',
  levelLabel: 'Level',
  hideUnknown: 'Hide lines with no known level',
  readAgain: 'Read again',
  jumpToNewest: 'Jump to newest',
  levelHint: 'Lines with no known level stay visible unless you hide them.',
  noRun:
    'No container log yet. It starts with the next successful deploy or recreate.',
  reading: 'Reading the log…',
  noLines: 'No lines yet.',
  noMatch: 'No line matches the filter.',
  newRun: 'A new run started. Lines of the run before it are no longer shown.',
} as const;

/** The levels in the filter, in severity order, with "all" first. */
export const severityFilterWords: Record<'all' | LogSeverity, string> = {
  all: 'All',
  debug: 'Debug',
  info: 'Info',
  warn: 'Warn',
  error: 'Error',
};

/** The word a line shows for its own level. */
export const severityWords: Record<LogSeverity, string> = {
  debug: 'Debug',
  info: 'Info',
  warn: 'Warn',
  error: 'Error',
};

/** Why the followed log ended. */
export const endedWords: Record<LogEndedReason, string> = {
  stopped: 'The log ended.',
  replaced: 'The log ended: a deploy or recreate was replacing this run.',
  failed:
    'Reading the container log failed on the agent. Deploy again to restart it.',
};

/**
 * The missing-line markers. Pending: a gap a later read could still fill.
 * Settled: a gap nothing can fill (evicted from the agent's ring, or
 * cut by this view's bound).
 */
export const missingWords = {
  pending: (count: number): string =>
    `${count} ${count === 1 ? 'line' : 'lines'} not received yet`,
  settled: (count: number): string =>
    `${count} ${count === 1 ? 'line is' : 'lines are'} no longer available`,
} as const;

/**
 * What a failed log read says, by kind. The deploy error words are not
 * reused where they claim "nothing was done" — reading a log would do
 * nothing anyway — so this record gives the log its own truth.
 */
export const logErrorWords: Record<DeployErrorKind, string> = {
  invalid:
    'The agent did not understand the log request: name a listed root and its pipeline directory.',
  notAuthorized:
    'This pipeline is not in an authorized project root any more, so its log cannot be read.',
  rootUnavailable:
    "This pipeline's project directory is unavailable, so its log cannot be read.",
  notFound: 'There is no pipeline in this directory any more.',
  unreadable:
    "This pipeline's pipeline.yaml could not be read, so its log cannot be read.",
  unavailable:
    "No generator is wired for this pipeline's language, so its log cannot be read.",
  prerequisites:
    'Docker and Compose v2 are needed, and they are not both available.',
  busy: deployErrorWords.busy,
  unsupported: deployErrorWords.unsupported,
  io: 'The container log could not be read.',
};
