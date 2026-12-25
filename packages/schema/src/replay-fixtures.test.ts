// The TypeScript half of the shared replay fixtures (#29). The Go half
// is agent/internal/httpapi/replay_fixtures_test.go and reads the same
// file, so the divergence kinds and the stage pairings are held to the
// same cases on both sides.

import { readFileSync } from 'node:fs';

import { Validator } from '@cfworker/json-schema';
import { describe, expect, it } from 'vitest';

import type { ReplayPayload, ReplayStage } from './index.js';
import {
  replayDivergenceKindSchema,
  replayJsonSchema,
  replayNotRunReasonSchema,
  replayStageFailureSchema,
  replayStageSchema,
} from './index.js';

interface Case {
  name: string;
  why: string;
  body: unknown;
}

interface Fixtures {
  divergenceKinds: {
    all: string[];
  };
  stages: {
    valid: Case[];
    invalid: Case[];
    pairingViolations: Case[];
  };
}

const fixtures = JSON.parse(
  readFileSync(
    new URL('../../../schema/fixtures/replay-responses.json', import.meta.url),
    'utf8',
  ),
) as Fixtures;

// A definition is validated as a reference into a clone of the schema's
// definitions, for the reason directory-fixtures.test.ts gives.
const stageValidator = new Validator(
  {
    $schema: replayJsonSchema['$schema'] as string,
    $defs: structuredClone(replayJsonSchema['$defs']) as Record<
      string,
      unknown
    >,
    $ref: '#/$defs/replayStage',
  },
  '2020-12',
  false,
);

/** Whether a stage keeps errorKind exactly with error, notRunReason exactly
 * with notRun, and validationAction only on a validate step. */
const stagePaired = (stage: ReplayStage): boolean =>
  (stage.status === 'error') === (stage.errorKind !== undefined) &&
  (stage.status === 'notRun') === (stage.notRunReason !== undefined) &&
  (stage.validationAction === undefined || stage.stepType === 'validate');

/** Whether a payload spells its value with exactly its format's member:
 * json with no text, text with a text member and no json member. */
const payloadPaired = (payload: ReplayPayload): boolean =>
  payload.format === 'json'
    ? payload.text === undefined
    : payload.text !== undefined && payload.json === undefined;

const stageHoldsPayloads = (stage: ReplayStage): boolean =>
  (stage.input === undefined || payloadPaired(stage.input)) &&
  (stage.output === undefined || payloadPaired(stage.output));

const kindsOf = (values: readonly string[]): string[] => [...values].sort();

/** The distinct values of one stage member across the valid fixtures,
 * sorted. */
const validValuesOf = (member: 'errorKind' | 'notRunReason'): string[] =>
  kindsOf([
    ...new Set(
      fixtures.stages.valid
        .map((c) => (c.body as ReplayStage)[member])
        .filter(
          (value): value is NonNullable<typeof value> => value !== undefined,
        ),
    ),
  ]);

describe('replay divergence kinds', () => {
  it('lists every kind the schema enum holds, and no other', () => {
    const schemaKinds = (
      replayJsonSchema['$defs'] as Record<string, { enum: string[] }>
    )['replayDivergenceKind']!.enum;
    expect(kindsOf(schemaKinds)).toEqual(kindsOf(fixtures.divergenceKinds.all));
    expect(kindsOf(replayDivergenceKindSchema.options)).toEqual(
      kindsOf(fixtures.divergenceKinds.all),
    );
  });

  it('has a valid stage fixture for every failure and not-run reason', () => {
    expect(kindsOf(replayStageFailureSchema.options)).toEqual(
      validValuesOf('errorKind'),
    );
    expect(kindsOf(replayNotRunReasonSchema.options)).toEqual(
      validValuesOf('notRunReason'),
    );
  });
});

describe('replay stage fixtures', () => {
  it.each(fixtures.stages.valid)('accepts $name', ({ body }) => {
    expect(stageValidator.validate(body).valid).toBe(true);
    expect(replayStageSchema.safeParse(body).success).toBe(true);
    const stage = body as ReplayStage;
    expect(stagePaired(stage)).toBe(true);
    expect(stageHoldsPayloads(stage)).toBe(true);
  });

  it.each(fixtures.stages.invalid)('refuses $name', ({ body }) => {
    expect(stageValidator.validate(body).valid).toBe(false);
  });

  it.each(fixtures.stages.pairingViolations)(
    'passes the schema but breaks the pairing of $name',
    ({ body }) => {
      expect(stageValidator.validate(body).valid).toBe(true);
      const stage = body as ReplayStage;
      const holds = stagePaired(stage) && stageHoldsPayloads(stage);
      expect(holds).toBe(false);
    },
  );
});
