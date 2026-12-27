// Starting the agent for development, and learning where this run of it is.
//
// The agent binds an ephemeral port per run (#4) and says which on stdout, so
// the address cannot be configuration: it is read from the startup lines of
// the process this starts. The same lines carry the session token, in the URL
// they say to open, which is how the dev page gets it from a clean clone with
// nothing committed.

import { spawn, type ChildProcess } from 'node:child_process';
import { execFile } from 'node:child_process';
import { rmSync } from 'node:fs';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';

/** The agent's Go module, from this file. */
export const agentModule = fileURLToPath(
  new URL('../../../agent/', import.meta.url),
);

/** What the startup URL says: where the agent is, and the token it minted. */
export interface AgentAddress {
  /** The agent's own origin, for example `http://127.0.0.1:41234`. */
  origin: string;
  /** The session token for this run of the agent. */
  token: string;
}

/**
 * Reads one startup line. The agent prints `open <url>` with the token in the
 * `token` query parameter; any other line is not the one this wants.
 */
export function parseStartupLine(line: string): AgentAddress | undefined {
  const match = /^open (\S+)$/.exec(line.trim());
  if (match?.[1] === undefined) {
    return undefined;
  }
  let url: URL;
  try {
    url = new URL(match[1]);
  } catch {
    return undefined;
  }
  const token = url.searchParams.get('token');
  if (url.protocol !== 'http:' || token === null || token === '') {
    return undefined;
  }
  return { origin: url.origin, token };
}

/** A running agent this started. */
export interface RunningAgent extends AgentAddress {
  /** The agent's startup lines other than the one carrying the token. */
  banner: string[];
  /** Stops the agent and removes the binary built for it. */
  stop(): Promise<void>;
  /** Settles when the agent exits, for whatever reason. */
  exited: Promise<number | null>;
}

/** How to end, at once, each agent this process started and has not stopped. */
const running = new Set<() => void>();

const endRunning = () => {
  for (const end of running) end();
};

const signals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;

/**
 * A signal nothing else handles ends this process without an `exit` event, so
 * the agents are ended here and the signal is sent again, which then does what
 * it would have done. With another listener (`dev.ts`'s, Vite's) the signal is
 * that listener's to answer, and the `exit` event covers how it ends. It is
 * put first among the listeners, so it counts a `process.once` listener added
 * earlier (Vitest's, for one) before that listener removes itself.
 */
const onSignal = (signal: NodeJS.Signals) => {
  if (process.listenerCount(signal) > 1) return;
  endRunning();
  running.clear();
  unguard();
  process.kill(process.pid, signal);
};

const guard = () => {
  process.on('exit', endRunning);
  for (const signal of signals) process.prependListener(signal, onSignal);
};

const unguard = () => {
  process.off('exit', endRunning);
  for (const signal of signals) process.off(signal, onSignal);
};

/**
 * Builds the agent into a temporary directory and starts it.
 *
 * It is built and then run rather than `go run`, so that the process stopped
 * is the agent itself and not a `go` command standing in front of it.
 * `stderr` is the agent's log and goes to `log`; `stdout` is read for the
 * startup lines and nothing else of it is passed on, because one of them is a
 * URL carrying the token that points at the agent rather than at the page.
 *
 * `environment` replaces the environment the agent is started with. `pnpm dev`
 * passes none, so the agent reads the developer's own `HOME` and settings
 * directory (`agent/CLAUDE.md`, Startup lines); a test that must not touch
 * them passes a scratch `HOME` and `XDG_CONFIG_HOME` instead.
 *
 * The agent does not outlive this process: `stop` is the way to end it, and
 * when this process ends without that (a setup that failed, `process.exit`, an
 * uncaught error, a signal) the agent is ended with it. Only SIGKILL leaves it
 * running, because then nothing here gets to run.
 */
export async function startAgent(
  log: (chunk: Buffer) => void = (chunk) => process.stderr.write(chunk),
  environment?: NodeJS.ProcessEnv,
): Promise<RunningAgent> {
  const dir = await mkdtemp(join(tmpdir(), 'kpv-agent-'));
  const binary = join(dir, 'kpv-agent');
  try {
    await promisify(execFile)('go', ['build', '-o', binary, './cmd/agent'], {
      cwd: agentModule,
    });
  } catch (err) {
    await rm(dir, { recursive: true, force: true });
    throw err;
  }

  const child: ChildProcess = spawn(binary, [], {
    stdio: ['ignore', 'pipe', 'pipe'],
    ...(environment === undefined ? {} : { env: environment }),
  });
  const end = () => {
    child.kill('SIGTERM');
    rmSync(dir, { recursive: true, force: true });
  };
  if (running.size === 0) guard();
  running.add(end);
  child.stderr?.on('data', log);
  const exited = new Promise<number | null>((resolve) => {
    child.on('exit', (code) => resolve(code));
    child.on('error', () => resolve(null));
  });
  const stop = async () => {
    if (child.exitCode === null && child.signalCode === null) {
      child.kill('SIGTERM');
    }
    await exited;
    if (running.delete(end) && running.size === 0) unguard();
    await rm(dir, { recursive: true, force: true });
  };

  const banner: string[] = [];
  const lines = createInterface({ input: child.stdout! });
  try {
    const address = await new Promise<AgentAddress>((resolve, reject) => {
      lines.on('line', (line) => {
        const parsed = parseStartupLine(line);
        if (parsed === undefined) {
          banner.push(line);
          return;
        }
        resolve(parsed);
      });
      void exited.then((code) =>
        reject(new Error(`the agent exited (${code}) before it was ready`)),
      );
    });
    return { ...address, banner, stop, exited };
  } catch (err) {
    await stop();
    throw err;
  }
}
