// The container log viewer against a real agent (#34): the page's own typed
// client and log controller, a real agent built from this checkout, and a real
// pipeline. The docker command is a stand-in script (no Docker): it serves the
// prerequisite probes, tails a file as `compose logs -f`, and answers `compose
// ps`. So this proves the page follows a real agent's log stream and snapshot,
// not that Compose itself works. Each run has a log file of its own, named in
// container.run: some tails (uutils, on Ubuntu 26.04) follow the path and would
// read a file put in the first one's place into the first run.

import {
  appendFile,
  chmod,
  mkdir,
  mkdtemp,
  rm,
  writeFile,
} from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { pipelineSchema, type PipelineLocation } from '@kpv/schema';

import { createAgentClient, type AgentClient } from '../src/api/client.ts';
import {
  createConnectionMonitor,
  type ConnectionMonitor,
} from '../src/connection/monitor.ts';
import {
  createLogsController,
  type LogsController,
} from '../src/deploy/logs-controller.ts';
import { logRows, noFilter, type LogRow } from '../src/deploy/logs.ts';
import { startAgent, type RunningAgent } from './agent-process.ts';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;

/** How long one wait lasts at most. */
const waitTimeout = 15_000;

/** Longer than the waits of any one case together (at most three). */
const caseTimeout = 90_000;

const dockerScript = `#!/bin/sh
case "$*" in
  info*) echo 29.0 ;;
  'compose version') echo 'Docker Compose version v5.0' ;;
  *' logs '*)
    tail -n +1 -f "$HOME/$(cat "$HOME/container.run")" &
    while [ ! -e "$HOME/container.stop" ]; do sleep 0.05; done
    kill $! ;;
  *' ps -a --format json') echo '{"Name":"orders-1","State":"running","ExitCode":0}' ;;
  *) echo fake-ok ;;
esac
exit 0
`;

interface Setup {
  agent: RunningAgent;
  client: AgentClient;
  home: string;
  location: PipelineLocation;
  monitor: ConnectionMonitor;
  logs: LogsController;
}

let setup: Setup | null = null;

beforeAll(async () => {
  const home = await mkdtemp(join(tmpdir(), 'kpv-logs-home-'));
  const project = join(home, 'project');
  const bin = join(home, 'bin');
  await mkdir(project);
  await mkdir(bin);
  const docker = join(bin, 'docker');
  await writeFile(docker, dockerScript);
  await chmod(docker, 0o755);
  await startRun(home, 'first.log', '');
  const agent = await startAgent(() => undefined, {
    PATH: `${bin}:${process.env['PATH'] ?? ''}`,
    HOME: home,
    XDG_CONFIG_HOME: join(home, '.config'),
  });
  const client = createAgentClient(agent.token, {
    origin: agent.origin,
    fetch: (input, init) =>
      fetch(input, {
        ...init,
        headers: { ...init?.headers, Origin: agent.origin },
      }),
    WebSocket: TrackedSocket as unknown as new (url: string) => WebSocket,
  });
  const authorized = await client.authorizeRoot(project);
  if (authorized.kind !== 'ok') throw new Error('the root was not authorized');
  const created = await client.createPipeline({
    root: authorized.value.path,
    name: 'Orders',
    language: 'python',
    sourceTopic: 'orders',
    destinationTopic: 'billing',
    networkMode: 'docker',
  });
  if (created.kind !== 'ok') throw new Error('the pipeline was not created');
  const { root, directory } = created.value;
  const path = join(root, directory ?? '');
  await writeFile(
    join(path, '.env'),
    'KPV_SOURCE_BOOTSTRAP_SERVERS=localhost:9092\nKPV_DESTINATION_BOOTSTRAP_SERVERS=localhost:9092\n',
  );
  const location = directory === undefined ? { root } : { root, directory };
  const pipelineId = pipelineSchema.parse(created.value.pipeline).id;
  const monitor = createConnectionMonitor(client);
  const logs = createLogsController(client, location, monitor, pipelineId);
  monitor.subscribe(() => {
    logs.setOnline(monitor.current().status === 'connected');
  });
  setup = { agent, client, home, location, monitor, logs };
  // The channel's socket reads the agent's origin from setup.
  monitor.start();
}, startTimeout);

afterAll(async () => {
  if (setup === null) return;
  setup.logs.dispose();
  setup.monitor.stop();
  await setup.agent.stop();
  await rm(setup.home, { recursive: true, force: true });
});

/** Every channel socket opened, so a case can close it. */
const sockets: WebSocket[] = [];
class TrackedSocket {
  constructor(url: string) {
    const inner = new WebSocket(url, {
      headers: { Origin: setup!.agent.origin },
    } as unknown as string[]);
    sockets.push(inner);
    return inner;
  }
}

/** Reads until `done` accepts the value, and answers that value. */
async function waitFor<T>(
  label: string,
  read: () => T,
  done: (value: T) => boolean,
): Promise<T> {
  const deadline = Date.now() + waitTimeout;
  for (;;) {
    const value = read();
    if (done(value)) return value;
    if (Date.now() > deadline) {
      throw new Error(
        `waited ${waitTimeout} ms for ${label}; last saw ${JSON.stringify(value).slice(0, 500)}`,
      );
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
}

/** Makes a log file for the next run, which its deploy starts to follow. */
const startRun = async (home: string, name: string, text: string) => {
  await writeFile(join(home, name), text);
  await writeFile(join(home, 'container.run'), name);
};

/** Appends every line in one write to the first run, so many are one burst. */
const append = (lines: readonly string[]) =>
  appendFile(
    join(setup!.home, 'first.log'),
    lines.map((line) => `${line}\n`).join(''),
  );

const numbered = (name: string, count: number): string[] =>
  Array.from({ length: count }, (_, index) => `${name}-${index + 1}`);

const range = (from: number, to: number): number[] =>
  Array.from({ length: to - from + 1 }, (_, index) => from + index);

const status = () => setup!.monitor.current().status;
const view = () => setup!.logs.current().view;
const rows = (): LogRow[] => logRows(view(), noFilter);
const seqs = () => view().lines.map((line) => line.seq);
const texts = () => view().lines.map((line) => line.text);
const missingRows = () => rows().filter((row) => row.kind === 'missing');

/** Deploys, and holds the report to have no problem. */
const deploy = async () => {
  const result = await setup!.client.deployPipeline(setup!.location);
  if (result.kind !== 'ok') {
    throw new Error(`the deploy was not answered: ${JSON.stringify(result)}`);
  }
  expect(result.value.problem).toBeUndefined();
};

// The cases run in order, each on the state the one before left.
describe('the log viewer on a real agent', () => {
  it(
    'shows a line written before the panel opened, and one written after',
    async () => {
      await append(['before-open']);
      await deploy();
      await waitFor('the channel', status, (now) => now === 'connected');
      setup!.logs.setShown(true);
      await waitFor('the line written before', texts, (now) =>
        now.includes('before-open'),
      );
      await append(['after-open']);
      await waitFor('the line written after', texts, (now) =>
        now.includes('after-open'),
      );
    },
    caseTimeout,
  );

  it(
    'has the lines written while the socket was closed, each once and in order',
    async () => {
      for (const socket of sockets.splice(0)) socket.close();
      await waitFor('the disconnect', status, (now) => now !== 'connected');
      await append(numbered('gap', 20));
      await waitFor('the reconnect', status, (now) => now === 'connected');
      await waitFor('the last line', texts, (now) => now.includes('gap-20'));
      expect(seqs()).toEqual(range(1, 22));
      expect(texts()).toEqual([
        'before-open',
        'after-open',
        ...numbered('gap', 20),
      ]);
    },
    caseTimeout,
  );

  it(
    'fills in a burst the channel carried only a part of',
    async () => {
      await append(numbered('burst', 600));
      await waitFor(
        'all 600 lines',
        () => ({ lastSeq: view().lastSeq, missing: missingRows() }),
        (now) => now.lastSeq === 622 && now.missing.length === 0,
      );
      expect(seqs()).toEqual(range(1, 622));
    },
    caseTimeout,
  );

  it(
    'keeps the last 1000 lines of a longer burst and marks the rest as gone',
    async () => {
      await append(numbered('big', 3000));
      await waitFor(
        'the last line and one settled missing row',
        () => ({ last: view().lines.at(-1)?.text, missing: missingRows() }),
        ({ last, missing }) =>
          last === 'big-3000' &&
          missing.length === 1 &&
          missing.every((row) => !row.pending),
      );
      expect(view().lines).toHaveLength(1000);
      expect(missingRows()).toEqual([
        { kind: 'missing', from: 1, to: 2622, pending: false },
      ]);
    },
    caseTimeout,
  );

  it(
    'starts again with a second deploy, without the lines of the first run',
    async () => {
      await startRun(setup!.home, 'second.log', 'second-run\n');
      await deploy();
      await waitFor('the new run', texts, (now) => now.includes('second-run'));
      expect(rows()[0]).toEqual({ kind: 'newRun' });
      expect(texts()).toEqual(['second-run']);
    },
    caseTimeout,
  );

  it(
    'says the run ended when the container stops, and keeps its lines',
    async () => {
      await writeFile(join(setup!.home, 'container.stop'), '');
      await waitFor(
        'the end',
        () => view().ended,
        (now) => now !== null,
      );
      expect(view().ended).toBe('stopped');
      expect(texts()).toEqual(['second-run']);
    },
    caseTimeout,
  );
});
