// The connection check against a real agent (#25): the page's own typed
// client and connections controller, and the real agent built from this
// checkout, started as dev/messages.test.ts starts it.
//
// What it holds above all is that no credential comes back. Two values made
// at run time are planted in stored connections, a password and a piece of a
// client key, and after every check they are looked for in every place a check
// can write to: the raw answer, the controller's state, the page drawn from
// it, the agent's log, and the files left in its configuration directory.
//
// The first group needs no Docker: the agent's PATH is a directory of the
// test's own, empty until a stand-in docker is written there. The second runs
// the real one, and is skipped unless KPV_TEST_DOCKER is set.

import { execFile, execFileSync } from 'node:child_process';
import { createHash, generateKeyPairSync, randomBytes } from 'node:crypto';
import { readFileSync } from 'node:fs';
import {
  chmod,
  mkdir,
  mkdtemp,
  readdir,
  readFile,
  rm,
  writeFile,
} from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { basename, join } from 'node:path';
import { promisify } from 'node:util';

import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';

import { createAgentClient, type AgentClient } from '../src/api/client.ts';
import { ConnectionsView } from '../src/connections/ConnectionsScreen.tsx';
import {
  createConnectionsController,
  type ConnectionCheck,
  type ConnectionsController,
} from '../src/connections/controller.ts';
import type { ConnectionField } from '../src/connections/form.ts';
import { agentModule, startAgent, type RunningAgent } from './agent-process.ts';

/** Building and starting the agent takes a while on a cold module cache. */
const startTimeout = 180_000;
/** One check with the stand-in docker, on a machine that is busy. */
const checkTimeout = 30_000;
/** The first real check builds the image. */
const liveTimeout = 420_000;

const probePath = '/api/connections/probe';

/** A certificate made for this test. The agent only checks that it parses. */
const certificate = `-----BEGIN CERTIFICATE-----
MIIBPDCB76ADAgECAhQz+ya5PXKbglI7JyN7sn6q7R26QjAFBgMrZXAwEzERMA8G
A1UEAwwIa3B2IHRlc3QwIBcNMjYxMjI1MDc0NzU0WhgPMjEyNjEyMDEwNzQ3NTRa
MBMxETAPBgNVBAMMCGtwdiB0ZXN0MCowBQYDK2VwAyEAbSATs6TwObB58h2oXqVl
d/+9Eb6ssNPqrY8xuyEU/+6jUzBRMB0GA1UdDgQWBBTHsDmg2i8oFq0Q2aiule9p
c4TMFzAfBgNVHSMEGDAWgBTHsDmg2i8oFq0Q2aiule9pc4TMFzAPBgNVHRMBAf8E
BTADAQH/MAUGAytlcANBALVcvsQk3rDPUQUFSKZZ16zFFsz/eHns8p5RdHTaQGiA
nQVvG/tNUZyfrYd7pXdU7HpF9qsLW/oAw6E6wSpNCg8=
-----END CERTIFICATE-----
`;

/** The values that must never come back, and how a check would carry them. */
interface Planted {
  password: string;
  /** The whole client key, as it is typed into the form. */
  key: string;
  /** A piece of the key's own private bytes, as its text spells them. */
  keyMarker: string;
  /** The same piece as the credential file carries it: base64 of the text. */
  keyMarkerEncoded: string;
}

function plant(): Planted {
  const key = generateKeyPairSync('ed25519')
    .privateKey.export({ type: 'pkcs8', format: 'pem' })
    .toString();
  // An Ed25519 key is one line of 64 characters whose last 32 bytes are the
  // private seed, so its last 40 characters are nothing but private bytes.
  const keyMarker = (key.split('\n')[1] ?? '').slice(-40);
  // Base64 encodes three characters at a time, so the part of the marker that
  // starts and ends on such a group is spelled the same inside the whole.
  const at = key.indexOf(keyMarker);
  const from = Math.ceil(at / 3) * 3;
  const to = Math.floor((at + keyMarker.length) / 3) * 3;
  return {
    password: `pw-${randomBytes(18).toString('hex')}`,
    key,
    keyMarker,
    keyMarkerEncoded: Buffer.from(key.slice(from, to)).toString('base64'),
  };
}

interface Setup {
  agent: RunningAgent;
  client: AgentClient;
  controller: ConnectionsController;
  home: string;
  planted: Planted;
  /** The body of every create request the page sent. */
  created: string[];
  /** The raw text of every answer to a check. */
  answers: string[];
  /** Everything the agent wrote to stderr so far. */
  log: () => string;
}

/** Waits until the controller has no request running. */
async function idle(controller: ConnectionsController, within = checkTimeout) {
  const deadline = Date.now() + within;
  const busy = () => {
    const { loading, saving, checks } = controller.current();
    return (
      loading ||
      saving ||
      [...checks.values()].some((check) => check.kind === 'running')
    );
  };
  while (busy()) {
    if (Date.now() > deadline) throw new Error('the controller is still busy');
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

/** Creates a connection through the controller's own form. */
async function create(
  controller: ConnectionsController,
  fields: Partial<Record<ConnectionField, string>>,
) {
  controller.startCreate();
  for (const [field, value] of Object.entries(fields)) {
    controller.edit(field as ConnectionField, value);
  }
  controller.save();
  await idle(controller);
  const { draft, refusal, failure, problem } = controller.current();
  expect({ refusal, failure, problem }).toEqual({
    refusal: {},
    failure: null,
    problem: null,
  });
  expect(draft).toBeNull();
}

/** An agent in a home of its own, with the two connections stored. */
async function setUp(
  environment: (home: string) => NodeJS.ProcessEnv,
): Promise<Setup> {
  const home = await mkdtemp(join(tmpdir(), 'kpv-connections-home-'));
  await mkdir(join(home, 'bin'));
  let log = '';
  const agent = await startAgent(
    (chunk) => {
      log += chunk.toString();
    },
    {
      ...environment(home),
      HOME: home,
      XDG_CONFIG_HOME: join(home, '.config'),
    },
  );
  const created: string[] = [];
  const answers: string[] = [];
  const client = createAgentClient(agent.token, {
    origin: agent.origin,
    fetch: async (input, init) => {
      const { pathname } = new URL(
        input instanceof Request ? input.url : String(input),
      );
      if (pathname === '/api/connections' && init?.method === 'POST') {
        created.push(typeof init.body === 'string' ? init.body : '');
      }
      const answer = await fetch(input, {
        ...init,
        headers: { ...init?.headers, Origin: agent.origin },
      });
      if (pathname === probePath) answers.push(await answer.clone().text());
      return answer;
    },
    WebSocket: class {
      constructor() {
        throw new Error('this test opens no channel');
      }
    } as unknown as new (url: string) => WebSocket,
  });
  const controller = createConnectionsController(client);
  const planted = plant();
  controller.setOnline(true);
  await idle(controller);
  const sasl = {
    bootstrapServers: '127.0.0.1:1',
    saslMechanism: 'PLAIN',
    saslUsername: 'svc',
    saslPassword: planted.password,
  };
  await create(controller, {
    name: 'password',
    securityProtocol: 'SASL_PLAINTEXT',
    ...sasl,
  });
  await create(controller, {
    name: 'client-key',
    securityProtocol: 'SASL_SSL',
    ...sasl,
    tlsClientCertificate: certificate,
    tlsClientKey: planted.key,
  });
  return {
    agent,
    client,
    controller,
    home,
    planted,
    created,
    answers,
    log: () => log,
  };
}

async function tearDown(setup: Setup | null) {
  if (setup === null) return;
  await setup.agent.stop();
  await rm(setup.home, { recursive: true, force: true });
}

/** Checks a connection through the controller, and answers how it ended. */
async function check(
  { controller }: Setup,
  name: string,
  topic = '',
  within = checkTimeout,
): Promise<ConnectionCheck | undefined> {
  controller.setTopic(name, topic);
  controller.test(name);
  expect(controller.current().checks.get(name)?.kind).toBe('running');
  await idle(controller, within);
  return controller.current().checks.get(name);
}

/** No planted value is anywhere a check could have put it. */
async function assertNoCredential(setup: Setup) {
  const { controller, planted, created, answers, home } = setup;
  // The values really were sent, so finding none of them means something.
  expect(created.some((body) => body.includes(planted.password))).toBe(true);
  expect(created.some((body) => body.includes(planted.keyMarker))).toBe(true);
  expect(answers.length).toBeGreaterThan(0);

  // What the agent wrote before it answered may still be in the pipe.
  await new Promise((resolve) => setTimeout(resolve, 50));
  const state = controller.current();
  const places = {
    'an answer to a check': answers.join('\n'),
    "the controller's state": JSON.stringify({
      ...state,
      topics: [...state.topics],
      checks: [...state.checks],
    }),
    'the page': renderToStaticMarkup(
      createElement(ConnectionsView, {
        state,
        actions: controller,
        onClose: () => undefined,
      }),
    ),
    "the agent's log": setup.log(),
  };
  const values = {
    'the password': planted.password,
    'the client key': planted.keyMarker,
    'the encoded client key': planted.keyMarkerEncoded,
  };
  for (const [where, text] of Object.entries(places)) {
    for (const [what, value] of Object.entries(values)) {
      // A boolean, so a failure does not print the value either.
      expect(text.includes(value), `${what} is in ${where}`).toBe(false);
    }
  }
  const files = await readdir(join(home, '.config'), { recursive: true });
  expect(
    files.filter((file) => /^probe-.*\.env$/.test(basename(file))),
  ).toEqual([]);
}

/**
 * A docker that answers what the agent asks for, and is careless: it copies
 * the credential file it is given to its own stderr. The probe's outcome is
 * chosen by the topic. It uses only what the shell itself has, because its
 * PATH holds nothing but itself.
 */
const standInDocker = `#!/bin/sh
case "$1 $2" in
  'info '*) echo 29.0 ;;
  'compose version') echo 'Docker Compose version v5.0' ;;
  'image inspect') echo sha256:0 ;;
  'run --rm')
    printf '%s\\n' "$*" >> "$HOME/argv"
    while [ $# -gt 0 ]; do
      if [ "$1" = --env-file ]; then file=$2; fi
      shift
    done
    topic=
    while IFS= read -r line; do
      printf '%s\\n' "$line" >&2
      printf '%s\\n' "$line" >> "$HOME/seen"
      case "$line" in KPV_PROBE_TOPIC=*) topic=\${line#*=} ;; esac
    done < "$file"
    case "$topic" in
      '') echo '{"outcome":"auth"}' ;;
      gone) echo '{"outcome":"topicMissing","topic":"missing"}' ;;
      *) echo '{"outcome":"ok","topic":"present"}' ;;
    esac ;;
esac
exit 0
`;

// The cases run in order: the stand-in is written after the case without it.
describe('the connection check on a real agent', () => {
  let setup: Setup | null = null;

  beforeAll(async () => {
    setup = await setUp((home) => ({ PATH: join(home, 'bin') }));
  }, startTimeout);

  afterAll(() => tearDown(setup));

  it('refuses a name no connection has', async () => {
    // Asked of the client: the controller sends nothing for such a name.
    const answer = await setup!.client.probeConnection({ name: 'nowhere' });
    expect(answer).toMatchObject({
      kind: 'error',
      status: 404,
      error: { error: 'notFound' },
    });
    await assertNoCredential(setup!);
  });

  it(
    'says that Docker is not installed',
    async () => {
      expect(await check(setup!, 'password')).toMatchObject({
        kind: 'refused',
        error: {
          error: 'prerequisites',
          sentences: ['Docker is not installed.'],
        },
      });
      await assertNoCredential(setup!);
    },
    checkTimeout,
  );

  describe('with a docker that repeats the credentials it is given', () => {
    beforeAll(async () => {
      const path = join(setup!.home, 'bin', 'docker');
      await writeFile(path, standInDocker);
      await chmod(path, 0o755);
    });

    /** The stand-in was given the value in its file, and not on its argv. */
    const assertHandedOver = async (value: string) => {
      const read = (name: string) => readFile(join(setup!.home, name), 'utf8');
      expect((await read('seen')).includes(value)).toBe(true);
      expect((await read('argv')).includes(value)).toBe(false);
    };

    it(
      'reads a rejected sign-in as reached and not signed in',
      async () => {
        expect(await check(setup!, 'password')).toMatchObject({
          topic: null,
          kind: 'done',
          result: {
            reachable: true,
            authenticated: false,
            failure: { kind: 'auth' },
          },
        });
        await assertHandedOver(setup!.planted.password);
        await assertNoCredential(setup!);
      },
      checkTimeout,
    );

    it(
      'reads a topic that exists as a success',
      async () => {
        const done = await check(setup!, 'password', 'orders');
        expect(done).toMatchObject({
          topic: 'orders',
          kind: 'done',
          result: { reachable: true, authenticated: true, topic: 'present' },
        });
        expect(done).not.toHaveProperty('result.failure');
        await assertNoCredential(setup!);
      },
      checkTimeout,
    );

    it(
      'reads a topic that is missing as signed in, and failed',
      async () => {
        expect(await check(setup!, 'password', 'gone')).toMatchObject({
          topic: 'gone',
          kind: 'done',
          result: {
            reachable: true,
            authenticated: true,
            topic: 'missing',
            failure: { kind: 'topicMissing' },
          },
        });
        await assertNoCredential(setup!);
      },
      checkTimeout,
    );

    it(
      'hands a client key to the check and to nothing else',
      async () => {
        expect(await check(setup!, 'client-key')).toMatchObject({
          kind: 'done',
          result: { failure: { kind: 'auth' } },
        });
        await assertHandedOver(setup!.planted.keyMarkerEncoded);
        await assertNoCredential(setup!);
      },
      checkTimeout,
    );
  });
});

/** The probe image's tag, as internal/probe's ImageTag makes it. */
function imageTag(): string {
  const read = (name: string) =>
    readFileSync(join(agentModule, 'internal', 'probe', name));
  const sum = createHash('sha256')
    .update(read('Dockerfile'))
    .update(Buffer.from([0]))
    .update(read('probe.py'))
    .digest('hex');
  return `kpv-probe:${sum.slice(0, 12)}`;
}

/** Why the live case cannot run here, naming the variable to set. */
function liveSkip(): string | null {
  if (!process.env['KPV_TEST_DOCKER']) return 'KPV_TEST_DOCKER is not set';
  if (process.env['KPV_TEST_PROBE_BUILD']) return null;
  try {
    execFileSync('docker', ['image', 'inspect', imageTag()], {
      stdio: 'ignore',
      timeout: 30_000,
    });
    return null;
  } catch {
    return 'the probe image is not built and KPV_TEST_PROBE_BUILD is not set';
  }
}

const skipped = liveSkip();

/** The probe containers there are, running or not. */
const probeContainers = async () => {
  const { stdout } = await promisify(execFile)('docker', [
    'ps',
    '-a',
    '--format',
    '{{.Names}}',
  ]);
  return stdout.split('\n').filter((name) => name.startsWith('kpv-probe-'));
};

describe.skipIf(skipped !== null)(
  `the connection check with a real Docker${skipped === null ? '' : ` (skipped: ${skipped})`}`,
  () => {
    let setup: Setup | null = null;

    beforeAll(async () => {
      setup = await setUp(() => {
        const environment: NodeJS.ProcessEnv = {};
        // The daemon the test itself talks to, whatever HOME says.
        for (const name of [
          'PATH',
          'DOCKER_HOST',
          'DOCKER_CONFIG',
          'DOCKER_CONTEXT',
        ]) {
          const value = process.env[name];
          if (value !== undefined) environment[name] = value;
        }
        return environment;
      });
    }, startTimeout);

    afterAll(() => tearDown(setup));

    it(
      'finds no broker at a closed port, and leaves no container behind',
      async () => {
        const before = await probeContainers();
        const done = await check(setup!, 'password', '', liveTimeout);
        expect(done).toMatchObject({
          kind: 'done',
          result: { reachable: false, failure: { kind: 'timeout' } },
        });
        expect(done).toHaveProperty(
          'result.checkedWith',
          expect.stringContaining('confluent-kafka'),
        );
        await assertNoCredential(setup!);
        expect(
          (await probeContainers()).filter((name) => !before.includes(name)),
        ).toEqual([]);
      },
      liveTimeout,
    );
  },
);
