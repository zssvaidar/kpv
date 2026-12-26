// The conflict page against a real agent (#44): the page's own typed client,
// conflicts controller, pipelines controller and panel, the real agent built
// from this checkout, and a real Go pipeline whose source the agent parses in
// process. What it holds is what no stand-in can: the report a real reparse
// gives for a change outside the tool, the conflict an inserted consumer
// makes, the choices the agent takes, the apply and save the gate refuses,
// and that nothing the page sends writes a byte into the project but the
// source repair and the one save it is asked to make.
//
// The page never starts tracking a file, so this test does, with the one
// `GET /api/pipelines/conflicts` that names a `path`. The agent is started as
// dev/messages.test.ts starts it: a scratch HOME and XDG_CONFIG_HOME, the
// project inside that home, and only the Origin header a browser would add
// put on the client's fetch. After every request the project's files are
// compared with what the test itself last wrote there.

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

import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest';

import type {
  ConflictFinding,
  ConflictReport,
  PipelineLocation,
} from '@kpv/schema';

import {
  createAgentClient,
  isConflictRefusal,
  isWorkcopyError,
  type AgentClient,
} from '../src/api/client.ts';
import {
  createConflictsController,
  type ConflictsController,
} from '../src/conflicts/controller.ts';
import { conflictsEntry, offeredChoices } from '../src/conflicts/controls.ts';
import { ConflictsPanel } from '../src/conflicts/ConflictsPanel.tsx';
import {
  createPipelinesController,
  unsavedEdits,
} from '../src/pipelines/controller.ts';
import { startAgent, type RunningAgent } from './agent-process.ts';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;

/** The one tracked source file, relative to the pipeline directory. */
const sourcePath = 'src/main.go';

/** A revision no review ever had: the gate answers before it is looked at. */
const noRevision = '00000000000000000000000000000000';

// The Go source of agent/internal/httpapi/conflicts_test.go: one consumer
// loop, one produce, and a helper function the parser does not recognize.
const helper =
  "func helper(value []byte) []byte {\n\treturn append(value, '!')\n}";
const goSource = (topic: string) => `package main

import (
	"context"

	"github.com/twmb/franz-go/pkg/kgo"
)

${helper}

func main() {
	ctx := context.Background()
	client, err := kgo.NewClient(kgo.SeedBrokers("localhost:9092"), kgo.ConsumeTopics("${topic}"), kgo.ConsumerGroup("kpv"))
	if err != nil {
		panic(err)
	}
	defer client.Close()
	for {
		fetches := client.PollFetches(ctx)
		fetches.EachRecord(func(record *kgo.Record) {
			client.Produce(ctx, &kgo.Record{Topic: "orders.out", Value: helper(record.Value)}, nil)
		})
	}
}
`;

/**
 * A second consumer before the first, which shifts every ordinal after it.
 * Its client is bound to a name: the parser reads a consumer only from
 * `<name>, err := kgo.NewClient(...)`, so a bare call is opaque code.
 */
const withInsertedConsumer = (source: string) =>
  source.replace(
    'func main() {',
    'func other() {\n\tconsumer, _ := kgo.NewClient(kgo.ConsumeTopics("orders.other"), kgo.ConsumerGroup("kpv"))\n\tdefer consumer.Close()\n}\n\nfunc main() {',
  );

interface Setup {
  agent: RunningAgent;
  client: AgentClient;
  home: string;
  /** The authorized root, the whole project. */
  project: string;
  location: PipelineLocation;
  /** The pipeline's directory on disk. */
  directory: string;
}

let setup: Setup | null = null;

/** Every request the agent answered. */
let requests = 0;
/** Each project file by its path in the project, as the test last wrote it. */
let expected = new Map<string, Buffer>();
/** The one path the next request may write, and its bytes once it did. */
let allowed: { path: string; written: Buffer | null } | null = null;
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
    if (allowed?.path === path && have !== undefined) {
      allowed.written = have;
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

/** The test's own write into the project, which becomes what is expected. */
async function write(path: string, text: string) {
  const bytes = Buffer.from(text, 'utf8');
  const full = join(setup!.directory, path);
  await mkdir(join(full, '..'), { recursive: true });
  await writeFile(full, bytes);
  expected.set(relative(setup!.project, full), bytes);
}

const inProject = (path: string) =>
  relative(setup!.project, join(setup!.directory, path));

/** Polls a condition until a deadline, as messages.test.ts's `idle` does. */
async function until(condition: () => boolean) {
  for (let i = 0; i < 2000 && !condition(); i++) {
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  expect(condition()).toBe(true);
}

/** Waits until the conflicts controller has no request running. */
const settled = (conflicts: ConflictsController) =>
  until(
    () => !conflicts.current().loading && conflicts.current().busy === null,
  );

beforeAll(async () => {
  const home = await mkdtemp(join(tmpdir(), 'kpv-conflicts-home-'));
  const project = join(home, 'project');
  await mkdir(project);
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
      requests++;
      if (setup !== null) await compareProject();
      return response;
    },
    WebSocket: class {
      constructor() {
        throw new Error('this test opens no channel');
      }
    } as unknown as new (url: string) => WebSocket,
  });
  const authorized = await client.authorizeRoot(project);
  if (authorized.kind !== 'ok') throw new Error('the root was not authorized');
  const created = await client.createPipeline({
    root: authorized.value.path,
    name: 'Orders',
    language: 'go',
    sourceTopic: 'orders',
    destinationTopic: 'billing',
    networkMode: 'docker',
  });
  if (created.kind !== 'ok') throw new Error('the pipeline was not created');
  const { root, directory } = created.value;
  setup = {
    agent,
    client,
    home,
    project: root,
    location: directory === undefined ? { root } : { root, directory },
    directory: join(root, directory ?? ''),
  };
  expected = await projectFiles(root);
  await write(sourcePath, goSource('orders.in'));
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

/** Starts tracking the source file: the one call the page never makes. */
async function track() {
  const { agent, location } = setup!;
  const params = new URLSearchParams({ root: location.root, path: sourcePath });
  if (location.directory !== undefined) {
    params.set('directory', location.directory);
  }
  const response = await fetch(
    `${agent.origin}/api/pipelines/conflicts?${params.toString()}`,
    {
      headers: { Authorization: `Bearer ${agent.token}`, Origin: agent.origin },
    },
  );
  requests++;
  await compareProject();
  expect(response.status).toBe(200);
  return (await response.json()) as ConflictReport;
}

const findingsOf = (report: ConflictReport | null) =>
  report?.files.flatMap((file) => file.findings) ?? [];

const conflictsOf = (report: ConflictReport | null) =>
  findingsOf(report).filter((finding) => finding.outcome === 'conflict');

const findingOn = (report: ConflictReport | null, blockId: string) =>
  conflictsOf(report).find((finding) => finding.blockId === blockId);

/** Every hash an unreadable version carries in a report. */
const opaqueHashes = (findings: ConflictFinding[]) =>
  findings.flatMap((finding) =>
    [finding.graph, finding.source].flatMap((version) => {
      const hash = (version as { sha256?: unknown } | undefined)?.sha256;
      return typeof hash === 'string' ? [hash] : [];
    }),
  );

/** A finding without its sentence, which is the agent's, fixed per reason. */
const shapeOf = (finding: ConflictFinding) => {
  const rest: Partial<ConflictFinding> = { ...finding };
  delete rest.message;
  return rest;
};

const hash = { sha256: expect.stringMatching(/^[0-9a-f]{64}$/) as unknown };

/** The panel as the shell draws it, from the controller's state. */
const panel = (conflicts: ConflictsController) =>
  renderToStaticMarkup(
    createElement(ConflictsPanel, {
      state: conflicts.current(),
      actions: conflicts,
      offline: null,
      confirm: () => true,
      stagedPaths: [],
      onOpenFile: () => undefined,
    }),
  );

let conflicts: ConflictsController;
/** The source as the test last wrote it. */
let source = goSource('orders.in');

// The cases run in order, each on what the one before left.
describe('the conflict page on a real Go pipeline', () => {
  it('reports nothing for a file nobody tracks, and a tracked file with no findings', async () => {
    conflicts = createConflictsController(setup!.client, setup!.location);
    conflicts.setOnline(true);
    await settled(conflicts);
    expect(conflicts.current().readFailure).toBeNull();
    expect(conflicts.current().report?.files).toEqual([]);
    expect(conflicts.current().report?.blocked).toBe(false);
    expect(
      conflictsEntry(
        conflicts.current().report,
        conflicts.current().readFailure,
      ).shown,
    ).toBe(false);

    const first = await track();
    expect(first.files.map((file) => [file.path, file.state])).toEqual([
      [sourcePath, 'parsed'],
    ]);

    conflicts.load();
    await settled(conflicts);
    const { report, readFailure } = conflicts.current();
    expect(readFailure).toBeNull();
    expect(report?.files).toHaveLength(1);
    expect(report?.files[0]).toMatchObject({
      path: sourcePath,
      state: 'parsed',
      findings: [],
      messages: [],
    });
    expect(report?.blocked).toBe(false);
    expect(conflictsEntry(report, readFailure).shown).toBe(false);
  });

  it('takes a topic changed in place once, without blocking', async () => {
    source = goSource('orders.changed');
    await write(sourcePath, source);
    conflicts.load();
    await settled(conflicts);
    const report = conflicts.current().report;
    expect(report?.blocked).toBe(false);
    expect(findingsOf(report).map(shapeOf)).toEqual([
      {
        outcome: 'autoUpdated',
        reliability: 'reliable',
        reason: 'updated',
        blockId: 'kafkaSource-1',
        graph: { topic: 'orders.in' },
        source: { topic: 'orders.changed' },
      },
      {
        outcome: 'warning',
        reliability: 'unreliable',
        reason: 'opaqueAdjacent',
        blockId: 'kafkaSource-1',
        opaqueBlockId: 'unsupportedCode-1',
      },
      {
        outcome: 'warning',
        reliability: 'unreliable',
        reason: 'opaqueAdjacent',
        blockId: 'kafkaSource-1',
        opaqueBlockId: 'unsupportedCode-2',
      },
    ]);
    expect(conflictsEntry(report, null)).toMatchObject({
      conflicts: 0,
      blocking: false,
    });

    conflicts.load();
    await settled(conflicts);
    expect(conflicts.current().report?.blocked).toBe(false);
    expect(findingsOf(conflicts.current().report)).toEqual([]);
  });

  it('reports an inserted consumer as conflicts on the shifted stages', async () => {
    source = withInsertedConsumer(source);
    await write(sourcePath, source);
    conflicts.load();
    await settled(conflicts);
    const report = conflicts.current().report;
    expect(report?.blocked).toBe(true);
    // An inserted stage shifts every id after it of its type, the opaque
    // blocks' too, so nothing is matched and nothing is auto-updated.
    expect(findingsOf(report).map(shapeOf)).toEqual([
      {
        outcome: 'conflict',
        reliability: 'unreliable',
        reason: 'unreliableSource',
        blockId: 'unsupportedCode-1',
        graph: hash,
        source: hash,
      },
      {
        outcome: 'conflict',
        reliability: 'reliable',
        reason: 'unmatched',
        blockId: 'kafkaSource-1',
        graph: { topic: 'orders.changed' },
        source: { topic: 'orders.other' },
      },
      {
        outcome: 'warning',
        reliability: 'unreliable',
        reason: 'opaqueAdjacent',
        blockId: 'kafkaSource-1',
        opaqueBlockId: 'unsupportedCode-1',
      },
      {
        outcome: 'warning',
        reliability: 'unreliable',
        reason: 'opaqueAdjacent',
        blockId: 'kafkaSource-1',
        opaqueBlockId: 'unsupportedCode-2',
      },
      {
        outcome: 'conflict',
        reliability: 'unreliable',
        reason: 'unreliableSource',
        blockId: 'unsupportedCode-2',
        graph: hash,
        source: hash,
      },
      {
        outcome: 'conflict',
        reliability: 'unreliable',
        reason: 'unreliableSource',
        blockId: 'unsupportedCode-3',
        graph: hash,
        source: hash,
      },
      {
        outcome: 'conflict',
        reliability: 'reliable',
        reason: 'unmatched',
        blockId: 'kafkaSource-2',
        source: { topic: 'orders.changed' },
      },
      {
        outcome: 'warning',
        reliability: 'unreliable',
        reason: 'opaqueAdjacent',
        blockId: 'kafkaSource-2',
        opaqueBlockId: 'unsupportedCode-2',
      },
      {
        outcome: 'warning',
        reliability: 'unreliable',
        reason: 'opaqueAdjacent',
        blockId: 'kafkaSource-2',
        opaqueBlockId: 'unsupportedCode-3',
      },
      {
        outcome: 'conflict',
        reliability: 'unreliable',
        reason: 'unmatched',
        blockId: 'unsupportedCode-4',
        source: hash,
      },
    ]);
    expect(conflictsEntry(report, null)).toMatchObject({
      shown: true,
      conflicts: 6,
      blocking: true,
    });
    expect(offeredChoices(findingOn(report, 'kafkaSource-1')!)).toEqual([
      'keepGraph',
      'keepSource',
    ]);
    expect(offeredChoices(findingOn(report, 'kafkaSource-2')!)).toEqual([
      'keepSource',
    ]);

    const markup = panel(conflicts);
    expect(markup).toContain('<code>orders.changed</code>');
    expect(markup).toContain('<code>orders.other</code>');
    const hashes = opaqueHashes(findingsOf(report));
    expect(hashes).toHaveLength(7);
    for (const opaque of hashes) {
      expect(
        markup.includes(opaque),
        'an unreadable block shows its hash',
      ).toBe(false);
    }
    expect(/[0-9a-f]{64}/.test(markup)).toBe(false);
    expect(markup.includes('func helper')).toBe(false);
    expect(markup.includes("append(value, '!')")).toBe(false);
  });

  it('opens the panel on the report a refused apply came with, sending nothing more', async () => {
    const applied = await setup!.client.applyWorkcopy({
      ...setup!.location,
      revision: noRevision,
    });
    expect(applied.kind).toBe('error');
    if (applied.kind !== 'error') return;
    expect(isConflictRefusal(applied.error)).toBe(true);
    if (!isConflictRefusal(applied.error)) return;
    const refusal = applied.error.report;
    expect(refusal.blocked).toBe(true);
    // The gate's own check, in its own order: the same conflicts.
    const ids = (report: ConflictReport | null) =>
      conflictsOf(report)
        .map((finding) => finding.blockId)
        .sort();
    expect(ids(refusal)).toEqual(ids(conflicts.current().report));

    conflicts.hide();
    const before = requests;
    conflicts.refusedBy('apply', refusal);
    expect(conflicts.current()).toMatchObject({
      open: true,
      refused: 'apply',
      loading: false,
      busy: null,
    });
    expect(conflicts.current().report).toBe(refusal);
    await new Promise((resolve) => setTimeout(resolve, 50));
    expect(requests).toBe(before);
  });

  it('takes both choices, each only where it is offered, until nothing blocks', async () => {
    const first = findingOn(conflicts.current().report, 'kafkaSource-1')!;
    expect(offeredChoices(first)).toContain('keepGraph');
    conflicts.resolve(sourcePath, 'kafkaSource-1', 'keepGraph');
    await settled(conflicts);
    expect(conflicts.current().failure).toBeNull();
    expect(conflicts.current().resolved).toEqual({
      path: sourcePath,
      blockId: 'kafkaSource-1',
      choice: 'keepGraph',
    });
    expect(
      findingOn(conflicts.current().report, 'kafkaSource-1'),
    ).toBeUndefined();
    expect(conflicts.current().refused).toBe('apply');

    const kept: string[] = [];
    for (let i = 0; i < 10; i++) {
      const next = conflictsOf(conflicts.current().report)[0];
      if (next === undefined) break;
      expect(offeredChoices(next)).toContain('keepSource');
      conflicts.resolve(sourcePath, next.blockId!, 'keepSource');
      await settled(conflicts);
      expect(conflicts.current().failure).toBeNull();
      kept.push(next.blockId!);
    }
    // A resolve answers the report in the gate's order, not the query's.
    expect(kept.sort()).toEqual([
      'kafkaSource-2',
      'unsupportedCode-1',
      'unsupportedCode-2',
      'unsupportedCode-3',
      'unsupportedCode-4',
    ]);
    expect(conflicts.current().report?.blocked).toBe(false);
    expect(conflicts.current().refused).toBeNull();

    const applied = await setup!.client.applyWorkcopy({
      ...setup!.location,
      revision: noRevision,
    });
    expect(applied.kind).toBe('error');
    if (applied.kind !== 'error') return;
    expect(isConflictRefusal(applied.error)).toBe(false);
    expect(isWorkcopyError(applied.error)).toBe(true);

    conflicts.load();
    await settled(conflicts);
    expect(conflicts.current().report?.blocked).toBe(false);
    expect(findingsOf(conflicts.current().report)).toEqual([]);
  });

  it('refuses a save while the source does not parse, and saves once it is repaired', async () => {
    const broken = `${source}\nfunc broken( {\n`;
    await write(sourcePath, broken);
    conflicts.load();
    await settled(conflicts);
    const report = conflicts.current().report;
    expect(report?.blocked).toBe(true);
    expect(report?.files).toHaveLength(1);
    expect(report?.files[0]).toMatchObject({
      path: sourcePath,
      state: 'parseFailed',
      messages: ["expected ')', found '{' (line 33)"],
    });
    expect(findingsOf(report).map(shapeOf)).toEqual([
      {
        outcome: 'parseFailed',
        reliability: 'unreliable',
        reason: 'parseFailed',
      },
    ]);
    expect(panel(conflicts)).toContain(
      '<li>expected &#x27;)&#x27;, found &#x27;{&#x27; (line 33)</li>',
    );

    const pipelines = createPipelinesController(setup!.client);
    pipelines.setOnline(true);
    pipelines.open(setup!.location);
    await until(
      () =>
        pipelines.current().opening === null && !pipelines.current().loading,
    );
    const opened = pipelines.current().opened;
    expect(opened).not.toBeNull();
    const edited = { ...opened!.pipeline, name: 'Orders renamed' };
    const yaml = expected.get(inProject('pipeline.yaml'));

    pipelines.save(edited);
    await until(() => !pipelines.current().saving);
    const failure = pipelines.current().saveFailure;
    expect(failure?.kind).toBe('conflict');
    if (failure?.kind !== 'conflict') return;
    expect(failure.report.blocked).toBe(true);
    expect(unsavedEdits(pipelines.current(), edited)).toBe(true);
    expect(expected.get(inProject('pipeline.yaml'))).toBe(yaml);
    conflicts.refusedBy('save', failure.report);
    expect(conflicts.current().refused).toBe('save');

    // The repair is the test's own write, through the page's client.
    expected.set(inProject(sourcePath), Buffer.from(source, 'utf8'));
    const written = await setup!.client.writeSource({
      ...setup!.location,
      path: sourcePath,
      text: source,
      expectedSha256: createHash('sha256').update(broken).digest('hex'),
    });
    expect(written.kind).toBe('ok');
    conflicts.load();
    await settled(conflicts);
    expect(conflicts.current().report?.files[0]).toMatchObject({
      state: 'parsed',
      findings: [],
      messages: [],
    });
    expect(conflicts.current().report?.blocked).toBe(false);
    expect(conflicts.current().refused).toBeNull();

    allowed = { path: inProject('pipeline.yaml'), written: null };
    pipelines.save(edited);
    await until(() => !pipelines.current().saving);
    expect(pipelines.current().saveFailure).toBeNull();
    expect(unsavedEdits(pipelines.current(), edited)).toBe(false);
    expect(allowed.written).not.toBeNull();
    allowed = null;
    const reopened = await setup!.client.openPipeline(setup!.location);
    expect(reopened.kind).toBe('ok');
    if (reopened.kind !== 'ok') return;
    expect(reopened.value.pipeline).toMatchObject({ name: 'Orders renamed' });
  });
});
