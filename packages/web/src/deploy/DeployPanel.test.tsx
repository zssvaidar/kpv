// The deploy panel rendered to a string (#32, slice 2): its running,
// finished, failed and disconnected states. There is no DOM in this
// harness, so what is held is the markup each state draws — real click
// flows, auto-scroll and focus are the named browser-only limits in
// the PR body, not substituted here.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type {
  DeployProblem,
  DeployReport,
  DeployStepStatus,
  RuntimeState,
} from '@kpv/schema';

import type { StatusView } from '../status/controller.ts';
import { DeployPanel } from './DeployPanel.tsx';
import type { DeployState } from './controller.ts';
import { deployStepOrder, recreateStepOrder } from './channel.ts';

const actions = {
  hide: () => undefined,
  deploy: () => undefined,
  stop: () => undefined,
  recreate: () => undefined,
  cancel: () => undefined,
};

const baseState = (fields: Partial<DeployState>): DeployState => ({
  online: true,
  open: true,
  running: false,
  cancelling: false,
  deployId: null,
  seq: 0,
  steps: deployStepOrder.map((step) => ({ step, status: 'skipped' as const })),
  currentStep: null,
  tail: [],
  report: null,
  failure: null,
  problem: null,
  ...fields,
});

const cleanReport: DeployReport = {
  steps: [
    { step: 'prerequisites', status: 'ok' },
    { step: 'validation', status: 'ok' },
    { step: 'environment', status: 'ok' },
    { step: 'generate', status: 'ok' },
    { step: 'up', status: 'ok', output: 'fake-up-ok\n' },
    { step: 'cleanup', status: 'skipped' },
  ],
  findings: [],
};

const known = (state: RuntimeState): StatusView => ({
  kind: 'known',
  status: { state, derivedAt: '2026-12-19T00:00:00Z' },
});

const render = (
  state: DeployState,
  offline: string | null = null,
  status: StatusView | null = known('running'),
) =>
  renderToStaticMarkup(
    <DeployPanel
      state={state}
      actions={actions}
      offline={offline}
      status={status}
      confirm={() => false}
    />,
  );

/** A button's reason: null while it is enabled, else the text of the
 * element its aria-describedby names. */
const reasonOf = (html: string, label: string): string | null => {
  const tag = new RegExp(`<button([^>]*)>${label}</button>`).exec(html)?.[1];
  if (tag === undefined) throw new Error(`no button ${label}`);
  const id = /aria-describedby="([^"]+)"/.exec(tag)?.[1];
  if (!tag.includes('disabled=""')) {
    expect(id).toBeUndefined();
    return null;
  }
  const text = html.split(`id="${id ?? ''}">`)[1]?.split('</span>')[0];
  if (text === undefined) throw new Error(`no reason for ${label}`);
  return text;
};

const count = (html: string, part: string) => html.split(part).length - 1;

const alreadyRunning =
  'A deploy, stop or recreate is already running for this pipeline.';

describe('the deploy panel', () => {
  it('shows a running deploy with its step, tail and Cancel, and no finished claim', () => {
    const html = render(
      baseState({
        running: true,
        currentStep: 'up',
        tail: ['Image orders:latest Built', 'Container Started'],
        steps: deployStepOrder.map((step) => ({
          step,
          status:
            step === 'up'
              ? ('running' as const)
              : step === 'cleanup'
                ? ('skipped' as const)
                : ('ok' as const),
        })),
      }),
    );
    expect(html).toContain('Up: running');
    expect(html).toContain('Image orders:latest Built');
    expect(html).toContain('>Cancel</button>');
    expect(html).not.toContain('Deployed:');
  });

  it('shows the finished report sentences, clean and failed', () => {
    expect(render(baseState({ report: cleanReport }))).toContain(
      'Deployed: every step completed.',
    );
    const failed: DeployReport = {
      ...cleanReport,
      steps: cleanReport.steps.map((step) =>
        step.step === 'up' ? { ...step, status: 'failed' as const } : step,
      ),
      problem: { kind: 'upFailed', processKind: 'exited' },
    };
    const html = render(baseState({ report: failed }));
    expect(html).toContain('The compose up run failed. (exited)');
    expect(html).not.toContain('>Cancel</button>');
  });

  it('disables its controls while disconnected, with the reason in words', () => {
    const html = render(baseState({}), 'Agent unreachable');
    expect(html).toContain('Unavailable: Agent unreachable');
    expect(html).toContain('disabled=""');
    expect(html).toContain('No output yet.');
    expect(html).toContain('Prerequisites: not reached');
  });

  it('shows a busy failure in its own sentence', () => {
    const html = render(
      baseState({
        failure: {
          error: 'busy',
          message: 'a deploy is already running for this pipeline',
        },
      }),
    );
    expect(html).toContain(alreadyRunning);
  });
});

describe('Stop and Recreate (#33)', () => {
  const onlyRunning =
    'Only a running pipeline can be recreated. Use Deploy to start it.';
  const nothingToStop =
    'There is nothing to stop: the pipeline is not running.';
  const notKnown = 'It is not known whether the pipeline runs.';

  it.each([
    ['running', known('running'), null, null],
    ['failed', known('failed'), null, onlyRunning],
    ['stopped', known('stopped'), nothingToStop, onlyRunning],
    ['being checked', { kind: 'checking' }, notKnown, notKnown],
    ['without a status', null, notKnown, notKnown],
  ] as const)(
    'names each button’s own reason for a pipeline %s',
    (_name, status, stop, recreate) => {
      const html = render(baseState({}), null, status);
      expect(reasonOf(html, 'Deploy')).toBeNull();
      expect(reasonOf(html, 'Stop')).toBe(stop);
      expect(reasonOf(html, 'Recreate')).toBe(recreate);
    },
  );

  it.each([
    [
      'offline',
      baseState({}),
      'Agent unreachable',
      'Unavailable: Agent unreachable',
    ],
    ['an operation runs', baseState({ running: true }), null, alreadyRunning],
  ] as const)(
    'shows one reason for all three buttons while %s',
    (_name, state, offline, reason) => {
      const html = render(state, offline, null);
      for (const label of ['Deploy', 'Stop', 'Recreate']) {
        expect(reasonOf(html, label)).toBe(reason);
      }
      expect(count(html, reason)).toBe(1);
      expect(html).not.toContain(notKnown);
    },
  );

  const recreateReport = (
    down: DeployStepStatus,
    up: DeployStepStatus,
    cleanup: DeployStepStatus,
    problem?: DeployProblem,
  ): DeployReport => ({
    steps: recreateStepOrder.map((step) => ({
      step,
      status:
        step === 'down'
          ? down
          : step === 'up'
            ? up
            : step === 'cleanup'
              ? cleanup
              : 'ok',
    })),
    findings: [],
    ...(problem === undefined ? {} : { problem }),
  });

  it('says for each operation what its clean report means', () => {
    const stopped: DeployReport = {
      steps: [{ step: 'down', status: 'ok' }],
      findings: [],
    };
    const sentences = [
      [cleanReport, 'Deployed: every step completed.'],
      [stopped, 'Stopped: this pipeline has no container now.'],
      [
        recreateReport('ok', 'ok', 'skipped'),
        'Recreated: every step completed.',
      ],
    ] as const;
    for (const [report] of sentences) {
      const html = render(baseState({ report }));
      expect(sentences.filter(([, words]) => html.includes(words))).toEqual(
        sentences.filter(([other]) => other === report),
      );
      expect(html).not.toContain('previous version');
    }
  });

  const notStopped =
    'Nothing was stopped, so a version that was running still runs.';
  const gone = 'The previous version is not running.';
  const goneNotCleaned = `${gone} The cleanup failed too, so parts of the new one may be left.`;

  it.each([
    [
      'before its down',
      recreateReport('skipped', 'skipped', 'skipped', { kind: 'conflicts' }),
      notStopped,
    ],
    [
      'at its up, cleaned up',
      recreateReport('ok', 'failed', 'ok', { kind: 'upFailed' }),
      gone,
    ],
    [
      'at its up and its cleanup',
      recreateReport('ok', 'failed', 'failed', { kind: 'upFailed' }),
      goneNotCleaned,
    ],
  ])(
    'says what a recreate that failed %s left, whatever the status says',
    (_name, report, sentence) => {
      for (const status of [known('running'), known('stopped'), null]) {
        const html = render(baseState({ report }), null, status);
        expect(html).toContain(`<p>${sentence}</p>`);
      }
    },
  );

  it('adds no second sentence to a failed down, or to a deploy or stop that failed', () => {
    const downFailed: DeployProblem = { kind: 'downFailed' };
    const reports: DeployReport[] = [
      recreateReport('failed', 'skipped', 'skipped', downFailed),
      {
        steps: [{ step: 'down', status: 'failed' }],
        findings: [],
        problem: downFailed,
      },
      { ...cleanReport, problem: { kind: 'upFailed' } },
    ];
    for (const report of reports) {
      const html = render(baseState({ report }));
      expect(html).not.toContain(notStopped);
      expect(html).not.toContain(gone);
    }
  });
});
