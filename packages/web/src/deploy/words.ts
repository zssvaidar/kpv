// What the deploy view says (#32, slice 2): a word for every step, every
// step state and every problem and error kind the deploy schema carries.
// The records are exhaustive over the generated enums, so a new enum
// value fails typecheck rather than rendering blank. A deploy, a stop and
// a recreate (#33) share these words, so each is true for all three.

import type {
  DeployError,
  DeployErrorKind,
  DeployFindingLevel,
  DeployNetworking,
  DeployProblem,
  DeployProblemKind,
  DeployStepName,
  DeployTranslation,
} from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';
import type { DeployStepState } from './channel.ts';
import type { FindingCounts } from './findings.ts';

/** What the page can start. No answer names it: `operationOf` in
 * `restart.ts` reads it from a report's steps. */
export type Operation = 'deploy' | 'stop' | 'recreate';

/** The steps' names, in the order they run. */
export const stepWords: Record<DeployStepName, string> = {
  prerequisites: 'Prerequisites',
  validation: 'Validation',
  environment: 'Environment',
  generate: 'Generate',
  down: 'Stop',
  up: 'Up',
  cleanup: 'Cleanup',
};

/** What state a step is in while its operation runs or has run. */
export const stepStateWords: Record<DeployStepState, string> = {
  running: 'running',
  ok: 'ok',
  failed: 'failed',
  skipped: 'not reached',
};

/** Why an operation that ran did not complete cleanly. */
export const problemKindWords: Record<DeployProblemKind, string> = {
  validationFailed:
    'Validation found an error, so nothing was written, generated or built.',
  conflicts:
    'Generated files would be overwritten, so nothing was built or started. Resolve them in the generated-files view, then try again.',
  generatorFailed: 'A generator failed, so nothing was built or started.',
  generateFailed: 'Generation failed, so nothing was built or started.',
  environmentRefused:
    'The connection environment was refused, so nothing was generated or built.',
  downFailed:
    'Stopping the pipeline failed, so its container may still be running.',
  upFailed: 'The compose up run failed.',
};

/** What a refused request says, by kind (the handler's table). */
export const deployErrorWords: Record<DeployErrorKind, string> = {
  invalid:
    'The agent did not understand the request: name a listed root and its pipeline directory.',
  notAuthorized:
    'This pipeline is not in an authorized project root any more, so nothing was done.',
  rootUnavailable:
    "This pipeline's project directory is unavailable, so nothing was done.",
  notFound: 'There is no pipeline in this directory any more.',
  unreadable:
    "This pipeline's pipeline.yaml could not be read, so nothing was done.",
  unavailable:
    "No generator is wired for this pipeline's language yet, so nothing was done.",
  prerequisites:
    'Docker and Compose v2 are needed for this, and they are not both available.',
  busy: 'A deploy, stop or recreate is already running for this pipeline.',
  unsupported:
    'Host networking works only on Linux, so nothing was done. Choose Docker (bridge) networking for this pipeline.',
  io: 'This could not be done for the pipeline.',
};

/** The sentence for one typed error, with its root reason and, for
 * prerequisites, each failing entry's own sentence where it has them. */
export const deployErrorSentence = (error: DeployError): string => {
  const base = deployErrorWords[error.error];
  if (error.error === 'rootUnavailable' && error.reason !== undefined) {
    return `${base} ${unavailableWords[error.reason]}`;
  }
  if (error.error === 'prerequisites' && error.sentences !== undefined) {
    return `${base} ${error.sentences.join(' ')}`;
  }
  return base;
};

/** What a report's problem says, naming what it is about where it has one. */
export const problemSentence = (problem: DeployProblem): string => {
  const base = problemKindWords[problem.kind];
  switch (problem.kind) {
    case 'validationFailed':
      return base;
    case 'conflicts':
      return problem.paths === undefined
        ? base
        : `${base} (${problem.paths.join(', ')})`;
    case 'generateFailed':
      return problem.paths === undefined
        ? base
        : `${base} (${problem.paths.join(', ')})`;
    case 'generatorFailed':
      return problem.generator === undefined
        ? base
        : `${base} (${problem.generator})`;
    case 'environmentRefused': {
      const about = [
        problem.variable === undefined ? null : `variable ${problem.variable}`,
        problem.blockId === undefined ? null : `block ${problem.blockId}`,
        problem.connection === undefined
          ? null
          : `connection ${problem.connection}`,
      ].filter((part) => part !== null);
      return about.length === 0 ? base : `${base} (${about.join('; ')})`;
    }
    case 'downFailed':
      return problem.processKind === undefined
        ? base
        : `${base} (${problem.processKind})`;
    case 'upFailed':
      return problem.processKind === undefined
        ? base
        : `${base} (${problem.processKind})`;
  }
};

/** What a report without a problem says, by its operation. */
export const completedWords: Record<Operation, string> = {
  deploy: 'Deployed: every step completed.',
  stop: 'Stopped: this pipeline has no container now.',
  recreate: 'Recreated: every step completed.',
};

/** What a recreate that failed left of the version before it. */
export const recreateLeftWords = {
  notStopped: 'Nothing was stopped, so a version that was running still runs.',
  gone: 'The previous version is not running.',
  goneNotCleaned:
    'The previous version is not running. The cleanup failed too, so parts of the new one may be left.',
} as const;

export const deployWords = {
  title: 'Deploy',
  deploy: 'Deploy',
  // Stop asks nothing: it removes only the container and its network, and
  // Deploy starts the pipeline again.
  stop: 'Stop',
  recreate: 'Recreate',
  recreateQuestion:
    'Recreate this pipeline? It is stopped first, then built and started again from the files as they are now. It processes nothing until the new container has started. A message in progress when it stops may be processed twice.',
  cancel: 'Cancel',
  show: 'Show progress',
  close: 'Close',
  running: (step: DeployStepName) => `${stepWords[step]}… running`,
  alreadyRunning: deployErrorWords.busy,
  onlyRunning:
    'Only a running pipeline can be recreated. Use Deploy to start it.',
  nothingToStop: 'There is nothing to stop: the pipeline is not running.',
  runsUnknown: 'It is not known whether the pipeline runs.',
  noOutput: 'No output yet.',
  unavailable: (offline: string) => `Unavailable: ${offline}`,
} as const;

/** A finding's level as a word (#36); the colour only repeats it. */
export const findingLevelWords: Record<DeployFindingLevel, string> = {
  error: 'Error',
  warning: 'Warning',
};

/** How many errors and warnings, leaving out a zero: "1 error, 2
 * warnings". Empty when both are zero. */
export const findingCountWords = (counts: FindingCounts): string =>
  [
    counts.errors === 0
      ? null
      : `${counts.errors} ${counts.errors === 1 ? 'error' : 'errors'}`,
    counts.warnings === 0
      ? null
      : `${counts.warnings} ${counts.warnings === 1 ? 'warning' : 'warnings'}`,
  ]
    .filter((part) => part !== null)
    .join(', ');

/** The deploy summary's count of what the last run found. */
export const lastRunFindings = (counts: FindingCounts): string =>
  `Last run: ${findingCountWords(counts)}`;

/** The words of the findings list and of a block's mark (#36). The
 * findings are from the last run: the page may show edits made since. */
export const findingWords = {
  title: 'Found by the last run',
  note: 'These are from the last run. Changes made since then are checked on the next one.',
  wholePipeline: 'The whole pipeline',
  notShown: '(not in the pipeline shown)',
  selectBlock: (kind: string, id: string) =>
    `Select ${kind} ${id} on the graph`,
  markTitle: (messages: readonly string[]) =>
    `From the last run: ${messages.join('; ')}`,
} as const;

/** The network modes' names (#45), as Docker itself calls them. */
export const networkModeNames: Record<DeployNetworking['mode'], string> = {
  docker: 'Docker (bridge)',
  host: 'Host (Linux only)',
};

/** What each mode does to the pipeline's broker addresses. */
export const networkModeHints: Record<DeployNetworking['mode'], string> = {
  docker:
    'The container has its own network. A broker address on this computer, such as localhost, is written for it as host.docker.internal.',
  host: "The container shares this computer's network, with no isolation, and broker addresses are used as they are. It works only on Linux: on another system the deploy is refused.",
};

/** The words of the network mode control and of a report's mode (#45). */
export const networkWords = {
  title: 'Network mode',
  applies:
    'A change applies on the next deploy or recreate after you save it. A running container keeps its network mode until then.',
  unsavedMode: (saved: DeployNetworking['mode']) =>
    `Not saved yet: a deploy or recreate uses ${networkModeNames[saved]} until you save.`,
  lastRunMode: (mode: DeployNetworking['mode']) =>
    `Network mode of the last run: ${networkModeNames[mode]}.`,
  translated: 'Broker addresses changed for the container:',
  translation: (translation: DeployTranslation) =>
    `${translation.blockId}: ${translation.from} was written as ${translation.to}`,
  noTranslation: 'No broker address was changed.',
} as const;
