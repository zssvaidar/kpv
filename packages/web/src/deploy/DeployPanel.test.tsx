// The deploy panel rendered to a string (#32, slice 2): its running,
// finished, failed and disconnected states. There is no DOM in this
// harness, so what is held is the markup each state draws — real click
// flows, auto-scroll and focus are the named browser-only limits in
// the PR body, not substituted here.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type { DeployReport } from '@kpv/schema';

import { DeployPanel } from './DeployPanel.tsx';
import type { DeployState } from './controller.ts';
import { deployStepOrder } from './channel.ts';

const actions = {
  hide: () => undefined,
  deploy: () => undefined,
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

const render = (state: DeployState, offline: string | null = null) =>
  renderToStaticMarkup(
    <DeployPanel state={state} actions={actions} offline={offline} />,
  );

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
    expect(html).toContain('A deploy is already running for this pipeline.');
  });
});
