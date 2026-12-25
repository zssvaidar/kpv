// When Stop and Recreate are offered, which operation a report is of, and
// the question before a recreate (#33), as pure functions. What a failed
// recreate left behind is held in DeployPanel.test.tsx, where it is drawn.

import { describe, expect, it } from 'vitest';

import type { DeployReport, DeployStepName, RuntimeState } from '@kpv/schema';

import type { StatusView } from '../status/controller.ts';
import { deployStepOrder, recreateStepOrder } from './channel.ts';
import { confirmRecreate, operationOf, restartBlocked } from './restart.ts';
import { deployWords } from './words.ts';

const known = (state: RuntimeState): StatusView => ({
  kind: 'known',
  status: { state, derivedAt: '2026-12-19T00:00:00Z' },
});

const onlyRunning =
  'Only a running pipeline can be recreated. Use Deploy to start it.';
const nothingToStop = 'There is nothing to stop: the pipeline is not running.';
const notKnown = 'It is not known whether the pipeline runs.';

describe('when Stop and Recreate are enabled', () => {
  const byState: Record<
    RuntimeState,
    { stop: string | null; recreate: string | null }
  > = {
    running: { stop: null, recreate: null },
    restarting: { stop: null, recreate: null },
    failed: { stop: null, recreate: onlyRunning },
    stopped: { stop: nothingToStop, recreate: onlyRunning },
    neverDeployed: { stop: nothingToStop, recreate: onlyRunning },
    unknown: { stop: notKnown, recreate: notKnown },
  };

  it.each(Object.entries(byState))('answers for %s', (state, expected) => {
    const view = known(state as RuntimeState);
    expect(restartBlocked('stop', view)).toBe(expected.stop);
    expect(restartBlocked('recreate', view)).toBe(expected.recreate);
  });

  const unknownViews: Record<
    Exclude<StatusView['kind'], 'known'>,
    StatusView
  > = {
    checking: { kind: 'checking' },
    disconnected: { kind: 'disconnected' },
    duplicate: { kind: 'duplicate' },
    notWatched: { kind: 'notWatched' },
    unreadable: { kind: 'unreadable' },
    refused: { kind: 'refused', error: { error: 'io', message: 'no' } },
    problem: { kind: 'problem', problem: { kind: 'unreachable' } },
  };

  it.each([...Object.entries(unknownViews), ['no status', null] as const])(
    'does not know for the view %s',
    (_kind, view) => {
      expect(restartBlocked('stop', view)).toBe(notKnown);
      expect(restartBlocked('recreate', view)).toBe(notKnown);
    },
  );
});

describe('operationOf', () => {
  const reportOf = (steps: DeployStepName[]): DeployReport => ({
    steps: steps.map((step) => ({ step, status: 'ok' })),
    findings: [],
  });

  it('tells a deploy, a stop and a recreate apart by their steps', () => {
    expect(operationOf(reportOf(deployStepOrder))).toBe('deploy');
    expect(operationOf(reportOf(['down']))).toBe('stop');
    expect(operationOf(reportOf(recreateStepOrder))).toBe('recreate');
  });
});

describe('confirmRecreate', () => {
  it.each([true, false])(
    'asks the question once and recreates only on yes (%s)',
    (answer) => {
      const asked: string[] = [];
      let sent = 0;
      const result = confirmRecreate(
        (question) => {
          asked.push(question);
          return answer;
        },
        () => {
          sent += 1;
        },
      );
      expect(asked).toEqual([deployWords.recreateQuestion]);
      expect(sent).toBe(answer ? 1 : 0);
      expect(result).toBe(answer);
    },
  );
});
