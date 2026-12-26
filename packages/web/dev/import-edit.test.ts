// Editing an imported pipeline against a real agent (#97): the page's own
// typed client, import controller and editing object (with the review and
// conflicts controllers it owns), the real agent built from this checkout,
// and a real Go project whose source the agent parses in process, so no
// python3 or node is needed. What it holds is what no stand-in can: the
// settings the page builds are the ones the agent accepts, each edit is
// staged one on top of the other, a second import shows the staged graph,
// a stale editor is told the text moved, an apply writes exactly the staged
// text, a change outside the tool is a conflict resolved either way, and a
// discard leaves the project as it was.
//
// The agent is started as dev/conflicts.test.ts starts it: a scratch HOME and
// XDG_CONFIG_HOME, the project inside that home, and only the Origin header a
// browser would add put on the client's fetch. After every request every
// file in the project is compared with what the test last wrote there: only
// an apply may change main.go, and then only to exactly the expected text.
// Every wait is on a condition, never on a fixed time.

import { createHash } from 'node:crypto';
import {
  mkdir,
  mkdtemp,
  readdir,
  readFile,
  rm,
  writeFile,
} from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, relative } from 'node:path';

import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest';

import type {
  ConflictReport,
  ImportGraph,
  PipelineLocation,
} from '@kpv/schema';

import { createAgentClient, type AgentClient } from '../src/api/client.ts';
import { conflictsEntry } from '../src/conflicts/controls.ts';
import {
  createImportController,
  type ImportedPipeline,
} from '../src/import/controller.ts';
import {
  createImportEditing,
  type ImportEditing,
} from '../src/import/editing.ts';
import { startAgent, type RunningAgent } from './agent-process.ts';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;

/** The importable directory, inside the authorized root. */
const directory = 'orders';
const entryPoint = 'main.go';

const goMod = `module example.com/orders

go 1.22

require github.com/twmb/franz-go v1.18.0
`;

// The Go source of agent/internal/importedit/importedit_test.go's goApp: one
// consumer, two produces, and a helper the parser cannot read.
const helper = 'func helper() string { return "not a stage" }';
const goApp = `package main

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

${helper}

func main() {
	ctx := context.Background()
	client, err := kgo.NewClient(kgo.SeedBrokers("localhost:9092"), kgo.ConsumeTopics("orders"), kgo.ConsumerGroup("kpv"))
	if err != nil {
		panic(err)
	}
	defer client.Close()
	for {
		fetches := client.PollFetches(ctx)
		fetches.EachRecord(func(record *kgo.Record) {
			client.Produce(ctx, &kgo.Record{Topic: "paid", Value: record.Value}, nil)
			client.Produce(ctx, &kgo.Record{Topic: "late", Value: record.Value}, nil)
		})
	}
}
`;

/** One produce statement's line, as the Go test writes it. */
const line = (topic: string) =>
  `\t\t\tclient.Produce(ctx, &kgo.Record{Topic: "${topic}", Value: record.Value}, nil)\n`;

/** One replacement that must find its text exactly once. */
function replaced(text: string, from: string, to: string): string {
  expect(text.split(from)).toHaveLength(2);
  return text.replace(from, to);
}

const digest = (text: string) =>
  createHash('sha256').update(text, 'utf8').digest('hex');

interface Setup {
  agent: RunningAgent;
  client: AgentClient;
  home: string;
  /** The authorized root. */
  project: string;
  location: PipelineLocation;
}

let setup: Setup | null = null;

/** Each project file by its path in the project, as the test last wrote it. */
let expected = new Map<string, Buffer>();
/** The one write the next request may make: a path and its exact bytes. */
let allowed: { path: string; bytes: Buffer; written: boolean } | null = null;
/** Every difference a comparison found, said by path. */
const differences: string[] = [];

async function projectFiles(dir: string, into = new Map<string, Buffer>()) {
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) await projectFiles(path, into);
    else into.set(relative(setup!.project, path), await readFile(path));
  }
  return into;
}

/** Compares the project with `expected`, after a request was answered. */
async function compareProject() {
  const now = await projectFiles(setup!.project);
  for (const path of new Set([...expected.keys(), ...now.keys()])) {
    const want = expected.get(path);
    const have = now.get(path);
    if (want !== undefined && have !== undefined && want.equals(have)) {
      continue;
    }
    if (
      allowed?.path === path &&
      have !== undefined &&
      have.equals(allowed.bytes)
    ) {
      allowed.written = true;
      expected.set(path, have);
      continue;
    }
    differences.push(
      want === undefined
        ? `${path} added`
        : have === undefined
          ? `${path} removed`
          : `${path} changed`,
    );
  }
}

const mainPath = join(directory, entryPoint);

/** The test's own write into the project, which becomes what is expected. */
async function write(path: string, text: string) {
  const bytes = Buffer.from(text, 'utf8');
  const full = join(setup!.project, path);
  await mkdir(join(full, '..'), { recursive: true });
  await writeFile(full, bytes);
  expected.set(path, bytes);
}

/** main.go as the project holds it now. */
const projectText = async () =>
  (await readFile(join(setup!.project, mainPath))).toString('utf8');

/** Polls a condition until a deadline, as conflicts.test.ts's `until` does. */
async function until(condition: () => boolean, what: string) {
  for (let i = 0; i < 4000 && !condition(); i++) {
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  expect(condition(), what).toBe(true);
}

/** Waits until neither the editing object nor its controllers is busy. */
const idle = (editing: ImportEditing) =>
  until(() => {
    const state = editing.current();
    const review = editing.review.current();
    const conflicts = editing.conflicts.current();
    return (
      state.busy === null &&
      !state.reading &&
      !review.loading &&
      review.busy === null &&
      !conflicts.loading &&
      conflicts.busy === null
    );
  }, 'the edit, the review and the conflicts to be answered');

/** Imports the entry point through the page's own import controller. */
async function imported(): Promise<ImportedPipeline> {
  const controller = createImportController(setup!.client);
  controller.setOnline(true);
  await until(
    () => !controller.current().loading && controller.current().list !== null,
    'the importable list',
  );
  controller.start(setup!.location);
  await until(() => {
    const flow = controller.current().flow;
    return flow !== null && !flow.detecting && flow.detection !== null;
  }, 'the detection');
  controller.choose(entryPoint);
  controller.confirm();
  await until(() => {
    const state = controller.current();
    return (
      state.imported !== null ||
      (state.flow !== null &&
        !state.flow.importing &&
        state.flow.failure !== null)
    );
  }, 'the graph');
  const drawn = controller.current().imported;
  expect(controller.current().flow?.failure ?? null).toBeNull();
  if (drawn === null) throw new Error('nothing was drawn');
  return drawn;
}

/** An editing object for a drawn import, online, its first reads answered. */
async function editingOf(drawn: ImportedPipeline): Promise<ImportEditing> {
  const editing = createImportEditing(setup!.client, drawn);
  editing.setOnline(true);
  await idle(editing);
  return editing;
}

/** Selects a block, types its topic and stages it. */
async function changeTopic(
  editing: ImportEditing,
  blockId: string,
  topic: string,
) {
  editing.select(blockId);
  expect(editing.current().selected).toBe(blockId);
  editing.typeTopic(topic);
  editing.changeTopic();
  expect(editing.current().busy).toBe('edit');
  await idle(editing);
}

/** The topics of the drawn pipeline's Kafka blocks, by block id. */
const topics = (graph: { pipeline: ImportedPipeline['pipeline'] }) =>
  graph.pipeline.blocks.flatMap((entry) =>
    entry.block.type === 'kafkaSource' ||
    entry.block.type === 'kafkaDestination'
      ? [[entry.block.id, entry.block.topic]]
      : [],
  );

/** The staged text of main.go, as the review drew it; null for none. */
const stagedText = (editing: ImportEditing): string | null => {
  const files = editing.review.current().review?.files ?? [];
  expect(files.length).toBeLessThanOrEqual(1);
  return files[0]?.stagedText ?? null;
};

const conflictOf = (report: ConflictReport | null) =>
  report?.files
    .flatMap((file) => file.findings)
    .find((finding) => finding.outcome === 'conflict');

/** Applies what the review shows, letting main.go become exactly `text`. */
async function apply(editing: ImportEditing, text: string) {
  allowed = {
    path: mainPath,
    bytes: Buffer.from(text, 'utf8'),
    written: false,
  };
  editing.review.apply();
  expect(editing.review.current().busy).toBe('apply');
  await idle(editing);
  expect(editing.review.current().failure).toBeNull();
  expect(allowed.written).toBe(true);
  allowed = null;
  expect(await projectText()).toBe(text);
}

beforeAll(async () => {
  const home = await mkdtemp(join(tmpdir(), 'kpv-import-edit-home-'));
  const root = join(home, 'project');
  await mkdir(join(root, directory), { recursive: true });
  await writeFile(join(root, directory, 'go.mod'), goMod);
  await writeFile(join(root, mainPath), goApp);
  const agent = await startAgent(() => undefined, {
    PATH: process.env['PATH'] ?? '',
    HOME: home,
    XDG_CONFIG_HOME: join(home, '.config'),
  });
  const client = createAgentClient(agent.token, {
    origin: agent.origin,
    fetch: async (input, init) => {
      const response = await fetch(input, {
        ...init,
        headers: { ...init?.headers, Origin: agent.origin },
      });
      if (setup !== null) await compareProject();
      return response;
    },
    WebSocket: class {
      constructor() {
        throw new Error('this test opens no channel');
      }
    } as unknown as new (url: string) => WebSocket,
  });
  const authorized = await client.authorizeRoot(root);
  if (authorized.kind !== 'ok') throw new Error('the root was not authorized');
  const project = authorized.value.path;
  setup = {
    agent,
    client,
    home,
    project,
    location: { root: project, directory },
  };
  expected = await projectFiles(project);
}, startTimeout);

afterAll(async () => {
  if (setup === null) return;
  await setup.agent.stop();
  await rm(setup.home, { recursive: true, force: true });
});

afterEach(() => {
  expect(differences).toEqual([]);
  expect(allowed).toBeNull();
});

let editing: ImportEditing;
let second: ImportEditing;
/** What the import's working copy should stage for main.go. */
let staged = goApp;

// The cases run in order, each on what the one before left.
describe('editing an imported Go project through the page', () => {
  it('draws the import from the project, with nothing staged and no conflict', async () => {
    const drawn = await imported();
    expect(drawn.graph.staged).toBe('none');
    expect(drawn.graph.sha256).toBe(digest(goApp));
    expect(topics(drawn)).toEqual([
      ['kafkaSource-1', 'orders'],
      ['kafkaDestination-1', 'paid'],
      ['kafkaDestination-2', 'late'],
    ]);
    editing = await editingOf(drawn);
    expect(stagedText(editing)).toBeNull();
    const conflicts = editing.conflicts.current();
    expect(conflicts.report?.blocked).toBe(false);
    expect(conflictsEntry(conflicts.report, conflicts.readFailure).shown).toBe(
      false,
    );
  });

  it("changes the source's topic, then the first destination's, both accepted", async () => {
    await changeTopic(editing, 'kafkaSource-1', 'orders.v2');
    expect(editing.current().failure).toBeNull();
    expect(editing.current().selected).toBe('kafkaSource-1');
    await changeTopic(editing, 'kafkaDestination-1', 'paid.v2');
    expect(editing.current().failure).toBeNull();
    staged = replaced(
      replaced(goApp, 'ConsumeTopics("orders")', 'ConsumeTopics("orders.v2")'),
      'Topic: "paid"',
      'Topic: "paid.v2"',
    );
    expect(editing.current().graph.staged).toBe('staged');
    expect(editing.current().graph.sha256).toBe(digest(staged));
    expect(editing.review.current().review?.files.map((f) => f.path)).toEqual([
      entryPoint,
    ]);
    expect(stagedText(editing)).toBe(staged);
  });

  it('adds a destination after the last one, with its note', async () => {
    editing.typeInsertTopic('audit');
    editing.insert();
    expect(editing.current().busy).toBe('insert');
    await idle(editing);
    expect(editing.current().failure).toBeNull();
    expect(editing.current().note).toEqual(expect.any(String));
    expect(editing.current().insertTopic).toBe('');
    staged = replaced(staged, line('late'), line('late') + line('audit'));
    expect(stagedText(editing)).toBe(staged);
    expect(topics(editing.current())).toEqual([
      ['kafkaSource-1', 'orders.v2'],
      ['kafkaDestination-1', 'paid.v2'],
      ['kafkaDestination-2', 'late'],
      ['kafkaDestination-3', 'audit'],
    ]);
  });

  it('refuses the delete of the Go source, which the page does not offer, staging nothing', async () => {
    const answer = await setup!.client.editImport({
      ...setup!.location,
      entryPoint,
      sha256: editing.current().graph.sha256,
      action: 'delete',
      blockId: 'kafkaSource-1',
    });
    expect(answer.kind).toBe('error');
    if (answer.kind !== 'error') return;
    expect(answer.error).toMatchObject({
      error: 'refused',
      refusal: { reason: 'goSource' },
    });
    editing.review.load();
    await idle(editing);
    expect(stagedText(editing)).toBe(staged);
  });

  it('shows the staged graph to a second import with new controllers', async () => {
    const drawn = await imported();
    expect(drawn.graph.staged).toBe('staged');
    expect(drawn.graph.sha256).toBe(digest(staged));
    expect(topics(drawn)).toEqual(topics(editing.current()));
    second = await editingOf(drawn);
    expect(stagedText(second)).toBe(staged);
  });

  it('tells a second editor on the same graph that the text moved, and clears its selection', async () => {
    editing.select('kafkaDestination-2');
    editing.remove();
    expect(editing.current().busy).toBe('delete');
    await idle(editing);
    expect(editing.current().failure).toBeNull();
    // A Go delete takes the statement and leaves its line's indent.
    staged = replaced(staged, line('late'), '\t\t\t\n');
    expect(stagedText(editing)).toBe(staged);

    second.select('kafkaDestination-1');
    second.typeTopic('paid.x');
    second.changeTopic();
    await idle(second);
    expect(second.current().failure).toMatchObject({
      kind: 'error',
      error: { error: 'changed' },
    });
    expect(second.current().graph.sha256).toBe(digest(staged));
    expect(second.current().selected).toBeNull();
    expect(second.current().topic).toBeNull();
    expect(stagedText(second)).toBe(staged);
  });

  it('applies through the review: main.go is the staged text byte for byte', async () => {
    editing.review.load();
    await idle(editing);
    await apply(editing, staged);
    // The helper the parser cannot read is where it was, byte for byte.
    expect((await projectText()).indexOf(helper)).toBe(goApp.indexOf(helper));
    await until(
      () =>
        editing.current().graph.staged === 'none' && !editing.current().reading,
      'the graph drawn again from the project',
    );
    expect(editing.current().graph.sha256).toBe(digest(staged));
    expect(stagedText(editing)).toBeNull();
  });

  it('shows a change outside as a conflict, and takes Keep the graph version', async () => {
    const applied = staged;
    await changeTopic(editing, 'kafkaDestination-1', 'paid.page');
    expect(editing.current().failure).toBeNull();
    const outside = replaced(
      applied,
      'Topic: "paid.v2"',
      'Topic: "paid.outside"',
    );
    await write(mainPath, outside);

    editing.typeTopic('paid.next');
    editing.changeTopic();
    await idle(editing);
    expect(editing.current().failure).toEqual({ kind: 'conflict' });
    const conflicts = editing.conflicts.current();
    expect(conflicts.open).toBe(true);
    expect(conflicts.refused).toBe('edit');
    expect(conflicts.report?.blocked).toBe(true);
    const finding = conflictOf(conflicts.report);
    expect(finding?.blockId).toBe('kafkaDestination-1');

    editing.review.apply();
    await idle(editing);
    expect(editing.review.current().failure).toEqual({
      action: 'apply',
      kind: 'conflict',
    });
    expect(editing.conflicts.current().refused).toBe('apply');
    expect(await projectText()).toBe(outside);

    editing.conflicts.resolve(entryPoint, 'kafkaDestination-1', 'keepGraph');
    await idle(editing);
    expect(editing.conflicts.current().failure).toBeNull();
    expect(editing.conflicts.current().report?.blocked).toBe(false);
    staged = replaced(outside, 'Topic: "paid.outside"', 'Topic: "paid.page"');
    expect(stagedText(editing)).toBe(staged);
    expect(editing.current().graph.staged).toBe('staged');

    await apply(editing, staged);
    await until(
      () =>
        editing.current().graph.staged === 'none' && !editing.current().reading,
      'the graph drawn again from the project',
    );
  });

  it('shows a change outside as a conflict, and takes Keep the source version', async () => {
    const applied = staged;
    await changeTopic(editing, 'kafkaDestination-1', 'paid.page2');
    expect(editing.current().failure).toBeNull();
    const outside = replaced(
      applied,
      'Topic: "paid.page"',
      'Topic: "paid.outside2"',
    );
    await write(mainPath, outside);

    editing.typeTopic('paid.next');
    editing.changeTopic();
    await idle(editing);
    expect(editing.current().failure).toEqual({ kind: 'conflict' });
    expect(editing.conflicts.current()).toMatchObject({
      open: true,
      refused: 'edit',
    });
    expect(conflictOf(editing.conflicts.current().report)?.blockId).toBe(
      'kafkaDestination-1',
    );

    editing.review.apply();
    await idle(editing);
    expect(editing.review.current().failure).toEqual({
      action: 'apply',
      kind: 'conflict',
    });
    expect(await projectText()).toBe(outside);

    editing.conflicts.resolve(entryPoint, 'kafkaDestination-1', 'keepSource');
    await idle(editing);
    expect(editing.conflicts.current().failure).toBeNull();
    expect(editing.conflicts.current().report?.blocked).toBe(false);
    expect(stagedText(editing)).toBeNull();
    expect(editing.current().graph.staged).toBe('none');
    expect(editing.current().graph.sha256).toBe(digest(outside));
    expect(topics(editing.current())).toContainEqual([
      'kafkaDestination-1',
      'paid.outside2',
    ]);
    staged = outside;
  });

  it('discards a staged change: the project is unchanged and the graph is its own again', async () => {
    const project = await projectText();
    await changeTopic(editing, 'kafkaDestination-1', 'paid.discarded');
    expect(editing.current().failure).toBeNull();
    expect(editing.current().graph.staged).toBe('staged');
    expect(stagedText(editing)).toBe(
      replaced(project, 'Topic: "paid.outside2"', 'Topic: "paid.discarded"'),
    );

    editing.review.discard();
    expect(editing.review.current().busy).toBe('discard');
    await idle(editing);
    expect(editing.review.current().failure).toBeNull();
    expect(stagedText(editing)).toBeNull();
    expect(await projectText()).toBe(project);
    expect(editing.current().graph).toMatchObject({
      staged: 'none',
      sha256: digest(project),
    } satisfies Partial<ImportGraph>);
    expect(topics(editing.current())).toContainEqual([
      'kafkaDestination-1',
      'paid.outside2',
    ]);
  });
});
