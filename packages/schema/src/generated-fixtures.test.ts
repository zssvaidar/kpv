// The TypeScript half of the shared generated-files fixtures (#70). The
// Go half is agent/internal/httpapi/generated_fixtures_test.go and reads
// the same file, so what the agent sends and takes and what the browser
// parses and sends are held to the same cases.

import { readFileSync } from 'node:fs';

import { Validator } from '@cfworker/json-schema';
import { describe, expect, it } from 'vitest';
import type { ZodType } from 'zod';

import type {
  GeneratedError,
  GeneratedPreview,
  GeneratedPreviewFile,
  GeneratedReport,
  GeneratedResolveRequest,
} from './index.js';
import {
  generatedErrorSchema,
  generatedJsonSchema,
  generatedPreviewSchema,
  generatedReportSchema,
  generatedResolveRequestSchema,
  pipelinesJsonSchema,
} from './index.js';

interface Case {
  name: string;
  why: string;
  body: unknown;
}

interface CaseSet {
  valid: Case[];
  invalid: Case[];
}

interface Fixtures {
  previews: CaseSet;
  requests: CaseSet;
  reports: CaseSet;
  errors: CaseSet;
  pairingViolations: {
    previews: Case[];
    requests: Case[];
    reports: Case[];
    errors: Case[];
  };
}

const fixtures = JSON.parse(
  readFileSync(
    new URL(
      '../../../schema/fixtures/generated-responses.json',
      import.meta.url,
    ),
    'utf8',
  ),
) as Fixtures;

// A definition is validated as a reference into a clone of the schema's
// definitions, for the reason directory-fixtures.test.ts gives.
const validatorFor = (definition: string | null): Validator =>
  definition === null
    ? new Validator(structuredClone(generatedJsonSchema), '2020-12', false)
    : new Validator(
        {
          $schema: generatedJsonSchema['$schema'] as string,
          $defs: structuredClone(generatedJsonSchema['$defs']) as Record<
            string,
            unknown
          >,
          $ref: `#/$defs/${definition}`,
        },
        '2020-12',
        false,
      );

const groups: [string, CaseSet, Validator, ZodType][] = [
  ['preview', fixtures.previews, validatorFor(null), generatedPreviewSchema],
  [
    'request',
    fixtures.requests,
    validatorFor('generatedResolveRequest'),
    generatedResolveRequestSchema,
  ],
  [
    'report',
    fixtures.reports,
    validatorFor('generatedReport'),
    generatedReportSchema,
  ],
  [
    'error',
    fixtures.errors,
    validatorFor('generatedError'),
    generatedErrorSchema,
  ],
];

/** Whether one preview file keeps its status's hash and texts pairing. */
const previewFilePaired = (file: GeneratedPreviewFile): boolean => {
  switch (file.status) {
    case 'notRegularFile':
    case 'blocked':
    case 'failed':
      return (
        file.expectedSha256 === undefined &&
        file.diskText === undefined &&
        file.generatedText === undefined
      );
    case 'orphaned':
      return (
        file.generatedText === undefined &&
        (file.diskText === undefined || file.expectedSha256 !== undefined)
      );
    case 'modified':
    case 'unowned':
      return (
        file.expectedSha256 !== undefined &&
        (file.diskText !== undefined) === (file.generatedText !== undefined)
      );
  }
};

/** Whether a preview keeps every file's pairing. */
const previewPaired = (preview: GeneratedPreview): boolean =>
  preview.files.every(previewFilePaired);

/** Whether every choice carries the hash its action needs. */
const requestPaired = (request: GeneratedResolveRequest): boolean =>
  request.choices.every(
    (choice) => choice.action === 'keep' || choice.expectedSha256 !== undefined,
  );

/** Whether a report keeps its problem and blocked-directory pairings. */
const reportPaired = (report: GeneratedReport): boolean =>
  (report.problem === undefined ||
    (report.problem.kind === 'generatorFailed') ===
      (report.problem.generator !== undefined)) &&
  report.files.every(
    (file) => file.at === undefined || file.status === 'blocked',
  );

/** Whether an error keeps the pairing its description states. */
const errorPaired = (failure: GeneratedError): boolean =>
  (failure.error === 'rootUnavailable') === (failure.reason !== undefined);

const paired = (
  shape: 'preview' | 'request' | 'report' | 'error',
  value:
    | GeneratedPreview
    | GeneratedResolveRequest
    | GeneratedReport
    | GeneratedError,
): boolean => {
  switch (shape) {
    case 'preview':
      return previewPaired(value as GeneratedPreview);
    case 'request':
      return requestPaired(value as GeneratedResolveRequest);
    case 'report':
      return reportPaired(value as GeneratedReport);
    case 'error':
      return errorPaired(value as GeneratedError);
  }
};

describe('the generated-files endpoint shapes in @kpv/schema', () => {
  it('has fixtures of every kind, or it is asserting nothing', () => {
    for (const [, set] of groups) {
      expect(set.valid.length).toBeGreaterThan(0);
      expect(set.invalid.length).toBeGreaterThan(0);
    }
    expect(fixtures.pairingViolations.previews.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.requests.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.reports.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.errors.length).toBeGreaterThan(0);
  });

  for (const [name, set, validator, zod] of groups) {
    describe(`a valid ${name}`, () => {
      it.each(set.valid)('is accepted: $name', ({ body, why }) => {
        expect(validator.validate(body).valid, why).toBe(true);
        const parsed = zod.safeParse(body);
        expect(parsed.error?.issues ?? [], why).toEqual([]);
        expect(
          paired(
            name as 'preview' | 'request' | 'report' | 'error',
            parsed.data as never,
          ),
          why,
        ).toBe(true);
      });
    });

    describe(`an invalid ${name}`, () => {
      it.each(set.invalid)('is refused: $name', ({ body, why }) => {
        expect(validator.validate(body).valid, why).toBe(false);
        expect(zod.safeParse(body).success, why).toBe(false);
      });
    });
  }

  it('holds the pairings the schema states in words', () => {
    const violations: [string, Case[], ZodType][] = [
      ['preview', fixtures.pairingViolations.previews, generatedPreviewSchema],
      [
        'request',
        fixtures.pairingViolations.requests,
        generatedResolveRequestSchema,
      ],
      ['report', fixtures.pairingViolations.reports, generatedReportSchema],
      ['error', fixtures.pairingViolations.errors, generatedErrorSchema],
    ];
    for (const [name, cases, zod] of violations) {
      for (const { body, why } of cases) {
        const parsed = zod.safeParse(body);
        expect(parsed.success, why).toBe(true);
        expect(
          paired(
            name as 'preview' | 'request' | 'report' | 'error',
            parsed.data as never,
          ),
          why,
        ).toBe(false);
      }
    }
  });

  it('copies the open route root reasons', () => {
    const defs = (schema: Readonly<Record<string, unknown>>) =>
      schema['$defs'] as Record<string, Record<string, unknown>>;
    expect(defs(generatedJsonSchema)['generatedRootReason']?.['enum']).toEqual(
      defs(pipelinesJsonSchema)['pipelineRootReason']?.['enum'],
    );
  });
});
