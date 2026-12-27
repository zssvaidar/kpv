import type {
  Connection,
  MessagesSet,
  ReplayResult,
  ReplayStage,
} from '@kpv/schema';
import { describe, expect, it } from 'vitest';

import conflictFixtures from '../../../../schema/fixtures/conflicts-responses.json';
import importFixtures from '../../../../schema/fixtures/import-responses.json';
import shared from '../../../../schema/fixtures/replay-responses.json';
import {
  createAgentClient,
  isConflictRefusal,
  isImportEditError,
  type AgentClient,
  type ClientEnvironment,
} from './client.ts';

const token = 'the-session-token';
const origin = 'http://127.0.0.1:5173';

const listing = {
  path: '/home/user',
  entries: [
    {
      name: 'code',
      path: '/home/user/code',
      kind: 'directory',
      unreadable: false,
    },
  ],
  truncated: false,
  limit: 1000,
  looksLikeProject: false,
  evidence: [],
};

// The agent's uniform rejection (#4): 404, a fixed plain-text body.
const rejection = () =>
  new Response('not found\n', {
    status: 404,
    headers: { 'Content-Type': 'text/plain; charset=utf-8' },
  });
const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json; charset=utf-8' },
  });

interface Sent {
  url: string;
  init: RequestInit | undefined;
}

class FakeSocket {
  static opened: string[] = [];
  constructor(readonly url: string) {
    FakeSocket.opened.push(url);
  }
}

function client(answer: (url: string) => Response | Promise<Response>) {
  const sent: Sent[] = [];
  const environment: ClientEnvironment = {
    origin,
    fetch: (input, init) => {
      const url = input instanceof Request ? input.url : String(input);
      sent.push({ url, init });
      return Promise.resolve(answer(url));
    },
    WebSocket: FakeSocket as unknown as ClientEnvironment['WebSocket'],
  };
  return { api: createAgentClient(token, environment), sent };
}

// Every method of the client that makes a request, called once.
const everyRequest: [string, (api: AgentClient) => Promise<unknown>][] = [
  ['probe', (api) => api.probe()],
  ['listDirectories', (api) => api.listDirectories()],
  [
    'listDirectories with a query',
    (api) => api.listDirectories({ path: '/tmp', limit: 5 }),
  ],
  ['listRoots', (api) => api.listRoots()],
  ['authorizeRoot', (api) => api.authorizeRoot('/home/user/code')],
  ['revokeRoot', (api) => api.revokeRoot('/home/user/code')],
  ['listPipelines', (api) => api.listPipelines()],
  [
    'openPipeline',
    (api) => api.openPipeline({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'createPipeline',
    (api) =>
      api.createPipeline({
        root: '/home/user/code',
        name: 'Orders',
        language: 'go',
        sourceTopic: 'in',
        destinationTopic: 'out',
        networkMode: 'docker',
      }),
  ],
  [
    'readSource',
    (api) =>
      api.readSource({
        root: '/home/user/code',
        directory: 'a',
        path: 'src/main.py',
      }),
  ],
  [
    'writeSource',
    (api) =>
      api.writeSource({
        root: '/home/user/code',
        path: 'src/main.py',
        text: '',
        expectedAbsent: true,
      }),
  ],
  [
    'listSourceFiles',
    (api) =>
      api.listSourceFiles({
        root: '/home/user/code',
        directory: 'a',
        path: 'src',
      }),
  ],
  [
    'savePipeline',
    (api) =>
      api.savePipeline({
        root: '/home/user/code',
        directory: 'a',
        pipeline: { id: 'a' } as never,
        expectedSha256: 'a'.repeat(64),
      }),
  ],
  ['listConnections', (api) => api.listConnections()],
  ['listConnectionNames', (api) => api.listConnectionNames()],
  [
    'createConnection',
    (api) =>
      api.createConnection({
        name: 'local',
        bootstrapServers: ['localhost:9092'],
        securityProtocol: 'PLAINTEXT',
      }),
  ],
  [
    'updateConnection',
    (api) =>
      api.updateConnection({
        current: 'local',
        name: 'local',
        bootstrapServers: ['localhost:9092'],
        securityProtocol: 'PLAINTEXT',
      }),
  ],
  ['deleteConnection', (api) => api.deleteConnection({ name: 'local' })],
  [
    'probeConnection',
    (api) => api.probeConnection({ name: 'local', topic: 'orders' }),
  ],
  [
    'sampleConnection',
    (api) => api.sampleConnection({ name: 'local', topic: 'orders' }),
  ],
  [
    'listMessageSets',
    (api) => api.listMessageSets({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'replayPipeline',
    (api) =>
      api.replayPipeline({
        root: '/home/user/code',
        directory: 'a',
        setName: 'orders',
      }),
  ],
  [
    'readMessageSet',
    (api) =>
      api.readMessageSet({
        root: '/home/user/code',
        directory: 'a',
        name: 'orders',
      }),
  ],
  [
    'saveMessageSet',
    (api) =>
      api.saveMessageSet({
        root: '/home/user/code',
        name: 'orders',
        messages: [],
        expectedAbsent: true,
      }),
  ],
  [
    'deleteMessageSet',
    (api) =>
      api.deleteMessageSet({
        root: '/home/user/code',
        name: 'orders',
        expectedSha256: 'a'.repeat(64),
      }),
  ],
  ['listWorkcopies', (api) => api.listWorkcopies()],
  [
    'reviewWorkcopy',
    (api) => api.reviewWorkcopy({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'applyWorkcopy',
    (api) =>
      api.applyWorkcopy({ root: '/home/user/code', revision: 'a'.repeat(32) }),
  ],
  [
    'restoreSnapshot',
    (api) =>
      api.restoreSnapshot({
        root: '/home/user/code',
        snapshot: '20261122T101500Z-0a1b2c3d',
      }),
  ],
  [
    'discardWorkcopy',
    (api) =>
      api.discardWorkcopy({
        root: '/home/user/code',
        revision: 'a'.repeat(32),
      }),
  ],
  [
    'removeSnapshot',
    (api) =>
      api.removeSnapshot({
        root: '/home/user/code',
        snapshot: '20261122T101500Z-0a1b2c3d',
      }),
  ],
  [
    'previewGenerated',
    (api) => api.previewGenerated({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'resolveGenerated',
    (api) =>
      api.resolveGenerated({
        root: '/home/user/code',
        directory: 'a',
        pipelineSha256: 'a'.repeat(64),
        choices: [
          {
            path: 'main.py',
            action: 'discard',
            expectedSha256: 'b'.repeat(64),
          },
        ],
      }),
  ],
  [
    'queryConflicts',
    (api) => api.queryConflicts({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'resolveConflicts',
    (api) =>
      api.resolveConflicts({
        root: '/home/user/code',
        directory: 'a',
        resolutions: [
          { path: 'main.py', blockId: 'filter-1', choice: 'keepSource' },
        ],
      }),
  ],
  [
    'deployPipeline',
    (api) => api.deployPipeline({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'stopPipeline',
    (api) => api.stopPipeline({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'recreatePipeline',
    (api) => api.recreatePipeline({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'deployStatus',
    (api) => api.deployStatus({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'cancelDeploy',
    (api) => api.cancelDeploy({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'deployLogs',
    (api) => api.deployLogs({ root: '/home/user/code', directory: 'a' }),
  ],
  ['listImportable', (api) => api.listImportable()],
  [
    'detectImport',
    (api) => api.detectImport({ root: '/home/user/code', directory: 'a' }),
  ],
  [
    'importEntryPoint',
    (api) =>
      api.importEntryPoint({
        root: '/home/user/code',
        directory: 'a',
        entryPoint: 'main.py',
      }),
  ],
  [
    'importGraph',
    (api) =>
      api.importGraph({
        root: '/home/user/code',
        directory: 'a',
        entryPoint: 'main.py',
      }),
  ],
  [
    'editImport',
    (api) =>
      api.editImport({
        root: '/home/user/code',
        entryPoint: 'main.py',
        sha256: 'a'.repeat(64),
        action: 'delete',
        blockId: 'kafkaDestination-1',
      }),
  ],
];

describe('createAgentClient', () => {
  it.each(everyRequest)(
    '%s carries the token as a bearer header',
    async (_name, call) => {
      const { api, sent } = client(() => json(200, listing));
      await call(api);
      expect(sent).toHaveLength(1);
      const headers = new Headers(sent[0]?.init?.headers);
      expect(headers.get('Authorization')).toBe(`Bearer ${token}`);
      // And not in the URL, which is what gets logged and kept in history.
      expect(sent[0]?.url).not.toContain(token);
      // Nothing that would make a browser send a cookie or follow a redirect
      // somewhere the token should not go.
      expect(sent[0]?.init?.credentials).toBe('omit');
      expect(sent[0]?.init?.redirect).toBe('error');
    },
  );

  it('exposes nothing but the typed calls, so no caller can send its own request', () => {
    const { api } = client(() => json(200, listing));
    expect(Object.keys(api).sort()).toEqual([
      'applyWorkcopy',
      'authorizeRoot',
      'cancelDeploy',
      'createConnection',
      'createPipeline',
      'deleteConnection',
      'deleteMessageSet',
      'deployLogs',
      'deployPipeline',
      'deployStatus',
      'detectImport',
      'discardWorkcopy',
      'editImport',
      'importEntryPoint',
      'importGraph',
      'listConnectionNames',
      'listConnections',
      'listDirectories',
      'listImportable',
      'listMessageSets',
      'listPipelines',
      'listRoots',
      'listSourceFiles',
      'listWorkcopies',
      'openChannel',
      'openPipeline',
      'previewGenerated',
      'probe',
      'probeConnection',
      'queryConflicts',
      'readMessageSet',
      'readSource',
      'recreatePipeline',
      'removeSnapshot',
      'replayPipeline',
      'resolveConflicts',
      'resolveGenerated',
      'restoreSnapshot',
      'reviewWorkcopy',
      'revokeRoot',
      'sampleConnection',
      'saveMessageSet',
      'savePipeline',
      'stopPipeline',
      'updateConnection',
      'writeSource',
    ]);
  });

  it('asks the page origin, so the browser request is same-origin and never preflighted', async () => {
    const { api, sent } = client(() => json(200, listing));
    await api.listDirectories({ path: '/home/user', limit: 5 });
    const url = new URL(sent[0]?.url ?? '');
    expect(url.origin).toBe(origin);
    expect(url.pathname).toBe('/api/directories');
    expect(url.searchParams.get('path')).toBe('/home/user');
    expect(url.searchParams.get('limit')).toBe('5');
    // A GET with only an Authorization header to its own origin is not a
    // CORS request at all; no content type, no custom method.
    expect(sent[0]?.init?.method).toBe('GET');
    expect(sent[0]?.init?.body).toBeUndefined();
  });

  it('parses a listing with the generated schema', async () => {
    const { api } = client(() => json(200, listing));
    expect(await api.listDirectories()).toEqual({ kind: 'ok', value: listing });
  });

  it('reads the uniform 404 as a rejection, an authentication problem', async () => {
    const { api } = client(rejection);
    expect(await api.listDirectories()).toEqual({ kind: 'rejected' });
    expect(await api.probe()).toEqual({ kind: 'rejected' });
  });

  it('reads no answer at all as an agent that is not there', async () => {
    const { api } = client(() =>
      Promise.reject(new TypeError('Failed to fetch')),
    );
    expect(await api.listDirectories()).toEqual({ kind: 'unreachable' });
    expect(await api.probe()).toEqual({ kind: 'unreachable' });
  });

  it("reads the endpoint's own typed 404 as that error, not as a rejection", async () => {
    // GET /api/directories answers a directory that does not exist with a 404
    // too, but with a DirectoryError body: the agent accepted us.
    const notFound = {
      error: 'notFound',
      message: 'this directory does not exist',
    };
    const { api } = client(() => json(404, notFound));
    expect(await api.listDirectories({ path: '/nope' })).toEqual({
      kind: 'error',
      status: 404,
      error: notFound,
    });
  });

  it('reads a route this agent never served as a rejection, which is the known consequence', async () => {
    // The agent answers a path it does not serve exactly as it answers a
    // refused request, so the client cannot tell them apart and does not try.
    // net/http's own routing 404 (what an authorized request to an unknown
    // path gets) is a 404 that is not the endpoint's typed error either.
    const routing = () => new Response('404 page not found\n', { status: 404 });
    const { api } = client(routing);
    expect(await api.listDirectories()).toEqual({ kind: 'rejected' });
  });

  it('reads any other answer as a failure that is neither', async () => {
    const { api } = client(() => new Response('boom', { status: 500 }));
    expect(await api.listDirectories()).toEqual({
      kind: 'failed',
      status: 500,
    });
    expect(await api.probe()).toEqual({ kind: 'failed', status: 500 });
  });

  it('reads a 200 the schema does not accept as a failure, not as data', async () => {
    const { api } = client(() => json(200, { path: '' }));
    expect(await api.listDirectories()).toEqual({
      kind: 'failed',
      status: 200,
    });
  });

  it('opens the channel on the page origin with the token in the handshake URL', () => {
    FakeSocket.opened = [];
    const { api } = client(() => json(200, listing));
    api.openChannel();
    expect(FakeSocket.opened).toHaveLength(1);
    const url = new URL(FakeSocket.opened[0] ?? '');
    expect(url.protocol).toBe('ws:');
    expect(url.host).toBe('127.0.0.1:5173');
    expect(url.pathname).toBe('/api/channel');
    expect(url.searchParams.get('token')).toBe(token);
  });
});

describe('the roots methods', () => {
  const roots = {
    roots: [
      { path: '/home/user/code/app', available: true },
      { path: '/home/user/gone', available: false, reason: 'notFound' },
    ],
  };

  it('lists the roots with GET /api/roots and the generated schema', async () => {
    const { api, sent } = client(() => json(200, roots));
    expect(await api.listRoots()).toEqual({ kind: 'ok', value: roots });
    const url = new URL(sent[0]?.url ?? '');
    expect(url.pathname).toBe('/api/roots');
    expect(url.search).toBe('');
    expect(sent[0]?.init?.method).toBe('GET');
    expect(sent[0]?.init?.body).toBeUndefined();
  });

  it.each([
    ['authorizeRoot', 'POST', { path: '/home/user/code/app' }],
    ['revokeRoot', 'DELETE', roots],
  ] as const)(
    '%s sends %s with a JSON RootRequest and nothing else',
    async (method, verb, answer) => {
      const { api, sent } = client(() => json(200, answer));
      const result = await api[method]('/home/user/code/app');
      expect(result).toEqual({ kind: 'ok', value: answer });
      const url = new URL(sent[0]?.url ?? '');
      expect(url.origin).toBe(origin);
      expect(url.pathname).toBe('/api/roots');
      expect(url.search).toBe('');
      expect(sent[0]?.init?.method).toBe(verb);
      const headers = new Headers(sent[0]?.init?.headers);
      expect(headers.get('Content-Type')).toBe('application/json');
      expect(headers.get('Authorization')).toBe(`Bearer ${token}`);
      const body = sent[0]?.init?.body;
      expect(typeof body).toBe('string');
      expect(JSON.parse(body as string)).toEqual({
        path: '/home/user/code/app',
      });
    },
  );

  it("reads a revoke's typed 404 as notFound, not as a rejection", async () => {
    const notFound = {
      error: 'notFound',
      message: 'this path is not an authorized project directory',
    };
    const { api } = client(() => json(404, notFound));
    expect(await api.revokeRoot('/home/user/code/app')).toEqual({
      kind: 'error',
      status: 404,
      error: notFound,
    });
  });

  it('reads an overlaps refusal with the root it names', async () => {
    const overlaps = {
      error: 'overlaps',
      message:
        'this directory is inside, or contains, a project directory that is already authorized',
      root: '/home/user/code/app',
    };
    const { api } = client(() => json(409, overlaps));
    expect(await api.authorizeRoot('/home/user/code')).toEqual({
      kind: 'error',
      status: 409,
      error: overlaps,
    });
  });

  it('reads the uniform rejection, no answer and a bad answer the same way as every other call', async () => {
    expect(await client(rejection).api.listRoots()).toEqual({
      kind: 'rejected',
    });
    expect(await client(rejection).api.authorizeRoot('/x')).toEqual({
      kind: 'rejected',
    });
    expect(
      await client(() =>
        Promise.reject(new TypeError('Failed to fetch')),
      ).api.revokeRoot('/x'),
    ).toEqual({ kind: 'unreachable' });
    expect(
      await client(() =>
        json(200, { roots: [{ path: '/x' }] }),
      ).api.listRoots(),
    ).toEqual({ kind: 'failed', status: 200 });
    expect(
      await client(() =>
        json(200, { path: '/x', available: true }),
      ).api.authorizeRoot('/x'),
    ).toEqual({ kind: 'failed', status: 200 });
  });
});

describe('the pipeline methods', () => {
  const list = {
    roots: [
      {
        path: '/home/user/code',
        available: true,
        truncated: false,
        skippedLinks: 0,
        pipelines: [
          {
            root: '/home/user/code',
            directory: 'orders',
            readable: true,
            id: 'orders',
            language: 'go',
          },
        ],
      },
    ],
  };
  const document = {
    root: '/home/user/code',
    directory: 'orders',
    pipeline: { id: 'orders' },
    sha256: 'a'.repeat(64),
    envTracking: { state: 'notTracked' },
  };

  it('lists the pipelines with GET /api/pipelines and the generated schema', async () => {
    const { api, sent } = client(() => json(200, list));
    expect(await api.listPipelines()).toEqual({ kind: 'ok', value: list });
    const url = new URL(sent[0]?.url ?? '');
    expect(url.pathname).toBe('/api/pipelines');
    expect(url.search).toBe('');
    expect(sent[0]?.init?.method).toBe('GET');
  });

  it('opens by root and directory only, and leaves the directory out for a root pipeline', async () => {
    const { api, sent } = client(() => json(200, document));
    expect(
      await api.openPipeline({ root: '/home/user/code', directory: 'orders' }),
    ).toEqual({ kind: 'ok', value: document });
    await api.openPipeline({ root: '/home/user/single' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/pipelines/open');
    expect([...first.searchParams.keys()]).toEqual(['root', 'directory']);
    expect(first.searchParams.get('root')).toBe('/home/user/code');
    expect(first.searchParams.get('directory')).toBe('orders');
    const second = new URL(sent[1]?.url ?? '');
    expect([...second.searchParams.keys()]).toEqual(['root']);
  });

  it('creates with a JSON body of exactly the request fields', async () => {
    const { api, sent } = client(() => json(200, document));
    const request = {
      root: '/home/user/code',
      name: 'Orders',
      language: 'go',
      sourceTopic: 'in',
      destinationTopic: 'out',
      networkMode: 'docker',
    };
    expect(await api.createPipeline({ ...request })).toEqual({
      kind: 'ok',
      value: document,
    });
    expect(sent[0]?.init?.method).toBe('POST');
    const headers = new Headers(sent[0]?.init?.headers);
    expect(headers.get('Content-Type')).toBe('application/json');
    expect(JSON.parse(sent[0]?.init?.body as string)).toEqual(request);
  });

  it('saves with PUT /api/pipelines, the pipeline and the hash it was opened with', async () => {
    const saved = {
      root: '/home/user/code',
      directory: 'orders',
      sha256: 'b'.repeat(64),
    };
    const { api, sent } = client(() => json(200, saved));
    const pipeline = { id: 'orders' } as never;
    expect(
      await api.savePipeline({
        root: '/home/user/code',
        directory: 'orders',
        pipeline,
        expectedSha256: 'a'.repeat(64),
      }),
    ).toEqual({ kind: 'ok', value: saved });
    expect(sent[0]?.init?.method).toBe('PUT');
    expect(new URL(sent[0]?.url ?? '').pathname).toBe('/api/pipelines');
    expect(JSON.parse(sent[0]?.init?.body as string)).toEqual({
      root: '/home/user/code',
      directory: 'orders',
      pipeline: { id: 'orders' },
      expectedSha256: 'a'.repeat(64),
    });
    // A root that is itself the pipeline takes no directory, as the open
    // route takes none either.
    await api.savePipeline({
      root: '/home/user/single',
      pipeline,
      expectedSha256: 'a'.repeat(64),
    });
    expect(
      Object.keys(JSON.parse(sent[1]?.init?.body as string) as object),
    ).toEqual(['root', 'pipeline', 'expectedSha256']);
  });

  it('reads a save whose file changed on disk as the endpoint error with the current hash', async () => {
    const changed = {
      error: 'changed',
      message: 'nothing was written',
      sha256: 'c'.repeat(64),
    };
    expect(
      await client(() => json(409, changed)).api.savePipeline({
        root: '/home/user/code',
        directory: 'orders',
        pipeline: { id: 'orders' } as never,
        expectedSha256: 'a'.repeat(64),
      }),
    ).toEqual({ kind: 'error', status: 409, error: changed });
  });

  it("reads a typed error as the endpoint's own, and anything else as a rejection or failure", async () => {
    const notFound = { error: 'notFound', message: 'there is no pipeline' };
    expect(
      await client(() => json(404, notFound)).api.openPipeline({ root: '/x' }),
    ).toEqual({ kind: 'error', status: 404, error: notFound });
    expect(await client(rejection).api.listPipelines()).toEqual({
      kind: 'rejected',
    });
    expect(
      await client(() =>
        json(200, { roots: [{ path: '/x' }] }),
      ).api.listPipelines(),
    ).toEqual({ kind: 'failed', status: 200 });
  });
});

describe('the source file methods', () => {
  const sha = 'a'.repeat(64);
  const file = {
    root: '/home/user/code',
    directory: 'orders',
    path: 'src/main.py',
    text: 'a = 1\r\n',
    sha256: sha,
    generated: false,
  };
  const written = {
    root: '/home/user/code',
    directory: 'orders',
    path: 'src/main.py',
    sha256: 'b'.repeat(64),
  };

  it('reads by root, directory and path only, and leaves the directory out for a root pipeline', async () => {
    const { api, sent } = client(() => json(200, file));
    expect(
      await api.readSource({
        root: '/home/user/code',
        directory: 'orders',
        path: 'src/main.py',
      }),
    ).toEqual({ kind: 'ok', value: file });
    await api.readSource({ root: '/home/user/single', path: 'src/a.py' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/pipelines/source');
    expect([...first.searchParams.keys()]).toEqual([
      'root',
      'directory',
      'path',
    ]);
    expect(first.searchParams.get('path')).toBe('src/main.py');
    expect(sent[0]?.init?.method).toBe('GET');
    const second = new URL(sent[1]?.url ?? '');
    expect([...second.searchParams.keys()]).toEqual(['root', 'path']);
  });

  it('writes with PUT and a JSON body of exactly the request fields', async () => {
    const { api, sent } = client(() => json(200, written));
    expect(
      await api.writeSource({
        root: '/home/user/code',
        directory: 'orders',
        path: 'src/main.py',
        text: 'a = 2\n',
        expectedSha256: sha,
      }),
    ).toEqual({ kind: 'ok', value: written });
    await api.writeSource({
      root: '/home/user/single',
      path: 'src/new.py',
      text: '',
      expectedAbsent: true,
    });
    expect(sent[0]?.init?.method).toBe('PUT');
    expect(new URL(sent[0]?.url ?? '').pathname).toBe('/api/pipelines/source');
    expect(new Headers(sent[0]?.init?.headers).get('Content-Type')).toBe(
      'application/json',
    );
    expect(JSON.parse(sent[0]?.init?.body as string)).toEqual({
      root: '/home/user/code',
      directory: 'orders',
      path: 'src/main.py',
      text: 'a = 2\n',
      expectedSha256: sha,
    });
    expect(JSON.parse(sent[1]?.init?.body as string)).toEqual({
      root: '/home/user/single',
      path: 'src/new.py',
      text: '',
      expectedAbsent: true,
    });
  });

  it('takes exactly one of the hash and expectedAbsent, by its type', () => {
    const { api } = client(() => json(200, written));
    const location = { root: '/x', path: 'a', text: '' };
    // @ts-expect-error neither expectation
    void api.writeSource({ ...location });
    const both = {
      ...location,
      expectedSha256: sha,
      expectedAbsent: true as const,
    };
    // @ts-expect-error both expectations
    void api.writeSource(both);
  });

  it('reads each kind as a typed error, a changed one with its current hash', async () => {
    const changed = {
      error: 'changed',
      message:
        'the file or a directory on its path changed since it was read, so nothing was written',
      sha256: 'c'.repeat(64),
    };
    const answer = await client(() => json(409, changed)).api.writeSource({
      root: '/x',
      path: 'a',
      text: '',
      expectedSha256: sha,
    });
    expect(answer).toEqual({ kind: 'error', status: 409, error: changed });
    if (answer.kind === 'error' && answer.error.error === 'changed') {
      expect(answer.error.sha256).toBe('c'.repeat(64));
    }
    const notFound = { error: 'notFound', message: 'there is no such file' };
    expect(
      await client(() => json(404, notFound)).api.readSource({
        root: '/x',
        path: 'a',
      }),
    ).toEqual({ kind: 'error', status: 404, error: notFound });
    // An error the schema does not name is not trusted as one.
    expect(
      await client(() =>
        json(500, { error: 'EACCES', message: '/etc/shadow' }),
      ).api.readSource({ root: '/x', path: 'a' }),
    ).toEqual({ kind: 'failed', status: 500 });
    expect(
      await client(rejection).api.readSource({ root: '/x', path: 'a' }),
    ).toEqual({ kind: 'rejected' });
    // A read answer without its hash is not data.
    expect(
      await client(() =>
        json(200, { ...file, sha256: undefined }),
      ).api.readSource({ root: '/x', path: 'a' }),
    ).toEqual({ kind: 'failed', status: 200 });
  });
});

describe('the source files listing method (#91)', () => {
  const listing = {
    root: '/home/user/code',
    directory: 'orders',
    entries: [
      {
        name: 'pipeline.yaml',
        kind: 'file',
        size: 240,
        generated: false,
        reserved: true,
      },
      {
        name: 'src',
        kind: 'directory',
        generated: false,
        reserved: false,
      },
    ],
    truncated: false,
    hiddenCount: 2,
  };

  it('lists by root and directory, the path only when one is named', async () => {
    const { api, sent } = client(() => json(200, listing));
    expect(
      await api.listSourceFiles({
        root: '/home/user/code',
        directory: 'orders',
      }),
    ).toEqual({ kind: 'ok', value: listing });
    await api.listSourceFiles({
      root: '/home/user/code',
      directory: 'orders',
      path: 'src',
    });
    await api.listSourceFiles({ root: '/home/user/single' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/pipelines/files');
    expect([...first.searchParams.keys()]).toEqual(['root', 'directory']);
    expect(sent[0]?.init?.method).toBe('GET');
    const second = new URL(sent[1]?.url ?? '');
    expect([...second.searchParams.keys()]).toEqual([
      'root',
      'directory',
      'path',
    ]);
    expect(second.searchParams.get('path')).toBe('src');
    const third = new URL(sent[2]?.url ?? '');
    expect([...third.searchParams.keys()]).toEqual(['root']);
  });

  it('reads each kind as a typed error, and anything else as a rejection or failure', async () => {
    const notDirectory = {
      error: 'notDirectory',
      message: 'this path is not a directory',
    };
    expect(
      await client(() => json(409, notDirectory)).api.listSourceFiles({
        root: '/x',
        path: 'a.py',
      }),
    ).toEqual({ kind: 'error', status: 409, error: notDirectory });
    expect(await client(rejection).api.listSourceFiles({ root: '/x' })).toEqual(
      { kind: 'rejected' },
    );
    // An entry kind the schema does not name is not trusted as data.
    expect(
      await client(() =>
        json(200, {
          ...listing,
          entries: [
            { name: 'x', kind: 'symlink', generated: false, reserved: false },
          ],
        }),
      ).api.listSourceFiles({ root: '/x' }),
    ).toEqual({ kind: 'failed', status: 200 });
  });
});

describe('the connection methods', () => {
  const summary = {
    name: 'local',
    bootstrapServers: ['localhost:9092'],
    securityProtocol: 'SASL_PLAINTEXT',
    saslMechanism: 'PLAIN',
    saslUsername: 'u',
    saslPasswordSet: true,
    tlsClientKeySet: false,
  };

  it('lists with GET /api/connections and the names with GET /api/connections/names', async () => {
    const { api, sent } = client((url) =>
      url.endsWith('/names')
        ? json(200, { names: [] })
        : json(200, { connections: [summary] }),
    );
    expect(await api.listConnections()).toEqual({
      kind: 'ok',
      value: { connections: [summary] },
    });
    expect(await api.listConnectionNames()).toEqual({
      kind: 'ok',
      value: { names: [] },
    });
    expect(new URL(sent[0]?.url ?? '').pathname).toBe('/api/connections');
    expect(new URL(sent[1]?.url ?? '').pathname).toBe('/api/connections/names');
  });

  it('refuses an answer that carries a credential', async () => {
    const leaking = { connections: [{ ...summary, saslPassword: 'p' }] };
    expect(
      await client(() => json(200, leaking)).api.listConnections(),
    ).toEqual({ kind: 'failed', status: 200 });
  });

  it('creates, updates and deletes with POST, PUT and DELETE and a JSON body', async () => {
    const { api, sent } = client(() => json(200, summary));
    const record: Connection = {
      name: 'local',
      bootstrapServers: ['localhost:9092'],
      securityProtocol: 'SASL_PLAINTEXT',
      saslMechanism: 'PLAIN',
      saslUsername: 'u',
      saslPassword: 'typed',
    };
    expect(await api.createConnection(record)).toEqual({
      kind: 'ok',
      value: summary,
    });
    await api.updateConnection({
      current: 'local',
      name: record.name,
      bootstrapServers: record.bootstrapServers,
      securityProtocol: record.securityProtocol,
      remove: ['saslPassword'],
    });
    expect(sent[0]?.init?.method).toBe('POST');
    expect(JSON.parse(sent[0]?.init?.body as string)).toEqual(record);
    expect(sent[1]?.init?.method).toBe('PUT');
    expect(JSON.parse(sent[1]?.init?.body as string)).not.toHaveProperty(
      'saslPassword',
    );
    const deleted = client(() => json(200, { connections: [] }));
    expect(
      await deleted.api.deleteConnection({ name: 'local', confirm: true }),
    ).toEqual({ kind: 'ok', value: { connections: [] } });
    expect(deleted.sent[0]?.init?.method).toBe('DELETE');
    expect(JSON.parse(deleted.sent[0]?.init?.body as string)).toEqual({
      name: 'local',
      confirm: true,
    });
  });

  it("reads a referenced refusal as the endpoint's own error, with its report", async () => {
    const referenced = {
      error: 'referenced',
      message: 'm',
      references: [
        {
          root: '/home/u/code',
          directory: 'orders',
          pipelineId: 'orders',
          block: 'source',
        },
      ],
      unchecked: [],
    };
    expect(
      await client(() => json(409, referenced)).api.deleteConnection({
        name: 'local',
      }),
    ).toEqual({ kind: 'error', status: 409, error: referenced });
    const notFound = { error: 'notFound', message: 'm' };
    expect(
      await client(() => json(404, notFound)).api.deleteConnection({
        name: 'x',
      }),
    ).toEqual({ kind: 'error', status: 404, error: notFound });
  });

  const checkedWith = 'confluent-kafka 2.16.2 (librdkafka 2.16.0), Python';

  it('checks a connection with POST /api/connections/probe, sending only the name and a given topic', async () => {
    const result = {
      reachable: true,
      authenticated: true,
      topic: 'present',
      checkedWith,
    };
    const { api, sent } = client(() => json(200, result));
    expect(await api.probeConnection({ name: 'local' })).toEqual({
      kind: 'ok',
      value: result,
    });
    await api.probeConnection({ name: 'local', topic: 'orders.created' });
    // A topic present but undefined, and fields a caller spreading a form or
    // a stored connection may send along: none of them leaves the page.
    const extra = {
      name: 'local',
      topic: undefined,
      saslPassword: 'typed',
      tlsClientKey: 'typed',
    };
    await api.probeConnection(extra as never);
    for (const request of sent) {
      expect(new URL(request.url ?? '').pathname).toBe(
        '/api/connections/probe',
      );
      expect(request.init?.method).toBe('POST');
    }
    expect(sent.map((request) => request.init?.body)).toEqual([
      '{"name":"local"}',
      '{"name":"local","topic":"orders.created"}',
      '{"name":"local"}',
    ]);
  });

  it('reads a check that ran and failed as an answer, not an error', async () => {
    const failed = {
      reachable: true,
      authenticated: false,
      failure: { kind: 'auth', message: 'The broker rejected it.' },
      checkedWith,
    };
    expect(
      await client(() => json(200, failed)).api.probeConnection({
        name: 'local',
      }),
    ).toEqual({ kind: 'ok', value: failed });
  });

  it('keeps the sentences of a check that could not run', async () => {
    const prerequisites = {
      error: 'prerequisites',
      message: 'the connectivity check could not run',
      sentences: ['Docker is not installed.'],
    };
    expect(
      await client(() => json(503, prerequisites)).api.probeConnection({
        name: 'local',
      }),
    ).toEqual({ kind: 'error', status: 503, error: prerequisites });
  });

  it('tells a connection that is not there from a rejection', async () => {
    const notFound = { error: 'notFound', message: 'no such connection' };
    expect(
      await client(() => json(404, notFound)).api.probeConnection({
        name: 'local',
      }),
    ).toEqual({ kind: 'error', status: 404, error: notFound });
    expect(
      await client(rejection).api.probeConnection({ name: 'local' }),
    ).toEqual({ kind: 'rejected' });
  });

  const message = {
    key: null,
    value: 'AAEC',
    valueEncoding: 'base64',
    headers: [
      { name: 'trace', value: 'a' },
      { name: 'trace', value: 'b' },
      { name: 'empty', value: null },
    ],
    timestamp: '2026-12-25T10:15:00.123Z',
    partition: 0,
    offset: 42,
    truncated: true,
    valueBytes: 70000,
  };

  it('samples with POST /api/connections/sample, sending count only when it is given', async () => {
    const { api, sent } = client(() =>
      json(200, { messages: [], outcome: 'idle' }),
    );
    const extra = { name: 'local', topic: 'orders', extra: 'x' };
    await api.sampleConnection(extra);
    await api.sampleConnection({ name: 'local', topic: 'orders', count: 5 });
    // A count present but undefined, as a caller spreading a form may send.
    await api.sampleConnection({
      name: 'local',
      topic: 'orders',
      count: undefined,
    } as never);
    expect(new URL(sent[0]?.url ?? '').pathname).toBe(
      '/api/connections/sample',
    );
    expect(sent[0]?.init?.method).toBe('POST');
    expect(JSON.parse(sent[0]?.init?.body as string)).toEqual({
      name: 'local',
      topic: 'orders',
    });
    expect(JSON.parse(sent[1]?.init?.body as string)).toEqual({
      name: 'local',
      topic: 'orders',
      count: 5,
    });
    expect(sent[2]?.init?.body).toBe('{"name":"local","topic":"orders"}');
  });

  it('answers a sample unchanged: a null key, base64, repeated and null headers, truncation', async () => {
    const sample = { messages: [message], outcome: 'idle' };
    expect(
      await client(() => json(200, sample)).api.sampleConnection({
        name: 'local',
        topic: 'orders',
      }),
    ).toEqual({ kind: 'ok', value: sample });
  });

  it('reads an empty sample as an answer, not a failure', async () => {
    const empty = { messages: [], outcome: 'timeout' };
    expect(
      await client(() => json(200, empty)).api.sampleConnection({
        name: 'local',
        topic: 'orders',
      }),
    ).toEqual({ kind: 'ok', value: empty });
  });

  it("reads a sample refusal as the endpoint's own error, with its status and problems", async () => {
    const topicMissing = {
      error: 'topicMissing',
      message: 'there is no topic with this name on this cluster',
    };
    expect(
      await client(() => json(404, topicMissing)).api.sampleConnection({
        name: 'local',
        topic: 'gone',
      }),
    ).toEqual({ kind: 'error', status: 404, error: topicMissing });
    const invalid = {
      error: 'invalid',
      message: 'm',
      problems: [{ pointer: '/count', message: 'at most 100' }],
    };
    expect(
      await client(() => json(400, invalid)).api.sampleConnection({
        name: 'local',
        topic: 'orders',
        count: 101,
      }),
    ).toEqual({ kind: 'error', status: 400, error: invalid });
  });

  it('refuses a sampled message with a property the schema does not have', async () => {
    const odd = { messages: [{ ...message, extra: 1 }], outcome: 'count' };
    expect(
      await client(() => json(200, odd)).api.sampleConnection({
        name: 'local',
        topic: 'orders',
      }),
    ).toEqual({ kind: 'failed', status: 200 });
  });
});

describe('the message set methods (#28)', () => {
  const sha = 'a'.repeat(64);
  const written = { sha256: 'b'.repeat(64) };
  const list = {
    present: true,
    sha256: sha,
    sets: [{ name: 'orders', count: 2 }],
  };
  const set: MessagesSet = {
    name: 'orders',
    messages: [
      {
        key: null,
        value: '/wA=',
        valueEncoding: 'base64',
        valueType: 'text',
        headers: [
          { name: 'trace', value: 'b' },
          { name: 'trace', value: 'a' },
          { name: 'none', value: null },
          { name: 'bin', value: 'AP8=', valueEncoding: 'base64' },
        ],
      },
      { key: '', value: ' {"b": 1.0}\r\n', valueType: 'json', headers: [] },
      {
        key: 'AAE=',
        keyEncoding: 'base64',
        value: '',
        valueType: 'text',
        headers: [],
      },
    ],
    sha256: sha,
  };
  const path = '/api/pipelines/messages/set';
  const bodyOf = (request: Sent | undefined) =>
    JSON.parse(request?.init?.body as string) as unknown;

  it('lists with GET and the root and directory, the directory only when there is one', async () => {
    const { api, sent } = client(() => json(200, list));
    expect(
      await api.listMessageSets({ root: '/home/user/code', directory: 'a' }),
    ).toEqual({ kind: 'ok', value: list });
    await api.listMessageSets({ root: '/home/user/single' });
    const [first, second] = sent.map((request) => new URL(request.url));
    expect(sent.map((request) => request.init?.method)).toEqual(['GET', 'GET']);
    expect(first?.pathname).toBe('/api/pipelines/messages');
    expect([...(first?.searchParams ?? [])]).toEqual([
      ['root', '/home/user/code'],
      ['directory', 'a'],
    ]);
    expect(second?.pathname).toBe('/api/pipelines/messages');
    expect([...(second?.searchParams ?? [])]).toEqual([
      ['root', '/home/user/single'],
    ]);
  });

  it('reads a pipeline with no messages file as an answer, not an error', async () => {
    const none = { present: false, sets: [] };
    const { api } = client(() => json(200, none));
    expect(await api.listMessageSets({ root: '/x' })).toEqual({
      kind: 'ok',
      value: none,
    });
  });

  it('reads one set with GET and its name', async () => {
    const { api, sent } = client(() => json(200, set));
    await api.readMessageSet({
      root: '/home/user/code',
      directory: 'a',
      name: 'orders',
    });
    await api.readMessageSet({ root: '/home/user/single', name: 'orders' });
    const [first, second] = sent.map((request) => new URL(request.url));
    expect(sent.map((request) => request.init?.method)).toEqual(['GET', 'GET']);
    expect(first?.pathname).toBe(path);
    expect([...(first?.searchParams ?? [])]).toEqual([
      ['root', '/home/user/code'],
      ['directory', 'a'],
      ['name', 'orders'],
    ]);
    expect(second?.pathname).toBe(path);
    expect([...(second?.searchParams ?? [])]).toEqual([
      ['root', '/home/user/single'],
      ['name', 'orders'],
    ]);
  });

  it('answers a set unchanged: base64, a null and an empty key, repeated and null headers', async () => {
    const { api } = client(() => json(200, set));
    const answer = await api.readMessageSet({ root: '/x', name: 'orders' });
    expect(answer).toStrictEqual({ kind: 'ok', value: set });
  });

  it('saves with PUT and exactly the request fields, with either guard', async () => {
    const { api, sent } = client(() => json(200, written));
    expect(
      await api.saveMessageSet({
        root: '/home/user/code',
        directory: 'a',
        name: 'orders',
        messages: set.messages,
        expectedSha256: sha,
      }),
    ).toEqual({ kind: 'ok', value: written });
    await api.saveMessageSet({
      root: '/home/user/single',
      name: 'orders',
      messages: [],
      expectedAbsent: true,
    });
    for (const request of sent) {
      expect(request.init?.method).toBe('PUT');
      const url = new URL(request.url);
      expect(url.pathname).toBe(path);
      expect(url.search).toBe('');
      expect(new Headers(request.init?.headers).get('Content-Type')).toBe(
        'application/json',
      );
    }
    expect(bodyOf(sent[0])).toStrictEqual({
      root: '/home/user/code',
      directory: 'a',
      name: 'orders',
      messages: set.messages,
      expectedSha256: sha,
    });
    expect(bodyOf(sent[1])).toStrictEqual({
      root: '/home/user/single',
      name: 'orders',
      messages: [],
      expectedAbsent: true,
    });
  });

  it('takes exactly one of the hash and expectedAbsent, by its type', () => {
    const { api } = client(() => json(200, written));
    const write = { root: '/x', name: 'orders', messages: [] };
    // @ts-expect-error neither expectation
    void api.saveMessageSet({ ...write });
    const both = {
      ...write,
      expectedSha256: sha,
      expectedAbsent: true as const,
    };
    // @ts-expect-error both expectations
    void api.saveMessageSet(both);
  });

  it('deletes with DELETE and exactly the request fields', async () => {
    const { api, sent } = client(() => json(200, written));
    expect(
      await api.deleteMessageSet({
        root: '/home/user/code',
        directory: 'a',
        name: 'orders',
        expectedSha256: sha,
      }),
    ).toEqual({ kind: 'ok', value: written });
    await api.deleteMessageSet({
      root: '/home/user/single',
      name: 'orders',
      expectedSha256: sha,
    });
    expect(sent.map((request) => request.init?.method)).toEqual([
      'DELETE',
      'DELETE',
    ]);
    expect(sent.map((request) => new URL(request.url).pathname)).toEqual([
      path,
      path,
    ]);
    expect(bodyOf(sent[0])).toStrictEqual({
      root: '/home/user/code',
      directory: 'a',
      name: 'orders',
      expectedSha256: sha,
    });
    expect(bodyOf(sent[1])).toStrictEqual({
      root: '/home/user/single',
      name: 'orders',
      expectedSha256: sha,
    });
  });

  it('reads a changed file as a typed error with the hash it has now', async () => {
    const changed = {
      error: 'changed',
      message: 'the saved messages changed, so nothing was written',
      sha256: 'c'.repeat(64),
    };
    const { api } = client(() => json(409, changed));
    expect(
      await api.saveMessageSet({
        root: '/x',
        name: 'orders',
        messages: [],
        expectedSha256: sha,
      }),
    ).toEqual({ kind: 'error', status: 409, error: changed });
  });

  it('reads a typed 404 as notFound, and only the uniform 404 as a rejection', async () => {
    const notFound = { error: 'notFound', message: 'there is no such set' };
    const read = { root: '/x', name: 'orders' };
    expect(
      await client(() => json(404, notFound)).api.readMessageSet(read),
    ).toEqual({ kind: 'error', status: 404, error: notFound });
    expect(await client(rejection).api.readMessageSet(read)).toEqual({
      kind: 'rejected',
    });
  });
});

describe('the replay method (#30)', () => {
  const path = '/api/pipelines/replay';
  const bodyOf = (request: Sent | undefined) =>
    JSON.parse(request?.init?.body as string) as unknown;
  // A result built from the shared fixtures' valid stages, every divergence
  // kind included, so the answer goes through the generated schema whole.
  const result: ReplayResult = {
    messages: shared.stages.valid.map((entry, index) => ({
      index,
      stages: [entry.body as unknown as ReplayStage],
      outcome: 'ok',
    })),
    divergences: shared.divergenceKinds.all.map((kind) => ({
      kind: kind as ReplayResult['divergences'][number]['kind'],
      message: `The ${kind} divergence.`,
    })),
  };

  it('sends a POST naming the set, the directory only when there is one, and no messages', async () => {
    const { api, sent } = client(() => json(200, result));
    await api.replayPipeline({
      root: '/home/user/code',
      directory: 'a',
      setName: 'orders',
    });
    await api.replayPipeline({ root: '/home/user/single', setName: 'orders' });
    expect(sent.map((request) => request.init?.method)).toEqual([
      'POST',
      'POST',
    ]);
    expect(sent.map((request) => new URL(request.url).pathname)).toEqual([
      path,
      path,
    ]);
    expect(sent.map((request) => new URL(request.url).search)).toEqual([
      '',
      '',
    ]);
    expect(bodyOf(sent[0])).toEqual({
      root: '/home/user/code',
      directory: 'a',
      setName: 'orders',
    });
    expect(bodyOf(sent[1])).toEqual({
      root: '/home/user/single',
      setName: 'orders',
    });
    expect(bodyOf(sent[0])).not.toHaveProperty('messages');
    expect(bodyOf(sent[1])).not.toHaveProperty('messages');
    expect(bodyOf(sent[1])).not.toHaveProperty('directory');
    expect(new Headers(sent[0]?.init?.headers).get('Content-Type')).toBe(
      'application/json',
    );
  });

  it('answers a 200 result unchanged', async () => {
    expect(result.messages.length).toBeGreaterThan(0);
    const { api } = client(() => json(200, result));
    expect(await api.replayPipeline({ root: '/x', setName: 'orders' })).toEqual(
      { kind: 'ok', value: result },
    );
  });

  it('reads a typed 404 as its error and the uniform 404 as a rejection', async () => {
    const notFound = {
      error: 'notFound',
      message: 'There is no saved message set of this name.',
    };
    expect(
      await client(() => json(404, notFound)).api.replayPipeline({
        root: '/x',
        setName: 'gone',
      }),
    ).toEqual({ kind: 'error', status: 404, error: notFound });
    expect(
      await client(rejection).api.replayPipeline({
        root: '/x',
        setName: 'orders',
      }),
    ).toEqual({ kind: 'rejected' });
  });
});

describe('the working-copy calls (#43)', () => {
  const revision = 'a'.repeat(32);
  const snapshot = '20261122T101500Z-0a1b2c3d';
  const review = {
    root: '/home/user/code',
    directory: 'orders',
    revision,
    files: [
      {
        path: 'src/main.py',
        change: 'modified',
        state: 'ready',
        baseText: 'a\r\n',
        stagedText: 'a\n',
      },
    ],
    unreadable: false,
    snapshots: [],
  };
  const report = {
    root: '/home/user/code',
    directory: 'orders',
    snapshot,
    complete: true,
    files: [{ path: 'src/main.py', result: 'written' }],
  };

  it('reviews with GET and the root and directory as the open route takes them', async () => {
    const { api, sent } = client(() => json(200, review));
    expect(
      await api.reviewWorkcopy({
        root: '/home/user/code',
        directory: 'orders',
      }),
    ).toEqual({ kind: 'ok', value: review });
    await api.reviewWorkcopy({ root: '/home/user/single' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/workcopies/review');
    expect([...first.searchParams.keys()]).toEqual(['root', 'directory']);
    expect([...new URL(sent[1]?.url ?? '').searchParams.keys()]).toEqual([
      'root',
    ]);
  });

  it('applies, restores, discards and removes with exactly the request fields', async () => {
    const { api, sent } = client((url) =>
      url.endsWith('/discard')
        ? json(200, { root: '/r', discarded: 1 })
        : url.endsWith('/snapshot')
          ? json(200, { root: '/r', snapshot })
          : json(200, report),
    );
    expect(
      await api.applyWorkcopy({
        root: '/home/user/code',
        directory: 'orders',
        revision,
      }),
    ).toEqual({ kind: 'ok', value: report });
    await api.restoreSnapshot({ root: '/r', snapshot });
    await api.discardWorkcopy({ root: '/r', revision });
    await api.removeSnapshot({ root: '/r', snapshot });
    const shapes = sent.map((request) => [
      new URL(request.url).pathname,
      request.init?.method,
      JSON.parse(request.init?.body as string) as unknown,
    ]);
    expect(shapes).toEqual([
      [
        '/api/workcopies/apply',
        'POST',
        { root: '/home/user/code', directory: 'orders', revision },
      ],
      ['/api/workcopies/restore', 'POST', { root: '/r', snapshot }],
      ['/api/workcopies/discard', 'POST', { root: '/r', revision }],
      ['/api/workcopies/snapshot', 'DELETE', { root: '/r', snapshot }],
    ]);
    for (const request of sent) {
      expect(new Headers(request.init?.headers).get('Content-Type')).toBe(
        'application/json',
      );
    }
  });

  it("reads a drift as the endpoint's own error, with every file", async () => {
    const drift = {
      error: 'drift',
      message: 'm',
      drift: [{ path: 'src/a.py', now: 'changed' }],
    };
    expect(
      await client(() => json(409, drift)).api.applyWorkcopy({
        root: '/r',
        revision,
      }),
    ).toEqual({ kind: 'error', status: 409, error: drift });
  });
});

describe('the generated-files methods (#70)', () => {
  const pipelineSha256 = 'a'.repeat(64);
  const preview = {
    root: '/home/user/code',
    directory: 'orders',
    pipelineSha256,
    files: [
      {
        path: 'main.py',
        status: 'modified',
        expectedSha256: 'b'.repeat(64),
        diskText: 'yours\n',
        generatedText: 'generated\n',
      },
    ],
  };
  const report = {
    files: [{ path: 'main.py', status: 'discarded' }],
    manifestWritten: true,
  };

  it('previews with GET and the location as the open route takes it, directory omitted when absent', async () => {
    const { api, sent } = client(() => json(200, preview));
    expect(
      await api.previewGenerated({
        root: '/home/user/code',
        directory: 'orders',
      }),
    ).toEqual({ kind: 'ok', value: preview });
    await api.previewGenerated({ root: '/home/user/single' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/pipelines/generated/preview');
    expect([...first.searchParams.keys()]).toEqual(['root', 'directory']);
    expect(sent[0]?.init?.method).toBe('GET');
    expect([...new URL(sent[1]?.url ?? '').searchParams.keys()]).toEqual([
      'root',
    ]);
  });

  it('resolves with POST and exactly the request fields, directory omitted when absent', async () => {
    const { api, sent } = client(() => json(200, report));
    expect(
      await api.resolveGenerated({
        root: '/home/user/code',
        directory: 'orders',
        pipelineSha256,
        choices: [
          {
            path: 'main.py',
            action: 'discard',
            expectedSha256: 'b'.repeat(64),
          },
        ],
      }),
    ).toEqual({ kind: 'ok', value: report });
    await api.resolveGenerated({
      root: '/home/user/single',
      pipelineSha256,
      choices: [],
    });
    const shapes = sent.map((request) => [
      new URL(request.url).pathname,
      request.init?.method,
      JSON.parse(request.init?.body as string) as unknown,
    ]);
    expect(shapes).toEqual([
      [
        '/api/pipelines/generated/resolve',
        'POST',
        {
          root: '/home/user/code',
          directory: 'orders',
          pipelineSha256,
          choices: [
            {
              path: 'main.py',
              action: 'discard',
              expectedSha256: 'b'.repeat(64),
            },
          ],
        },
      ],
      [
        '/api/pipelines/generated/resolve',
        'POST',
        {
          root: '/home/user/single',
          pipelineSha256,
          choices: [],
        },
      ],
    ]);
  });

  it('reads typed errors, rejections and transport failures through the generated Zod', async () => {
    const unavailable = { error: 'unavailable', message: 'm' };
    expect(
      await client(() => json(503, unavailable)).api.previewGenerated({
        root: '/x',
      }),
    ).toEqual({ kind: 'error', status: 503, error: unavailable });
    const changed = { error: 'changed', message: 'm' };
    expect(
      await client(() => json(409, changed)).api.resolveGenerated({
        root: '/x',
        pipelineSha256,
        choices: [],
      }),
    ).toEqual({ kind: 'error', status: 409, error: changed });
    expect(
      await client(rejection).api.previewGenerated({ root: '/x' }),
    ).toEqual({ kind: 'rejected' });
    expect(
      await client(() =>
        Promise.reject(new TypeError('Failed to fetch')),
      ).api.resolveGenerated({ root: '/x', pipelineSha256, choices: [] }),
    ).toEqual({ kind: 'unreachable' });
    // An answer the generated schema does not accept is not trusted as data.
    expect(
      await client(() =>
        json(200, { ...preview, files: [{ path: 'x', status: 'written' }] }),
      ).api.previewGenerated({ root: '/x' }),
    ).toEqual({ kind: 'failed', status: 200 });
  });
});

describe('the conflict methods and answers (#44)', () => {
  const report = {
    root: '/home/user/code',
    directory: 'orders',
    files: [
      {
        path: 'main.py',
        state: 'parsed',
        sha256: 'a'.repeat(64),
        findings: [
          {
            outcome: 'conflict',
            reliability: 'reliable',
            reason: 'keptGraph',
            message: 'm',
            blockId: 'filter-1',
            graph: { expression: 'a > 1' },
            source: { expression: 'a > 2' },
          },
        ],
        messages: [],
      },
    ],
    blocked: true,
  };
  const refusal = { error: 'conflict', message: 'm', report };
  const revision = 'a'.repeat(32);

  it('queries with GET, the root and the directory only when defined, and never a path', async () => {
    const { api, sent } = client(() => json(200, report));
    expect(
      await api.queryConflicts({
        root: '/home/user/code',
        directory: 'orders',
      }),
    ).toEqual({ kind: 'ok', value: report });
    await api.queryConflicts({ root: '/home/user/single' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/pipelines/conflicts');
    expect(sent[0]?.init?.method).toBe('GET');
    expect([...first.searchParams.entries()]).toEqual([
      ['root', '/home/user/code'],
      ['directory', 'orders'],
    ]);
    expect([...new URL(sent[1]?.url ?? '').searchParams.entries()]).toEqual([
      ['root', '/home/user/single'],
    ]);
    for (const request of sent) {
      expect(new URL(request.url).searchParams.has('path')).toBe(false);
    }
  });

  it('resolves with POST and exactly the request fields, directory omitted when absent', async () => {
    const resolved = {
      resolved: 1,
      report: { ...report, files: [], blocked: false },
    };
    const { api, sent } = client(() => json(200, resolved));
    expect(
      await api.resolveConflicts({
        root: '/home/user/code',
        directory: 'orders',
        resolutions: [
          {
            path: 'main.py',
            blockId: 'filter-1',
            choice: 'keepGraph',
            extra: 'dropped',
          } as never,
        ],
      }),
    ).toEqual({ kind: 'ok', value: resolved });
    await api.resolveConflicts({
      root: '/home/user/single',
      resolutions: [{ path: 'a.py', blockId: 'map-2', choice: 'keepSource' }],
    });
    const shapes = sent.map((request) => [
      new URL(request.url).pathname,
      request.init?.method,
      JSON.parse(request.init?.body as string) as unknown,
    ]);
    expect(shapes).toEqual([
      [
        '/api/pipelines/conflicts/resolve',
        'POST',
        {
          root: '/home/user/code',
          directory: 'orders',
          resolutions: [
            { path: 'main.py', blockId: 'filter-1', choice: 'keepGraph' },
          ],
        },
      ],
      [
        '/api/pipelines/conflicts/resolve',
        'POST',
        {
          root: '/home/user/single',
          resolutions: [
            { path: 'a.py', blockId: 'map-2', choice: 'keepSource' },
          ],
        },
      ],
    ]);
  });

  it('reads a ConflictError from both routes, and a body neither schema takes as failed', async () => {
    const unavailable = { error: 'unavailable', message: 'm' };
    expect(
      await client(() => json(503, unavailable)).api.queryConflicts({
        root: '/x',
      }),
    ).toEqual({ kind: 'error', status: 503, error: unavailable });
    expect(
      await client(() => json(409, refusal)).api.resolveConflicts({
        root: '/x',
        resolutions: [{ path: 'a.py', blockId: 'map-1', choice: 'keepSource' }],
      }),
    ).toEqual({ kind: 'error', status: 409, error: refusal });
    expect(
      await client(() => json(200, { files: [] })).api.queryConflicts({
        root: '/x',
      }),
    ).toEqual({ kind: 'failed', status: 200 });
  });

  it("reads an apply's 409 conflict as a ConflictError with its report", async () => {
    const result = await client(() => json(409, refusal)).api.applyWorkcopy({
      root: '/r',
      revision,
    });
    expect(result).toEqual({ kind: 'error', status: 409, error: refusal });
    expect(result.kind === 'error' && isConflictRefusal(result.error)).toBe(
      true,
    );
  });

  it("keeps an apply's changed and drift as the WorkcopyError they are", async () => {
    const drift = {
      error: 'drift',
      message: 'm',
      drift: [{ path: 'src/a.py', now: 'changed' }],
    };
    const changed = { error: 'changed', message: 'm' };
    for (const body of [drift, changed]) {
      const result = await client(() => json(409, body)).api.applyWorkcopy({
        root: '/r',
        revision,
      });
      expect(result).toEqual({ kind: 'error', status: 409, error: body });
      expect(result.kind === 'error' && isConflictRefusal(result.error)).toBe(
        false,
      );
    }
  });

  it("reads a save's 409 conflict with its report, and keeps changed a PipelinesError", async () => {
    const save = {
      root: '/home/user/code',
      directory: 'orders',
      pipeline: { id: 'orders' } as never,
      expectedSha256: 'a'.repeat(64),
    };
    const refused = await client(() => json(409, refusal)).api.savePipeline(
      save,
    );
    expect(refused).toEqual({ kind: 'error', status: 409, error: refusal });
    expect(refused.kind === 'error' && isConflictRefusal(refused.error)).toBe(
      true,
    );
    const changed = { error: 'changed', message: 'm', sha256: 'c'.repeat(64) };
    const stale = await client(() => json(409, changed)).api.savePipeline(save);
    expect(stale).toEqual({ kind: 'error', status: 409, error: changed });
    expect(stale.kind === 'error' && isConflictRefusal(stale.error)).toBe(
      false,
    );
  });

  it('answers failed for an apply or save body that matches neither error', async () => {
    const neither = { error: 'conflict', message: 'm', drift: [] };
    expect(
      await client(() => json(409, neither)).api.applyWorkcopy({
        root: '/r',
        revision,
      }),
    ).toEqual({ kind: 'failed', status: 409 });
    expect(
      await client(() => json(409, neither)).api.savePipeline({
        root: '/r',
        pipeline: { id: 'p' } as never,
        expectedSha256: 'a'.repeat(64),
      }),
    ).toEqual({ kind: 'failed', status: 409 });
  });

  it('calls a refusal only kind conflict with a report', () => {
    expect(isConflictRefusal(refusal)).toBe(true);
    expect(isConflictRefusal({ error: 'conflict', message: 'm' })).toBe(false);
    expect(isConflictRefusal({ error: 'unavailable', message: 'm' })).toBe(
      false,
    );
  });
});

describe('the deploy methods (#32)', () => {
  const report = {
    steps: [
      { step: 'prerequisites', status: 'ok' },
      { step: 'validation', status: 'ok' },
      { step: 'environment', status: 'ok' },
      { step: 'generate', status: 'ok' },
      { step: 'up', status: 'ok', output: 'fake-up-ok\n' },
      { step: 'cleanup', status: 'skipped' },
    ],
    findings: [],
  };
  const status = {
    running: false,
    tail: [] as string[],
    state: 'unknown',
    derivedAt: '2026-12-19T00:00:00Z',
  };

  it('deploys and cancels with POST and exactly the location fields, directory omitted when absent', async () => {
    const { api, sent } = client(() => json(200, report));
    expect(
      await api.deployPipeline({
        root: '/home/user/code',
        directory: 'orders',
      }),
    ).toEqual({ kind: 'ok', value: report });
    await api.deployPipeline({ root: '/home/user/single' });
    const shapes = sent.map((request) => [
      new URL(request.url).pathname,
      request.init?.method,
      JSON.parse(request.init?.body as string) as unknown,
    ]);
    expect(shapes).toEqual([
      [
        '/api/pipelines/deploy',
        'POST',
        { root: '/home/user/code', directory: 'orders' },
      ],
      ['/api/pipelines/deploy', 'POST', { root: '/home/user/single' }],
    ]);

    const cancelling = client(() => json(200, status));
    expect(
      await cancelling.api.cancelDeploy({
        root: '/home/user/code',
        directory: 'orders',
      }),
    ).toEqual({ kind: 'ok', value: status });
    const request = cancelling.sent[0];
    expect(new URL(request?.url ?? '').pathname).toBe(
      '/api/pipelines/deploy/cancel',
    );
    expect(request?.init?.method).toBe('POST');
    expect(JSON.parse(request?.init?.body as string) as unknown).toEqual({
      root: '/home/user/code',
      directory: 'orders',
    });
  });

  it.each([
    ['stopPipeline', '/api/pipelines/down'],
    ['recreatePipeline', '/api/pipelines/recreate'],
  ] as const)(
    '%s sends POST to %s with exactly the location fields (#33)',
    async (method, path) => {
      const { api, sent } = client(() => json(200, report));
      expect(
        await api[method]({ root: '/home/user/code', directory: 'orders' }),
      ).toEqual({ kind: 'ok', value: report });
      await api[method]({ root: '/home/user/single' });
      expect(
        sent.map((request) => [
          new URL(request.url).pathname,
          request.init?.method,
          JSON.parse(request.init?.body as string) as unknown,
        ]),
      ).toEqual([
        [path, 'POST', { root: '/home/user/code', directory: 'orders' }],
        [path, 'POST', { root: '/home/user/single' }],
      ]);
    },
  );

  it('reads the status with GET and the location as the open route takes it', async () => {
    const { api, sent } = client(() => json(200, status));
    expect(
      await api.deployStatus({ root: '/home/user/code', directory: 'orders' }),
    ).toEqual({ kind: 'ok', value: status });
    await api.deployStatus({ root: '/home/user/single' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/pipelines/deploy');
    expect([...first.searchParams.keys()]).toEqual(['root', 'directory']);
    expect(sent[0]?.init?.method).toBe('GET');
    expect([...new URL(sent[1]?.url ?? '').searchParams.keys()]).toEqual([
      'root',
    ]);
  });

  it('carries the typed busy error, not a failure', async () => {
    const failure = {
      error: 'busy',
      message: 'a deploy is already running for this pipeline',
    };
    const { api } = client(() => json(409, failure));
    expect(
      await api.deployPipeline({
        root: '/home/user/code',
        directory: 'orders',
      }),
    ).toEqual({ kind: 'error', status: 409, error: failure });
  });

  it('carries the typed unsupported refusal of a deploy and a recreate (#45)', async () => {
    const failure = {
      error: 'unsupported',
      message:
        'host networking works only on Linux: choose Docker (bridge) networking for this pipeline',
    };
    const { api } = client(() => json(422, failure));
    const location = { root: '/home/user/code', directory: 'orders' };
    expect(await api.deployPipeline(location)).toEqual({
      kind: 'error',
      status: 422,
      error: failure,
    });
    expect(await api.recreatePipeline(location)).toEqual({
      kind: 'error',
      status: 422,
      error: failure,
    });
  });
});

describe('the log snapshot method (#34)', () => {
  const empty = {
    following: false,
    lastSeq: 0,
    droppedBefore: 0,
    lines: [] as unknown[],
  };
  const full = {
    generation: 'log-0123456789abcdef',
    following: false,
    ended: 'replaced',
    lastSeq: 3,
    firstSeq: 2,
    droppedBefore: 1,
    lines: [
      { seq: 2, stream: 'out', text: '{"level":"info","msg":"two"}' },
      { seq: 3, stream: 'err', text: 'three' },
    ],
  };

  it('reads with GET on the logs route, the location as the open route takes it', async () => {
    const { api, sent } = client(() => json(200, empty));
    await api.deployLogs({ root: '/home/user/code', directory: 'orders' });
    await api.deployLogs({ root: '/home/user/single' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/pipelines/logs');
    expect([...first.searchParams.entries()]).toEqual([
      ['root', '/home/user/code'],
      ['directory', 'orders'],
    ]);
    expect(sent[0]?.init?.method).toBe('GET');
    const second = new URL(sent[1]?.url ?? '');
    expect(second.pathname).toBe('/api/pipelines/logs');
    expect([...second.searchParams.entries()]).toEqual([
      ['root', '/home/user/single'],
    ]);
  });

  it('reads an empty snapshot with no generation', async () => {
    const { api } = client(() => json(200, empty));
    const result = await api.deployLogs({ root: '/home/user/single' });
    expect(result).toEqual({ kind: 'ok', value: empty });
    expect(result.kind === 'ok' && 'generation' in result.value).toBe(false);
  });

  it('reads a full snapshot unchanged', async () => {
    const { api } = client(() => json(200, full));
    expect(
      await api.deployLogs({ root: '/home/user/code', directory: 'orders' }),
    ).toEqual({ kind: 'ok', value: full });
  });

  it('carries a typed notFound, not a rejection', async () => {
    const failure = {
      error: 'notFound',
      message: 'no pipeline in this directory',
    };
    const { api } = client(() => json(404, failure));
    expect(
      await api.deployLogs({ root: '/home/user/code', directory: 'gone' }),
    ).toEqual({ kind: 'error', status: 404, error: failure });
  });
});

describe('the import methods (#96)', () => {
  const list = { roots: [] as unknown[] };
  const detection = {
    languages: [],
    candidates: [],
    outcome: 'noSupportedLanguage',
    message: 'No supported source files were found here.',
    stopped: false,
    warnings: [],
  };
  const answer = {
    language: 'python',
    entryPoint: 'main.py',
    pipeline: { language: 'python', blocks: [], warnings: [] },
  };

  it('lists the importable directories with GET and no query at all', async () => {
    const { api, sent } = client(() => json(200, list));
    expect(await api.listImportable()).toEqual({ kind: 'ok', value: list });
    const url = new URL(sent[0]?.url ?? '');
    expect(url.pathname).toBe('/api/imports');
    expect([...url.searchParams.keys()]).toEqual([]);
    expect(sent[0]?.init?.method).toBe('GET');
  });

  it('detects with GET and the location as the open route takes it', async () => {
    const { api, sent } = client(() => json(200, detection));
    expect(
      await api.detectImport({ root: '/home/user/code', directory: 'orders' }),
    ).toEqual({ kind: 'ok', value: detection });
    await api.detectImport({ root: '/home/user/single' });
    const first = new URL(sent[0]?.url ?? '');
    expect(first.pathname).toBe('/api/imports/detect');
    expect([...first.searchParams.keys()]).toEqual(['root', 'directory']);
    expect(sent[0]?.init?.method).toBe('GET');
    // The root itself: no directory parameter at all, never an empty one.
    expect([...new URL(sent[1]?.url ?? '').searchParams.keys()]).toEqual([
      'root',
    ]);
  });

  it('imports with POST and exactly the location and the entry point', async () => {
    const { api, sent } = client(() => json(200, answer));
    expect(
      await api.importEntryPoint({
        root: '/home/user/code',
        directory: 'orders',
        entryPoint: 'src/worker.py',
      }),
    ).toEqual({ kind: 'ok', value: answer });
    await api.importEntryPoint({
      root: '/home/user/single',
      entryPoint: 'main.py',
    });
    const shapes = sent.map((request) => [
      new URL(request.url).pathname,
      request.init?.method,
      JSON.parse(request.init?.body as string) as unknown,
    ]);
    expect(shapes).toEqual([
      [
        '/api/imports',
        'POST',
        {
          root: '/home/user/code',
          directory: 'orders',
          entryPoint: 'src/worker.py',
        },
      ],
      [
        '/api/imports',
        'POST',
        { root: '/home/user/single', entryPoint: 'main.py' },
      ],
    ]);
  });

  it('carries a typed import error rather than a failure', async () => {
    const failure = {
      error: 'tooLarge',
      message: 'the entry point is over 1 MiB',
    };
    const { api } = client(() => json(413, failure));
    expect(
      await api.importEntryPoint({
        root: '/home/user/code',
        entryPoint: 'main.py',
      }),
    ).toEqual({ kind: 'error', status: 413, error: failure });
  });

  it('reads an answer that is not the endpoint shape as a failure, parsing nothing', async () => {
    const { api } = client(() => json(200, { language: 'python' }));
    expect(
      await api.importEntryPoint({
        root: '/home/user/code',
        entryPoint: 'main.py',
      }),
    ).toEqual({ kind: 'failed', status: 200 });
  });
});

describe('the import graph and edit methods (#97)', () => {
  const graph = importFixtures.graphs.valid[0]?.body;
  const sha256 = 'a'.repeat(64);
  const where = {
    root: '/home/user/code',
    directory: 'orders',
    entryPoint: 'main.go',
  };
  const shapes = (sent: Sent[]) =>
    sent.map((request) => [
      new URL(request.url).pathname,
      request.init?.method,
      JSON.parse(request.init?.body as string) as unknown,
    ]);

  it('asks for the graph with POST and exactly the location and the entry point', async () => {
    const { api, sent } = client(() => json(200, graph));
    expect(await api.importGraph(where)).toEqual({ kind: 'ok', value: graph });
    await api.importGraph({ root: '/home/user/single', entryPoint: 'main.go' });
    expect(shapes(sent)).toEqual([
      ['/api/imports/graph', 'POST', where],
      [
        '/api/imports/graph',
        'POST',
        { root: '/home/user/single', entryPoint: 'main.go' },
      ],
    ]);
  });

  it('sends an edit with its block and settings and nothing else, with and without a directory', async () => {
    const { api, sent } = client(() => json(200, graph));
    const settings = { topic: 'paid.v3', connection: 'local' };
    await api.editImport({
      ...where,
      sha256,
      action: 'edit',
      blockId: 'kafkaDestination-1',
      settings,
      // A field of another action is never sent.
      type: 'kafkaDestination',
    });
    await api.editImport({
      root: '/home/user/single',
      entryPoint: 'main.go',
      sha256,
      action: 'edit',
      blockId: 'kafkaSource-1',
      settings: { topic: 'orders.v2' },
    });
    expect(shapes(sent)).toEqual([
      [
        '/api/imports/edit',
        'POST',
        {
          ...where,
          sha256,
          action: 'edit',
          blockId: 'kafkaDestination-1',
          settings,
        },
      ],
      [
        '/api/imports/edit',
        'POST',
        {
          root: '/home/user/single',
          entryPoint: 'main.go',
          sha256,
          action: 'edit',
          blockId: 'kafkaSource-1',
          settings: { topic: 'orders.v2' },
        },
      ],
    ]);
  });

  it('sends an insert with its type and settings and nothing else', async () => {
    const { api, sent } = client(() => json(200, graph));
    await api.editImport({
      ...where,
      sha256,
      action: 'insert',
      type: 'kafkaDestination',
      settings: { topic: 'audit' },
      blockId: 'kafkaDestination-1',
    });
    await api.editImport({
      root: '/home/user/single',
      entryPoint: 'main.go',
      sha256,
      action: 'insert',
      type: 'kafkaDestination',
      settings: { topic: 'audit' },
    });
    expect(shapes(sent)).toEqual([
      [
        '/api/imports/edit',
        'POST',
        {
          ...where,
          sha256,
          action: 'insert',
          type: 'kafkaDestination',
          settings: { topic: 'audit' },
        },
      ],
      [
        '/api/imports/edit',
        'POST',
        {
          root: '/home/user/single',
          entryPoint: 'main.go',
          sha256,
          action: 'insert',
          type: 'kafkaDestination',
          settings: { topic: 'audit' },
        },
      ],
    ]);
  });

  it('sends a delete with its block and nothing else', async () => {
    const { api, sent } = client(() => json(200, graph));
    await api.editImport({
      ...where,
      sha256,
      action: 'delete',
      blockId: 'kafkaDestination-2',
      settings: { topic: 'audit' },
      type: 'kafkaDestination',
    });
    await api.editImport({
      root: '/home/user/single',
      entryPoint: 'main.go',
      sha256,
      action: 'delete',
      blockId: 'kafkaDestination-2',
    });
    expect(shapes(sent)).toEqual([
      [
        '/api/imports/edit',
        'POST',
        { ...where, sha256, action: 'delete', blockId: 'kafkaDestination-2' },
      ],
      [
        '/api/imports/edit',
        'POST',
        {
          root: '/home/user/single',
          entryPoint: 'main.go',
          sha256,
          action: 'delete',
          blockId: 'kafkaDestination-2',
        },
      ],
    ]);
  });

  it.each(importFixtures.editErrors.valid)(
    'reads the $name fixture as an ImportEditError from both routes',
    async ({ body }) => {
      const edited = await client(() => json(422, body)).api.editImport({
        ...where,
        sha256,
        action: 'delete',
        blockId: 'kafkaDestination-1',
      });
      expect(edited).toEqual({ kind: 'error', status: 422, error: body });
      expect(
        edited.kind === 'error' &&
          isImportEditError(edited.error) &&
          !isConflictRefusal(edited.error),
      ).toBe(true);
      expect(
        await client(() => json(422, body)).api.importGraph(where),
      ).toEqual({ kind: 'error', status: 422, error: body });
    },
  );

  it('reads a conflict that blocks the apply as a conflict refusal, not an import error', async () => {
    const report = conflictFixtures.reports.valid.find(
      (entry) => entry.name === 'a conflict that blocks the apply',
    )?.body;
    expect(report).toBeDefined();
    const refusal = { error: 'conflict', message: 'm', report };
    const result = await client(() => json(409, refusal)).api.editImport({
      ...where,
      sha256,
      action: 'delete',
      blockId: 'kafkaDestination-1',
    });
    expect(result).toEqual({ kind: 'error', status: 409, error: refusal });
    expect(result.kind === 'error' && isConflictRefusal(result.error)).toBe(
      true,
    );
    expect(result.kind === 'error' && isImportEditError(result.error)).toBe(
      false,
    );
  });

  it('reads a graph without its sha256 as a failure, from both routes', async () => {
    const partial: Record<string, unknown> = { ...graph };
    delete partial.sha256;
    expect(
      await client(() => json(200, partial)).api.importGraph(where),
    ).toEqual({ kind: 'failed', status: 200 });
    expect(
      await client(() => json(200, partial)).api.editImport({
        ...where,
        sha256,
        action: 'delete',
        blockId: 'kafkaDestination-1',
      }),
    ).toEqual({ kind: 'failed', status: 200 });
  });
});
