// Stop and Recreate against a real agent (#33): the page's own typed client,
// deploy controller and status controller, a real agent built from this
// checkout, and a real pipeline. The docker command is a stand-in script (no
// Docker): `up` writes a file that stands for the container, `down` removes
// it, `compose ps` reads it, and an `up` fails while `build.fail` exists. So
// this proves what the page shows for a real agent's answers and status, not
// that Compose itself works; agent/internal/deploy/docker_test.go does that.
// The last case switches the network mode (#45) through the page's own edit
// and Save, and the next recreate uses it.

import {
  appendFile,
  chmod,
  mkdir,
  mkdtemp,
  readFile,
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
  createDeployController,
  type DeployController,
} from '../src/deploy/controller.ts';
import {
  operationOf,
  recreateLeft,
  restartBlocked,
} from '../src/deploy/restart.ts';
import { deployWords, recreateLeftWords } from '../src/deploy/words.ts';
import { setNetworkMode } from '../src/graph/edit.ts';
import {
  createPipelinesController,
  unsavedEdits,
} from '../src/pipelines/controller.ts';
import {
  createStatusController,
  statusKey,
  type StatusController,
} from '../src/status/controller.ts';
import { startAgent, type RunningAgent } from './agent-process.ts';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;

/** How long one wait lasts at most. */
const waitTimeout = 15_000;

/** Longer than the waits of any one case together (at most five). */
const caseTimeout = 90_000;

const dockerScript = `#!/bin/sh
case "$*" in
  info*) echo 29.0 ;;
  'compose version') echo 'Docker Compose version v5.0' ;;
  *' up -d --build')
    echo up >> "$HOME/calls"
    if [ -e "$HOME/build.fail" ]; then
      echo 'the image does not build' >&2
      exit 1
    fi
    echo "$$" > "$HOME/container"
    echo started ;;
  *' down')
    echo down >> "$HOME/calls"
    rm -f "$HOME/container"
    echo removed ;;
  *' logs '*) while [ -e "$HOME/container" ]; do sleep 0.05; done ;;
  *' ps -a --format json')
    if [ -e "$HOME/container" ]; then
      echo '{"Name":"orders-1","State":"running","ExitCode":0}'
    fi ;;
esac
exit 0
`;

interface Setup {
  agent: RunningAgent;
  client: AgentClient;
  location: PipelineLocation;
  home: string;
  /** The pipeline's directory. */
  path: string;
  key: string;
  monitor: ConnectionMonitor;
  deploy: DeployController;
  statuses: StatusController;
}

let setup: Setup | null = null;

beforeAll(async () => {
  const home = await mkdtemp(join(tmpdir(), 'kpv-restart-home-'));
  const project = join(home, 'project');
  const bin = join(home, 'bin');
  await mkdir(project);
  await mkdir(bin);
  const docker = join(bin, 'docker');
  await writeFile(docker, dockerScript);
  await chmod(docker, 0o755);
  await writeFile(join(home, 'calls'), '');
  const agent = await startAgent(() => undefined, {
    PATH: `${bin}:${process.env['PATH'] ?? ''}`,
    HOME: home,
    XDG_CONFIG_HOME: join(home, '.config'),
  });
  const client = createAgentClient(agent.token, {
    origin: agent.origin,
    // The Origin header a browser adds and Node does not.
    fetch: (input, init) =>
      fetch(input, {
        ...init,
        headers: { ...init?.headers, Origin: agent.origin },
      }),
    WebSocket: class {
      constructor(url: string) {
        return new WebSocket(url, {
          headers: { Origin: agent.origin },
        } as unknown as string[]);
      }
    } as unknown as new (url: string) => WebSocket,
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
  const location: PipelineLocation =
    directory === undefined ? { root } : { root, directory };
  const pipelineId = pipelineSchema.parse(created.value.pipeline).id;
  const monitor = createConnectionMonitor(client);
  const deploy = createDeployController(client, location, monitor, pipelineId);
  const statuses = createStatusController(client, monitor);
  statuses.setTargets([{ location, pipelineId, duplicate: false }]);
  monitor.subscribe(() => {
    const online = monitor.current().status === 'connected';
    deploy.setOnline(online);
    statuses.setOnline(online);
  });
  const key = statusKey(location, pipelineId);
  setup = {
    agent,
    client,
    location,
    home,
    path,
    key,
    monitor,
    deploy,
    statuses,
  };
  monitor.start();
  await waitFor('the first status', runtime, (now) => now !== null);
}, startTimeout);

afterAll(async () => {
  if (setup === null) return;
  setup.deploy.dispose();
  setup.statuses.setTargets([]);
  setup.monitor.stop();
  await setup.agent.stop();
  await rm(setup.home, { recursive: true, force: true });
});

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

const status = () => setup!.statuses.current().get(setup!.key) ?? null;

/** The runtime state the page shows, or null while it knows none. */
const runtime = () => {
  const view = status();
  return view?.kind === 'known' ? view.status.state : null;
};

const stateIs = (state: string) =>
  waitFor(`the status ${state}`, runtime, (now) => now === state);

/** What stands for the container: its id, or null when there is none. */
const container = () =>
  readFile(join(setup!.home, 'container'), 'utf8').catch(() => null);

/** The compose downs and ups that ran since the last call of this. */
const calls = async () => {
  const file = join(setup!.home, 'calls');
  const text = await readFile(file, 'utf8');
  await writeFile(file, '');
  return text.split('\n').filter((line) => line !== '');
};

/** Runs one operation as its button does, and answers its report. */
const run = async (operation: 'deploy' | 'stop' | 'recreate') => {
  const { deploy } = setup!;
  const before = deploy.current().report;
  deploy[operation]();
  const { report } = await waitFor(
    `the ${operation}'s report`,
    () => deploy.current(),
    (now) => !now.running && now.report !== null && now.report !== before,
  );
  expect(deploy.current().failure).toBeNull();
  expect(deploy.current().problem).toBeNull();
  expect(operationOf(report!)).toBe(operation);
  return report!;
};

const stepsOf = (report: Awaited<ReturnType<typeof run>>) =>
  report.steps.map(({ step, status: state }) => `${step}:${state}`);

// The cases run in order, each on the state the one before left.
describe('Stop and Recreate on a real agent', () => {
  it(
    'stops a pipeline that was never deployed, running no down',
    async () => {
      await stateIs('neverDeployed');
      const report = await run('stop');
      expect(report.problem).toBeUndefined();
      expect(stepsOf(report)).toEqual(['down:ok']);
      expect(await calls()).toEqual([]);
      expect(runtime()).toBe('neverDeployed');
    },
    caseTimeout,
  );

  it(
    'stops a running pipeline, and then offers no stop',
    async () => {
      await run('deploy');
      await stateIs('running');
      expect(restartBlocked('stop', status())).toBeNull();
      expect(restartBlocked('recreate', status())).toBeNull();
      expect(await calls()).toEqual(['up']);

      const report = await run('stop');
      expect(report.problem).toBeUndefined();
      expect(stepsOf(report)).toEqual(['down:ok']);
      expect(await calls()).toEqual(['down']);
      expect(await container()).toBeNull();
      await stateIs('stopped');
      expect(restartBlocked('stop', status())).toBe(deployWords.nothingToStop);
      expect(restartBlocked('recreate', status())).toBe(
        deployWords.onlyRunning,
      );
    },
    caseTimeout,
  );

  it(
    'stops a stopped pipeline again without an error',
    async () => {
      const report = await run('stop');
      expect(report.problem).toBeUndefined();
      expect(stepsOf(report)).toEqual(['down:ok']);
      expect(runtime()).toBe('stopped');
    },
    caseTimeout,
  );

  it(
    'recreates a running pipeline: a down, then an up, and a new container',
    async () => {
      await run('deploy');
      await stateIs('running');
      const old = await container();
      await calls();

      const report = await run('recreate');
      expect(report.problem).toBeUndefined();
      expect(stepsOf(report)).toEqual([
        'prerequisites:ok',
        'validation:ok',
        'environment:ok',
        'generate:ok',
        'down:ok',
        'up:ok',
        'cleanup:skipped',
      ]);
      expect(await calls()).toEqual(['down', 'up']);
      expect(await container()).not.toBeNull();
      expect(await container()).not.toBe(old);
      await stateIs('running');
    },
    caseTimeout,
  );

  it(
    'keeps the old container when a recreate fails before its down, and says so',
    async () => {
      const old = await container();
      const compose = join(setup!.path, 'generated', 'compose.yaml');
      const generated = await readFile(compose);
      await appendFile(compose, '# edited by hand\n');
      const report = await run('recreate');
      expect(report.problem?.kind).toBe('conflicts');
      expect(stepsOf(report)).toContain('down:skipped');
      expect(recreateLeft(report)).toBe(recreateLeftWords.notStopped);
      expect(await calls()).toEqual([]);
      expect(await container()).toBe(old);
      await stateIs('running');
      await writeFile(compose, generated);
    },
    caseTimeout,
  );

  it(
    'ends stopped when the image no longer builds, with the build failure',
    async () => {
      await writeFile(join(setup!.home, 'build.fail'), '');
      const report = await run('recreate');
      expect(report.problem?.kind).toBe('upFailed');
      expect(stepsOf(report).slice(-3)).toEqual([
        'down:ok',
        'up:failed',
        'cleanup:ok',
      ]);
      const up = report.steps.find(({ step }) => step === 'up');
      expect(up?.output).toContain('the image does not build');
      expect(recreateLeft(report)).toBe(recreateLeftWords.gone);
      expect(await container()).toBeNull();
      await stateIs('stopped');
      expect(restartBlocked('recreate', status())).toBe(
        deployWords.onlyRunning,
      );
    },
    caseTimeout,
  );

  // Host networking works only on Linux: elsewhere the agent refuses it.
  it.skipIf(process.platform !== 'linux')(
    'switches the network mode on the next recreate, and reports it',
    async () => {
      await rm(join(setup!.home, 'build.fail'));
      const deployed = await run('deploy');
      expect(deployed.networking).toEqual({ mode: 'docker', translations: [] });
      await stateIs('running');
      await calls();

      const pipelines = createPipelinesController(setup!.client);
      pipelines.setOnline(true);
      pipelines.open(setup!.location);
      await waitFor(
        'the pipeline opened',
        () => pipelines.current(),
        (now) => now.opening === null && !now.loading,
      );
      const opened = pipelines.current().opened;
      expect(opened).not.toBeNull();
      const switched = setNetworkMode(opened!.pipeline, 'host');
      expect(switched.ok).toBe(true);
      pipelines.save(switched.pipeline);
      await waitFor(
        'the save',
        () => pipelines.current(),
        (now) => !now.saving,
      );
      expect(pipelines.current().saveFailure).toBeNull();
      expect(unsavedEdits(pipelines.current(), switched.pipeline)).toBe(false);
      // A save runs nothing, and the last run stays what it was.
      expect(await calls()).toEqual([]);
      expect(setup!.deploy.current().report?.networking).toEqual({
        mode: 'docker',
        translations: [],
      });

      const report = await run('recreate');
      expect(report.problem).toBeUndefined();
      expect(report.networking).toEqual({ mode: 'host', translations: [] });
      expect(await calls()).toEqual(['down', 'up']);
      const compose = await readFile(
        join(setup!.path, 'generated', 'compose.yaml'),
        'utf8',
      );
      expect(compose).toContain('network_mode: host');
    },
    caseTimeout,
  );
});
