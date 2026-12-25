// Runs one custom-code step's TypeScript file for one message of a local
// replay (#29). internal/replay/code.go sends this module to node on stdin,
// followed by one line kpv_call("<base64 of the request JSON>").
//
// It copies the deployed runtime's behaviour (internal/codegen/typescript/
// templates/runtime.ts.tmpl: RuntimeMessage, serializePayload, CustomCode,
// checkMessage, loadCustomCode), so a change there is a change here. The
// answer is the request's nonce and then one JSON object, written to fd 1;
// whatever the user's code throws or prints never becomes part of it.

import { Buffer } from 'node:buffer';
import { writeSync } from 'node:fs';
import { join } from 'node:path';
import process from 'node:process';
import { clearTimeout, setInterval, setTimeout } from 'node:timers';
import { pathToFileURL } from 'node:url';

class RuntimeMessage {
  key;
  value;
  headers;
  timestamp;
  #topic;
  #partition;
  #offset;

  constructor(topic, partition, offset, key, value, headers, timestamp) {
    this.#topic = topic;
    this.#partition = partition;
    this.#offset = offset;
    this.key = key;
    this.value = value;
    this.headers = headers;
    this.timestamp = timestamp;
  }

  get topic() {
    return this.#topic;
  }

  get partition() {
    return this.#partition;
  }

  get offset() {
    return this.#offset;
  }
}

class Failure extends Error {
  constructor(outcome) {
    super(outcome);
    this.outcome = outcome;
  }
}

function validateJSON(value, seen) {
  if (
    value === null ||
    typeof value === 'boolean' ||
    typeof value === 'string'
  ) {
    return;
  }
  if (typeof value === 'number') {
    if (!Number.isFinite(value)) {
      throw new TypeError('a number is not finite');
    }
    return;
  }
  if (Array.isArray(value)) {
    if (seen.has(value)) {
      throw new TypeError('a value is circular');
    }
    seen.add(value);
    for (const item of value) {
      validateJSON(item, seen);
    }
    seen.delete(value);
    return;
  }
  if (typeof value === 'object') {
    const prototype = Object.getPrototypeOf(value);
    if (prototype !== Object.prototype && prototype !== null) {
      throw new TypeError('a value is not a plain object');
    }
    if (seen.has(value)) {
      throw new TypeError('a value is circular');
    }
    seen.add(value);
    for (const key of Object.keys(value)) {
      validateJSON(value[key], seen);
    }
    seen.delete(value);
    return;
  }
  throw new TypeError('a value does not serialize as JSON');
}

// The value as JSON, or an error for one the deployed runtime's
// serializePayload refuses. A text value is its JSON string here.
function serialized(value, textOutput) {
  if (textOutput) {
    if (typeof value !== 'string') {
      throw new TypeError('a text value is not a string');
    }
    return JSON.stringify(value);
  }
  validateJSON(value, new Set());
  return JSON.stringify(value);
}

function decoded(field) {
  return field === null ? null : new Uint8Array(Buffer.from(field, 'base64'));
}

function encoded(field) {
  return field === null ? null : Buffer.from(field).toString('base64');
}

// The user's function: the file imported once by its path.
async function load(directory, relativePath, entrypoint) {
  let loaded;
  try {
    process.chdir(directory);
    loaded = await import(
      pathToFileURL(join(directory, ...relativePath.split('/'))).href
    );
  } catch {
    throw new Failure('customCodeMissing');
  }
  let fn;
  try {
    fn = loaded[entrypoint];
  } catch {
    fn = undefined;
  }
  if (typeof fn !== 'function') {
    throw new Failure('entrypointMissing');
  }
  return fn;
}

const TIMED_OUT = Symbol('timedOut');

async function call(fn, message, timeoutMs) {
  let resultPromise;
  try {
    resultPromise = Promise.resolve(fn(message));
  } catch {
    throw new Failure('raised');
  }
  // A call raced out by its timeout may reject later; that rejection is
  // nobody's to handle.
  resultPromise.catch(() => undefined);
  if (!timeoutMs) {
    try {
      return await resultPromise;
    } catch {
      throw new Failure('raised');
    }
  }
  let timer;
  const timeoutPromise = new Promise((_resolve, reject) => {
    timer = setTimeout(() => reject(TIMED_OUT), timeoutMs);
  });
  try {
    return await Promise.race([resultPromise, timeoutPromise]);
  } catch (error) {
    throw new Failure(error === TIMED_OUT ? 'timeout' : 'raised');
  } finally {
    clearTimeout(timer);
  }
}

// The changed message as the answer, or invalidResult for one the deployed
// runtime's checkMessage refuses.
function checked(message, textOutput) {
  try {
    if (message.key !== null && !(message.key instanceof Uint8Array)) {
      throw new TypeError('a key is not bytes');
    }
    if (!Array.isArray(message.headers)) {
      throw new TypeError('the headers are not a list');
    }
    const headers = [];
    for (const header of message.headers) {
      if (
        header === null ||
        typeof header !== 'object' ||
        Array.isArray(header)
      ) {
        throw new TypeError('a header is not a name and a value');
      }
      if (typeof header.name !== 'string') {
        throw new TypeError('a header name is not a string');
      }
      if (header.value !== null && !(header.value instanceof Uint8Array)) {
        throw new TypeError('a header value is not bytes');
      }
      headers.push([header.name, encoded(header.value)]);
    }
    const timestamp = message.timestamp;
    if (
      typeof timestamp !== 'number' ||
      !Number.isInteger(timestamp) ||
      timestamp < 0
    ) {
      throw new TypeError('a timestamp is not a non-negative integer');
    }
    const members = JSON.stringify({
      outcome: 'ok',
      key: encoded(message.key),
      headers,
      timestamp,
    });
    return `${members.slice(0, -1)},"value":${serialized(message.value, textOutput)}}`;
  } catch {
    throw new Failure('invalidResult');
  }
}

async function answer(request) {
  try {
    const fn = await load(request.directory, request.path, request.entrypoint);
    const message = new RuntimeMessage(
      request.topic,
      request.partition,
      request.offset,
      decoded(request.key),
      request.value,
      request.headers.map(([name, value]) => ({ name, value: decoded(value) })),
      request.timestamp,
    );
    const result = await call(fn, message, request.timeoutMs);
    if (result === null || result === undefined) {
      throw new Failure('dropped');
    }
    if (result !== message) {
      throw new Failure('invalidResult');
    }
    return checked(message, request.textOutput);
  } catch (failure) {
    if (failure instanceof Failure) {
      return JSON.stringify({ outcome: failure.outcome });
    }
    throw failure;
  }
}

// Writes all of bytes to fd 1. Node may have made the pipe non-blocking, so
// a full one answers EAGAIN and is tried again a millisecond later.
function writeAll(bytes) {
  const pause = new Int32Array(new SharedArrayBuffer(4));
  let written = 0;
  while (written < bytes.length) {
    try {
      written += writeSync(1, bytes, written);
    } catch (error) {
      if (error.code !== 'EAGAIN') {
        throw error;
      }
      Atomics.wait(pause, 0, 0, 1);
    }
  }
}

export async function kpv_call(text) {
  // console.log and process.stdout go to stderr from here on.
  process.stdout.write = (...given) => process.stderr.write(...given);
  // With nothing pending node would exit before a promise that never
  // settles; the step's bound ends that wait instead.
  setInterval(() => undefined, 1 << 30);
  const request = JSON.parse(Buffer.from(text, 'base64').toString('utf8'));
  const result = await answer(request);
  writeAll(Buffer.from(request.nonce + result, 'utf8'));
  // At once, and past the user's own exit listeners: a timer or a timed-out
  // call left behind must not hold the replay.
  process.removeAllListeners('exit');
  process.exit(0);
}
