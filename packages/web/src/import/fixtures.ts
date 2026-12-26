// The shared import endpoint fixtures (#96), for the import flow's tests,
// read the way pipelines/fixtures.ts reads its own: the file the agent and
// @kpv/schema already hold valid, nothing copied.
/// <reference types="vite/client" />

import type {
  ImportAnswer,
  ImportDetection,
  ImportEditError,
  ImportError,
  ImportGraph,
  ImportableList,
  MappedPipeline,
} from '@kpv/schema';

import type { Case } from '../picker/fixtures.ts';

interface ImportFixtures {
  lists: { valid: Case<ImportableList>[]; invalid: Case<unknown>[] };
  detections: { valid: Case<ImportDetection>[]; invalid: Case<unknown>[] };
  answers: { valid: Case<ImportAnswer>[]; invalid: Case<unknown>[] };
  errors: { valid: Case<ImportError>[]; invalid: Case<unknown>[] };
  graphs: { valid: Case<ImportGraph>[]; invalid: Case<unknown>[] };
  editErrors: { valid: Case<ImportEditError>[]; invalid: Case<unknown>[] };
}

interface MappedCase {
  name: string;
  why: string;
  mapped: MappedPipeline;
}

const files = import.meta.glob<unknown>(
  '../../../../schema/fixtures/{import-responses,mapped-pipelines}.json',
  { eager: true, import: 'default' },
);

function file(name: string): unknown {
  const found = files[`../../../../schema/fixtures/${name}`];
  if (found === undefined) {
    throw new Error(`schema/fixtures/${name} was not found`);
  }
  return found;
}

export const importFixtures = file('import-responses.json') as ImportFixtures;

export const mappedFixtures = file('mapped-pipelines.json') as {
  valid: MappedCase[];
  invalid: { name: string; why: string; mapped: unknown }[];
};

/** One detection fixture by name, or a thrown error. */
export function fixtureDetection(name: string): ImportDetection {
  const found = importFixtures.detections.valid.find((c) => c.name === name);
  if (found === undefined) throw new Error(name);
  return found.body;
}

/** One import answer fixture by name, or a thrown error. */
export function fixtureAnswer(name: string): ImportAnswer {
  const found = importFixtures.answers.valid.find((c) => c.name === name);
  if (found === undefined) throw new Error(name);
  return found.body;
}

/** One graph fixture (#97) by name, or a thrown error. */
export function fixtureGraph(name: string): ImportGraph {
  const found = importFixtures.graphs.valid.find((c) => c.name === name);
  if (found === undefined) throw new Error(name);
  return found.body;
}

/**
 * An import answer fixture as the graph route answers it (#97): the same
 * language, entry point and pipeline, with a hash and nothing staged.
 */
export function answerGraph(
  name: string,
  sha256 = 'a'.repeat(64),
): ImportGraph {
  return { ...fixtureAnswer(name), sha256, staged: 'none' };
}

/** One importable listing fixture by name, or a thrown error. */
export function fixtureImportable(name: string): ImportableList {
  const found = importFixtures.lists.valid.find((c) => c.name === name);
  if (found === undefined) throw new Error(name);
  return found.body;
}

/** One mapped pipeline fixture by name, or a thrown error. */
export function fixtureMapped(name: string): MappedPipeline {
  const found = mappedFixtures.valid.find((c) => c.name === name);
  if (found === undefined) throw new Error(name);
  return found.mapped;
}
