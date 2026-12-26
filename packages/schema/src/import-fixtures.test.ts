// The TypeScript half of the shared import fixtures (#96, slice B). The
// Go half is agent/internal/httpapi/import_fixtures_test.go and reads the
// same file, so what the agent sends and takes and what the browser parses
// and sends are held to the same cases. An answer's pipeline is also
// checked against pipeline.schema.json's $defs/mappedPipeline here,
// because a $ref cannot reach that file from the import schema, and so are
// a graph's pipeline and a refusal's (#97).

import { readFileSync } from 'node:fs';

import { Validator } from '@cfworker/json-schema';
import { describe, expect, it } from 'vitest';
import type { ZodType } from 'zod';

import type {
  ImportAnswer,
  ImportDetection,
  ImportEditError,
  ImportError,
  ImportGraph,
  ImportableList,
} from './index.js';
import {
  importAnswerSchema,
  importDetectionSchema,
  importEditErrorSchema,
  importEditRequestSchema,
  importErrorSchema,
  importGraphSchema,
  importJsonSchema,
  importRequestSchema,
  importableListSchema,
  pipelineJsonSchema,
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
  lists: CaseSet;
  detections: CaseSet;
  answers: CaseSet;
  errors: CaseSet;
  editRequests: CaseSet;
  graphs: CaseSet;
  editErrors: CaseSet;
  pairingViolations: {
    lists: Case[];
    detections: Case[];
    errors: Case[];
    editErrors: Case[];
  };
}

const fixtures = JSON.parse(
  readFileSync(
    new URL('../../../schema/fixtures/import-responses.json', import.meta.url),
    'utf8',
  ),
) as Fixtures;

// A definition is validated as a reference into a clone of the schema's
// definitions, for the reason directory-fixtures.test.ts gives.
const validatorFor = (definition: string | null): Validator =>
  definition === null
    ? new Validator(structuredClone(importJsonSchema), '2020-12', false)
    : new Validator(
        {
          $schema: importJsonSchema['$schema'] as string,
          $defs: structuredClone(importJsonSchema['$defs']) as Record<
            string,
            unknown
          >,
          $ref: `#/$defs/${definition}`,
        },
        '2020-12',
        false,
      );

const mappedValidator = new Validator(
  {
    $schema: pipelineJsonSchema['$schema'] as string,
    $defs: structuredClone(pipelineJsonSchema['$defs']) as Record<
      string,
      unknown
    >,
    $ref: '#/$defs/mappedPipeline',
  },
  '2020-12',
  false,
);

type Shape =
  | 'request'
  | 'list'
  | 'detection'
  | 'answer'
  | 'error'
  | 'editRequest'
  | 'graph'
  | 'editError';

const groups: [Shape, CaseSet, Validator, ZodType][] = [
  ['request', fixtures.requests, validatorFor(null), importRequestSchema],
  [
    'list',
    fixtures.lists,
    validatorFor('importableList'),
    importableListSchema,
  ],
  [
    'detection',
    fixtures.detections,
    validatorFor('importDetection'),
    importDetectionSchema,
  ],
  [
    'answer',
    fixtures.answers,
    validatorFor('importAnswer'),
    importAnswerSchema,
  ],
  ['error', fixtures.errors, validatorFor('importError'), importErrorSchema],
  [
    'editRequest',
    fixtures.editRequests,
    validatorFor('importEditRequest'),
    importEditRequestSchema,
  ],
  ['graph', fixtures.graphs, validatorFor('importGraph'), importGraphSchema],
  [
    'editError',
    fixtures.editErrors,
    validatorFor('importEditError'),
    importEditErrorSchema,
  ],
];

/** Whether a list keeps a reason exactly with an unavailable root. */
const listPaired = (list: ImportableList): boolean =>
  list.roots.every(
    (root) =>
      root.available === (root.reason === undefined) &&
      (root.available || root.directories.length === 0),
  );

/** Whether a detection keeps its message and candidates pairings. */
const detectionPaired = (detection: ImportDetection): boolean =>
  (detection.outcome === 'found') === detection.candidates.length > 0 &&
  (detection.outcome === 'found') === (detection.message === undefined);

/** Whether an error keeps its reason exactly with rootUnavailable. */
const errorPaired = (failure: ImportError): boolean =>
  (failure.error === 'rootUnavailable') === (failure.reason !== undefined);

/**
 * Whether an edit error keeps its reason exactly with rootUnavailable and its
 * refusal exactly with refused.
 */
const editErrorPaired = (failure: ImportEditError): boolean =>
  (failure.error === 'rootUnavailable') === (failure.reason !== undefined) &&
  (failure.error === 'refused') === (failure.refusal !== undefined);

const paired = (
  shape: Shape,
  value: ImportableList | ImportDetection | ImportError | object,
): boolean => {
  switch (shape) {
    case 'list':
      return listPaired(value as ImportableList);
    case 'detection':
      return detectionPaired(value as ImportDetection);
    case 'error':
      return errorPaired(value as ImportError);
    case 'editError':
      return editErrorPaired(value as ImportEditError);
    case 'request':
    case 'answer':
    case 'editRequest':
    case 'graph':
      return true;
  }
};

describe('the import endpoint shapes in @kpv/schema', () => {
  it('has fixtures of every kind, or it is asserting nothing', () => {
    for (const [, set] of groups) {
      expect(set.valid.length).toBeGreaterThan(0);
      expect(set.invalid.length).toBeGreaterThan(0);
    }
    expect(fixtures.pairingViolations.lists.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.detections.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.errors.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.editErrors.length).toBeGreaterThan(0);
  });

  for (const [name, set, validator, zod] of groups) {
    describe(`a valid ${name}`, () => {
      it.each(set.valid)('is accepted: $name', ({ body, why }) => {
        expect(validator.validate(body).valid, why).toBe(true);
        const parsed = zod.safeParse(body);
        expect(parsed.error?.issues ?? [], why).toEqual([]);
        expect(paired(name, parsed.data as never), why).toBe(true);
        if (name === 'answer' || name === 'graph') {
          const answer = parsed.data as ImportAnswer | ImportGraph;
          expect(mappedValidator.validate(answer.pipeline).valid, why).toBe(
            true,
          );
        }
        const refused = (parsed.data as ImportEditError).refusal?.pipeline;
        if (name === 'editError' && refused !== undefined) {
          expect(mappedValidator.validate(refused).valid, why).toBe(true);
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
    const violations: [Shape, Case[], ZodType][] = [
      ['list', fixtures.pairingViolations.lists, importableListSchema],
      [
        'detection',
        fixtures.pairingViolations.detections,
        importDetectionSchema,
      ],
      ['error', fixtures.pairingViolations.errors, importErrorSchema],
      [
        'editError',
        fixtures.pairingViolations.editErrors,
        importEditErrorSchema,
      ],
    ];
    for (const [name, cases, zod] of violations) {
      for (const { body, why } of cases) {
        const parsed = zod.safeParse(body);
        expect(parsed.success, why).toBe(true);
        expect(paired(name, parsed.data as never), why).toBe(false);
      }
    }
  });

  it('copies the open route root reasons', () => {
    const defs = (schema: Readonly<Record<string, unknown>>) =>
      schema['$defs'] as Record<string, Record<string, unknown>>;
    expect(defs(importJsonSchema)['importRootReason']?.['enum']).toEqual(
      defs(pipelinesJsonSchema)['pipelineRootReason']?.['enum'],
    );
  });
});
