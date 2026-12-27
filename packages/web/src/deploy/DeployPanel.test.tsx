// The deploy panel rendered to a string (#32, slice 2): its running,
// finished, failed and disconnected states. There is no DOM in this
// harness, so what is held is the markup each state draws — real click
// flows, auto-scroll and focus are the named browser-only limits in
// the PR body, not substituted here.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type {
  DeployError,
  DeployFinding,
  DeployProblem,
  DeployReport,
  DeployStepStatus,
  Pipeline,
  RuntimeState,
} from '@kpv/schema';

import { deployErrorSchema, deployReportSchema } from '@kpv/schema';

import shared from '../../../../schema/fixtures/deploy-responses.json';
import type { EditResult, NetworkMode } from '../graph/edit.ts';
import { graphFixtures } from '../graph/fixtures.ts';
import type { StatusView } from '../status/controller.ts';
import { DeployPanel } from './DeployPanel.tsx';
import { NetworkModeSelect } from './NetworkMode.tsx';
import type { DeployState } from './controller.ts';
import { deployStepOrder, recreateStepOrder } from './channel.ts';
import {
  deployErrorWords,
  networkModeHints,
  networkModeNames,
  networkWords,
} from './words.ts';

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

const everyBlock = graphFixtures['every-block-type'];

const render = (
  state: DeployState,
  offline: string | null = null,
  status: StatusView | null = known('running'),
  pipeline: Pipeline | null = everyBlock,
  savedMode: NetworkMode | null = 'host',
) =>
  renderToStaticMarkup(
    <DeployPanel
      state={state}
      actions={actions}
      offline={offline}
      status={status}
      confirm={() => false}
      pipeline={pipeline}
      onSelectBlock={() => undefined}
      savedMode={savedMode}
      onEdit={() => undefined}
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

describe('what the last run found (#36)', () => {
  const title = 'Found by the last run';
  const note =
    'These are from the last run. Changes made since then are checked on the next one.';
  const unchecked: DeployFinding = {
    level: 'warning',
    kind: 'syntaxUnchecked',
    blockId: 'apply-discounts',
    message:
      "this step's custom code was not checked, because its syntax check could not run",
  };
  const noFile: DeployFinding = {
    level: 'error',
    kind: 'source',
    blockId: 'apply-discounts',
    message: 'the custom code file this step names does not exist',
  };
  const refused = (findings: DeployFinding[]): DeployReport => ({
    steps: [
      { step: 'prerequisites', status: 'ok' },
      { step: 'validation', status: 'failed' },
    ],
    findings,
    problem: { kind: 'validationFailed' },
  });
  /** The findings section's markup, or undefined when there is none. */
  const section = (html: string) =>
    /<section class="deploy-findings"[^>]*>(.*?)<\/section>/.exec(html)?.[1];
  const items = (html: string) =>
    [...(section(html) ?? '').matchAll(/<li[^>]*>(.*?)<\/li>/g)].map(
      (match) => match[0],
    );

  it('lists a refused deploy’s error before its warning, whatever the agent’s order', () => {
    const html = render(baseState({ report: refused([unchecked, noFile]) }));
    expect(html).toContain(`<h3 id=`);
    expect(section(html)).toContain(`>${title}</h3>`);
    expect(section(html)).toContain(`<p>${note}</p>`);
    const [first, second] = items(html);
    expect(first).toContain('data-level="error"');
    expect(first).toContain('>Error</span>');
    expect(first).toContain(noFile.message);
    expect(second).toContain('data-level="warning"');
    expect(second).toContain('>Warning</span>');
    expect(second).toContain('this step&#x27;s custom code was not checked');
  });

  it('lists a warning beside the sentence of a deploy that completed', () => {
    const html = render(
      baseState({ report: { ...cleanReport, findings: [unchecked] } }),
    );
    expect(html).toContain('Deployed: every step completed.');
    expect(items(html)).toHaveLength(1);
  });

  it('draws no section without findings', () => {
    const html = render(baseState({ report: cleanReport }));
    expect(html).not.toContain(title);
    expect(html).not.toContain('deploy-findings');
  });

  it('names one matching block by a button that says what it selects', () => {
    const [item] = items(render(baseState({ report: refused([noFile]) })));
    expect(item).toContain(
      'aria-label="Select Custom code apply-discounts on the graph">apply-discounts</button>',
    );
  });

  it('names the whole pipeline without a button', () => {
    const [item] = items(
      render(
        baseState({
          report: refused([
            {
              level: 'error',
              kind: 'schema',
              message: 'a required field is missing',
            },
          ]),
        }),
      ),
    );
    expect(item).toContain('The whole pipeline');
    expect(item).not.toContain('<button');
  });

  it('gives each block a shared id can be its own button, naming its type', () => {
    const shared: Pipeline = {
      ...everyBlock,
      destination: { ...everyBlock.destination, id: 'orders' },
    };
    const [item] = items(
      render(
        baseState({
          report: refused([
            {
              level: 'error',
              kind: 'connection',
              blockId: 'orders',
              message: 'this block names a connection the agent does not have',
            },
          ]),
        }),
        null,
        known('running'),
        shared,
      ),
    );
    expect(item?.split('<button').length).toBe(3);
    expect(item).toContain('>Kafka source orders</button>');
    expect(item).toContain('>Kafka destination orders</button>');
    expect(item).toContain(
      'aria-label="Select Kafka destination orders on the graph"',
    );
  });

  it('names an id the pipeline shown no longer has, without a button', () => {
    const [item] = items(
      render(baseState({ report: refused([{ ...noFile, blockId: 'gone' }]) })),
    );
    expect(item).toContain('gone (not in the pipeline shown)');
    expect(item).not.toContain('<button');
  });

  it('keeps its buttons out of the report’s live region', () => {
    const html = render(baseState({ report: refused([noFile]) }));
    const status = /<div class="deploy-report" role="status">(.*?)<\/div>/.exec(
      html,
    )?.[1];
    expect(status).toBeDefined();
    expect(status).not.toContain(title);
    expect(status).not.toContain('<button');
    expect(html.indexOf('deploy-report')).toBeLessThan(
      html.indexOf('deploy-findings'),
    );
  });

  it('still lists the findings while disconnected', () => {
    const html = render(
      baseState({ report: refused([noFile]) }),
      'Agent unreachable',
    );
    expect(html).toContain('Unavailable: Agent unreachable');
    expect(items(html)).toHaveLength(1);
  });
});

describe('the network mode (#45)', () => {
  const inMode = (mode: NetworkMode): Pipeline => ({
    ...everyBlock,
    runtimeConfiguration: {
      ...everyBlock.runtimeConfiguration,
      networkMode: mode,
    },
  });
  /** The network section's markup, or undefined when there is none. */
  const section = (html: string) =>
    /<section class="deploy-network"[^>]*>(.*?)<\/section>/.exec(html)?.[1];
  const selectTag = (html: string) =>
    /<select([^>]*)>/.exec(section(html) ?? '')?.[1];
  /** A sentence as the markup holds it: React writes an apostrophe as an
   * entity. */
  const escaped = (text: string) => text.replaceAll("'", '&#x27;');
  /** The report's live region. */
  const status = (html: string) =>
    /<div class="deploy-report" role="status">(.*?)<\/div>/.exec(html)?.[1];
  const reportNamed = (name: string): DeployReport => {
    const found = (
      shared.reports.valid as { name: string; body: unknown }[]
    ).find((c) => c.name === name);
    if (found === undefined) throw new Error(`no report ${name}`);
    return deployReportSchema.parse(found.body) as unknown as DeployReport;
  };

  it.each(['docker', 'host'] as const)(
    'shows %s selected, with its hint and when a change applies',
    (mode) => {
      const html = render(
        baseState({}),
        null,
        known('running'),
        inMode(mode),
        mode,
      );
      const inside = section(html);
      expect(inside).toContain(`>${networkWords.title}</h3>`);
      expect(inside).toContain(`<option value="${mode}" selected="">`);
      for (const other of Object.keys(networkModeNames)) {
        if (other !== mode) {
          expect(inside).not.toContain(`<option value="${other}" selected="">`);
        }
      }
      expect(inside).toContain(`<p>${escaped(networkModeHints[mode])}</p>`);
      const describedBy = /aria-describedby="([^"]+)"/.exec(
        selectTag(html) ?? '',
      )?.[1];
      expect(describedBy).toBeDefined();
      expect(inside).toContain(
        `<p id="${describedBy ?? ''}">${networkWords.applies}</p>`,
      );
      expect(html).not.toContain('Not saved yet');
    },
  );

  it('says the saved mode is still used only when it differs, and not when none is known', () => {
    const differs = render(
      baseState({}),
      null,
      known('running'),
      inMode('docker'),
      'host',
    );
    expect(section(differs)).toContain(networkWords.unsavedMode('host'));
    expect(networkWords.unsavedMode('host')).toContain(networkModeNames.host);
    expect(
      render(baseState({}), null, known('running'), inMode('docker'), 'docker'),
    ).not.toContain('Not saved yet');
    expect(
      render(baseState({}), null, known('running'), inMode('docker'), null),
    ).not.toContain('Not saved yet');
  });

  it('draws no control without a pipeline', () => {
    const html = render(baseState({}), null, known('running'), null);
    expect(html).not.toContain('deploy-network');
    expect(html).not.toContain('<select');
  });

  it('keeps the select enabled while offline and while a run goes on', () => {
    const offline = render(baseState({}), 'Agent unreachable');
    expect(offline).toContain('Unavailable: Agent unreachable');
    expect(selectTag(offline)).toBeDefined();
    expect(selectTag(offline)).not.toContain('disabled');
    const running = render(baseState({ running: true, currentStep: 'up' }));
    expect(running).toContain('>Cancel</button>');
    expect(selectTag(running)).toBeDefined();
    expect(selectTag(running)).not.toContain('disabled');
  });

  it('hands onEdit the edit for a mode chosen, and nothing for a value that is not one', () => {
    const results: EditResult[] = [];
    const element = NetworkModeSelect({
      pipeline: everyBlock,
      describedBy: 'applies',
      onEdit: (result) => results.push(result),
    });
    const onChange = (
      element.props as {
        onChange: (event: { target: { value: string } }) => void;
      }
    ).onChange;
    onChange({ target: { value: 'docker' } });
    expect(results).toHaveLength(1);
    const [result] = results;
    expect(result?.ok).toBe(true);
    expect(result?.pipeline.runtimeConfiguration.networkMode).toBe('docker');
    expect(everyBlock.runtimeConfiguration.networkMode).toBe('host');
    onChange({ target: { value: 'bridge' } });
    onChange({ target: { value: 'constructor' } });
    expect(results).toHaveLength(1);
  });

  it('shows the last run’s mode and each translation in the agent’s order', () => {
    const html = render(
      baseState({
        report: reportNamed('a docker-mode deploy with two translations'),
      }),
    );
    const live = status(html) ?? '';
    expect(live).toContain(networkWords.lastRunMode('docker'));
    expect(live).toContain(networkWords.translated);
    const first = networkWords.translation({
      blockId: 'orders-in',
      from: 'localhost:9092',
      to: 'host.docker.internal:9092',
    });
    const second = networkWords.translation({
      blockId: 'billing-out',
      from: '127.0.0.1:9093',
      to: 'host.docker.internal:9093',
    });
    expect(live).toContain(`<li>${first}</li>`);
    expect(live).toContain(`<li>${second}</li>`);
    expect(live.indexOf(first)).toBeLessThan(live.indexOf(second));
    expect(live).not.toContain(networkWords.noTranslation);
    expect(live).not.toContain('<button');

    const host = status(
      render(
        baseState({
          report: reportNamed('a host-mode deploy with no translation'),
        }),
      ),
    );
    expect(host).toContain(networkWords.lastRunMode('host'));
    expect(host).toContain(networkWords.noTranslation);
    expect(host).not.toContain(networkWords.translated);
  });

  it('says nothing of translations for a run stopped at validation, and no mode for a stop', () => {
    const refused: DeployReport = {
      steps: [
        { step: 'prerequisites', status: 'ok' },
        { step: 'validation', status: 'failed' },
        { step: 'environment', status: 'skipped' },
      ],
      findings: [],
      problem: { kind: 'validationFailed' },
      networking: { mode: 'docker', translations: [] },
    };
    const live = status(render(baseState({ report: refused }))) ?? '';
    expect(live).toContain(networkWords.lastRunMode('docker'));
    expect(live).not.toContain(networkWords.translated);
    expect(live).not.toContain(networkWords.noTranslation);

    const stop =
      status(render(baseState({ report: reportNamed('a stop') }))) ?? '';
    expect(stop).toContain('Stopped:');
    expect(stop).not.toContain('Network mode of the last run');
  });

  it('draws the unsupported refusal in its own sentence, in an alert', () => {
    const found = (
      shared.errors.valid as { name: string; body: unknown }[]
    ).find((c) => c.name === 'unsupported');
    const failure = deployErrorSchema.parse(
      found?.body,
    ) as unknown as DeployError;
    const html = render(baseState({ failure }));
    expect(html).toContain(
      `<p class="deploy-message" role="alert">${deployErrorWords.unsupported}</p>`,
    );
  });
});
