// The agent does not outlive the process that started it (dev/agent-process.ts):
// a real agent, started by a real `node` process that then ends in each of the
// ways a test run or `pnpm dev` ends without calling `stop`. SIGKILL is not
// here: nothing can run after it.
//
// The agent is gone when nothing answers at its address any more, and its
// directory is gone when the scratch TMPDIR it was made in is empty.

import { spawn } from 'node:child_process';
import { mkdtemp, readdir, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

import { afterEach, describe, expect, it } from 'vitest';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;

const agentProcess = new URL('./agent-process.ts', import.meta.url).href;
const devScript = fileURLToPath(new URL('./dev.ts', import.meta.url));

/** Does `first`, starts an agent, says where it is, then does `then`. */
const program = (then: string, first = '') => `
  import { startAgent } from ${JSON.stringify(agentProcess)};
  ${first}
  const agent = await startAgent(() => undefined);
  await new Promise((done) => process.stdout.write(\`agent at \${agent.origin}\\n\`, done));
  ${then}
`;

/** Keeps the process alive until a signal ends it. */
const wait = 'setInterval(() => undefined, 1000);';

const scratch: string[] = [];

afterEach(async () => {
  for (const dir of scratch.splice(0)) {
    await rm(dir, { recursive: true, force: true, maxRetries: 5 });
  }
});

/** Whether anything answers at an address. */
const answers = (origin: string) =>
  fetch(origin).then(
    () => true,
    () => false,
  );

/** Polls a condition until a deadline, failing with what was waited for. */
async function until(condition: () => Promise<boolean>, what: string) {
  const deadline = Date.now() + 20_000;
  while (!(await condition())) {
    if (Date.now() > deadline) throw new Error(`gave up waiting for ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 20));
  }
}

/**
 * Runs `node` with the arguments until it has said where its agent is, sends
 * the signal if there is one, and waits for the process and then the agent to
 * be gone. It answers how the process ended.
 */
async function endedWith(args: string[], signal?: NodeJS.Signals) {
  const config = await mkdtemp(join(tmpdir(), 'kpv-guard-config-'));
  const temp = await mkdtemp(join(tmpdir(), 'kpv-guard-tmp-'));
  scratch.push(config, temp);
  const child = spawn(process.execPath, args, {
    stdio: ['ignore', 'pipe', 'ignore'],
    env: {
      ...process.env,
      XDG_CONFIG_HOME: config,
      TMPDIR: temp,
    },
  });
  const ended = new Promise<number | NodeJS.Signals | null>((resolve) => {
    child.on('exit', (code, by) => resolve(code ?? by));
  });
  let out = '';
  const origin = await new Promise<string>((resolve, reject) => {
    child.stdout.on('data', (chunk: Buffer) => {
      out += chunk.toString();
      const match = /^agent at (http:\/\/[^\s,]+)/m.exec(out);
      if (match?.[1] !== undefined) resolve(match[1]);
    });
    void ended.then((how) =>
      reject(new Error(`the process ended (${how}) before its agent was up`)),
    );
  });
  if (signal !== undefined) {
    expect(await answers(origin), 'the agent runs').toBe(true);
    child.kill(signal);
  }
  const how = await ended;
  await until(async () => !(await answers(origin)), 'the agent to be gone');
  await until(
    async () =>
      (await readdir(temp)).every((name) => !name.startsWith('kpv-agent-')),
    'its directory to be gone',
  );
  return how;
}

const inline = (then: string, first?: string) => [
  '--input-type=module',
  '--eval',
  program(then, first),
];

describe('an agent whose process ends without stop', () => {
  it.each<[string, string, number]>([
    ['process.exit', 'process.exit(3);', 3],
    ['an uncaught error', "throw new Error('a setup that failed');", 1],
    ['nothing left to do', 'await agent.stop();', 0],
  ])(
    'is gone after %s',
    async (_, then, code) => {
      expect(await endedWith(inline(then))).toBe(code);
    },
    startTimeout,
  );

  it.each<NodeJS.Signals>(['SIGINT', 'SIGTERM', 'SIGHUP'])(
    'is gone after %s, which still ends the process',
    async (signal) => {
      expect(await endedWith(inline(wait), signal)).toBe(signal);
    },
    startTimeout,
  );

  it(
    'leaves a signal to the listener that handles it',
    async () => {
      const then = `process.on('SIGTERM', () => process.exit(7)); ${wait}`;
      expect(await endedWith(inline(then), 'SIGTERM')).toBe(7);
    },
    startTimeout,
  );

  it(
    'leaves a signal to a once listener added before the agent started',
    async () => {
      // `once` removes the listener before it runs, so the guard has to be
      // asked first to see it. It ends the process later, as a cleanup would.
      const first = `process.once('SIGTERM', () => {
        setTimeout(() => process.exit(9), 100);
      });`;
      expect(await endedWith(inline(wait, first), 'SIGTERM')).toBe(9);
    },
    startTimeout,
  );

  it(
    'is gone when pnpm dev is ended by SIGINT or SIGTERM',
    async () => {
      expect(await endedWith([devScript], 'SIGINT')).toBe(0);
      // Vite's own SIGTERM listener ends the process, with 128 + 15.
      expect(await endedWith([devScript], 'SIGTERM')).toBe(143);
    },
    startTimeout,
  );
});
