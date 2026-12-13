// The evaluate driver: imports a module of rendered expressions, one
// function per evaluate case, and writes one outcome line per case.
//
//   node evaluate.mjs <pipeline directory> <cases module> <cases.json>
//
// cases.json is [{"name", "function", "format", "payload" (base64)}]; each
// line written is {"name", "value"} or {"name", "error"}.

import { Buffer } from 'node:buffer';
import { readFileSync } from 'node:fs';
import process from 'node:process';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

const [pipelineDirectory, modulePath, casesPath] = process.argv.slice(2);
const runtime = await import(
  pathToFileURL(join(pipelineDirectory, 'generated', 'runtime.ts')).href
);
const rendered = await import(pathToFileURL(modulePath).href);

const cases = JSON.parse(readFileSync(casesPath, 'utf8'));
for (const item of cases) {
  const payload = runtime.parsePayload(
    Buffer.from(item.payload, 'base64'),
    item.format,
  );
  let line;
  try {
    line = { name: item.name, value: rendered[item.function](payload) };
  } catch (error) {
    if (!(error instanceof runtime.ExpressionError)) {
      throw error;
    }
    line = { name: item.name, error: error.kind };
  }
  process.stdout.write(JSON.stringify(line) + '\n');
}
