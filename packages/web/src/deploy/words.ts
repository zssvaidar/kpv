// What the deploy view says (#32, slice 2): a word for every step, every
// step state and every problem and error kind the deploy schema carries.
// The records are exhaustive over the generated enums, so a new enum
// value fails typecheck rather than rendering blank.

import type {
  DeployError,
  DeployErrorKind,
  DeployProblem,
  DeployProblemKind,
  DeployStepName,
} from '@kpv/schema';

import { unavailableWords } from '../picker/words.ts';
import type { DeployStepState } from './channel.ts';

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

/** What state a step is in while its deploy runs or has run. */
export const stepStateWords: Record<DeployStepState, string> = {
  running: 'running',
  ok: 'ok',
  failed: 'failed',
  skipped: 'not reached',
};

/** Why a deploy that ran did not complete cleanly. */
export const problemKindWords: Record<DeployProblemKind, string> = {
  validationFailed:
    'Validation stopped the deploy: an error finding was reported, so nothing was written, generated or built.',
  conflicts:
    'Generation stopped the deploy: generated files would be overwritten. Resolve them in the generated-files view, then deploy again.',
  generatorFailed: 'A generator failed, so nothing was built or started.',
  generateFailed: 'Generation failed, so nothing was built or started.',
  environmentRefused:
    'The connection environment was refused, so nothing was generated or built.',
  downFailed:
    'Stopping the pipeline failed, so its container may still be running.',
  upFailed: 'The compose up run failed.',
};

/** What a refused deploy request says, by kind (the handler's table). */
export const deployErrorWords: Record<DeployErrorKind, string> = {
  invalid:
    'The agent did not understand the request: name a listed root and its pipeline directory.',
  notAuthorized:
    'This pipeline is not in an authorized project root any more, so nothing was deployed.',
  rootUnavailable:
    "This pipeline's project directory is unavailable, so nothing was deployed.",
  notFound: 'There is no pipeline in this directory any more.',
  unreadable:
    "This pipeline's pipeline.yaml could not be read, so nothing was deployed.",
  unavailable:
    "No generator is wired for this pipeline's language yet, so nothing was deployed.",
  prerequisites:
    'Docker and Compose v2 are needed to deploy, and they are not both available.',
  busy: 'A deploy is already running for this pipeline.',
  io: 'The pipeline could not be deployed.',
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

export const deployWords = {
  title: 'Deploy',
  deploy: 'Deploy',
  cancel: 'Cancel',
  show: 'Show deploy',
  close: 'Close',
  running: (step: DeployStepName) => `${stepWords[step]}… running`,
  alreadyRunning: 'A deploy is already running for this pipeline.',
  deployed: 'Deployed: every step completed.',
  noOutput: 'No output yet.',
  unavailable: (offline: string) => `Unavailable: ${offline}`,
} as const;
