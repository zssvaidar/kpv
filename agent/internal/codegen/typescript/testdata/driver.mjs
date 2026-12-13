// The case driver (agent/internal/codegen/casetest/CLAUDE.md): runs a
// generated runtime's broker-free core against a fake consumer and producer.
//
//   node driver.mjs <pipeline directory> <input.json> <report.json>
//
// The fake consumer delivers the input records in order, then sends this
// process SIGTERM; the fake producer acknowledges every produce but those of
// a record with produceRefused. The report lists what was acknowledged and
// what was committed. The generated modules are imported from their paths,
// so the working directory may be anywhere.

import { Buffer } from 'node:buffer';
import { readFileSync, writeFileSync } from 'node:fs';
import process from 'node:process';
import { setTimeout } from 'node:timers';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const [pipelineDirectory, inputPath, reportPath] = process.argv.slice(2);
const generatedDirectory = join(pipelineDirectory, 'generated');
const runtime = await import(
  pathToFileURL(join(generatedDirectory, 'runtime.ts')).href
);
const pipelineModule = await import(
  pathToFileURL(join(generatedDirectory, 'pipeline.ts')).href
);

function decode(text) {
  return text === null ? null : Buffer.from(text, 'base64');
}

function encode(data) {
  return data === null ? null : Buffer.from(data).toString('base64');
}

const records = JSON.parse(readFileSync(inputPath, 'utf8')).records;

const produced = [];
const commits = {};
const state = { next: 0, current: null, signalled: false };

class Consumer {
  async poll() {
    if (state.next < records.length) {
      const record = records[state.next];
      state.next += 1;
      state.current = record;
      return {
        partition: record.partition,
        offset: record.offset,
        timestamp: record.timestamp,
        key: decode(record.key),
        value: decode(record.value),
        headers: record.headers.map((header) => ({
          name: header.name,
          value: decode(header.value),
        })),
      };
    }
    if (!state.signalled) {
      state.signalled = true;
      process.kill(process.pid, 'SIGTERM');
    }
    await new Promise((resolve) => setTimeout(resolve, 5));
    return null;
  }

  async commit(partition, offset) {
    commits[partition] = offset;
  }

  async close() {}
}

class Producer {
  async send(topic, key, value, headers, timestamp) {
    const current = state.current;
    if (current !== null && current.produceRefused) {
      throw new runtime.KafkaError('produceRefused');
    }
    produced.push({
      topic,
      partition: 0,
      offset: produced.length,
      timestamp,
      key: encode(key),
      value: encode(value),
      headers: headers.map((header) => ({
        name: header.name,
        value: encode(header.value),
      })),
    });
  }

  async flush() {}
}

async function connect() {
  return { consumer: new Consumer(), producer: new Producer() };
}

let code;
try {
  code = await runtime.main(pipelineModule.pipeline, connect);
} finally {
  writeFileSync(
    reportPath,
    JSON.stringify({
      produced,
      commits: Object.entries(commits)
        .map(([partition, offset]) => ({
          partition: Number(partition),
          offset,
        }))
        .sort((a, b) => a.partition - b.partition),
    }),
  );
}
process.exit(code);
