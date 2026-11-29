// The TypeScript half of the shared mapped-pipeline fixtures (#42). The Go
// half is agent/internal/mapping/fixtures_test.go and reads the same file, so
// what a mapped pipeline may be is held to the same cases on both sides.

import { readFileSync } from 'node:fs';

import { Validator } from '@cfworker/json-schema';
import { describe, expect, it } from 'vitest';

import type { MappedPipeline } from './index.js';
import {
  mappedPipelineSchema,
  pipelineJsonSchema,
  pipelineSchema,
} from './index.js';

interface Case {
  name: string;
  why: string;
  instanceLocation?: string;
  mapped: unknown;
}

const fixtures = JSON.parse(
  readFileSync(
    new URL('../../../schema/fixtures/mapped-pipelines.json', import.meta.url),
    'utf8',
  ),
) as { valid: Case[]; invalid: Case[] };

// $defs/mappedPipeline of the authoritative schema, with every definition it
// refers to.
const validator = new Validator(
  {
    $defs: structuredClone(pipelineJsonSchema['$defs']),
    $ref: '#/$defs/mappedPipeline',
  },
  '2020-12',
  false,
);

describe('the mapped pipeline in @kpv/schema', () => {
  it('has fixtures of both kinds, or it is asserting nothing', () => {
    expect(fixtures.valid.length).toBeGreaterThan(0);
    expect(fixtures.invalid.length).toBeGreaterThan(0);
  });

  it.each(fixtures.valid)('accepts $name', ({ mapped, why }) => {
    expect(validator.validate(mapped).valid, why).toBe(true);
    const parsed = mappedPipelineSchema.safeParse(mapped);
    expect(parsed.error?.issues ?? [], why).toEqual([]);
  });

  it.each(fixtures.invalid)(
    'refuses $name where it names',
    ({ mapped, why, instanceLocation }) => {
      const result = validator.validate(mapped);
      expect(result.valid, why).toBe(false);
      expect(
        result.errors.map((error) => error.instanceLocation.replace(/^#/, '')),
      ).toContain(instanceLocation);
      expect(mappedPipelineSchema.safeParse(mapped).success, why).toBe(false);
    },
  );

  it('parses a mapped pipeline written as the generated type unchanged', () => {
    const mapped: MappedPipeline = {
      language: 'go',
      blocks: [
        {
          block: {
            type: 'unsupportedCode',
            id: 'unsupportedCode-1',
            sourceText: 'x = 1\r\n',
          },
          range: { start: 0, end: 7 },
        },
      ],
      warnings: [{ message: 'kept', blockId: 'unsupportedCode-1' }],
    };
    expect(mappedPipelineSchema.parse(mapped)).toEqual(mapped);
  });

  it('is no Pipeline: an opaque block is never a processing step', () => {
    const pipeline = {
      id: 'p',
      language: 'go',
      source: { id: 's', type: 'kafkaSource', topic: 'a' },
      processingSteps: [
        { id: 'u', type: 'unsupportedCode', sourceText: 'legacy()' },
      ],
      destination: { id: 'd', type: 'kafkaDestination', topic: 'b' },
      runtimeConfiguration: { networkMode: 'docker' },
    };
    expect(pipelineSchema.safeParse(pipeline).success).toBe(false);
  });
});
