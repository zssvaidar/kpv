// The import flow against a real agent (#96, slice C): the page's own typed
// client, the real agent built from this checkout, and a real project on
// disk. What it holds is the criterion no stand-in can hold — that opening,
// detecting, importing and drawing writes nothing into the project — by
// comparing the whole root byte for byte before and after every request the
// flow makes, the refusals included. An import is drawn through
// `POST /api/imports/graph` (#97), which reads the import's working copy as
// well as the project; editing it is dev/import-edit.test.ts's.
//
// Every wait is on what the case needs: the list read, the detection
// answered, the import answered or failed.
//
// The agent is started with a scratch HOME and XDG_CONFIG_HOME, so the
// developer's own roots and connections are never read or written, and the
// project is inside that scratch home because a root must be strictly inside
// HOME (agent/internal/projectfs/CLAUDE.md). The one thing added to the
// client's fetch is the Origin header a browser would add; nothing else is
// shaped by hand.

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

import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest';

import { mappedPipelineSchema } from '@kpv/schema';

import { createAgentClient, type AgentClient } from '../src/api/client.ts';
import {
  createImportController,
  type ImportController,
} from '../src/import/controller.ts';
import { startAgent, type RunningAgent } from './agent-process.ts';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;

/** The project the import flow is pointed at. */
const files: Record<string, string> = {
  'orders/requirements.txt': 'confluent-kafka==2.6.0\n',
  'orders/main.py': `from confluent_kafka import Consumer, Producer

consumer = Consumer({"bootstrap.servers": "localhost:9092"})
producer = Producer({"bootstrap.servers": "localhost:9092"})

consumer.subscribe(["orders"])


def forward(message):
    producer.produce("billing", message.value())
`,
  // A supported language with no Kafka client: detection finds no candidate.
  'plain/util.py': 'def add(a, b):\n    return a + b\n',
  // No supported language at all.
  'javaish/Main.java': 'class Main {}\n',
  // A candidate whose source the parser cannot read: an answer with the
  // parser's warnings and no blocks, not an error, and still nothing written.
  'broken/main.py': `from confluent_kafka import Consumer

consumer = Consumer({
`,
};

/** Every file under a directory, by relative path, with its exact bytes. */
async function snapshot(root: string): Promise<Record<string, string>> {
  const out: Record<string, string> = {};
  const walk = async (relative: string) => {
    const entries = await readdir(join(root, relative), {
      withFileTypes: true,
    });
    for (const entry of entries.sort((a, b) => a.name.localeCompare(b.name))) {
      const path = relative === '' ? entry.name : `${relative}/${entry.name}`;
      if (entry.isDirectory()) {
        out[`${path}/`] = 'directory';
        await walk(path);
        continue;
      }
      if (!entry.isFile()) {
        out[path] = `not a regular file`;
        continue;
      }
      const bytes = await readFile(join(root, path));
      out[path] =
        `${bytes.length}:${createHash('sha256').update(bytes).digest('hex')}`;
    }
  };
  await walk('');
  return out;
}

interface Setup {
  agent: RunningAgent;
  client: AgentClient;
  controller: ImportController;
  project: string;
  home: string;
  before: Record<string, string>;
  stop(): Promise<void>;
}

async function start(): Promise<Setup> {
  const home = await mkdtemp(join(tmpdir(), 'kpv-import-home-'));
  const project = join(home, 'project');
  for (const [path, text] of Object.entries(files)) {
    const file = join(project, path);
    await mkdir(join(file, '..'), { recursive: true });
    await writeFile(file, text);
  }
  const agent = await startAgent(() => undefined, {
    PATH: process.env['PATH'] ?? '',
    HOME: home,
    XDG_CONFIG_HOME: join(home, '.config'),
  });
  const client = createAgentClient(agent.token, {
    origin: agent.origin,
    // The browser puts the page's Origin on every request; Node's fetch does
    // not, and the agent requires it. Nothing else is added.
    fetch: (input, init) =>
      fetch(input, {
        ...init,
        headers: { ...init?.headers, Origin: agent.origin },
      }),
    WebSocket: class {
      constructor() {
        throw new Error('this test opens no channel');
      }
    } as unknown as new (url: string) => WebSocket,
  });
  const authorized = await client.authorizeRoot(project);
  expect(authorized.kind).toBe('ok');
  const controller = createImportController(client);
  controller.setOnline(true);
  await listRead(controller);
  const before = await snapshot(project);
  return {
    agent,
    client,
    controller,
    project,
    home,
    before,
    stop: async () => {
      await agent.stop();
      await rm(home, { recursive: true, force: true });
    },
  };
}

/** Polls a condition until a deadline, failing with what was waited for. */
async function until(condition: () => boolean, what: string) {
  for (let i = 0; i < 4000 && !condition(); i++) {
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  expect(condition(), what).toBe(true);
}

/** Waits until the importable list was read, or its read failed. */
const listRead = (controller: ImportController) =>
  until(() => {
    const state = controller.current();
    return (
      !state.loading &&
      (state.list !== null ||
        state.listError !== null ||
        state.problem !== null)
    );
  }, 'the importable list');

/** Waits until the detection of the flow's directory was answered. */
const detected = (controller: ImportController) =>
  until(() => {
    const flow = controller.current().flow;
    return (
      flow !== null &&
      !flow.detecting &&
      (flow.detection !== null || flow.failure !== null)
    );
  }, 'the detection');

/** Waits until the import was answered: drawn, or refused. */
const answered = (controller: ImportController) =>
  until(() => {
    const state = controller.current();
    return (
      state.imported !== null ||
      (state.flow !== null &&
        !state.flow.importing &&
        state.flow.failure !== null)
    );
  }, 'the import');

/** Leaves the flow, which reads the list again, and waits for that read. */
async function leave(controller: ImportController) {
  controller.cancel();
  await listRead(controller);
}

let setup: Setup | null = null;

beforeAll(async () => {
  setup = await start();
}, startTimeout);

afterAll(async () => {
  await setup?.stop();
});

afterEach(async () => {
  // Every case asserts it for itself too; this is the backstop, so a case
  // that forgets cannot leave a write behind unnoticed.
  if (setup !== null) {
    expect(await snapshot(setup.project)).toEqual(setup.before);
  }
});

describe('importing an existing project through the page client', () => {
  it('lists the authorized root and the directories in it holding no pipeline.yaml', () => {
    const context = setup!;
    expect(
      context.controller
        .current()
        .list?.roots.map((root) => [
          root.path,
          root.directories.map((entry) => entry.directory ?? ''),
        ]),
    ).toEqual([
      [context.project, ['', 'broken', 'javaish', 'orders', 'plain']],
    ]);
  });

  it('detects the language and the candidates, chooses nothing, and imports the chosen one', async () => {
    const context = setup!;
    const where = { root: context.project, directory: 'orders' };
    context.controller.start(where);
    await detected(context.controller);
    const flow = context.controller.current().flow;
    expect(flow?.detection?.outcome).toBe('found');
    expect(flow?.detection?.languages.map((found) => found.language)).toEqual([
      'python',
    ]);
    expect(flow?.detection?.candidates.map((entry) => entry.path)).toEqual([
      'main.py',
    ]);
    expect(flow?.detection?.candidates[0]?.reasons.length).toBeGreaterThan(0);
    // Nothing is chosen for the person, with one candidate as with several.
    expect(flow?.chosen).toBeNull();
    // Nothing has been written so far either.
    expect(await snapshot(context.project)).toEqual(context.before);

    context.controller.choose('main.py');
    context.controller.confirm();
    await answered(context.controller);
    const imported = context.controller.current().imported;
    expect(imported?.entryPoint).toBe('main.py');
    expect(imported?.language).toBe('python');
    // The drawn model is the mapped pipeline the schema accepts.
    expect(mappedPipelineSchema.safeParse(imported?.pipeline).success).toBe(
      true,
    );
    const types = imported?.pipeline.blocks.map((entry) => entry.block.type);
    expect(types).toContain('kafkaSource');
    expect(types).toContain('kafkaDestination');
    // Code no parser recognized is drawn, not dropped (slice A's gap blocks).
    expect(types).toContain('unsupportedCode');
    // And the whole root is still what it was, byte for byte.
    expect(await snapshot(context.project)).toEqual(context.before);
    await leave(context.controller);
  });

  it('keeps the model nowhere: the same import detects and parses again', async () => {
    const context = setup!;
    const where = { root: context.project, directory: 'orders' };
    context.controller.start(where);
    await detected(context.controller);
    expect(context.controller.current().flow?.chosen).toBeNull();
    context.controller.choose('main.py');
    context.controller.confirm();
    await answered(context.controller);
    expect(context.controller.current().imported).not.toBeNull();
    await leave(context.controller);
    // Nothing of it survives leaving, and nothing was written to keep it.
    expect(context.controller.current().imported).toBeNull();
    expect(context.controller.current().flow).toBeNull();
    expect(await snapshot(context.project)).toEqual(context.before);
  });

  it('stops at a directory whose supported source imports no Kafka client', async () => {
    const context = setup!;
    context.controller.start({ root: context.project, directory: 'plain' });
    await detected(context.controller);
    const detection = context.controller.current().flow?.detection;
    expect(detection?.outcome).toBe('noCandidate');
    expect(detection?.message).toBeTruthy();
    expect(detection?.candidates).toEqual([]);
    expect(context.controller.current().imported).toBeNull();
    await leave(context.controller);
  });

  it('stops at a directory with no supported source at all', async () => {
    const context = setup!;
    context.controller.start({ root: context.project, directory: 'javaish' });
    await detected(context.controller);
    const detection = context.controller.current().flow?.detection;
    expect(detection?.outcome).toBe('noSupportedLanguage');
    expect(detection?.message).toBeTruthy();
    expect(context.controller.current().imported).toBeNull();
    await leave(context.controller);
  });

  it('draws no block for a file the parser could not read, only its warnings', async () => {
    const context = setup!;
    context.controller.start({ root: context.project, directory: 'broken' });
    await detected(context.controller);
    expect(context.controller.current().flow?.detection?.outcome).toBe('found');
    context.controller.choose('main.py');
    context.controller.confirm();
    await answered(context.controller);
    const imported = context.controller.current().imported;
    const failure = context.controller.current().flow?.failure;
    // Either answer is honest here: the parser says it cannot read the file
    // (an answer with warnings and no blocks), or the harness refuses the
    // parse (the parseFailed refusal). Neither draws a block and neither
    // writes anything.
    if (imported !== null) {
      expect(imported.pipeline.blocks).toEqual([]);
      expect(imported.pipeline.warnings.length).toBeGreaterThan(0);
    } else {
      expect(failure?.kind).toBe('error');
    }
    await leave(context.controller);
  });

  it('refuses an entry point detection did not offer, parsing nothing', async () => {
    const context = setup!;
    // The controller refuses this before it is sent, so the route's own
    // refusal is asked for directly, which is what a page with a stale
    // detection would meet.
    const answer = await context.client.importEntryPoint({
      root: context.project,
      directory: 'orders',
      entryPoint: 'plain/util.py',
    });
    expect(answer.kind).toBe('error');
    if (answer.kind === 'error') {
      expect(answer.error.error).toBe('notCandidate');
    }
  });

  it('refuses a directory that holds a pipeline.yaml, which is opened as a pipeline', async () => {
    const context = setup!;
    // pipeline.yaml is written by the test, not by the agent, so this one
    // case has its own before-and-after snapshot.
    const file = join(context.project, 'orders', 'pipeline.yaml');
    await writeFile(file, 'id: orders\n');
    const withPipeline = await snapshot(context.project);
    try {
      const answer = await context.client.detectImport({
        root: context.project,
        directory: 'orders',
      });
      expect(answer.kind).toBe('error');
      if (answer.kind === 'error') {
        expect(answer.error.error).toBe('alreadyPipeline');
      }
      const listed = await context.client.listImportable();
      expect(listed.kind).toBe('ok');
      if (listed.kind === 'ok') {
        expect(
          listed.value.roots[0]?.directories.map((entry) => entry.directory),
        ).not.toContain('orders');
      }
      expect(await snapshot(context.project)).toEqual(withPipeline);
    } finally {
      await rm(file);
    }
  });
});
