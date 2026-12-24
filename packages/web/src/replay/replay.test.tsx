// The replay stage inspector (#30, slice 1): the pure diff, bounds and
// render-cap model; the exhaustive words; selection and the controller's run
// lifecycle, tested without a DOM; and the real panel rendered to a string
// for every recorded state.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type {
  ReplayDivergenceKind,
  ReplayError,
  ReplayMessage,
  ReplayMessageResult,
  ReplayPayload,
  ReplayResult,
  ReplayStage,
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
import type { ReplayRun, ReplayRunner, ReplayState } from './controller.ts';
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
  terminalStage,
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

const inputMessage = (over: Partial<ReplayMessage> = {}): ReplayMessage => ({
  key: null,
  value: '{"id":7}',
  headers: [],
  timestamp: '2026-12-13T00:00:00.000Z',
  partition: 0,
  offset: 0,
  ...over,
});

const noopActions: ReplayActions = {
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
  inputs: [],
  setName: null,
  result,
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
): string =>
  renderToStaticMarkup(<InspectorPanel state={state} actions={actions} />);

const html = (
  result: ReplayResult | null,
  over: Partial<ReplayState> = {},
): string => render(stateFor(result, over));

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
        text('x'.repeat(MAX_DIFF_TEXT_BYTES + 1)),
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
    expect(Object.keys(divergenceKindWords)).toHaveLength(6);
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
    expect(terminalStage(filtered)).toBe(0);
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
    expect(terminalStage(failed)).toBe(0);
    expect(terminalStage(three.messages[0] as ReplayMessageResult)).toBeNull();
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
  function started(options?: Parameters<typeof createReplayController>[1]) {
    const calls: ReplayMessage[][] = [];
    const pending: ((run: ReplayRun) => void)[] = [];
    const runner: ReplayRunner = (inputs) => {
      calls.push(inputs);
      return new Promise<ReplayRun>((resolve) => {
        pending.push(resolve);
      });
    };
    const controller = createReplayController(runner, options);
    return { controller, calls, pending };
  }

  const okRun = (result: ReplayResult): ReplayRun => ({ kind: 'ok', result });

  it('defaults to no inputs with Run unavailable and the reason stated', () => {
    const { controller, calls } = started();
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.noInputs,
    );
    controller.run();
    expect(calls).toHaveLength(0);
  });

  it('enables Run once inputs are supplied and snapshots them with the result', async () => {
    const { controller, calls, pending } = started();
    const supplied = [inputMessage()];
    controller.setInputs(supplied, 'saved set');
    expect(controller.current().runUnavailable).toBeNull();
    expect(controller.current().setName).toBe('saved set');
    controller.run();
    await tick();
    expect(calls).toEqual([supplied]);
    expect(controller.current().running).toBe(true);
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.inFlight,
    );
    const answer = resultOf([
      messageResult(
        0,
        [stage({ stepId: 's', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);
    pending[0]?.(okRun(answer));
    await tick();
    expect(controller.current().result).toBe(answer);
    expect(controller.current().inputsForResult).toEqual(supplied);
    expect(controller.current().selection).toEqual({ message: 0, stage: 0 });
    expect(controller.current().running).toBe(false);
    controller.setInputs([inputMessage({ value: 'other' }), inputMessage()]);
    expect(controller.current().inputsForResult).toEqual(supplied);
  });

  it('refuses to send offline and keeps a result in hand while disconnected', async () => {
    const result = resultOf([
      messageResult(
        0,
        [stage({ stepId: 's', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);
    const { controller, calls, pending } = started({
      inputs: [inputMessage()],
    });
    controller.run();
    await tick();
    pending[0]?.(okRun(result));
    await tick();
    controller.setOnline(false);
    expect(controller.current().runUnavailable).toBe(
      replayControlWords.offlineReason,
    );
    expect(controller.current().result).toBe(result);
    controller.run();
    await tick();
    expect(calls).toHaveLength(1);
  });

  it('ignores a second run while one is in flight', async () => {
    const { controller, calls } = started({ inputs: [inputMessage()] });
    controller.run();
    controller.run();
    await tick();
    expect(calls).toHaveLength(1);
  });

  it('keeps the last good result on a refusal or problem and clears the failure on the next ok', async () => {
    const first = resultOf([
      messageResult(
        0,
        [stage({ stepId: 'first', stepType: 'transform', status: 'ok' })],
        'ok',
      ),
    ]);
    const second = resultOf([
      messageResult(
        0,
        [stage({ stepId: 'second', stepType: 'filter', status: 'ok' })],
        'ok',
      ),
    ]);
    const { controller, pending } = started({ inputs: [inputMessage()] });
    controller.run();
    await tick();
    pending[0]?.(okRun(first));
    await tick();
    controller.run();
    await tick();
    pending[1]?.({
      kind: 'refused',
      error: { error: 'busy', message: 'A replay is already running.' },
    });
    await tick();
    expect(controller.current().result).toBe(first);
    expect(controller.current().failure).toContain(
      'A replay is already running.',
    );
    controller.run();
    await tick();
    pending[2]?.({ kind: 'problem', sentence: 'The connection dropped.' });
    await tick();
    expect(controller.current().result).toBe(first);
    expect(controller.current().failure).toBe('The connection dropped.');
    controller.run();
    await tick();
    pending[3]?.(okRun(second));
    await tick();
    expect(controller.current().result).toBe(second);
    expect(controller.current().failure).toBeNull();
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
    const { controller, pending } = started({ inputs: [inputMessage()] });
    controller.run();
    await tick();
    pending[0]?.(okRun(result));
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
    controller.setInputs([inputMessage()]);
    expect(calls).toBeGreaterThan(0);
    const seen = calls;
    stop();
    controller.setInputs([]);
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
    expect(second).toContain(replayControlWords.noInputPayload);
    expect(second).not.toContain('data-comparison=');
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
  });

  it('disables Run while disconnected with the reason while keeping the result shown', () => {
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
    const markup = html(result, {
      online: false,
      inputs: [inputMessage()],
      runUnavailable: replayControlWords.offlineReason,
    });
    expect(markup).toContain(replayControlWords.offlineReason);
    expect(markup).toMatch(/<button[^>]*disabled[^>]*>Run replay<\/button>/);
    expect(markup).toContain('&quot;id&quot;: 1');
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
      inputs: [inputMessage()],
      failure: 'The agent refused the replay.',
    });
    expect(failed).toContain('The agent refused the replay.');
    expect(failed).toContain('role="alert"');
    expect(failed).toContain('s');
    const running = html(null, {
      inputs: [inputMessage()],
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
