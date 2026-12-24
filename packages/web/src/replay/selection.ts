// Which message and stage the replay inspector has selected, and the derived
// stage list and render-cap arithmetic (#30, slice 1): pure, no React, no
// DOM. Every index is clamped to the result that holds it so an empty result
// or a message with no stages never indexes past the end of an array.

import type {
  ReplayMessageResult,
  ReplayResult,
  ReplayStageStatus,
  ReplayStepType,
} from '@kpv/schema';

import { RENDER_LINES, RENDER_LINES_HARD, RENDER_LINES_STEP } from './diff.ts';
import {
  errorKindWords,
  notRunReasonWords,
  statusWords,
  validationActionWords,
} from './words.ts';

export interface Selection {
  /** Index into result.messages; 0 when there are none. */
  message: number;
  /** Index into that message's stages; 0 when it has none. */
  stage: number;
}

export type Side = 'input' | 'output';

/** The key one side's render cap is held under for a selection. */
export const renderCapKey = (selection: Selection, side: Side): string =>
  `${selection.message}:${selection.stage}:${side}`;

/** The stage list entry for the stage selector. */
export interface StageEntry {
  stepId: string;
  stepType: ReplayStepType;
  status: ReplayStageStatus;
  /** The status sentence, from the capture record's status. */
  label: string;
  /** The error kind, not-run reason or validation action sentence, if any. */
  reason?: string | undefined;
}

const clampTo = (value: number, length: number): number => {
  if (length <= 0) return 0;
  if (!Number.isFinite(value)) return 0;
  const whole = Math.trunc(value);
  if (whole < 0) return 0;
  if (whole >= length) return length - 1;
  return whole;
};

/** Clamps a selection into a result that may hold no messages or no stages. */
export function clamp(result: ReplayResult, selection: Selection): Selection {
  const message = clampTo(selection.message, result.messages.length);
  const messageResult = result.messages[message];
  const stage = clampTo(
    selection.stage,
    messageResult === undefined ? 0 : messageResult.stages.length,
  );
  return { message, stage };
}

/** The initial selection: the first message and its first stage, clamped. */
export const initialSelection = (result: ReplayResult): Selection =>
  clamp(result, { message: 0, stage: 0 });

/** Moves the stage within the current message, clamped at both ends. */
export function stepStage(
  result: ReplayResult,
  selection: Selection,
  delta: 1 | -1,
): Selection {
  const current = clamp(result, selection);
  return clamp(result, {
    message: current.message,
    stage: current.stage + delta,
  });
}

/** Moves the message and resets the stage to the first, clamped. */
export function stepMessage(
  result: ReplayResult,
  selection: Selection,
  delta: 1 | -1,
): Selection {
  const current = clamp(result, selection);
  return clamp(result, {
    message: current.message + delta,
    stage: 0,
  });
}

/** Selects one stage of the current message, clamped into it. */
export function selectStage(
  result: ReplayResult,
  selection: Selection,
  stage: number,
): Selection {
  const current = clamp(result, selection);
  return clamp(result, { message: current.message, stage });
}

/** Every stage a message reached, in order, with its recorded words. */
export function stageList(message: ReplayMessageResult): StageEntry[] {
  return message.stages.map((stage) => {
    let reason: string | undefined;
    if (stage.status === 'error' && stage.errorKind !== undefined) {
      reason = errorKindWords[stage.errorKind];
    } else if (stage.status === 'notRun' && stage.notRunReason !== undefined) {
      reason = notRunReasonWords[stage.notRunReason];
    } else if (stage.validationAction !== undefined) {
      reason = validationActionWords[stage.validationAction];
    }
    const entry: StageEntry = {
      stepId: stage.stepId,
      stepType: stage.stepType,
      status: stage.status,
      label: statusWords[stage.status],
    };
    if (reason !== undefined) entry.reason = reason;
    return entry;
  });
}

/** The first stage that did not run ok, or null when every stage was ok. */
export function terminalStage(message: ReplayMessageResult): number | null {
  const at = message.stages.findIndex((stage) => stage.status !== 'ok');
  return at < 0 ? null : at;
}

/** The render cap after one Expand: one step up, never above the hard cap. */
export const expandedCap = (current: number): number =>
  Math.min(current + RENDER_LINES_STEP, RENDER_LINES_HARD);

/** Whether a cap has reached the hard cap, beyond which Expand does nothing. */
export const atHardCap = (current: number): boolean =>
  current >= RENDER_LINES_HARD;

/** The starting cap for a side's first render. */
export const initialCap = (): number => RENDER_LINES;
