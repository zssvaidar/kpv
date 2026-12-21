// The TypeScript half of the shared conflict fixtures (#44). The Go half
// is agent/internal/httpapi/conflicts_fixtures_test.go and reads the same
// file, so what the agent sends and takes and what the browser parses
// and sends are held to the same cases.

import { readFileSync } from 'node:fs';

import { Validator } from '@cfworker/json-schema';
import { describe, expect, it } from 'vitest';
import type { ZodType } from 'zod';

import type {
  ConflictError,
  ConflictReport,
  ConflictResolved,
} from './index.js';
import {
  conflictErrorSchema,
  conflictReportSchema,
  conflictResolvedSchema,
  conflictResolveRequestSchema,
  conflictsJsonSchema,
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
  requests: CaseSet;
  reports: CaseSet;
  resolved: CaseSet;
  errors: CaseSet;
  pairingViolations: {
    reports: Case[];
    resolved: Case[];
    errors: Case[];
  };
}

const fixtures = JSON.parse(
  readFileSync(
    new URL(
      '../../../schema/fixtures/conflicts-responses.json',
      import.meta.url,
    ),
    'utf8',
  ),
) as Fixtures;

// A definition is validated as a reference into a clone of the schema's
// definitions, for the reason directory-fixtures.test.ts gives.
const validatorFor = (definition: string | null): Validator =>
  definition === null
    ? new Validator(structuredClone(conflictsJsonSchema), '2020-12', false)
    : new Validator(
        {
          $schema: conflictsJsonSchema['$schema'] as string,
          $defs: structuredClone(conflictsJsonSchema['$defs']) as Record<
            string,
            unknown
          >,
          $ref: `#/$defs/${definition}`,
        },
        '2020-12',
        false,
      );

const groups: [string, CaseSet, Validator, ZodType][] = [
  [
    'request',
    fixtures.requests,
    validatorFor(null),
    conflictResolveRequestSchema,
  ],
  [
    'report',
    fixtures.reports,
    validatorFor('conflictReport'),
    conflictReportSchema,
  ],
  [
    'resolved',
    fixtures.resolved,
    validatorFor('conflictResolved'),
    conflictResolvedSchema,
  ],
  [
    'error',
    fixtures.errors,
    validatorFor('conflictError'),
    conflictErrorSchema,
  ],
];

/** Whether a report keeps its files, hashes, messages and finding pairings. */
const reportPaired = (report: ConflictReport): boolean => {
  const want = report.files.some(
    (file) =>
      file.state !== 'parsed' ||
      file.findings.some(
        (finding) =>
          finding.outcome === 'conflict' || finding.outcome === 'parseFailed',
      ),
  );
  if (report.blocked !== want) return false;
  for (const [index, file] of report.files.entries()) {
    if (index > 0 && !(report.files[index - 1]!.path < file.path)) return false;
    const hashed = file.state === 'parsed' || file.state === 'parseFailed';
    if ((file.sha256 !== undefined) !== hashed) return false;
    if (file.messages.length !== 0 && file.state !== 'parseFailed')
      return false;
    for (const finding of file.findings) {
      if (
        (finding.opaqueBlockId !== undefined) !==
        (finding.reason === 'opaqueAdjacent')
      ) {
        return false;
      }
      if (finding.blockId === undefined) {
        if (finding.graph !== undefined || finding.source !== undefined)
          return false;
      }
      if (
        (finding.graph !== undefined || finding.source !== undefined) &&
        finding.blockId === undefined
      ) {
        return false;
      }
    }
  }
  return true;
};

/** Whether a resolved answer resolves at least one stage and keeps its report. */
const resolvedPaired = (resolved: ConflictResolved): boolean =>
  resolved.resolved >= 1 && reportPaired(resolved.report);

/** Whether an error keeps its reason, report and kind pairings. */
const errorPaired = (failure: ConflictError): boolean =>
  (failure.error === 'rootUnavailable') === (failure.reason !== undefined) &&
  (failure.error === 'conflict') === (failure.report !== undefined) &&
  (failure.report === undefined || reportPaired(failure.report));

describe('the conflict endpoint shapes in @kpv/schema', () => {
  it('has fixtures of every kind, or it is asserting nothing', () => {
    for (const [, set] of groups) {
      expect(set.valid.length).toBeGreaterThan(0);
      expect(set.invalid.length).toBeGreaterThan(0);
    }
    expect(fixtures.pairingViolations.reports.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.resolved.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.errors.length).toBeGreaterThan(0);
  });

  for (const [name, set, validator, zod] of groups) {
    describe(`a valid ${name}`, () => {
      it.each(set.valid)('is accepted: $name', ({ body, why }) => {
        expect(validator.validate(body).valid, why).toBe(true);
        const parsed = zod.safeParse(body);
        expect(parsed.error?.issues ?? [], why).toEqual([]);
        if (name === 'report') {
          expect(reportPaired(parsed.data as ConflictReport), why).toBe(true);
        } else if (name === 'resolved') {
          expect(resolvedPaired(parsed.data as ConflictResolved), why).toBe(
            true,
          );
        } else if (name === 'error') {
          expect(errorPaired(parsed.data as ConflictError), why).toBe(true);
        }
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
      ['report', fixtures.pairingViolations.reports, conflictReportSchema],
      ['resolved', fixtures.pairingViolations.resolved, conflictResolvedSchema],
      ['error', fixtures.pairingViolations.errors, conflictErrorSchema],
    ];
    for (const [name, cases, zod] of violations) {
      for (const { body, why } of cases) {
        const parsed = zod.safeParse(body);
        expect(parsed.success, why).toBe(true);
        const paired =
          name === 'report'
            ? reportPaired(parsed.data as ConflictReport)
            : name === 'resolved'
              ? resolvedPaired(parsed.data as ConflictResolved)
              : errorPaired(parsed.data as ConflictError);
        expect(paired, why).toBe(false);
      }
    }
  });

  it("copies the open route's root reasons", () => {
    const defs = (schema: Readonly<Record<string, unknown>>) =>
      schema['$defs'] as Record<string, Record<string, unknown>>;
    expect(defs(conflictsJsonSchema)['conflictRootReason']?.['enum']).toEqual(
      defs(pipelinesJsonSchema)['pipelineRootReason']?.['enum'],
    );
  });
});
