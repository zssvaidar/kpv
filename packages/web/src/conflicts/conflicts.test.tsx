// The conflict page (#44): the controller through the real typed client
// against a stand-in agent, the pure entry, choices and ask, and the panel
// rendered to a string.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type {
  ConflictFile,
  ConflictFinding,
  ConflictReport,
} from '@kpv/schema';

import { fakeAgent, json } from '../picker/fake-agent.ts';
import { controlWords } from '../review/controls.ts';
import { ConflictsPanel, confirmAndResolve } from './ConflictsPanel.tsx';
import { createConflictsController } from './controller.ts';
import type { ConflictsState } from './controller.ts';
import { conflictsEntry, offeredChoices, resolveControl } from './controls.ts';
import {
  conflictErrorWords,
  conflictReasonWords,
  conflictsWords,
  entryWords,
  fileStateWords,
  keepSourceQuestion,
  stagedChangeWords,
} from './words.ts';

const location = { root: '/home/user/code', directory: 'orders' };
const hash = 'f'.repeat(64);

/** Fields to change; one given as undefined is left out. */
type Changes<T> = { [K in keyof T]?: T[K] | undefined };

const without = <T extends object>(value: T): T =>
  Object.fromEntries(
    Object.entries(value).filter(([, field]) => field !== undefined),
  ) as T;

const conflictFinding = (
  fields: Changes<ConflictFinding> = {},
): ConflictFinding =>
  without({
    outcome: 'conflict',
    reliability: 'reliable',
    reason: 'keptGraph',
    message: 'the agent sentence',
    blockId: 'filter-1',
    graph: { expression: 'a > 1', fields: ['a', 'b'] },
    source: { expression: 'a > 2', fields: ['a'] },
    ...fields,
  } as ConflictFinding);

const fileOf = (fields: Changes<ConflictFile> = {}): ConflictFile =>
  without({
    path: 'main.py',
    state: 'parsed',
    sha256: 'a'.repeat(64),
    findings: [conflictFinding()],
    messages: [],
    ...fields,
  } as ConflictFile);

const reportOf = (fields: Partial<ConflictReport> = {}): ConflictReport => ({
  ...location,
  files: [fileOf()],
  blocked: true,
  ...fields,
});

const clean = (): ConflictReport => ({
  ...location,
  files: [],
  blocked: false,
});

describe('the conflicts controller', () => {
  function started() {
    const agent = fakeAgent();
    const conflicts = createConflictsController(agent.client, location);
    return { agent, conflicts };
  }

  async function online() {
    const { agent, conflicts } = started();
    conflicts.setOnline(true);
    agent.next('GET', '/api/pipelines/conflicts').answer(json(200, reportOf()));
    await agent.settle();
    return { agent, conflicts };
  }

  it('reads nothing until online, then the report by root and directory and never a path', async () => {
    const { agent, conflicts } = started();
    conflicts.load();
    conflicts.show();
    expect(agent.sent).toHaveLength(0);
    expect(conflicts.current().open).toBe(true);
    conflicts.setOnline(true);
    const sent = agent.next('GET', '/api/pipelines/conflicts');
    expect([...sent.query.entries()]).toEqual([
      ['root', location.root],
      ['directory', location.directory],
    ]);
    sent.answer(json(200, reportOf()));
    await agent.settle();
    expect(conflicts.current().report).toEqual(reportOf());
    conflicts.hide();
    expect(conflicts.current().open).toBe(false);
    conflicts.show();
    agent.next('GET', '/api/pipelines/conflicts');
  });

  it('clears the report on a typed error, and keeps it on no answer', async () => {
    const { agent, conflicts } = await online();
    conflicts.load();
    agent.next('GET', '/api/pipelines/conflicts').drop();
    await agent.settle();
    expect(conflicts.current().report).toEqual(reportOf());
    expect(conflicts.current().problem).toEqual({ kind: 'unreachable' });
    conflicts.load();
    agent
      .next('GET', '/api/pipelines/conflicts')
      .answer(json(422, { error: 'unavailable', message: 'm' }));
    await agent.settle();
    expect(conflicts.current().report).toBeNull();
    expect(conflicts.current().readFailure?.error).toBe('unavailable');
    expect(conflicts.current().problem).toBeNull();
  });

  it('sends one resolution per request with the exact body, and stores the answered report', async () => {
    const { agent, conflicts } = await online();
    conflicts.resolve('main.py', 'filter-1', 'keepGraph');
    expect(conflicts.current().busy).toEqual({
      path: 'main.py',
      blockId: 'filter-1',
      choice: 'keepGraph',
    });
    const sent = agent.next('POST', '/api/pipelines/conflicts/resolve');
    expect(sent.body).toEqual({
      ...location,
      resolutions: [
        { path: 'main.py', blockId: 'filter-1', choice: 'keepGraph' },
      ],
    });
    sent.answer(json(200, { resolved: 1, report: clean() }));
    await agent.settle();
    expect(conflicts.current().report).toEqual(clean());
    expect(conflicts.current().busy).toBeNull();
    expect(conflicts.current().resolved).toEqual({
      path: 'main.py',
      blockId: 'filter-1',
      choice: 'keepGraph',
    });
    expect(agent.pending()).toHaveLength(0);
  });

  it('sends nothing offline, with no client, or while a resolve is running', async () => {
    const { agent, conflicts } = started();
    conflicts.resolve('main.py', 'filter-1', 'keepSource');
    expect(agent.sent).toHaveLength(0);
    const none = createConflictsController(null, location);
    none.setOnline(true);
    none.show();
    none.resolve('main.py', 'filter-1', 'keepSource');
    expect(none.current().busy).toBeNull();

    const live = await online();
    live.conflicts.resolve('main.py', 'filter-1', 'keepSource');
    live.conflicts.resolve('main.py', 'filter-1', 'keepGraph');
    live.conflicts.load();
    expect(live.agent.sent).toHaveLength(2);
  });

  it('does not let a read in flight replace a resolve’s report', async () => {
    const { agent, conflicts } = await online();
    conflicts.load();
    const read = agent.next('GET', '/api/pipelines/conflicts');
    conflicts.resolve('main.py', 'filter-1', 'keepSource');
    expect(conflicts.current().loading).toBe(false);
    agent
      .next('POST', '/api/pipelines/conflicts/resolve')
      .answer(json(200, { resolved: 1, report: clean() }));
    await agent.settle();
    read.answer(json(200, reportOf()));
    await agent.settle();
    expect(conflicts.current().report).toEqual(clean());
  });

  it('loads again after a refused resolve, and after an unanswered one', async () => {
    const { agent, conflicts } = await online();
    conflicts.resolve('main.py', 'filter-1', 'keepGraph');
    agent
      .next('POST', '/api/pipelines/conflicts/resolve')
      .answer(json(400, { error: 'invalid', message: 'm' }));
    await agent.settle();
    expect(conflicts.current().failure?.error).toBe('invalid');
    expect(conflicts.current().busy).toBeNull();
    agent.next('GET', '/api/pipelines/conflicts').answer(json(200, reportOf()));
    await agent.settle();

    conflicts.resolve('main.py', 'filter-1', 'keepSource');
    expect(conflicts.current().failure).toBeNull();
    agent.next('POST', '/api/pipelines/conflicts/resolve').drop();
    await agent.settle();
    expect(conflicts.current().problem).toEqual({ kind: 'unreachable' });
    agent.next('GET', '/api/pipelines/conflicts').answer(json(200, clean()));
    await agent.settle();
    expect(conflicts.current().report).toEqual(clean());
  });

  it('shows a refusal’s report, sends nothing, and a read in flight does not replace it', async () => {
    const { agent, conflicts } = await online();
    conflicts.load();
    const read = agent.next('GET', '/api/pipelines/conflicts');
    const refused = reportOf({
      files: [fileOf({ state: 'parseFailed', findings: [], messages: ['x'] })],
    });
    conflicts.refusedBy('save', refused);
    expect(conflicts.current()).toMatchObject({
      open: true,
      refused: 'save',
      report: refused,
      readFailure: null,
      problem: null,
    });
    read.answer(json(200, clean()));
    await agent.settle();
    expect(conflicts.current().report).toBe(refused);
    expect(agent.pending()).toHaveLength(0);
  });

  it('takes the same refusal object once, and clears the refusal when a resolve unblocks', async () => {
    const { agent, conflicts } = await online();
    const refused = reportOf();
    conflicts.refusedBy('apply', refused);
    conflicts.hide();
    conflicts.refusedBy('apply', refused);
    expect(conflicts.current().open).toBe(false);
    conflicts.resolve('main.py', 'filter-1', 'keepGraph');
    agent
      .next('POST', '/api/pipelines/conflicts/resolve')
      .answer(json(200, { resolved: 1, report: reportOf() }));
    await agent.settle();
    expect(conflicts.current().refused).toBe('apply');
    conflicts.resolve('main.py', 'filter-1', 'keepGraph');
    agent
      .next('POST', '/api/pipelines/conflicts/resolve')
      .answer(json(200, { resolved: 1, report: clean() }));
    await agent.settle();
    expect(conflicts.current().refused).toBeNull();
  });

  it('drops an answer that arrives after going offline, and loads on reconnect', async () => {
    const { agent, conflicts } = await online();
    conflicts.resolve('main.py', 'filter-1', 'keepGraph');
    const resolve = agent.next('POST', '/api/pipelines/conflicts/resolve');
    conflicts.setOnline(false);
    expect(conflicts.current().busy).toBeNull();
    resolve.answer(json(200, { resolved: 1, report: clean() }));
    await agent.settle();
    expect(conflicts.current().report).toEqual(reportOf());
    expect(conflicts.current().resolved).toBeNull();
    conflicts.setOnline(true);
    agent.next('GET', '/api/pipelines/conflicts');
  });
});

describe('whether an opened pipeline offers the conflict page', () => {
  it('is not shown before a read, for a clean report, or for a quiet failure', () => {
    expect(conflictsEntry(null, null).shown).toBe(false);
    expect(conflictsEntry(clean(), null).shown).toBe(false);
    expect(
      conflictsEntry(
        reportOf({ files: [fileOf({ findings: [] })], blocked: false }),
        null,
      ).shown,
    ).toBe(false);
    expect(
      conflictsEntry(null, { error: 'unavailable', message: 'm' }).shown,
    ).toBe(false);
    expect(
      conflictsEntry(null, { error: 'notFound', message: 'm' }).shown,
    ).toBe(false);
  });

  it('is shown for a finding, a file not parsed, a block, or another failure', () => {
    expect(conflictsEntry(reportOf(), null)).toEqual({
      shown: true,
      conflicts: 1,
      blocking: true,
      label: entryWords.resolve,
    });
    const warned = reportOf({
      blocked: false,
      files: [
        fileOf({
          findings: [
            conflictFinding({
              outcome: 'warning',
              reason: 'opaqueAdjacent',
              opaqueBlockId: 'unsupportedCode-1',
              graph: undefined,
              source: undefined,
            }),
          ],
        }),
      ],
    });
    expect(conflictsEntry(warned, null)).toEqual({
      shown: true,
      conflicts: 0,
      blocking: false,
      label: entryWords.open,
    });
    expect(
      conflictsEntry(
        reportOf({ files: [fileOf({ state: 'missing', findings: [] })] }),
        null,
      ).shown,
    ).toBe(true);
    expect(conflictsEntry(reportOf({ files: [] }), null).shown).toBe(true);
    expect(
      conflictsEntry(null, { error: 'unreadable', message: 'm' }).shown,
    ).toBe(true);
  });
});

describe('the choices a finding offers', () => {
  it('offers both for a conflict with both versions, only the source for a source-only stage', () => {
    expect(offeredChoices(conflictFinding())).toEqual([
      'keepGraph',
      'keepSource',
    ]);
    expect(offeredChoices(conflictFinding({ graph: undefined }))).toEqual([
      'keepSource',
    ]);
    expect(offeredChoices(conflictFinding({ source: undefined }))).toEqual([
      'keepGraph',
      'keepSource',
    ]);
  });

  it('offers nothing for a warning, an auto-update or a finding with no block', () => {
    expect(
      offeredChoices(
        conflictFinding({ outcome: 'warning', reason: 'opaqueAdjacent' }),
      ),
    ).toEqual([]);
    expect(
      offeredChoices(
        conflictFinding({ outcome: 'autoUpdated', reason: 'updated' }),
      ),
    ).toEqual([]);
    expect(offeredChoices(conflictFinding({ blockId: undefined }))).toEqual([]);
  });

  it('disables a choice offline or busy, in the review’s words', () => {
    expect(resolveControl(null, false)).toEqual({
      enabled: true,
      reason: null,
    });
    expect(resolveControl('Disconnected', false)).toEqual({
      enabled: false,
      reason: controlWords.unavailable('Disconnected'),
    });
    expect(resolveControl(null, true)).toEqual({
      enabled: false,
      reason: controlWords.busy,
    });
  });
});

describe('asking before Keep the source', () => {
  function held(answer: boolean) {
    const asked: string[] = [];
    const sent: [string, string, string][] = [];
    return {
      asked,
      sent,
      confirm: (question: string) => {
        asked.push(question);
        return answer;
      },
      resolve: (path: string, blockId: string, choice: string) => {
        sent.push([path, blockId, choice]);
      },
    };
  }

  it('sends nothing when the answer is no', () => {
    const h = held(false);
    expect(
      confirmAndResolve(
        h.confirm,
        h.resolve,
        'main.py',
        conflictFinding(),
        'keepSource',
      ),
    ).toBe(false);
    expect(h.asked).toEqual([keepSourceQuestion('filter-1', 'main.py', true)]);
    expect(h.sent).toEqual([]);
  });

  it('sends once when the answer is yes, and says when the stage is gone from the source', () => {
    const h = held(true);
    confirmAndResolve(
      h.confirm,
      h.resolve,
      'main.py',
      conflictFinding({ source: undefined }),
      'keepSource',
    );
    expect(h.asked).toEqual([keepSourceQuestion('filter-1', 'main.py', false)]);
    expect(h.asked[0]).toContain('gone from the source');
    expect(h.sent).toEqual([['main.py', 'filter-1', 'keepSource']]);
  });

  it('does not ask for Keep the graph', () => {
    const h = held(false);
    confirmAndResolve(
      h.confirm,
      h.resolve,
      'main.py',
      conflictFinding(),
      'keepGraph',
    );
    expect(h.asked).toEqual([]);
    expect(h.sent).toEqual([['main.py', 'filter-1', 'keepGraph']]);
  });
});

describe('the conflicts panel', () => {
  const state = (fields: Partial<ConflictsState> = {}): ConflictsState => ({
    online: true,
    open: true,
    loading: false,
    report: reportOf(),
    readFailure: null,
    problem: null,
    busy: null,
    failure: null,
    resolved: null,
    refused: null,
    ...fields,
  });
  const actions = {
    hide: () => undefined,
    load: () => undefined,
    resolve: () => undefined,
  };
  const draw = (
    s: ConflictsState,
    options: { offline?: string; staged?: string[] } = {},
  ) =>
    renderToStaticMarkup(
      <ConflictsPanel
        state={s}
        actions={actions}
        offline={options.offline ?? null}
        confirm={() => false}
        stagedPaths={options.staged ?? []}
        onOpenFile={() => undefined}
      />,
    );
  const buttons = (html: string) =>
    [...html.matchAll(/<button([^>]*)>([^<]*)<\/button>/g)].map(
      (match) =>
        `${match[2]}${match[1]?.includes('disabled') ? ' (disabled)' : ''}`,
    );

  it('shows a conflict’s two versions, labelled, setting by setting, with both choices', () => {
    const html = draw(state());
    expect(html).toContain(conflictsWords.inGraph);
    expect(html).toContain(conflictsWords.inSource);
    expect(html).toContain('<dt>expression</dt><dd><code>a &gt; 1</code></dd>');
    expect(html).toContain('<dt>expression</dt><dd><code>a &gt; 2</code></dd>');
    expect(html).toContain('<code>[&quot;a&quot;,&quot;b&quot;]</code>');
    expect(html).toContain(conflictReasonWords.keptGraph);
    expect(html).not.toContain('the agent sentence');
    expect(buttons(html)).toEqual([
      'Close',
      'Check again',
      'main.py',
      'Keep the graph version',
      'Keep the source version',
    ]);
  });

  it('shows an unreadable version by its reason, never its hash', () => {
    const html = draw(
      state({
        report: reportOf({
          files: [
            fileOf({
              findings: [
                conflictFinding({
                  reliability: 'unreliable',
                  reason: 'unreliableSource',
                  source: { sha256: hash, reason: 'the parser stopped' },
                }),
              ],
            }),
          ],
        }),
      }),
    );
    expect(html).toContain(`${conflictsWords.opaque} the parser stopped`);
    expect(html).not.toContain(hash);
    expect(html).not.toContain('sha256');
  });

  const unreadable = (source: object, reliability = 'unreliable') =>
    draw(
      state({
        report: reportOf({
          files: [
            fileOf({
              findings: [
                conflictFinding({
                  reliability: reliability as ConflictFinding['reliability'],
                  reason: 'unreliableSource',
                  source,
                }),
              ],
            }),
          ],
        }),
      }),
    );

  it.each([
    [
      'an extra key',
      { sha256: hash, reason: 'the parser stopped', extraKey: 'leaked' },
    ],
    ['a sha256 that is not text', { sha256: 7, extraKey: 'leaked' }],
    ['no reason', { sha256: hash, extraKey: 'leaked' }],
  ])(
    'never lists an unreadable version with %s as settings',
    (_name, source) => {
      const html = unreadable(source);
      expect(html).toContain(conflictsWords.opaque);
      expect(html).not.toContain(hash);
      expect(html).not.toContain('sha256');
      expect(html).not.toContain('extraKey');
      expect(html).not.toContain('leaked');
      // The readable side is still shown setting by setting.
      expect(html).toContain(
        '<dt>expression</dt><dd><code>a &gt; 1</code></dd>',
      );
    },
  );

  it('uses an unreadable version reason only when it is text', () => {
    const html = unreadable({ sha256: hash, reason: 42 });
    expect(html).toContain(
      `<p class="conflicts-message">${conflictsWords.opaque}</p>`,
    );
    expect(html).not.toContain('>42<');
  });

  it('shows a reliable finding setting by setting, even with a sha256 key', () => {
    const html = unreadable(
      { sha256: 'plain', expression: 'a > 2' },
      'reliable',
    );
    expect(html).toContain('<dt>expression</dt><dd><code>a &gt; 2</code></dd>');
    expect(html).toContain('<dt>sha256</dt>');
  });

  it('offers no Keep the graph for a stage only the source has', () => {
    const html = draw(
      state({
        report: reportOf({
          files: [
            fileOf({
              findings: [
                conflictFinding({ reason: 'unmatched', graph: undefined }),
              ],
            }),
          ],
        }),
      }),
    );
    expect(html).toContain(conflictsWords.noGraph);
    expect(buttons(html)).not.toContain('Keep the graph version');
    expect(buttons(html)).toContain('Keep the source version');
  });

  it('shows a file that does not parse with the parser’s messages, and a missing file with no open button', () => {
    const html = draw(
      state({
        report: reportOf({
          files: [
            fileOf({
              path: 'broken.py',
              state: 'parseFailed',
              messages: ['unexpected token at 3:4', 'gave up'],
              findings: [
                conflictFinding({
                  outcome: 'parseFailed',
                  reason: 'parseFailed',
                  blockId: undefined,
                  graph: undefined,
                  source: undefined,
                }),
              ],
            }),
            fileOf({
              path: 'gone.py',
              state: 'missing',
              sha256: undefined,
              findings: [],
            }),
          ],
        }),
      }),
    );
    expect(html).toContain(fileStateWords.parseFailed);
    expect(html).toContain('<li>unexpected token at 3:4</li><li>gave up</li>');
    expect(html).toContain(fileStateWords.missing);
    expect(html).toContain('<code>gone.py</code>');
    expect(buttons(html)).toEqual(['Close', 'Check again', 'broken.py']);
  });

  it('shows a warning naming the opaque block, and an auto-update, with no buttons', () => {
    const html = draw(
      state({
        report: reportOf({
          blocked: false,
          files: [
            fileOf({
              findings: [
                conflictFinding({
                  outcome: 'warning',
                  reason: 'opaqueAdjacent',
                  opaqueBlockId: 'unsupportedCode-1',
                  graph: undefined,
                  source: undefined,
                }),
                conflictFinding({
                  outcome: 'autoUpdated',
                  reason: 'updated',
                  graph: undefined,
                  source: undefined,
                }),
              ],
            }),
          ],
        }),
      }),
    );
    expect(html).toContain(conflictsWords.nextTo('unsupportedCode-1'));
    expect(html).toContain(conflictReasonWords.updated);
    expect(buttons(html)).toEqual(['Close', 'Check again', 'main.py']);
  });

  it('disables the choices offline and busy, with the reason', () => {
    const offline = draw(state(), { offline: 'Disconnected' });
    expect(offline).toContain(controlWords.unavailable('Disconnected'));
    expect(buttons(offline)).toEqual([
      'Close',
      'Check again (disabled)',
      'main.py',
      'Keep the graph version (disabled)',
      'Keep the source version (disabled)',
    ]);
    const busy = draw(
      state({
        busy: { path: 'main.py', blockId: 'filter-1', choice: 'keepGraph' },
      }),
    );
    expect(busy).toContain(controlWords.busy);
    expect(buttons(busy)).toContain('Keep the source version (disabled)');
  });

  it('says a kept source file also has a staged change, only when it does', () => {
    const resolved = {
      path: 'main.py',
      blockId: 'filter-1',
      choice: 'keepSource' as const,
    };
    expect(draw(state({ resolved }), { staged: ['main.py'] })).toContain(
      stagedChangeWords('main.py'),
    );
    expect(draw(state({ resolved }), { staged: ['other.py'] })).not.toContain(
      stagedChangeWords('main.py'),
    );
    expect(
      draw(state({ resolved: { ...resolved, choice: 'keepGraph' } }), {
        staged: ['main.py'],
      }),
    ).not.toContain(stagedChangeWords('main.py'));
  });

  it('says what a refused apply or save means', () => {
    expect(draw(state({ refused: 'apply' }))).toContain(
      conflictsWords.refusedApply,
    );
    expect(draw(state({ refused: 'save' }))).toContain(
      conflictsWords.refusedSave,
    );
  });

  it('shows the read failure and the resolve failure by kind', () => {
    const html = draw(
      state({
        report: null,
        readFailure: { error: 'unreadable', message: 'agent words' },
        failure: { error: 'invalid', message: 'agent words' },
      }),
    );
    expect(html).toContain(
      conflictErrorWords.unreadable.replaceAll("'", '&#x27;'),
    );
    expect(html).toContain(conflictErrorWords.invalid);
    expect(html).not.toContain('agent words');
  });

  it('says when nothing is compared, and when nothing was found', () => {
    expect(draw(state({ report: clean() }))).toContain(conflictsWords.noFiles);
    expect(
      draw(
        state({
          report: reportOf({
            blocked: false,
            files: [fileOf({ findings: [] })],
          }),
        }),
      ),
    ).toContain(conflictsWords.nothingFound);
  });

  it('escapes a path or a message holding markup', () => {
    const html = draw(
      state({
        report: reportOf({
          files: [
            fileOf({
              path: '<b>x</b>.py',
              state: 'parseFailed',
              messages: ['<b>bold</b>'],
            }),
          ],
        }),
      }),
    );
    expect(html).not.toContain('<b>');
    expect(html).toContain('&lt;b&gt;x&lt;/b&gt;.py');
    expect(html).toContain('&lt;b&gt;bold&lt;/b&gt;');
  });
});
