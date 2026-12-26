// Stop and Recreate (#33): when each is offered, which operation a
// report is of, and what a recreate that failed left behind. Pure
// functions; the panel draws their answers.

import type { DeployReport } from '@kpv/schema';

import type { StatusView } from '../status/controller.ts';
import { deployWords, recreateLeftWords, type Operation } from './words.ts';

/**
 * Why Stop or Recreate is disabled by the pipeline's runtime status, or
 * null when it is enabled. Stop is offered beyond running: a restarting or
 * failed pipeline still has a container to remove. A pipeline with no
 * status, or a view that is not a known status, may or may not run.
 */
export function restartBlocked(
  operation: Exclude<Operation, 'deploy'>,
  view: StatusView | null,
): string | null {
  if (view === null || view.kind !== 'known') return deployWords.runsUnknown;
  switch (view.status.state) {
    case 'running':
    case 'restarting':
      return null;
    case 'failed':
      return operation === 'stop' ? null : deployWords.onlyRunning;
    case 'stopped':
    case 'neverDeployed':
      return operation === 'stop'
        ? deployWords.nothingToStop
        : deployWords.onlyRunning;
    case 'unknown':
      return deployWords.runsUnknown;
  }
}

/** Which operation a report is of. Only its steps say it: a down alone is
 * a stop, a down among others a recreate, and no down a deploy. */
export function operationOf(report: DeployReport): Operation {
  if (!report.steps.some(({ step }) => step === 'down')) return 'deploy';
  return report.steps.length === 1 ? 'stop' : 'recreate';
}

/**
 * What a recreate that failed left of the version before it, or null for
 * any other report. It comes from the step states, never from the status
 * badge, which may be older than the report. A failed down has no sentence
 * here: its problem's own sentence already says it.
 */
export function recreateLeft(report: DeployReport): string | null {
  if (report.problem === undefined || operationOf(report) !== 'recreate') {
    return null;
  }
  const statusOf = (name: 'down' | 'cleanup') =>
    report.steps.find(({ step }) => step === name)?.status;
  switch (statusOf('down')) {
    case 'skipped':
      return recreateLeftWords.notStopped;
    case 'ok':
      return statusOf('cleanup') === 'failed'
        ? recreateLeftWords.goneNotCleaned
        : recreateLeftWords.gone;
    default:
      return null;
  }
}

/** Asks the one question and recreates only on yes. */
export function confirmRecreate(
  confirm: (question: string) => boolean,
  recreate: () => void,
): boolean {
  if (!confirm(deployWords.recreateQuestion)) return false;
  recreate();
  return true;
}
