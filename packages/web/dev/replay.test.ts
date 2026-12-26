// The replay stage inspector against a real agent (#30): the page's own typed
// client, its createReplayAgent and createReplayController, the real agent
// built from this checkout, and a real pipeline on disk whose custom code is
// real Python run by the agent. What it holds is what no stand-in can: the
// stages, statuses and reasons the agent's engine actually records for a
// filter, a transform, Python that raises, sleeps past its timeoutMs or
// leaves a field out, and a validate step that drops; that one run sends
// exactly the three requests the page means to send and writes nothing into
// the project; that a replay reads pipeline.yaml, the code and the set as
// they are saved on disk; that keys and headers are shown only when the
// messages file did not change around the run, here changed by the
// pipeline's own code while it ran; and that a set deleted on disk is the
// agent's notFound, after which the page reads the list again.
//
// The agent is started as dev/messages.test.ts starts it: a scratch HOME and
// XDG_CONFIG_HOME, the project inside that home, and only the Origin header a
// browser would add put on the client's fetch. The fetch wrapper also records
// each request's method and path, never its query, headers or the token.

import { createHash } from 'node:crypto';
import {
  mkdir,
  mkdtemp,
  readFile,
  readdir,
  rm,
  writeFile,
} from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import type { PipelineLocation, ReplayStage, StoredMessage } from '@kpv/schema';

import { createAgentClient } from '../src/api/client.ts';
import { createReplayAgent } from '../src/replay/agent.ts';
import {
  createReplayController,
  type ReplayController,
  type ReplayState,
} from '../src/replay/controller.ts';
import { replayErrorWords } from '../src/replay/words.ts';
import { startAgent, type RunningAgent } from './agent-process.ts';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;
/** One case: a run of five messages, one of which sleeps to its timeout. */
const caseTimeout = 60_000;

const pipelineYaml = `id: orders
language: python
source:
  id: source
  type: kafkaSource
  topic: orders.in
  messageFormat: json
destination:
  id: destination
  type: kafkaDestination
  topic: orders.out
  messageFormat: json
runtimeConfiguration:
  networkMode: docker
processingSteps:
  - id: paid-only
    type: filter
    configuration:
      expression: status == 'paid'
  - id: total
    type: transform
    configuration:
      mappings:
        - targetField: total
          expression: price * quantity
  - id: enrich
    type: customCode
    configuration:
      entrypoint: Enrich
      timeoutMs: 500
    customCode:
      path: src/enrich.py
  - id: check
    type: validate
    configuration:
      rules:
        - field: region
          required: true
      onInvalid: drop
`;

/** The step's code, setting region to the given value. */
const enrichPy = (region: string) => `import time


def Enrich(message):
    kind = message.value.get("id")
    if kind == "raises":
        raise ValueError("raised on purpose")
    if kind == "sleeps":
        time.sleep(30)
    if kind == "touches":
        with open("kpv-messages.json", "a") as messages:
            messages.write("\\n")
    if kind != "noregion":
        message.value["region"] = "${region}"
    return message
`;

const message = (
  id: string,
  status: string,
  headers: StoredMessage['headers'] = [],
): StoredMessage => ({
  key: `key-${id}`,
  value: JSON.stringify({ id, status, price: 3, quantity: 4 }),
  valueType: 'json',
  headers,
});

const walk: StoredMessage[] = [
  message('passes', 'paid', [
    { name: 'trace', value: 'first' },
    { name: 'trace', value: 'second' },
  ]),
  message('notpaid', 'refunded'),
  message('raises', 'paid', [{ name: 'empty', value: '' }]),
  message('sleeps', 'paid'),
  message('noregion', 'paid'),
];

const messagesFile = (sets: Record<string, StoredMessage[]>) =>
  `${JSON.stringify(
    {
      version: 1,
      sets: Object.entries(sets).map(([name, messages]) => ({
        name,
        messages,
      })),
    },
    null,
    2,
  )}\n`;

const allSets = {
  walk,
  touches: [message('touches', 'paid')],
  doomed: [message('passes', 'paid')],
};

/** Every file under a directory, by relative path, with its exact bytes. */
async function snapshot(root: string): Promise<Record<string, string>> {
  const out: Record<string, string> = {};
  const visit = async (relative: string) => {
    const entries = await readdir(join(root, relative), {
      withFileTypes: true,
    });
    for (const entry of entries.sort((a, b) => a.name.localeCompare(b.name))) {
      const path = relative === '' ? entry.name : `${relative}/${entry.name}`;
      if (entry.isDirectory()) {
        out[`${path}/`] = 'directory';
        await visit(path);
        continue;
      }
      if (!entry.isFile()) {
        out[path] = 'not a regular file';
        continue;
      }
      const bytes = await readFile(join(root, path));
      out[path] =
        `${bytes.length}:${createHash('sha256').update(bytes).digest('hex')}`;
    }
  };
  await visit('');
  return out;
}

interface Request {
  method: string;
  path: string;
}

interface Setup {
  agent: RunningAgent;
  home: string;
  project: string;
  /** The pipeline's directory on disk. */
  directory: string;
  location: PipelineLocation;
  requests: Request[];
  controller: ReplayController;
}

let setup: Setup | null = null;

beforeAll(async () => {
  const home = await mkdtemp(join(tmpdir(), 'kpv-replay-home-'));
  const project = join(home, 'project');
  const directory = join(project, 'orders');
  await mkdir(join(directory, 'src'), { recursive: true });
  await writeFile(join(directory, 'pipeline.yaml'), pipelineYaml);
  await writeFile(join(directory, 'src', 'enrich.py'), enrichPy('eu'));
  await writeFile(join(directory, 'kpv-messages.json'), messagesFile(allSets));
  const agent = await startAgent(() => undefined, {
    PATH: process.env['PATH'] ?? '',
    HOME: home,
    XDG_CONFIG_HOME: join(home, '.config'),
  });
  const requests: Request[] = [];
  const client = createAgentClient(agent.token, {
    origin: agent.origin,
    fetch: (input, init) => {
      const url = new URL(
        typeof input === 'string' || input instanceof URL ? input : input.url,
      );
      requests.push({ method: init?.method ?? 'GET', path: url.pathname });
      return fetch(input, {
        ...init,
        headers: { ...init?.headers, Origin: agent.origin },
      });
    },
    WebSocket: class {
      constructor() {
        throw new Error('this test opens no channel');
      }
    } as unknown as new (url: string) => WebSocket,
  });
  const authorized = await client.authorizeRoot(project);
  if (authorized.kind !== 'ok') throw new Error('the root was not authorized');
  const location = { root: authorized.value.path, directory: 'orders' };
  setup = {
    agent,
    home,
    project,
    directory,
    location,
    requests,
    controller: createReplayController(createReplayAgent(client, location)),
  };
}, startTimeout);

afterAll(async () => {
  if (setup === null) return;
  await setup.agent.stop();
  await rm(setup.home, { recursive: true, force: true });
});

/** Waits until the condition holds, failing with what it waited for. */
const until = async (
  what: string,
  condition: (state: ReplayState) => boolean,
  deadline = 45_000,
) => {
  const { controller } = setup!;
  const end = Date.now() + deadline;
  while (!condition(controller.current())) {
    if (Date.now() > end) throw new Error(`timed out waiting: ${what}`);
    await new Promise((resolve) => setTimeout(resolve, 10));
  }
};

/** Presses Run and waits for its answer. */
const run = async () => {
  const { controller } = setup!;
  expect(controller.current().runUnavailable).toBeNull();
  controller.run();
  expect(controller.current().running).toBe(true);
  await until('the run to answer', (state) => !state.running);
};

/** A stage's status and reason, as one word list. */
const summary = (stage: ReplayStage): string =>
  [
    stage.stepId,
    stage.status,
    stage.errorKind,
    stage.notRunReason,
    stage.validationAction,
  ]
    .filter((part) => part !== undefined)
    .join('/');

const requestsSince = (from: number) =>
  setup!.requests.slice(from).map(({ method, path }) => `${method} ${path}`);

const runRequests = [
  'GET /api/pipelines/messages/set',
  'POST /api/pipelines/replay',
  'GET /api/pipelines/messages',
];

// The cases run in order, on one controller, each on what the one before left.
describe('replaying saved message sets through a real agent', () => {
  it(
    'sends nothing until Run, then three requests, and shows every stage the engine recorded',
    async () => {
      const { controller, requests } = setup!;
      const opened = requests.length;
      controller.setOnline(true);
      controller.show();
      await until('the sets to be read', (state) => state.sets !== null);
      expect(controller.current().sets).toEqual([
        { name: 'walk', count: 5 },
        { name: 'touches', count: 1 },
        { name: 'doomed', count: 1 },
      ]);
      controller.chooseSet('walk');
      expect(controller.current().setName).toBe('walk');
      expect(requestsSince(opened)).toEqual(['GET /api/pipelines/messages']);

      const from = requests.length;
      await run();
      expect(requestsSince(from)).toEqual(runRequests);

      const state = controller.current();
      expect(state.failure).toBeNull();
      expect(state.resultSet).toBe('walk');
      const messages = state.result?.messages ?? [];
      expect(
        messages.map((entry) => [
          entry.index,
          entry.outcome,
          entry.stages.map(summary),
        ]),
      ).toEqual([
        [0, 'ok', ['paid-only/ok', 'total/ok', 'enrich/ok', 'check/ok']],
        [1, 'filtered', ['paid-only/filtered']],
        [
          2,
          'error',
          [
            'paid-only/ok',
            'total/ok',
            'enrich/error/raised',
            'check/notRun/upstreamError',
          ],
        ],
        [
          3,
          'timeout',
          [
            'paid-only/ok',
            'total/ok',
            'enrich/timeout',
            'check/notRun/upstreamTimeout',
          ],
        ],
        [
          4,
          'filtered',
          ['paid-only/ok', 'total/ok', 'enrich/ok', 'check/ok/drop'],
        ],
      ]);

      const total = messages[0]?.stages[1];
      expect(total?.input).toEqual({
        format: 'json',
        json: { id: 'passes', status: 'paid', price: 3, quantity: 4 },
      });
      expect(total?.output).toEqual({
        format: 'json',
        json: {
          id: 'passes',
          status: 'paid',
          price: 3,
          quantity: 4,
          total: 12,
        },
      });
      expect(messages[0]?.output).toEqual({
        format: 'json',
        json: {
          id: 'passes',
          status: 'paid',
          price: 3,
          quantity: 4,
          total: 12,
          region: 'eu',
        },
      });
      expect(state.inputsForResult).toStrictEqual(walk);
    },
    caseTimeout,
  );

  it(
    'wrote nothing into the project: every file keeps its bytes across a run',
    async () => {
      const { controller, project } = setup!;
      const before = await snapshot(project);
      await run();
      expect(controller.current().failure).toBeNull();
      expect(controller.current().result?.messages).toHaveLength(5);
      expect(await snapshot(project)).toEqual(before);
    },
    caseTimeout,
  );

  it(
    'reads the files as they are saved: changed code on disk is what runs',
    async () => {
      const { controller, directory } = setup!;
      await writeFile(join(directory, 'src', 'enrich.py'), enrichPy('us'));
      await run();
      const state = controller.current();
      expect(state.failure).toBeNull();
      expect(state.result?.messages[0]?.output).toMatchObject({
        json: { id: 'passes', region: 'us' },
      });
      expect(state.inputsForResult).toStrictEqual(walk);
    },
    caseTimeout,
  );

  it(
    'shows no keys or headers when the messages file changed around the run',
    async () => {
      const { controller, directory } = setup!;
      const file = join(directory, 'kpv-messages.json');
      const saved = await readFile(file);
      try {
        controller.chooseSet('touches');
        expect(controller.current().setName).toBe('touches');
        await run();
        const state = controller.current();
        expect(state.failure).toBeNull();
        expect(state.resultSet).toBe('touches');
        expect(
          state.result?.messages.map((entry) => [
            entry.outcome,
            entry.stages.map(summary),
          ]),
        ).toEqual([
          ['ok', ['paid-only/ok', 'total/ok', 'enrich/ok', 'check/ok']],
        ]);
        // The pipeline's own code changed the file while the replay ran.
        expect((await readFile(file)).equals(saved)).toBe(false);
        expect(state.inputsForResult).toBeNull();
      } finally {
        await writeFile(file, saved);
      }
    },
    caseTimeout,
  );

  it(
    'keeps the last result when the chosen set was deleted on disk, and reads the list again',
    async () => {
      const { controller, directory, requests } = setup!;
      controller.chooseSet('doomed');
      expect(controller.current().setName).toBe('doomed');
      const last = controller.current().result;
      expect(last).not.toBeNull();
      await writeFile(
        join(directory, 'kpv-messages.json'),
        messagesFile({ walk: allSets.walk, touches: allSets.touches }),
      );

      const from = requests.length;
      await run();
      await until(
        'the list to be read again',
        (state) => state.sets?.length === 2,
      );
      expect(requestsSince(from)).toEqual(runRequests);
      const state = controller.current();
      expect(state.failure?.startsWith(`${replayErrorWords.notFound} `)).toBe(
        true,
      );
      expect(state.result).toBe(last);
      expect(state.resultSet).toBe('touches');
      expect(state.setName).toBeNull();
      expect(state.sets?.map((set) => set.name)).toEqual(['walk', 'touches']);
    },
    caseTimeout,
  );
});
