// The TypeScript half of the shared deploy fixtures (#32). The Go half
// is agent/internal/httpapi/deploy_fixtures_test.go and reads the same
// file, so what the agent sends and takes and what the browser parses
// and sends are held to the same cases.

import { readFileSync } from 'node:fs';

import { Validator } from '@cfworker/json-schema';
import { describe, expect, it } from 'vitest';
import type { ZodType } from 'zod';

import type {
  DeployError,
  DeployFinding,
  DeployLogs,
  DeployProblem,
  DeployReport,
  DeployStatus,
} from './index.js';
import {
  deployErrorSchema,
  deployJsonSchema,
  deployLogsSchema,
  deployReportSchema,
  deployRequestSchema,
  deployStatusSchema,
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
  errors: CaseSet;
  statuses: CaseSet;
  logs: CaseSet;
  pairingViolations: {
    reports: Case[];
    errors: Case[];
    statuses: Case[];
    logs: Case[];
  };
}

const fixtures = JSON.parse(
  readFileSync(
    new URL('../../../schema/fixtures/deploy-responses.json', import.meta.url),
    'utf8',
  ),
) as Fixtures;

// A definition is validated as a reference into a clone of the schema's
// definitions, for the reason directory-fixtures.test.ts gives.
const validatorFor = (definition: string | null): Validator =>
  definition === null
    ? new Validator(structuredClone(deployJsonSchema), '2020-12', false)
    : new Validator(
        {
          $schema: deployJsonSchema['$schema'] as string,
          $defs: structuredClone(deployJsonSchema['$defs']) as Record<
            string,
            unknown
          >,
          $ref: `#/$defs/${definition}`,
        },
        '2020-12',
        false,
      );

const groups: [string, CaseSet, Validator, ZodType][] = [
  ['request', fixtures.requests, validatorFor(null), deployRequestSchema],
  [
    'report',
    fixtures.reports,
    validatorFor('deployReport'),
    deployReportSchema,
  ],
  ['error', fixtures.errors, validatorFor('deployError'), deployErrorSchema],
  [
    'status',
    fixtures.statuses,
    validatorFor('deployStatus'),
    deployStatusSchema,
  ],
  ['logs', fixtures.logs, validatorFor('deployLogs'), deployLogsSchema],
];

const deployStepOrder = [
  'prerequisites',
  'validation',
  'environment',
  'generate',
  'up',
  'cleanup',
] as const;
const stopStepOrder = ['down'] as const;
const recreateStepOrder = [
  'prerequisites',
  'validation',
  'environment',
  'generate',
  'down',
  'up',
  'cleanup',
] as const;
const stepOrders = [deployStepOrder, stopStepOrder, recreateStepOrder] as const;

/** Whether a problem keeps each field with exactly its kind. */
const problemPaired = (problem: DeployProblem): boolean =>
  (problem.kind === 'generatorFailed') === (problem.generator !== undefined) &&
  (problem.kind === 'upFailed' || problem.kind === 'downFailed') ===
    (problem.processKind !== undefined) &&
  (problem.paths === undefined ||
    problem.kind === 'conflicts' ||
    problem.kind === 'generateFailed') &&
  (problem.kind !== 'conflicts' || (problem.paths?.length ?? 0) > 0) &&
  (problem.kind === 'environmentRefused' ||
    (problem.variable === undefined &&
      problem.blockId === undefined &&
      problem.connection === undefined));

/** The one connection sentence about the pipeline rather than a block: a
 * KPV_ name its runtime configuration lists, reserved for its connections. */
const reservedNameSentence =
  /^the pipeline lists KPV_[A-Z0-9_]+, which is reserved for its connections, as an environment variable$/;

/** Whether a finding may come without a block id: a schema finding about
 * the pipeline, and the reserved-name connection finding. Every other
 * finding names its block. */
const findingMayOmitBlock = (finding: DeployFinding): boolean =>
  finding.kind === 'schema' ||
  (finding.kind === 'connection' && reservedNameSentence.test(finding.message));

/** Whether a report keeps its step order, output, findings and problem
 * pairings. A report matches one of the three operation step lists
 * exactly; output is only on the up, down and cleanup steps; a stop has
 * no findings and no validation step; downFailed pairs exactly with
 * a failed down step; and a stop's report never carries networking. */
const reportPaired = (report: DeployReport): boolean => {
  const order = stepOrders.find(
    (candidate) =>
      candidate.length === report.steps.length &&
      candidate.every((name, index) => report.steps[index]?.step === name),
  );
  if (order === undefined) return false;
  if (order === stopStepOrder && report.networking !== undefined) return false;
  let failed = false;
  let downFailed = false;
  for (const step of report.steps) {
    if (
      step.output !== undefined &&
      step.step !== 'up' &&
      step.step !== 'down' &&
      step.step !== 'cleanup'
    ) {
      return false;
    }
    if (step.status === 'failed') {
      failed = true;
      if (step.step === 'down') downFailed = true;
    }
  }
  const validation = report.steps.find((step) => step.step === 'validation');
  const validationFailed = validation?.status === 'failed';
  let hasError = false;
  for (const finding of report.findings) {
    if (
      (finding.kind === 'syntaxUnchecked') !==
      (finding.level === 'warning')
    ) {
      return false;
    }
    if (finding.blockId === '') return false;
    if (finding.blockId === undefined && !findingMayOmitBlock(finding)) {
      return false;
    }
    if (finding.level === 'error') hasError = true;
  }
  if (validation === undefined) {
    if (report.findings.length !== 0 || validationFailed) return false;
  } else {
    if (hasError !== validationFailed) return false;
  }
  if ((report.problem?.kind === 'validationFailed') !== validationFailed) {
    return false;
  }
  if ((report.problem?.kind === 'downFailed') !== downFailed) return false;
  if ((report.problem !== undefined) !== failed) return false;
  return report.problem === undefined || problemPaired(report.problem);
};

/** Whether an error keeps the pairings its description states. */
const errorPaired = (failure: DeployError): boolean =>
  (failure.error === 'rootUnavailable') === (failure.reason !== undefined) &&
  (failure.error === 'prerequisites') === (failure.sentences !== undefined);

/** Whether a status keeps its pairings: step exactly while running, a
 * running deploy has an id and no report, a finished report its id, reason
 * only with unknown, and exitCode exactly when a container exited (failed,
 * and stopped by exit zero). */
const statusPaired = (status: DeployStatus): boolean => {
  if (!(status.running === (status.step !== undefined))) return false;
  if (
    status.running &&
    (status.deployId === undefined || status.report !== undefined)
  ) {
    return false;
  }
  if (status.report !== undefined && status.deployId === undefined)
    return false;
  if (status.state === 'failed') {
    if (status.exitCode === undefined) return false;
  } else if (status.state === 'stopped') {
    if (status.exitCode !== undefined && status.exitCode !== 0) return false;
  } else if (status.exitCode !== undefined) {
    return false;
  }
  return status.reason === undefined || status.state === 'unknown';
};

/** Whether a logs snapshot keeps the pairings its description states. */
const logsPaired = (logs: DeployLogs): boolean => {
  if (logs.generation === undefined) {
    return (
      !logs.following &&
      logs.ended === undefined &&
      logs.firstSeq === undefined &&
      logs.lastSeq === 0 &&
      logs.droppedBefore === 0 &&
      logs.lines.length === 0
    );
  }
  if (logs.following && logs.ended !== undefined) return false;
  if (!logs.following && logs.ended === undefined) return false;
  if (logs.lines.length === 0) {
    return (
      logs.firstSeq === undefined &&
      logs.lastSeq === 0 &&
      logs.droppedBefore === 0
    );
  }
  if (logs.firstSeq === undefined || logs.firstSeq !== logs.lines[0]?.seq) {
    return false;
  }
  if (logs.lastSeq !== logs.lines[logs.lines.length - 1]?.seq) return false;
  if (logs.droppedBefore !== logs.firstSeq - 1) return false;
  return logs.lines.every((line, index) => line.seq === logs.firstSeq! + index);
};

const paired = (
  shape: 'request' | 'report' | 'error' | 'status' | 'logs',
  value: DeployReport | DeployError | DeployStatus | DeployLogs | object,
): boolean => {
  switch (shape) {
    case 'report':
      return reportPaired(value as DeployReport);
    case 'error':
      return errorPaired(value as DeployError);
    case 'status':
      return statusPaired(value as DeployStatus);
    case 'logs':
      return logsPaired(value as DeployLogs);
    case 'request':
      return true;
  }
};

describe('the deploy endpoint shapes in @kpv/schema', () => {
  it('has fixtures of every kind, or it is asserting nothing', () => {
    for (const [, set] of groups) {
      expect(set.valid.length).toBeGreaterThan(0);
      expect(set.invalid.length).toBeGreaterThan(0);
    }
    expect(fixtures.pairingViolations.reports.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.errors.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.statuses.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.logs.length).toBeGreaterThan(0);
  });

  for (const [name, set, validator, zod] of groups) {
    describe(`a valid ${name}`, () => {
      it.each(set.valid)('is accepted: $name', ({ body, why }) => {
        expect(validator.validate(body).valid, why).toBe(true);
        const parsed = zod.safeParse(body);
        expect(parsed.error?.issues ?? [], why).toEqual([]);
        expect(
          paired(
            name as 'request' | 'report' | 'error' | 'status' | 'logs',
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
      ['report', fixtures.pairingViolations.reports, deployReportSchema],
      ['error', fixtures.pairingViolations.errors, deployErrorSchema],
      ['status', fixtures.pairingViolations.statuses, deployStatusSchema],
      ['logs', fixtures.pairingViolations.logs, deployLogsSchema],
    ];
    for (const [name, cases, zod] of violations) {
      for (const { body, why } of cases) {
        const parsed = zod.safeParse(body);
        expect(parsed.success, why).toBe(true);
        expect(
          paired(
            name as 'request' | 'report' | 'error' | 'status' | 'logs',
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
    expect(defs(deployJsonSchema)['deployRootReason']?.['enum']).toEqual(
      defs(pipelinesJsonSchema)['pipelineRootReason']?.['enum'],
    );
  });
});
