// The replay stage inspector (#30): the pure diff, bounds and render-cap
// model; the exhaustive words; selection, and the controller's set list and
// run lifecycle over a stand-in ReplayAgent, tested without a DOM; and the
// real panel rendered to a string for every recorded state.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type {
  MessagesSetSummary,
  ReplayDivergenceKind,
  ReplayError,
  ReplayMessageResult,
  ReplayPayload,
  ReplayResult,
  ReplayStage,
  StoredMessage,
} from '@kpv/schema';
import {
  replayDivergenceKindSchema,
  replayErrorKindSchema,
  replayNotRunReasonSchema,
  replayOutcomeSchema,
  replayStageFailureSchema,
  replayStageStatusSchema,
  replayStepTypeSchema,
  replayValidationActionSchema,
} from '@kpv/schema';

import shared from '../../../../schema/fixtures/replay-responses.json';
import { createReplayController } from './controller.ts';
import type {
  ReplayAgent,
  ReplayRun,
  ReplaySets,
  ReplayState,
} from './controller.ts';
import {
  comparePayloads,
  deepEqual,
  jsonBounds,
  MAX_DIFF_DEPTH,
  MAX_DIFF_NODES,
  MAX_DIFF_TEXT_BYTES,
  printLines,
  RENDER_LINES,
  RENDER_LINES_HARD,
} from './diff.ts';
import type { JsonLine } from './diff.ts';
import { InspectorPanel } from './InspectorPanel.tsx';
import type { ReplayActions } from './InspectorPanel.tsx';
import {
  atHardCap,
  clamp,
  expandedCap,
  initialSelection,
  selectStage,
  stageList,
  stepMessage,
  stepStage,
} from './selection.ts';
import {
  comparisonWords,
  divergenceKindWords,
  errorKindWords,
  lineMarker,
  notRunReasonWords,
  outcomeWords,
  replayControlWords,
  replayErrorSentence,
  replayErrorWords,
  replayRootReasonWords,
  statusWords,
  stepTypeWords,
  validationActionWords,
} from './words.ts';

const json = (value: unknown): ReplayPayload =>
  value === null
    ? { format: 'json' }
    : {
        format: 'json',
        json: value as Exclude<ReplayPayload['json'], undefined>,
      };
const text = (value: string): ReplayPayload => ({
  format: 'text',
  text: value,
});

const stage = (
  fields: Partial<ReplayStage> &
    Pick<ReplayStage, 'stepId' | 'stepType' | 'status'>,
): ReplayStage => fields;

const messageResult = (
  index: number,
  stages: ReplayStage[],
  outcome: ReplayMessageResult['outcome'],
  output?: ReplayPayload,
): ReplayMessageResult =>
  output === undefined
    ? { index, stages, outcome }
    : { index, stages, outcome, output };

const resultOf = (
  messages: ReplayMessageResult[],
  divergences: ReplayResult['divergences'] = [],
): ReplayResult => ({ messages, divergences });

const inputMessage = (over: Partial<StoredMessage> = {}): StoredMessage => ({
  key: null,
  value: '{"id":7}',
  valueType: 'json',
  headers: [],
  ...over,
});

const noopActions: ReplayActions = {
  hide: () => {},
  readSets: () => {},
  chooseSet: () => {},
  run: () => {},
  stepStage: () => {},
  stepMessage: () => {},
  selectStage: () => {},
  expand: () => {},
};

const stateFor = (
  result: ReplayResult | null,
  over: Partial<ReplayState> = {},
): ReplayState => ({
  online: true,
  open: true,
  sets: [],
  setsFailure: null,
  setName: null,
  result,
  resultSet: result === null ? null : 'orders',
  inputsForResult: [],
  running: false,
  failure: null,
  selection: { message: 0, stage: 0 },
  runUnavailable: null,
  renderCap: {},
  ...over,
});

const render = (
  state: ReplayState,
  actions: ReplayActions = noopActions,
  offline: string | null = null,
): string =>
  renderToStaticMarkup(
    <InspectorPanel state={state} actions={actions} offline={offline} />,
  );

const html = (
  result: ReplayResult | null,
  over: Partial<ReplayState> = {},
): string => render(stateFor(result, over));

const oneMessage = (): ReplayResult =>
  resultOf([
    messageResult(
      0,
      [stage({ stepId: 's', stepType: 'transform', status: 'ok' })],
      'ok',
    ),
  ]);

const tick = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

const nestedArrays = (depth: number): unknown => {
  let value: unknown = 0;
  for (let i = 0; i < depth; i++) value = [value];
  return value;
};

const lineStrings = (lines: JsonLine[]): string[] =>
  lines.map(
    (line) =>
      `${line.depth}|${line.key ?? (line.index === undefined ? '' : `[${line.index}]`)}|${line.text}|${line.change}`,
  );

describe('the replay diff model', () => {
  it('marks a changed nested field while unchanged fields stay unchanged', () => {
    const comparison = comparePayloads(
      json({ a: 1, nested: { b: 2, c: 3 } }),
      json({ a: 1, nested: { b: 5, c: 3 } }),
    );
    expect(comparison.kind).toBe('field-diff');
    if (comparison.kind !== 'field-diff') return;
    expect(lineStrings(comparison.input)).toContain('1|nested|{|changed');
    expect(lineStrings(comparison.input)).toContain('2|b|2,|changed');
    expect(lineStrings(comparison.output)).toContain('2|b|5,|changed');
    expect(lineStrings(comparison.input)).toContain('1|a|1,|unchanged');
    expect(lineStrings(comparison.input)).toContain('2|c|3|unchanged');
  });

  it('classifies array growth and shrinkage index-wise', () => {
    const grown = comparePayloads(json([1, 2]), json([1, 2, 3]));
    expect(grown.kind).toBe('field-diff');
    if (grown.kind === 'field-diff') {
      expect(lineStrings(grown.input)).toContain('0||[|changed');
      expect(
        lineStrings(grown.output).some(
          (l) => l.endsWith('|added') && l.includes('3'),
        ),
      ).toBe(true);
      expect(lineStrings(grown.input).some((l) => l.endsWith('|added'))).toBe(
        false,
      );
    }
    const shrunk = comparePayloads(json([1, 2, 3]), json([1, 2]));
    expect(shrunk.kind).toBe('field-diff');
    if (shrunk.kind === 'field-diff') {
      expect(
        lineStrings(shrunk.input).some(
          (l) => l.endsWith('|removed') && l.includes('3'),
        ),
      ).toBe(true);
      expect(
        lineStrings(shrunk.output).some((l) => l.endsWith('|removed')),
      ).toBe(false);
    }
  });

  it('marks added and removed object keys in union order', () => {
    const added = comparePayloads(json({ a: 1 }), json({ a: 1, b: 2 }));
    expect(added.kind).toBe('field-diff');
    if (added.kind === 'field-diff') {
      expect(
        lineStrings(added.output).some((l) => l.includes('|b|2|added')),
      ).toBe(true);
      expect(lineStrings(added.input).some((l) => l.includes('|b|'))).toBe(
        false,
      );
    }
    const removed = comparePayloads(json({ a: 1, b: 2 }), json({ a: 1 }));
    expect(removed.kind).toBe('field-diff');
    if (removed.kind === 'field-diff') {
      expect(
        lineStrings(removed.input).some((l) => l.includes('|b|2|removed')),
      ).toBe(true);
      expect(lineStrings(removed.output).some((l) => l.includes('|b|'))).toBe(
        false,
      );
    }
  });

  it('treats key order as insignificant: same value is deep-equal', () => {
    expect(comparePayloads(json({ a: 1, b: 2 }), json({ b: 2, a: 1 }))).toEqual(
      { kind: 'identical', reason: 'json-equal' },
    );
  });

  it('treats equal numbers after parse as equal, including -0 and 0', () => {
    expect(comparePayloads(json(1), json(1.0))).toEqual({
      kind: 'identical',
      reason: 'json-equal',
    });
    expect(comparePayloads(json(-0), json(0))).toEqual({
      kind: 'identical',
      reason: 'json-equal',
    });
    expect(deepEqual(-0, 0)).toBe(true);
  });

  it('treats a type change as a whole changed field', () => {
    const comparison = comparePayloads(json({ a: 1 }), json([1]));
    expect(comparison.kind).toBe('field-diff');
    if (comparison.kind === 'field-diff') {
      expect(comparison.input.every((line) => line.change === 'changed')).toBe(
        true,
      );
      expect(comparison.output.every((line) => line.change === 'changed')).toBe(
        true,
      );
    }
  });

  it('treats an absent json member as JSON null', () => {
    expect(comparePayloads({ format: 'json' }, json(null))).toEqual({
      kind: 'identical',
      reason: 'json-equal',
    });
    expect(comparePayloads({ format: 'json' }, json({ a: null })).kind).toBe(
      'field-diff',
    );
  });

  it('renders text payloads plain, never as a highlight diff', () => {
    expect(comparePayloads(text('same'), text('same'))).toEqual({
      kind: 'identical',
      reason: 'text-identical',
    });
    expect(comparePayloads(text('one'), text('two'))).toEqual({
      kind: 'plain',
      why: 'text',
    });
  });

  it('degrades a format mismatch to plain side-by-side', () => {
    expect(comparePayloads(text('{"a":1}'), json({ a: 1 }))).toEqual({
      kind: 'plain',
      why: 'format-mismatch',
    });
  });

  it('bounds JSON values at 10,000 nodes', () => {
    const at = new Array<number>(MAX_DIFF_NODES - 1).fill(0);
    expect(jsonBounds(at)).toEqual({ ok: true });
    const over = new Array<number>(MAX_DIFF_NODES).fill(0);
    expect(jsonBounds(over)).toEqual({ ok: false, why: 'too-many-nodes' });
    const comparison = comparePayloads(json(over), json([]));
    expect(comparison).toEqual({ kind: 'plain', why: 'too-many-nodes' });
  });

  it('bounds JSON depth at 100', () => {
    expect(jsonBounds(nestedArrays(MAX_DIFF_DEPTH))).toEqual({ ok: true });
    expect(jsonBounds(nestedArrays(MAX_DIFF_DEPTH + 1))).toEqual({
      ok: false,
      why: 'too-deep',
    });
    const comparison = comparePayloads(
      json(nestedArrays(MAX_DIFF_DEPTH + 1)),
      json(0),
    );
    expect(comparison).toEqual({ kind: 'plain', why: 'too-deep' });
  });

  it('bounds serialized bytes at 256 KiB in UTF-8', () => {
    expect(jsonBounds('x'.repeat(MAX_DIFF_TEXT_BYTES - 2))).toEqual({
      ok: true,
    });
    expect(jsonBounds('x'.repeat(MAX_DIFF_TEXT_BYTES - 1))).toEqual({
      ok: false,
      why: 'too-large',
    });
    expect(text('x'.repeat(MAX_DIFF_TEXT_BYTES))).toBeDefined();
    expect(
      comparePayloads(
        text('x'.repeat(MAX_DIFF_TEXT_BYTES)),
        text('y'.repeat(MAX_DIFF_TEXT_BYTES)),
      ),
    ).toEqual({ kind: 'plain', why: 'text' });
    expect(
      comparePayloads(
        text('x'.repeat(MAX_DIFF_TEXT_BYTES + 1)),
        text('y'.repeat(MAX_DIFF_TEXT_BYTES + 1)),
      ),
    ).toEqual({ kind: 'plain', why: 'too-large' });
    // Two-byte characters count as two bytes.
    expect(jsonBounds('é'.repeat(MAX_DIFF_TEXT_BYTES / 2 - 1))).toEqual({
      ok: true,
    });
    expect(jsonBounds('é'.repeat(MAX_DIFF_TEXT_BYTES / 2))).toEqual({
      ok: false,
      why: 'too-large',
    });
  });

  it('says identical text over the bound is identical, and holds JSON to its bounds first', () => {
    const big = 'x'.repeat(MAX_DIFF_TEXT_BYTES + 1);
    expect(comparePayloads(text(big), text(`${big}`))).toEqual({
      kind: 'identical',
      reason: 'text-identical',
    });
    expect(comparePayloads(text(big), text(`${big}y`))).toEqual({
      kind: 'plain',
      why: 'too-large',
    });
    expect(comparePayloads(text('small'), text(big))).toEqual({
      kind: 'plain',
      why: 'too-large',
    });
    expect(comparePayloads(json(big), json(big))).toEqual({
      kind: 'plain',
      why: 'too-large',
    });
    const deep = nestedArrays(MAX_DIFF_DEPTH + 1);
    expect(comparePayloads(json(deep), json(deep))).toEqual({
      kind: 'plain',
      why: 'too-deep',
    });
  });

  it('degrades pathological deep and wide payloads quickly without throwing', () => {
    const deep = nestedArrays(100_000);
    expect(comparePayloads(json(deep), json(deep))).toEqual({
      kind: 'plain',
      why: 'too-deep',
    });
    const wide = new Array<number>(1_000_000).fill(0);
    const wideComparison = comparePayloads(json(wide), json(wide));
    expect(wideComparison.kind).toBe('plain');
    if (wideComparison.kind === 'plain') {
      expect(['too-large', 'too-many-nodes']).toContain(wideComparison.why);
    }
    const printedDeep = printLines(json(deep), RENDER_LINES);
    expect(printedDeep.lines.length).toBeLessThanOrEqual(RENDER_LINES);
    expect(printedDeep.capped).toBe(true);
    const printedWide = printLines(json(wide), RENDER_LINES);
    expect(printedWide.lines.length).toBeLessThanOrEqual(RENDER_LINES);
    expect(printedWide.capped).toBe(true);
    expect(
      printedDeep.total === 'unknown' || printedDeep.total > RENDER_LINES,
    ).toBe(true);
  });

  it('prints capped lines with the total, and text lines as written', () => {
    const textLines = printLines(
      text(Array.from({ length: 600 }, (_, i) => `line ${i}`).join('\n')),
      500,
    );
    expect(textLines.lines).toHaveLength(500);
    expect(textLines.total).toBe(600);
    expect(textLines.capped).toBe(true);
    expect(textLines.lines[0]).toBe('line 0');
    const jsonLines = printLines(json({ a: 1, b: [true, null] }), 500);
    expect(jsonLines.capped).toBe(false);
    expect(jsonLines.total).toBe(jsonLines.lines.length);
    expect(jsonLines.lines.join('\n')).toContain('"b": [');
    const hard = printLines(
      text(Array.from({ length: 6000 }, (_, i) => `${i}`).join('\n')),
      RENDER_LINES_HARD,
    );
    expect(hard.lines).toHaveLength(RENDER_LINES_HARD);
    expect(hard.total).toBe(6000);
    expect(hard.capped).toBe(true);
  });
});

describe('the replay words', () => {
  const check = <K extends string>(
    schema: { options: readonly K[] },
    record: Record<K, string>,
  ) => {
    expect(schema.options.length).toBeGreaterThan(0);
    for (const value of schema.options) {
      expect(typeof record[value]).toBe('string');
      expect(record[value].length).toBeGreaterThan(0);
      expect(record[value]).not.toContain('undefined');
    }
  };

  it('covers every generated union value with non-empty words', () => {
    check(replayStageStatusSchema, statusWords);
    check(replayStageFailureSchema, errorKindWords);
    check(replayNotRunReasonSchema, notRunReasonWords);
    check(replayValidationActionSchema, validationActionWords);
    check(replayOutcomeSchema, outcomeWords);
    check(replayStepTypeSchema, stepTypeWords);
    check(replayDivergenceKindSchema, divergenceKindWords);
    check(replayErrorKindSchema, replayErrorWords);
    expect(Object.keys(divergenceKindWords)).toHaveLength(7);
    expect(Object.keys(replayErrorWords)).toHaveLength(7);
  });

  it('builds a refused-replay sentence from the title and the agent message verbatim', () => {
    const error: ReplayError = {
      error: 'notFound',
      message: 'There is no pipeline at that directory.',
    };
    expect(replayErrorSentence(error)).toBe(
      `${replayErrorWords.notFound} ${error.message}`,
    );
    const rootError: ReplayError = {
      error: 'rootUnavailable',
      message: 'The project root is unavailable.',
      reason: 'changed',
    };
    expect(replayErrorSentence(rootError)).toBe(
      `${replayErrorWords.rootUnavailable} ${rootError.message} ${replayRootReasonWords.changed}`,
    );
  });

  it('states the hard cap distinctly in the render marker', () => {
    expect(lineMarker(500, 600, false)).toBe('Showing first 500 of 600 lines');
    expect(lineMarker(500, 600, true)).toBe(
      'Showing first 500 of 600 lines (limit reached; cannot expand further)',
    );
    expect(lineMarker(500, 'unknown', false)).toBe(
      'Showing first 500 lines (more lines not counted)',
    );
  });
});

describe('replay selection and render caps', () => {
  const three = resultOf([
    messageResult(
      0,
      [
        stage({ stepId: 'one', stepType: 'transform', status: 'ok' }),
        stage({ stepId: 'two', stepType: 'transform', status: 'ok' }),
        stage({ stepId: 'three', stepType: 'transform', status: 'ok' }),
      ],
      'ok',
    ),
    messageResult(
      1,
      [
        stage({ stepId: 'a', stepType: 'filter', status: 'ok' }),
        stage({ stepId: 'b', stepType: 'filter', status: 'ok' }),
      ],
      'ok',
    ),
  ]);

  it('clamps steppers at both ends and resets stage when the message changes', () => {
    expect(initialSelection(three)).toEqual({ message: 0, stage: 0 });
    expect(stepStage(three, { message: 0, stage: 0 }, -1)).toEqual({
      message: 0,
      stage: 0,
    });
    expect(stepStage(three, { message: 0, stage: 2 }, 1)).toEqual({
      message: 0,
      stage: 2,
    });
    expect(stepStage(three, { message: 0, stage: 1 }, 1)).toEqual({
      message: 0,
      stage: 2,
    });
    const moved = stepMessage(three, { message: 0, stage: 2 }, 1);
    expect(moved).toEqual({ message: 1, stage: 0 });
    expect(stepMessage(three, { message: 1, stage: 1 }, 1)).toEqual({
      message: 1,
      stage: 0,
    });
    expect(selectStage(three, { message: 0, stage: 0 }, 99)).toEqual({
      message: 0,
      stage: 2,
    });
    expect(clamp(three, { message: Number.NaN, stage: -5 })).toEqual({
      message: 0,
      stage: 0,
    });
  });

  it('keeps an empty result and a zero-stage message valid', () => {
    const empty = resultOf([]);
    expect(initialSelection(empty)).toEqual({ message: 0, stage: 0 });
    expect(stepStage(empty, { message: 0, stage: 0 }, 1)).toEqual({
      message: 0,
      stage: 0,
    });
    expect(stepMessage(empty, { message: 0, stage: 0 }, 1)).toEqual({
      message: 0,
      stage: 0,
    });
    const zero = resultOf([messageResult(0, [], 'ok', json({ id: 1 }))]);
    expect(initialSelection(zero)).toEqual({ message: 0, stage: 0 });
    expect(stepStage(zero, { message: 0, stage: 0 }, 1)).toEqual({
      message: 0,
      stage: 0,
    });
  });

  it('lists stages in order with filtered, error and not-run words', () => {
    const filtered = messageResult(
      0,
      [
        stage({
          stepId: 'keepOrders',
          stepType: 'filter',
          status: 'filtered',
          input: json({ kind: 'refund' }),
        }),
      ],
      'filtered',
    );
    expect(stageList(filtered)).toMatchObject([
      { stepId: 'keepOrders', label: statusWords.filtered },
    ]);
    const failed = messageResult(
      0,
      [
        stage({
          stepId: 'reshape',
          stepType: 'transform',
          status: 'error',
          input: json({ id: 7 }),
          errorKind: 'expression',
        }),
        stage({
          stepId: 'keepOrders',
          stepType: 'filter',
          status: 'notRun',
          notRunReason: 'upstreamError',
        }),
        stage({
          stepId: 'enrich',
          stepType: 'customCode',
          status: 'notRun',
          notRunReason: 'customCodeNotRun',
        }),
      ],
      'error',
    );
    const listed = stageList(failed);
    expect(listed.map((entry) => entry.stepId)).toEqual([
      'reshape',
      'keepOrders',
      'enrich',
    ]);
    expect(listed[0]?.reason).toBe(errorKindWords.expression);
    expect(listed[1]?.reason).toBe(notRunReasonWords.upstreamError);
    expect(listed[2]?.reason).toBe(notRunReasonWords.customCodeNotRun);
  });

  it('steps the render cap by 500 up to the 5,000-line hard cap', () => {
    expect(RENDER_LINES).toBe(500);
    expect(RENDER_LINES_HARD).toBe(5000);
    expect(expandedCap(500)).toBe(1000);
    expect(expandedCap(4500)).toBe(5000);
    expect(expandedCap(5000)).toBe(5000);
    expect(atHardCap(4500)).toBe(false);
    expect(atHardCap(5000)).toBe(true);
  });
});

describe('the replay controller', () => {
  interface HeldList {
    resolve(answer: ReplaySets): void;
    reject(reason: unknown): void;
  }
  interface HeldRun {
    name: string;
    resolve(answer: ReplayRun): void;
    reject(reason: unknown): void;
  }

  /** A stand-in ReplayAgent whose every call is held until a test answers. */
  function started() {
    const lists: HeldList[] = [];
    const runs: HeldRun[] = [];
    const agent: ReplayAgent = {
      listSets: () =>
        new Promise<ReplaySets>((resolve, reject) => {
          lists.push({ resolve, reject });
        }),
      run: (name) =>
        new Promise<ReplayRun>((resolve, reject) => {
          runs.push({ name, resolve, reject });
        }),
    };
    const controller = createReplayController(agent);
    return { controller, lists, runs };
  }

  const summary = (name: string, count = 1): MessagesSetSummary => ({
    name,
    count,
  });
  const listed = (...names: string[]): ReplaySets => ({
    kind: 'ok',
    sets: names.map((name) => summary(name)),
  });

  /** Online, open, the list answered with these sets and none chosen. */
  async function ready(...names: string[]) {
    const held = started();
    held.controller.setOnline(true);
    held.controller.show();
    await tick();
    held.lists[0]?.resolve(listed(...names));
    await tick();
    return held;
  }

  const okRun = (
    result: ReplayResult,
    inputs: StoredMessage[] | null = [inputMessage()],
  ): ReplayRun => ({ kind: 'ok', result, inputs });

  const oneStage = (stepId: string): ReplayResult =>
    resultOf([
      messageResult(
        0,
        [stage({ stepId, stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);

  it('starts offline and closed, with nothing read and nothing chosen', () => {
    const { controller, lists } = started();
    const state = controller.current();
    expect(state.online).toBe(false);
    expect(state.open).toBe(false);
    expect(state.sets).toBeNull();
    expect(state.setName).toBeNull();
    expect(state.inputsForResult).toBeNull();
    expect(state.runUnavailable).toBe(replayControlWords.offlineReason);
    expect(lists).toHaveLength(0);
  });

  it('says why Run is unavailable, first match winning, in order', async () => {
    const { controller, lists, runs } = started();
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.offlineReason,
    );
    controller.setOnline(true);
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.setsNotRead,
    );
    controller.show();
    await tick();
    lists[0]?.resolve(listed());
    await tick();
    expect(controller.current().runUnavailable).toBe(replayControlWords.noSets);
    controller.readSets();
    await tick();
    lists[1]?.resolve(listed('orders'));
    await tick();
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.noneChosen,
    );
    controller.chooseSet('orders');
    expect(controller.current().runUnavailable).toBeNull();
    controller.run();
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.inFlight,
    );
    // Running wins over none chosen, and offline wins over running.
    controller.chooseSet(null);
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.inFlight,
    );
    controller.setOnline(false);
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.offlineReason,
    );
    await tick();
    expect(runs).toHaveLength(1);
  });

  it('never sends a replay from show, setOnline, readSets or chooseSet', async () => {
    const { controller, lists, runs } = started();
    controller.show();
    controller.setOnline(true);
    controller.readSets();
    await tick();
    for (const held of lists) held.resolve(listed('orders', 'refunds'));
    await tick();
    controller.chooseSet('orders');
    controller.chooseSet('refunds');
    controller.hide();
    controller.show();
    controller.setOnline(false);
    controller.setOnline(true);
    await tick();
    expect(lists.length).toBeGreaterThan(0);
    expect(runs).toHaveLength(0);
  });

  it('reads only while online and open, and again on reconnecting while open', async () => {
    const { controller, lists } = started();
    controller.readSets();
    controller.show();
    await tick();
    expect(lists).toHaveLength(0);
    controller.hide();
    controller.setOnline(true);
    controller.readSets();
    await tick();
    expect(lists).toHaveLength(0);
    controller.show();
    await tick();
    expect(lists).toHaveLength(1);
    controller.setOnline(false);
    controller.setOnline(true);
    await tick();
    expect(lists).toHaveLength(2);
  });

  it('drops a late list answer after a newer read and after a disconnect', async () => {
    const { controller, lists } = started();
    controller.setOnline(true);
    controller.show();
    controller.readSets();
    await tick();
    expect(lists).toHaveLength(2);
    lists[1]?.resolve(listed('newer'));
    await tick();
    lists[0]?.resolve(listed('older'));
    await tick();
    expect(controller.current().sets).toEqual([summary('newer')]);
    controller.readSets();
    await tick();
    controller.setOnline(false);
    lists[2]?.resolve(listed('after the drop'));
    await tick();
    expect(controller.current().sets).toEqual([summary('newer')]);
  });

  it('clears a chosen set a new list lacks, and keeps the list when a read fails', async () => {
    const { controller, lists } = await ready('orders', 'refunds');
    controller.chooseSet('refunds');
    controller.readSets();
    await tick();
    lists[1]?.resolve({ kind: 'problem', sentence: 'The agent is not there.' });
    await tick();
    expect(controller.current().setsFailure).toBe('The agent is not there.');
    expect(controller.current().sets).toEqual([
      summary('orders'),
      summary('refunds'),
    ]);
    expect(controller.current().setName).toBe('refunds');
    controller.readSets();
    await tick();
    lists[2]?.resolve(listed('orders'));
    await tick();
    expect(controller.current().setsFailure).toBeNull();
    expect(controller.current().setName).toBeNull();
    controller.chooseSet('orders');
    controller.readSets();
    await tick();
    lists[3]?.resolve(listed('orders', 'new'));
    await tick();
    expect(controller.current().setName).toBe('orders');
  });

  it('chooses nothing by itself, not even a single set, and ignores an unknown name', async () => {
    const { controller } = await ready('only');
    expect(controller.current().setName).toBeNull();
    controller.chooseSet('missing');
    expect(controller.current().setName).toBeNull();
    controller.chooseSet('only');
    expect(controller.current().setName).toBe('only');
    controller.chooseSet('missing');
    expect(controller.current().setName).toBe('only');
    controller.chooseSet(null);
    expect(controller.current().setName).toBeNull();
  });

  it('sends the set chosen when Run was pressed, and keeps it as the result set', async () => {
    const { controller, runs } = await ready('orders', 'refunds');
    controller.chooseSet('orders');
    controller.run();
    controller.chooseSet('refunds');
    await tick();
    expect(runs.map((held) => held.name)).toEqual(['orders']);
    const answer = oneStage('s');
    const inputs = [inputMessage({ key: 'k' })];
    runs[0]?.resolve(okRun(answer, inputs));
    await tick();
    const state = controller.current();
    expect(state.result).toBe(answer);
    expect(state.resultSet).toBe('orders');
    expect(state.setName).toBe('refunds');
    expect(state.inputsForResult).toBe(inputs);
    expect(state.selection).toEqual({ message: 0, stage: 0 });
    expect(state.running).toBe(false);
  });

  it('ignores a second run while one is in flight', async () => {
    const { controller, runs } = await ready('orders');
    controller.chooseSet('orders');
    controller.run();
    controller.run();
    await tick();
    expect(runs).toHaveLength(1);
  });

  it('keeps the last result on notFound, says so and reads the list again; busy reads nothing', async () => {
    const { controller, lists, runs } = await ready('orders');
    controller.chooseSet('orders');
    controller.run();
    await tick();
    const first = oneStage('first');
    runs[0]?.resolve(okRun(first));
    await tick();
    controller.run();
    await tick();
    const notFound: ReplayError = {
      error: 'notFound',
      message: 'There is no such set.',
    };
    runs[1]?.resolve({ kind: 'refused', error: notFound });
    await tick();
    expect(controller.current().result).toBe(first);
    expect(controller.current().resultSet).toBe('orders');
    expect(controller.current().failure).toBe(replayErrorSentence(notFound));
    expect(controller.current().failure).toContain(replayErrorWords.notFound);
    expect(lists).toHaveLength(2);
    lists[1]?.resolve(listed('orders'));
    await tick();
    controller.run();
    await tick();
    runs[2]?.resolve({
      kind: 'refused',
      error: { error: 'busy', message: 'Two replays are running.' },
    });
    await tick();
    expect(controller.current().failure).toContain('Two replays are running.');
    expect(controller.current().result).toBe(first);
    expect(lists).toHaveLength(2);
  });

  it('keeps the last good result on a problem and clears the failure on the next ok', async () => {
    const { controller, runs } = await ready('orders');
    controller.chooseSet('orders');
    const first = oneStage('first');
    const second = oneStage('second');
    controller.run();
    await tick();
    runs[0]?.resolve(okRun(first));
    await tick();
    controller.run();
    await tick();
    runs[1]?.resolve({ kind: 'problem', sentence: 'The connection dropped.' });
    await tick();
    expect(controller.current().result).toBe(first);
    expect(controller.current().failure).toBe('The connection dropped.');
    controller.run();
    await tick();
    runs[2]?.resolve(okRun(second, null));
    await tick();
    expect(controller.current().result).toBe(second);
    expect(controller.current().inputsForResult).toBeNull();
    expect(controller.current().failure).toBeNull();
  });

  it('ends a rejected or throwing call as a sentence, never stuck running', async () => {
    const { controller, lists, runs } = await ready('orders');
    controller.readSets();
    await tick();
    lists[1]?.reject(new Error('boom'));
    await tick();
    expect(controller.current().setsFailure).toBe(replayControlWords.setsThrew);
    expect(controller.current().sets).toEqual([summary('orders')]);
    controller.chooseSet('orders');
    controller.run();
    await tick();
    runs[0]?.reject(new Error('boom'));
    await tick();
    expect(controller.current().running).toBe(false);
    expect(controller.current().failure).toBe(replayControlWords.runThrew);

    const throwing = createReplayController({
      listSets: () => {
        throw new Error('sync');
      },
      run: () => {
        throw new Error('sync');
      },
    });
    throwing.setOnline(true);
    throwing.show();
    await tick();
    expect(throwing.current().setsFailure).toBe(replayControlWords.setsThrew);
    expect(throwing.current().runUnavailable).toBe(
      replayControlWords.setsNotRead,
    );
  });

  it('keeps a run answered after the connection dropped', async () => {
    const { controller, runs } = await ready('orders');
    controller.chooseSet('orders');
    controller.run();
    await tick();
    controller.setOnline(false);
    const answer = oneStage('late');
    runs[0]?.resolve(okRun(answer));
    await tick();
    expect(controller.current().result).toBe(answer);
    expect(controller.current().resultSet).toBe('orders');
    expect(controller.current().running).toBe(false);
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.offlineReason,
    );
  });

  it('keeps everything on hide', async () => {
    const { controller, runs } = await ready('orders');
    controller.chooseSet('orders');
    controller.run();
    await tick();
    const answer = oneStage('s');
    runs[0]?.resolve(okRun(answer));
    await tick();
    controller.hide();
    expect(controller.current().open).toBe(false);
    expect(controller.current().result).toBe(answer);
    expect(controller.current().setName).toBe('orders');
    expect(controller.current().sets).toEqual([summary('orders')]);
  });

  it('moves the selection and expands the per-selection side cap up to the hard cap', async () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({ stepId: 'one', stepType: 'transform', status: 'ok' }),
          stage({ stepId: 'two', stepType: 'transform', status: 'ok' }),
        ],
        'ok',
      ),
    ]);
    const { controller, runs } = await ready('orders');
    controller.chooseSet('orders');
    controller.run();
    await tick();
    runs[0]?.resolve(okRun(result));
    await tick();
    controller.stepStage(1);
    expect(controller.current().selection).toEqual({ message: 0, stage: 1 });
    controller.expand('output');
    expect(controller.current().renderCap['0:1:output']).toBe(1000);
    for (let i = 0; i < 10; i++) controller.expand('output');
    expect(controller.current().renderCap['0:1:output']).toBe(
      RENDER_LINES_HARD,
    );
    controller.expand('output');
    expect(controller.current().renderCap['0:1:output']).toBe(
      RENDER_LINES_HARD,
    );
    controller.stepStage(-1);
    expect(controller.current().renderCap['0:0:output']).toBeUndefined();
    controller.expand('input');
    expect(controller.current().renderCap['0:0:input']).toBe(1000);
  });

  it('notifies subscribers until they unsubscribe', () => {
    const { controller } = started();
    let calls = 0;
    const stop = controller.subscribe(() => {
      calls++;
    });
    controller.show();
    expect(calls).toBeGreaterThan(0);
    const seen = calls;
    stop();
    controller.hide();
    expect(calls).toBe(seen);
  });
});

describe('the replay stage inspector renders', () => {
  it('highlights changed and added fields in a field diff', () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'reshape',
            stepType: 'transform',
            status: 'ok',
            input: json({ id: 7, keep: true }),
            output: json({ id: 7, keep: true, kind: 'order' }),
          }),
        ],
        'ok',
        json({ id: 7, keep: true, kind: 'order' }),
      ),
    ]);
    const markup = html(result);
    expect(markup).toContain('data-comparison="field-diff"');
    expect(markup).toContain(comparisonWords.fieldDiff);
    expect(markup).toContain('replay-change-added');
    expect(markup).toContain('replay-change-unchanged');
    expect(markup).toContain('&quot;kind&quot;: &quot;order&quot;');
    expect(markup).toContain(replayControlWords.inputHeading);
    expect(markup).toContain(replayControlWords.outputHeading);
  });

  it('shows a removed field with its own marker', () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'reshape',
            stepType: 'transform',
            status: 'ok',
            input: json({ kept: 1, gone: 2 }),
            output: json({ kept: 1 }),
          }),
        ],
        'ok',
      ),
    ]);
    const markup = html(result);
    expect(markup).toContain('replay-change-removed');
    expect(markup).toContain('&quot;gone&quot;: 2');
  });

  it('shows a filtered stage at its stage with no later stages', () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'keepOrders',
            stepType: 'filter',
            status: 'filtered',
            input: json({ kind: 'refund' }),
          }),
        ],
        'filtered',
      ),
    ]);
    const markup = html(result);
    expect(markup).toContain(statusWords.filtered);
    expect(markup).toContain(outcomeWords.filtered);
    expect(markup).toContain('keepOrders');
    expect(markup).toContain('&quot;kind&quot;: &quot;refund&quot;');
    expect(markup).not.toContain('Not run:');
  });

  it('surfaces an error at its stage and lists downstream stages as not run with reasons', () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'reshape',
            stepType: 'transform',
            status: 'error',
            input: json({ id: 7 }),
            errorKind: 'expression',
          }),
          stage({
            stepId: 'keepOrders',
            stepType: 'filter',
            status: 'notRun',
            notRunReason: 'upstreamError',
          }),
          stage({
            stepId: 'enrich',
            stepType: 'customCode',
            status: 'notRun',
            notRunReason: 'customCodeNotRun',
          }),
        ],
        'error',
      ),
    ]);
    const markup = html(result);
    expect(markup).toContain(statusWords.error);
    expect(markup).toContain(errorKindWords.expression);
    expect(markup).toContain(outcomeWords.error);
    expect(markup).toContain(notRunReasonWords.upstreamError);
    expect(markup).toContain(notRunReasonWords.customCodeNotRun);
    expect(markup).toContain('data-status="notRun"');
    const second = html(result, { selection: { message: 0, stage: 1 } });
    expect(second).toContain(notRunReasonWords.upstreamError);
    expect(second).toContain(replayControlWords.notRunNoInput);
    expect(second).not.toContain(replayControlWords.noInputPayload);
    expect(second).not.toContain('data-comparison=');
  });

  it('keeps the old sentence for a stage with no input that is not a not-run one', () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'reshape',
            stepType: 'transform',
            status: 'error',
            errorKind: 'invalidPayload',
          }),
        ],
        'error',
      ),
    ]);
    const markup = html(result);
    expect(markup).toContain(replayControlWords.noInputPayload);
    expect(markup).not.toContain(replayControlWords.notRunNoInput);
  });

  it('renders a timeout at its stage and upstreamTimeout downstream', () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'reshape',
            stepType: 'transform',
            status: 'timeout',
            input: json({ id: 7 }),
          }),
          stage({
            stepId: 'keepOrders',
            stepType: 'filter',
            status: 'notRun',
            notRunReason: 'upstreamTimeout',
          }),
        ],
        'timeout',
      ),
    ]);
    const markup = html(result);
    expect(markup).toContain(statusWords.timeout);
    expect(markup).toContain(outcomeWords.timeout);
    expect(markup).toContain(notRunReasonWords.upstreamTimeout);
    expect(markup).not.toContain('data-error-kind');
  });

  it('shows the recorded validate action words, including drop and deadLetter', () => {
    const dropped = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'check',
            stepType: 'validate',
            status: 'ok',
            input: json({ id: 7 }),
            output: json({ id: 7 }),
            validationAction: 'drop',
          }),
        ],
        'filtered',
      ),
    ]);
    const dropMarkup = html(dropped);
    expect(dropMarkup).toContain(validationActionWords.drop);
    expect(dropMarkup).toContain(statusWords.ok);
    expect(dropMarkup).toContain(outcomeWords.filtered);
    const dead = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'check',
            stepType: 'validate',
            status: 'ok',
            input: json({ id: 7 }),
            output: json({ id: 7 }),
            validationAction: 'deadLetter',
          }),
        ],
        'filtered',
      ),
    ]);
    expect(html(dead)).toContain(validationActionWords.deadLetter);
    const failed = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'check',
            stepType: 'validate',
            status: 'error',
            input: json({}),
            errorKind: 'validationFailed',
            validationAction: 'fail',
          }),
        ],
        'error',
      ),
    ]);
    const failMarkup = html(failed);
    expect(failMarkup).toContain(validationActionWords.fail);
    expect(failMarkup).toContain(
      errorKindWords.validationFailed.replace("'", '&#x27;'),
    );
  });

  it('renders text payloads plain with no highlight classes and claims no diff', () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'nonEmpty',
            stepType: 'filter',
            status: 'ok',
            input: text('hello\nworld'),
            output: text('hello\nchanged'),
          }),
        ],
        'ok',
      ),
    ]);
    const markup = html(result);
    expect(markup).toContain(comparisonWords.textPlain);
    expect(markup).toContain('data-comparison="text"');
    expect(markup).toContain('hello');
    expect(markup).toContain('changed');
    expect(markup).not.toContain('replay-change-');
  });

  it('states identical JSON and identical text distinctly', () => {
    const sameJson = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'reshape',
            stepType: 'transform',
            status: 'ok',
            input: json({ a: 1, b: 2 }),
            output: json({ b: 2, a: 1 }),
          }),
        ],
        'ok',
      ),
    ]);
    const jsonMarkup = html(sameJson);
    expect(jsonMarkup).toContain('data-comparison="json-equal"');
    expect(jsonMarkup).toContain(comparisonWords.identicalJson);
    expect(jsonMarkup).not.toContain('replay-change-');
    const sameText = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'nonEmpty',
            stepType: 'filter',
            status: 'ok',
            input: text('hello'),
            output: text('hello'),
          }),
        ],
        'ok',
      ),
    ]);
    const textMarkup = html(sameText);
    expect(textMarkup).toContain('data-comparison="text-identical"');
    expect(textMarkup).toContain(comparisonWords.identicalText);
    expect(comparisonWords.identicalJson).not.toBe(
      comparisonWords.identicalText,
    );
  });

  it('notes a format mismatch and a bounds degradation instead of highlighting', () => {
    const mismatch = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'reshape',
            stepType: 'transform',
            status: 'ok',
            input: text('{"a":1}'),
            output: json({ a: 1 }),
          }),
        ],
        'ok',
      ),
    ]);
    const mismatchMarkup = html(mismatch);
    expect(mismatchMarkup).toContain('data-comparison="format-mismatch"');
    expect(mismatchMarkup).toContain(comparisonWords.formatMismatch);
    expect(mismatchMarkup).not.toContain('replay-change-');
    const huge = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 'reshape',
            stepType: 'transform',
            status: 'ok',
            input: json(nestedArrays(MAX_DIFF_DEPTH + 1)),
            output: json(0),
          }),
        ],
        'ok',
      ),
    ]);
    const hugeMarkup = html(huge);
    expect(hugeMarkup).toContain('data-comparison="too-deep"');
    expect(hugeMarkup).toContain(comparisonWords.boundsPlain);
    expect(hugeMarkup).not.toContain('replay-change-');
  });

  it('marks a base64 key and header as base64 and never decodes them', () => {
    const result = resultOf([
      messageResult(
        0,
        [stage({ stepId: 's', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);
    const markup = html(result, {
      inputsForResult: [
        inputMessage({
          key: 'aGVsbG8=',
          keyEncoding: 'base64',
          headers: [
            { name: 'trace', value: 'd29ybGQ=', valueEncoding: 'base64' },
          ],
        }),
      ],
    });
    expect(markup).toContain('aGVsbG8=');
    expect(markup).toContain('d29ybGQ=');
    expect(markup).toContain(replayControlWords.base64);
    expect(markup).not.toContain('hello');
    expect(markup).not.toContain('world');
  });

  it('distinguishes a null key and null header from empty ones', () => {
    const result = resultOf([
      messageResult(
        0,
        [stage({ stepId: 's', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);
    const nullMarkup = html(result, {
      inputsForResult: [
        inputMessage({
          key: null,
          headers: [
            { name: 'root', value: null },
            { name: 'empty', value: '' },
          ],
        }),
      ],
    });
    expect(nullMarkup).toContain(replayControlWords.noKey);
    expect(nullMarkup).toContain(replayControlWords.noValue);
    expect(nullMarkup).toContain(replayControlWords.emptyValue);
    const emptyKeyMarkup = html(result, {
      inputsForResult: [inputMessage({ key: '', headers: [] })],
    });
    expect(emptyKeyMarkup).not.toContain(replayControlWords.noKey);
    expect(emptyKeyMarkup).toContain(replayControlWords.emptyValue);
    expect(emptyKeyMarkup).not.toContain(replayControlWords.headersHeading);
  });

  it('caps a long side with a visible marker and an Expand control, and states the hard cap', () => {
    const longText = Array.from({ length: 600 }, (_, i) => `line ${i}`).join(
      '\n',
    );
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 's',
            stepType: 'transform',
            status: 'ok',
            input: text(longText),
            output: text(`${longText}\nlast`),
          }),
        ],
        'ok',
      ),
    ]);
    const markup = html(result);
    expect(markup).toContain(lineMarker(RENDER_LINES, 600, false));
    expect(markup).toContain(replayControlWords.expand);
    const expanded = html(result, {
      renderCap: { '0:0:input': 1000 },
    });
    expect(expanded).not.toContain('Showing first 500 of 600 lines');
    const hardText = Array.from({ length: 6000 }, (_, i) => `${i}`).join('\n');
    const hardResult = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 's',
            stepType: 'transform',
            status: 'ok',
            input: text('old'),
            output: text(hardText),
          }),
        ],
        'ok',
      ),
    ]);
    const hardMarkup = html(hardResult, {
      renderCap: { '0:0:output': RENDER_LINES_HARD },
    });
    expect(hardMarkup).toContain(lineMarker(RENDER_LINES_HARD, 6000, true));
  });

  it('renders no-result, zero-message and zero-stage states', () => {
    expect(html(null)).toContain(replayControlWords.noResult);
    const emptyMarkup = html(resultOf([]));
    expect(emptyMarkup).toContain(replayControlWords.emptyResult);
    const zeroStage = resultOf([
      messageResult(0, [], 'ok', json({ untouched: true })),
    ]);
    const zeroMarkup = html(zeroStage);
    expect(zeroMarkup).toContain(replayControlWords.noStages);
    expect(zeroMarkup).toContain('&quot;untouched&quot;: true');
    expect(zeroMarkup).not.toContain('replay-stage-nav');
  });

  it('renders a single-stage result without a message stepper and disables overflow steppers', () => {
    const result = resultOf([
      messageResult(
        0,
        [stage({ stepId: 'only', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);
    const markup = html(result);
    expect(markup).not.toContain(replayControlWords.previousMessage);
    expect(markup).not.toContain(replayControlWords.nextMessage);
    expect(markup).toContain(replayControlWords.previousStage);
    expect(markup).toContain(replayControlWords.nextStage);
    expect(markup).toContain('only');
  });

  it('renders the message stepper for several messages with both bounds disabled as recorded', () => {
    const result = resultOf([
      messageResult(
        0,
        [stage({ stepId: 'a', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
      messageResult(
        1,
        [stage({ stepId: 'b', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);
    const first = html(result);
    expect(first).toContain(replayControlWords.previousMessage);
    expect(first).toContain(replayControlWords.nextMessage);
    expect(first).toContain(replayControlWords.messageLabel(1, 2));
    const second = html(result, { selection: { message: 1, stage: 0 } });
    expect(second).toContain(replayControlWords.messageLabel(2, 2));
    expect(second).toContain('b');
    // A button that becomes `disabled` loses the keyboard focus, so a stepper
    // at its end is aria-disabled and stays focusable.
    const unavailable = (markup: string) =>
      [...markup.matchAll(/<button([^>]*)>([^<]*)<\/button>/g)]
        .filter((match) => match[1]?.includes('aria-disabled="true"'))
        .map((match) => match[2]);
    expect(unavailable(first)).toEqual([
      replayControlWords.previousMessage,
      replayControlWords.previousStage,
      replayControlWords.nextStage,
    ]);
    expect(unavailable(second)).toEqual([
      replayControlWords.nextMessage,
      replayControlWords.previousStage,
      replayControlWords.nextStage,
    ]);
    expect(first + second).not.toMatch(/ disabled=""/);
  });

  it('disables Run with the offline words, which win over other reasons, keeping the result', () => {
    const result = resultOf([
      messageResult(
        0,
        [
          stage({
            stepId: 's',
            stepType: 'transform',
            status: 'ok',
            input: json({ id: 1 }),
            output: json({ id: 1 }),
          }),
        ],
        'ok',
      ),
    ]);
    const markup = render(
      stateFor(result, {
        online: false,
        runUnavailable: replayControlWords.noneChosen,
      }),
      noopActions,
      'Agent not reachable',
    );
    expect(markup).toContain(
      '<span class="replay-reason" id="_R_0_-reason">Agent not reachable</span>',
    );
    expect(markup).not.toContain(replayControlWords.noneChosen);
    expect(markup).toMatch(
      /<button type="button" class="replay-run" aria-disabled="true"[^>]*>Run replay<\/button>/,
    );
    expect(markup).toMatch(
      /<button type="button" class="replay-read-sets" disabled=""[^>]*>/,
    );
    expect(markup).not.toMatch(/<select[^>]*disabled/);
    expect(markup).toContain('&quot;id&quot;: 1');
    const connected = html(result, {
      runUnavailable: replayControlWords.noneChosen,
    });
    expect(connected).toContain(replayControlWords.noneChosen);
    expect(connected).not.toMatch(/class="replay-read-sets" disabled/);
  });

  it('always shows both fixed sentences, which Run is described by', () => {
    for (const markup of [html(null), html(oneMessage())]) {
      expect(markup).toContain(replayControlWords.usesSaved);
      expect(markup).toContain(
        replayControlWords.runsCode.replace("'", '&#x27;'),
      );
      const runButton = /<button[^>]*class="replay-run"[^>]*>/.exec(markup);
      expect(runButton?.[0]).toContain(
        'aria-describedby="_R_0_-saved _R_0_-code"',
      );
    }
    const withResult = html(oneMessage());
    expect(withResult.indexOf('replay-runs-code')).toBeLessThan(
      withResult.indexOf('replay-result-of'),
    );
    const blocked = html(null, {
      runUnavailable: replayControlWords.setsNotRead,
    });
    expect(blocked).toContain(
      'aria-describedby="_R_0_-saved _R_0_-code _R_0_-reason"',
    );
  });

  it('offers the sets with their counts after a blank option, the chosen one selected', () => {
    const markup = html(null, {
      sets: [
        { name: 'orders', count: 3 },
        { name: 'one', count: 1 },
      ],
      setName: 'one',
    });
    expect(markup).toContain(
      `<label for="_R_0_-set">${replayControlWords.setLabel}</label>`,
    );
    expect(markup).toContain(
      '<select id="_R_0_-set" class="replay-set"><option value=""></option><option value="orders">orders (3 messages)</option><option value="one" selected="">one (1 message)</option></select>',
    );
    expect(markup).toContain(replayControlWords.readSets);
    expect(markup).toContain(replayControlWords.hide);
  });

  it('shows a failed read of the sets and a failed run as alerts', () => {
    const markup = html(null, {
      setsFailure: 'The sets could not be read.',
      failure: 'The replay was refused.',
    });
    expect(markup).toContain(
      '<p class="replay-sets-failure" role="alert">The sets could not be read.</p>',
    );
    expect(markup).toContain(
      '<p class="replay-failure" role="alert">The replay was refused.</p>',
    );
  });

  it('names the set a result came from, and says when keys and headers are unknown', () => {
    const markup = html(oneMessage(), {
      resultSet: 'orders',
      inputsForResult: null,
    });
    expect(markup).toContain(replayControlWords.resultOf('orders'));
    expect(markup).toContain(replayControlWords.metaUnknown);
    expect(markup).not.toContain('class="replay-key"');
    const known = html(oneMessage(), {
      inputsForResult: [inputMessage({ key: 'order-7' })],
    });
    expect(known).toContain('order-7');
    expect(known).not.toContain(replayControlWords.metaUnknown);
    expect(html(null)).not.toContain('replay-result-of');
  });

  it('shows the failure sentence while keeping the last result, and the running indicator', () => {
    const result = resultOf([
      messageResult(
        0,
        [stage({ stepId: 's', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);
    const failed = html(result, {
      failure: 'The agent refused the replay.',
    });
    expect(failed).toContain('The agent refused the replay.');
    expect(failed).toContain('role="alert"');
    expect(failed).toContain('s');
    const running = html(null, {
      running: true,
      runUnavailable: replayControlWords.inFlight,
    });
    expect(running).toContain(replayControlWords.running);
    expect(running).toContain(replayControlWords.inFlight);
  });

  it('renders divergences with the response message verbatim and step ids when present', () => {
    const result = resultOf(
      [
        messageResult(
          0,
          [stage({ stepId: 's', stepType: 'transform', status: 'ok' })],
          'ok',
        ),
      ],
      [
        {
          kind: 'destinationSuppressed',
          message: 'The final outputs were captured and nothing was published.',
        },
        {
          kind: 'customCodeNotRun',
          message: 'Custom-code steps were not executed locally.',
          stepIds: ['enrich'],
        },
      ],
    );
    const markup = html(result);
    expect(markup).toContain(
      'The final outputs were captured and nothing was published.',
    );
    expect(markup).toContain('Custom-code steps were not executed locally.');
    expect(markup).toContain(divergenceKindWords.destinationSuppressed);
    expect(markup).toContain('(enrich)');
  });

  it('renders no Kafka metadata words in a normal result', () => {
    const result = resultOf(
      [
        messageResult(
          0,
          [
            stage({
              stepId: 'reshape',
              stepType: 'transform',
              status: 'ok',
              input: json({ id: 7 }),
              output: json({ id: 8 }),
            }),
          ],
          'ok',
          json({ id: 8 }),
        ),
      ],
      [
        {
          kind: 'destinationSuppressed',
          message: 'The final outputs were captured and nothing was published.',
        },
      ],
    );
    const markup = html(result, {
      inputsForResult: [inputMessage()],
    });
    expect(markup).not.toMatch(/partition|offset|topic/i);
  });

  it('renders every stage and divergence kind fixture without throwing', () => {
    const groups = ['valid', 'invalid', 'pairingViolations'] as const;
    for (const group of groups) {
      for (const entry of shared.stages[group]) {
        const body = entry.body as unknown as ReplayStage;
        const result = resultOf([messageResult(0, [body], 'ok')]);
        expect(() => html(result)).not.toThrow();
      }
    }
    const kinds = shared.divergenceKinds.all as ReplayDivergenceKind[];
    const result = resultOf(
      [
        messageResult(
          0,
          [stage({ stepId: 's', stepType: 'transform', status: 'ok' })],
          'ok',
        ),
      ],
      kinds.map((kind) => ({
        kind,
        message: `Fixture message for ${kind}.`,
      })),
    );
    const markup = html(result);
    for (const kind of kinds) {
      expect(markup).toContain(divergenceKindWords[kind]);
      expect(markup).toContain(`Fixture message for ${kind}.`);
    }
  });
});
