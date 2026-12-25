// What the replay stage inspector says (#30). Every status, error
// kind, not-run reason, validation action, outcome, step type, divergence
// kind and replay error kind has a sentence in an exhaustive record over the
// generated @kpv/schema union, so a regenerated schema that adds a value
// fails typecheck here rather than rendering blank. The words only describe
// what the #29 capture record says; they add no interpretation, re-execute
// nothing and recompute no outcome. The control words say what Run does
// before it is pressed: it runs the pipeline's own code on this computer,
// from the files as they are saved.

import type {
  ReplayDivergenceKind,
  ReplayError,
  ReplayErrorKind,
  ReplayNotRunReason,
  ReplayOutcome,
  ReplayRootReason,
  ReplayStageFailure,
  ReplayStageStatus,
  ReplayStepType,
  ReplayValidationAction,
} from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';

/** What happened at a stage, as #29 records its status. */
export const statusWords: Record<ReplayStageStatus, string> = {
  ok: 'Ran',
  filtered: 'Filtered out at this stage',
  error: 'Failed at this stage',
  timeout: 'Timed out at this stage',
  notRun: 'Not run',
};

/** How a stage failed, when its status is error. */
export const errorKindWords: Record<ReplayStageFailure, string> = {
  expression: 'An expression could not be evaluated against this payload.',
  validationFailed: "Validation failed (the step's action is fail)",
  invalidPayload:
    'The message is not valid for the declared source format; no step could run',
  raised: 'Custom code raised an error',
  invalidResult: 'Custom code returned something that is not a message',
  customCodeMissing:
    'The custom code file is missing or did not load on this machine',
  entrypointMissing:
    'The custom code file has no function with the entrypoint name',
};

/** Why a stage was not run, when its status is notRun. */
export const notRunReasonWords: Record<ReplayNotRunReason, string> = {
  upstreamError: 'Not run: an earlier stage failed',
  upstreamTimeout: 'Not run: an earlier stage timed out',
  customCodeNotRun: 'Not run: Go custom code is not executed in a local replay',
  toolchainMissing:
    'Not run: the interpreter this custom code needs is not installed',
  deadline: 'Not run: the replay deadline expired before this stage',
};

/** The validate action a stage recorded for an invalid message. */
export const validationActionWords: Record<ReplayValidationAction, string> = {
  drop: 'Invalid message dropped (validate action: drop)',
  deadLetter:
    'Invalid message would go to the dead-letter topic; recorded, not published',
  fail: 'Invalid message failed the pipeline (validate action: fail)',
};

/** How one message's replay ended. */
export const outcomeWords: Record<ReplayOutcome, string> = {
  ok: 'Reached the end of the pipeline',
  filtered: 'Filtered',
  error: 'Failed',
  timeout: 'Timed out',
  notRun: 'Not run',
};

/** The step type of a stage. */
export const stepTypeWords: Record<ReplayStepType, string> = {
  filter: 'Filter',
  transform: 'Transform',
  validate: 'Validate',
  customCode: 'Custom code',
};

/** A short label for each kind of divergence #29 reports. */
export const divergenceKindWords: Record<ReplayDivergenceKind, string> = {
  expressionEvaluation: 'Expression evaluation',
  customCodeExecution: 'Custom code execution',
  customCodeNotRun: 'Custom code not run',
  deadLetterSuppressed: 'Dead-letter suppressed',
  destinationSuppressed: 'Destination suppressed',
  timestamps: 'Timestamps',
  recordMetadataMissing: 'Message metadata missing',
};

/** A title for each kind of request a replay can be refused with. */
export const replayErrorWords: Record<ReplayErrorKind, string> = {
  invalid: 'The replay request was not valid.',
  notAuthorized: 'This pipeline is not in an authorized project root any more.',
  rootUnavailable: "This pipeline's project root is unavailable.",
  notFound: 'The pipeline or the saved message set is not there any more.',
  unreadable: 'pipeline.yaml or the saved messages file could not be read.',
  busy: 'The agent is already running as many replays as it allows at once.',
  io: 'The replay could not run for another reason.',
};

/** Why a stored root is unavailable, in the picker's words. */
export const replayRootReasonWords: Record<ReplayRootReason, string> =
  unavailableWords;

/** The sentence for one refused replay: title and the agent's message verbatim. */
export function replayErrorSentence(error: ReplayError): string {
  const reason =
    error.error === 'rootUnavailable' && error.reason !== undefined
      ? ` ${replayRootReasonWords[error.reason]}`
      : '';
  return `${replayErrorWords[error.error]} ${error.message}${reason}`;
}

/** The three honesty headers and plain-rendering notes for a comparison. */
export const comparisonWords = {
  identicalJson:
    'Unchanged: output equals input (compared as parsed values; original formatting is not captured)',
  identicalText: 'Unchanged: output is byte-identical to input',
  fieldDiff: 'Changed fields are highlighted.',
  textPlain:
    'Text payload: shown side by side as text; no diff highlighting is claimed.',
  formatMismatch:
    'The input and output formats differ, so they are shown side by side with no highlighting.',
  boundsPlain:
    'Diff unavailable for this payload: too large or too deep to compare safely',
} as const;

/** What the controller says when the Run control cannot send. */
export const replayControlWords = {
  title: 'Replay stage inspector',
  run: 'Run replay',
  running: 'A replay is running',
  offlineReason: 'Replay needs a connection to the agent',
  setsNotRead: 'The saved message sets have not been read yet.',
  noSets: 'There are no saved message sets yet. Add one under Test messages.',
  noneChosen: 'Choose a saved message set to replay.',
  inFlight: 'A replay is running',
  show: 'Replay a message set',
  hide: 'Hide',
  setLabel: 'Saved message set',
  setOption: (name: string, count: number) =>
    `${name} (${count} message${count === 1 ? '' : 's'})`,
  readSets: 'Read the sets again',
  usesSaved:
    'A replay uses pipeline.yaml, the custom code and the message set as they are saved on disk. Unsaved changes are not used.',
  runsCode:
    "Run executes this pipeline's own Python or TypeScript code on this computer. That code can reach your files and the network. The replay itself sends nothing to Kafka.",
  resultOf: (name: string) =>
    `Result for the set ${name}, from the files as they were when it ran.`,
  runThrew: 'The replay request failed before an answer arrived.',
  setsThrew: 'The saved message sets could not be read.',
  metaUnknown:
    'Keys and headers are not shown: the saved messages could not be read, or changed while the replay ran.',
  noResult: 'No replay result yet.',
  emptyResult: 'The replay answered with no messages.',
  noStages: 'This message has no processing stages.',
  noInputPayload: 'No input payload was captured for this stage.',
  notRunNoInput: 'This stage did not run, so it received no input.',
  noKey: 'no key',
  emptyValue: '(empty)',
  noValue: 'no value',
  base64: 'base64',
  expand: 'Expand',
  inputHeading: 'Input',
  outputHeading: 'Output',
  keyHeading: 'Key',
  headersHeading: 'Headers',
  divergenceHeading: 'Where this run differs from the deployed runtime',
  previousMessage: 'Previous message',
  nextMessage: 'Next message',
  previousStage: 'Previous stage',
  nextStage: 'Next stage',
  messageLabel: (position: number, total: number) =>
    `Message ${position} of ${total}`,
} as const;

/** The render-cap marker for a side of a payload. */
export function lineMarker(
  shown: number,
  total: number | 'unknown',
  atHardCap: boolean,
): string {
  if (total === 'unknown') {
    return atHardCap
      ? `Showing first ${shown} lines (limit reached; cannot expand further)`
      : `Showing first ${shown} lines (more lines not counted)`;
  }
  const base = `Showing first ${shown} of ${total} lines`;
  return atHardCap ? `${base} (limit reached; cannot expand further)` : base;
}
