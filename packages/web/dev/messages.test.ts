// The message editor against a real agent (#28): the page's own typed client
// and messages controller, the real agent built from this checkout, and a
// real pipeline the agent created. What it holds is what no stand-in can:
// that what was typed is what kpv-messages.json holds, that it opens again as
// the same draft, that two editors of one file never write over each other,
// and that pipeline.yaml keeps its bytes throughout.
//
// The agent is started as dev/import.test.ts starts it: a scratch HOME and
// XDG_CONFIG_HOME, the project inside that home, and only the Origin header a
// browser would add put on the client's fetch.

import { mkdir, mkdtemp, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest';

import type { PipelineLocation } from '@kpv/schema';

import { createAgentClient, type AgentClient } from '../src/api/client.ts';
import {
  createMessagesController,
  saveBlocker,
  stale,
  unsaved,
  type MessagesController,
} from '../src/messages/controller.ts';
import {
  addHeader,
  withHeaderName,
  withHeaderValue,
  withKey,
  withValue,
  withValueType,
  type MessageDraft,
} from '../src/messages/model.ts';
import { startAgent, type RunningAgent } from './agent-process.ts';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;

interface Setup {
  agent: RunningAgent;
  client: AgentClient;
  home: string;
  location: PipelineLocation;
  /** The pipeline's directory on disk. */
  directory: string;
  pipelineYaml: Buffer;
}

let setup: Setup | null = null;

beforeAll(async () => {
  const home = await mkdtemp(join(tmpdir(), 'kpv-messages-home-'));
  const project = join(home, 'project');
  await mkdir(project);
  const agent = await startAgent(() => undefined, {
    PATH: process.env['PATH'] ?? '',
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
    language: 'python',
    sourceTopic: 'orders',
    destinationTopic: 'billing',
    networkMode: 'docker',
  });
  if (created.kind !== 'ok') throw new Error('the pipeline was not created');
  const { root, directory } = created.value;
  const path = join(root, directory ?? '');
  setup = {
    agent,
    client,
    home,
    location: directory === undefined ? { root } : { root, directory },
    directory: path,
    pipelineYaml: await readFile(join(path, 'pipeline.yaml')),
  };
}, startTimeout);

afterAll(async () => {
  if (setup === null) return;
  await setup.agent.stop();
  await rm(setup.home, { recursive: true, force: true });
});

afterEach(async () => {
  const { directory, pipelineYaml } = setup!;
  expect(
    (await readFile(join(directory, 'pipeline.yaml'))).equals(pipelineYaml),
  ).toBe(true);
});

/** Waits until the controller has no request running. */
const idle = async (messages: MessagesController) => {
  for (let i = 0; i < 1000 && messages.current().busy !== null; i++) {
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
  expect(messages.current().busy).toBeNull();
};

/** An editor of the pipeline's sets, shown, with the list read. */
const editor = async () => {
  const messages = createMessagesController(setup!.client, setup!.location);
  messages.setOnline(true);
  messages.show();
  await idle(messages);
  return messages;
};

const opened = async (name: string) => {
  const messages = await editor();
  messages.openSet(name);
  await idle(messages);
  expect(messages.current().origin).toBe(name);
  return messages;
};

const onDisk = async () =>
  JSON.parse(
    await readFile(join(setup!.directory, 'kpv-messages.json'), 'utf8'),
  ) as unknown;

const looksLikeJson = '{"id": 1.0, "note": "text"}\r\n';
const jsonPayload = '{\n  "b": 1.0,\n  "a": [ ]\n}';

// The cases run in order, each on the file the one before left.
describe('the message editor on a real pipeline', () => {
  it('saves a set exactly as it was typed, and opens it again as the same draft', async () => {
    const messages = await editor();
    expect(messages.current().list).toEqual({ present: false, sets: [] });
    messages.newSet();
    messages.setName('orders');
    const edit = (
      index: number,
      change: (draft: MessageDraft) => MessageDraft,
    ) => messages.editMessage(index, change);
    edit(0, (draft) => withValue(draft, looksLikeJson));
    messages.addMessage();
    edit(1, (draft) => withValueType(withValue(draft, jsonPayload), 'json'));
    edit(1, (draft) => withKey(draft, ''));
    messages.addMessage();
    for (const [at, [name, value]] of [
      ['trace', 'second'],
      ['trace', 'first'],
      ['empty', ''],
    ].entries()) {
      edit(2, (draft) =>
        withHeaderValue(
          withHeaderName(addHeader(draft), at, name ?? ''),
          at,
          value ?? '',
        ),
      );
    }
    expect(saveBlocker(messages.current())).toBeNull();
    messages.save();
    await idle(messages);
    expect(messages.current().failure).toBeNull();
    expect(unsaved(messages.current())).toBe(false);

    expect(await onDisk()).toStrictEqual({
      version: 1,
      sets: [
        {
          name: 'orders',
          messages: [
            { key: null, value: looksLikeJson, valueType: 'text', headers: [] },
            { key: '', value: jsonPayload, valueType: 'json', headers: [] },
            {
              key: null,
              value: '',
              valueType: 'text',
              headers: [
                { name: 'trace', value: 'second' },
                { name: 'trace', value: 'first' },
                { name: 'empty', value: '' },
              ],
            },
          ],
        },
      ],
    });

    const again = await opened('orders');
    expect(again.current().draft).toStrictEqual(messages.current().draft);
    expect(again.current().list).toEqual(messages.current().list);
  });

  it('refuses the second of two editors, keeps what it typed, and saves after check()', async () => {
    const first = await opened('orders');
    const second = await opened('orders');
    first.newSet();
    first.setName('refunds');
    first.save();
    await idle(first);
    expect(first.current().failure).toBeNull();

    second.editMessage(0, (draft) => withValue(draft, 'typed in the second'));
    second.save();
    await idle(second);
    expect(second.current().failure?.error).toBe('changed');
    expect(stale(second.current())).toBe(true);
    expect(second.current().draft?.messages[0]?.value.text).toBe(
      'typed in the second',
    );
    second.check();
    await idle(second);
    expect(second.current()).toMatchObject({
      notice: 'othersChanged',
      failure: null,
    });
    second.save();
    await idle(second);
    expect(second.current().failure).toBeNull();
    // Both are on disk: neither wrote over the other.
    expect(await onDisk()).toMatchObject({
      sets: [
        {
          name: 'orders',
          messages: [
            { value: 'typed in the second' },
            { value: jsonPayload },
            { value: '' },
          ],
        },
        { name: 'refunds', messages: [{ value: '' }] },
      ],
    });
  });

  it('deletes the sets, and leaves a file with none', async () => {
    const messages = await opened('orders');
    messages.deleteSet('refunds');
    await idle(messages);
    expect(messages.current().draft).not.toBeNull();
    messages.deleteSet('orders');
    await idle(messages);
    expect(messages.current().failure).toBeNull();
    expect(messages.current().draft).toBeNull();
    expect(await onDisk()).toStrictEqual({ version: 1, sets: [] });
  });
});
