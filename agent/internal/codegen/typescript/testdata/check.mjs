// Checks the emitted core files run on this Node: imports each file given
// (by absolute path) so its type stripping is exercised, and writes "ok".
//
//   node check.mjs <file.ts>...

import process from 'node:process';
import { pathToFileURL } from 'node:url';

for (const path of process.argv.slice(2)) {
  await import(pathToFileURL(path).href);
}
process.stdout.write('ok\n');
