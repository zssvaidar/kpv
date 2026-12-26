// What the last run found, placed on the pipeline shown (#36): the order,
// the blocks a finding can be about by its kind and id, and the counts
// and marks the summary and the graph show.

import { describe, expect, it } from 'vitest';

import type {
  DeployFinding,
  DeployFindingKind,
  DeployReport,
  Pipeline,
} from '@kpv/schema';

import shared from '../../../../schema/fixtures/deploy-responses.json';
import { graphFixtures } from '../graph/fixtures.ts';
import { nodeId } from '../graph/layout.ts';
import {
  findingBlocks,
  findingCounts,
  findingMarks,
  orderedFindings,
} from './findings.ts';
import { findingCountWords, findingLevelWords } from './words.ts';

const everyBlock = graphFixtures['every-block-type'];

/** every-block-type with its source, its destination and one step all
 * named `orders`. */
const sharedId: Pipeline = {
  ...everyBlock,
  destination: { ...everyBlock.destination, id: 'orders' },
  processingSteps: [
    ...(everyBlock.processingSteps ?? []),
    {
      id: 'orders',
      type: 'customCode',
      configuration: { entrypoint: 'Orders' },
      customCode: { path: 'src/orders.go' },
    },
  ],
};

const finding = (
  kind: DeployFindingKind,
  blockId?: string,
  level: DeployFinding['level'] = 'error',
  message = 'a required field is missing',
): DeployFinding => ({
  level,
  kind,
  message,
  ...(blockId === undefined ? {} : { blockId }),
});

const nodes = (pipeline: Pipeline, f: DeployFinding) =>
  findingBlocks(pipeline, f).map(nodeId);

describe('orderedFindings', () => {
  it('puts errors before warnings, keeping the agent’s order inside each, and changes nothing', () => {
    const findings = [
      finding('syntaxUnchecked', 'a', 'warning'),
      finding('schema', 'b'),
      finding('syntaxUnchecked', 'c', 'warning'),
      finding('source', 'd'),
    ];
    const before = [...findings];
    expect(orderedFindings(findings).map((f) => f.blockId)).toEqual([
      'b',
      'd',
      'a',
      'c',
    ]);
    expect(findings).toEqual(before);
  });
});

describe('findingBlocks', () => {
  it.each([
    ['schema', 'orders', ['source']],
    ['schema', 'apply-discounts', ['step:apply-discounts']],
    ['schema', 'billing', ['destination']],
    ['connection', 'orders', ['source']],
    ['connection', 'billing', ['destination']],
    ['connection', 'apply-discounts', []],
    ['requiredConfig', 'apply-discounts', ['step:apply-discounts']],
    ['requiredConfig', 'orders', []],
    ['syntax', 'apply-discounts', ['step:apply-discounts']],
    ['syntaxUnchecked', 'apply-discounts', ['step:apply-discounts']],
    ['source', 'apply-discounts', ['step:apply-discounts']],
    ['source', 'billing', []],
  ] as const)('places a %s finding on %s by its kind', (kind, id, expected) => {
    expect(nodes(everyBlock, finding(kind, id))).toEqual(expected);
  });

  it('gives every block a shared id can be, by the kind', () => {
    expect(nodes(sharedId, finding('connection', 'orders'))).toEqual([
      'source',
      'destination',
    ]);
    expect(nodes(sharedId, finding('schema', 'orders'))).toEqual([
      'source',
      'step:orders',
      'destination',
    ]);
    expect(nodes(sharedId, finding('syntax', 'orders'))).toEqual([
      'step:orders',
    ]);
  });

  it('gives nothing without a blockId, or for an id no longer in the pipeline', () => {
    expect(nodes(everyBlock, finding('schema'))).toEqual([]);
    expect(nodes(everyBlock, finding('source', 'gone'))).toEqual([]);
  });
});

describe('findingCounts and findingMarks', () => {
  const findings = [
    finding('syntaxUnchecked', 'apply-discounts', 'warning', 'unchecked'),
    finding('requiredConfig', 'apply-discounts', 'error', 'no entrypoint'),
    finding('source', 'apply-discounts', 'error', 'no file'),
    finding('connection', 'billing', 'error', 'no connection'),
    finding('schema', undefined, 'error', 'whole pipeline'),
  ];

  it('counts errors and warnings', () => {
    expect(findingCounts(findings)).toEqual({ errors: 4, warnings: 1 });
    expect(findingCounts([])).toEqual({ errors: 0, warnings: 0 });
  });

  it('marks each block by node id with its counts and messages, errors first', () => {
    const marks = findingMarks(everyBlock, findings);
    expect([...marks.keys()]).toEqual(['step:apply-discounts', 'destination']);
    expect(marks.get('step:apply-discounts')).toEqual({
      errors: 2,
      warnings: 1,
      messages: ['no entrypoint', 'no file', 'unchecked'],
    });
    expect(marks.get('destination')).toEqual({
      errors: 1,
      warnings: 0,
      messages: ['no connection'],
    });
  });

  it('marks every block a shared id can be', () => {
    const marks = findingMarks(sharedId, [finding('connection', 'orders')]);
    expect([...marks.keys()]).toEqual(['source', 'destination']);
  });

  it.each([
    [{ errors: 1, warnings: 0 }, '1 error'],
    [{ errors: 0, warnings: 2 }, '2 warnings'],
    [{ errors: 1, warnings: 2 }, '1 error, 2 warnings'],
    [{ errors: 2, warnings: 1 }, '2 errors, 1 warning'],
  ])('says %o as %s', (counts, words) => {
    expect(findingCountWords(counts)).toBe(words);
  });
});

describe('the shared deploy fixtures', () => {
  const reports = (shared.reports.valid as { body: unknown }[]).map(
    (c) => c.body as DeployReport,
  );

  it('give a level word for every finding and place it without throwing', () => {
    const all = reports.flatMap((report) => report.findings);
    expect(all.length).toBeGreaterThan(0);
    for (const f of all) {
      expect(findingLevelWords[f.level]).toMatch(/^(Error|Warning)$/);
      expect(() => findingBlocks(everyBlock, f)).not.toThrow();
    }
    for (const report of reports) {
      expect(() => findingMarks(everyBlock, report.findings)).not.toThrow();
    }
  });
});
