// What the deploy view's words must never claim (#33).

import { describe, expect, it } from 'vitest';

import * as words from './words.ts';

/** One call of every function the words hold, by its name; a new function
 * without one fails the test. */
const calls: Record<string, () => string> = {
  running: () => words.deployWords.running('down'),
  unavailable: () => words.deployWords.unavailable('Agent not reachable'),
  deployErrorSentence: () =>
    words.deployErrorSentence({
      error: 'prerequisites',
      message: 'no',
      sentences: ['Docker is not installed.'],
    }),
  problemSentence: () =>
    words.problemSentence({ kind: 'downFailed', processKind: 'exited' }),
  findingCountWords: () => words.findingCountWords({ errors: 1, warnings: 2 }),
  lastRunFindings: () => words.lastRunFindings({ errors: 2, warnings: 1 }),
  selectBlock: () => words.findingWords.selectBlock('Kafka source', 'orders'),
  markTitle: () =>
    words.findingWords.markTitle(['this custom-code step names no entrypoint']),
  unsavedMode: () => words.networkWords.unsavedMode('docker'),
  lastRunMode: () => words.networkWords.lastRunMode('host'),
  translation: () =>
    words.networkWords.translation({
      blockId: 'orders',
      from: 'localhost:9092',
      to: 'host.docker.internal:9092',
    }),
};

const everyWord = (value: unknown, name: string): string[] => {
  if (typeof value === 'string') return [value];
  if (typeof value === 'function') {
    const call = calls[name];
    if (call === undefined) throw new Error(`no call for ${name}`);
    return [call()];
  }
  return Object.entries(value as object).flatMap(([key, inner]) =>
    everyWord(inner, key),
  );
};

describe('the deploy words', () => {
  it('never claim exactly-once processing', () => {
    const all = everyWord(words, 'words');
    expect(all).toContain(words.deployWords.recreateQuestion);
    for (const word of all) expect(word).not.toMatch(/exactly[\s-]once/i);
  });
});
