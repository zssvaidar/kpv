// The connection screen rendered for its states (#24), to a string as the
// shell is.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type {
  ConnectionSummary,
  ProbeFailureKind,
  ProbeResult,
} from '@kpv/schema';
import { probeResultSchema } from '@kpv/schema';

import shared from '../../../../schema/fixtures/connections.json';
import {
  blockerWords,
  checkOutcome,
  failureTitles,
  networkExplanation,
  refusalWords,
} from './check-words.ts';
import type {
  CheckBlocker,
  ConnectionCheck,
  ConnectionsActions,
  ConnectionsState,
} from './controller.ts';
import { ConnectionsView, uncheckedWords } from './ConnectionsScreen.tsx';
import { draftFromSummary, emptyConnectionDraft } from './form.ts';

const nothing = () => undefined;
const actions: ConnectionsActions = {
  refresh: nothing,
  startCreate: nothing,
  startEdit: nothing,
  edit: nothing,
  toggleRemove: nothing,
  cancel: nothing,
  save: nothing,
  remove: nothing,
  confirm: nothing,
  cancelReport: nothing,
  setTopic: nothing,
  test: nothing,
};

const base: ConnectionsState = {
  session: true,
  online: true,
  list: [],
  loading: false,
  problem: null,
  draft: null,
  saving: false,
  refusal: {},
  failure: null,
  report: null,
  topics: new Map(),
  checks: new Map(),
};

const stored: ConnectionSummary = {
  name: 'eu',
  bootstrapServers: ['broker:9093'],
  securityProtocol: 'SASL_SSL',
  saslMechanism: 'SCRAM-SHA-256',
  saslUsername: 'svc',
  saslPasswordSet: true,
  tlsClientKeySet: false,
};

const render = (state: Partial<ConnectionsState>) =>
  renderToStaticMarkup(
    <ConnectionsView
      state={{ ...base, ...state }}
      actions={actions}
      onClose={nothing}
    />,
  );

const inputOf = (html: string, name: string) =>
  new RegExp(`<(input|textarea|select)[^>]*name="${name}"[^>]*>`).exec(
    html,
  )?.[0] ?? '';

describe('the connection screen', () => {
  it('lists every connection by name with its protocol and mechanism', () => {
    const plain: ConnectionSummary = {
      ...stored,
      name: 'local',
      securityProtocol: 'PLAINTEXT',
      saslPasswordSet: false,
    };
    delete plain.saslMechanism;
    const html = render({ list: [stored, plain] });
    expect(html).toMatch(
      /<th scope="row">eu<\/th><td>SASL_SSL<\/td><td>SCRAM-SHA-256<\/td>/,
    );
    expect(html).toMatch(
      /<th scope="row">local<\/th><td>PLAINTEXT<\/td><td>—<\/td>/,
    );
  });

  it('says when there are none', () => {
    expect(render({ list: [] })).toContain('No connections yet.');
  });

  it('shows only the protocol choice until one is made, preselecting none', () => {
    const html = render({ draft: emptyConnectionDraft() });
    expect(html).toContain(
      '<option value="" selected="">Choose a protocol</option>',
    );
    expect(html).not.toContain('data-group="sasl"');
    expect(html).not.toContain('data-group="tls"');
  });

  it('shows the SASL fields only for SASL_* and the TLS fields only for SSL and SASL_SSL', () => {
    const groups = (
      protocol: 'PLAINTEXT' | 'SSL' | 'SASL_PLAINTEXT' | 'SASL_SSL',
    ) => {
      const html = render({
        draft: { ...emptyConnectionDraft(), securityProtocol: protocol },
      });
      return [
        html.includes('data-group="sasl"'),
        html.includes('data-group="tls"'),
      ];
    };
    expect(groups('PLAINTEXT')).toEqual([false, false]);
    expect(groups('SSL')).toEqual([false, true]);
    expect(groups('SASL_PLAINTEXT')).toEqual([true, false]);
    expect(groups('SASL_SSL')).toEqual([true, true]);
  });

  it('puts each error next to its field with aria-invalid and aria-describedby, and cannot save', () => {
    const html = render({
      draft: {
        ...emptyConnectionDraft(),
        name: 'my cluster',
        bootstrapServers: 'b:1',
        securityProtocol: 'SASL_SSL',
      },
    });
    const name = inputOf(html, 'name');
    expect(name).toContain('aria-invalid="true"');
    expect(name).toContain('aria-describedby="connection-name-error"');
    expect(html).toContain('id="connection-name-error"');
    expect(inputOf(html, 'saslMechanism')).toContain('aria-invalid="true"');
    expect(html).toMatch(
      /data-error-for="saslMechanism">SASL_SSL needs a SASL mechanism/,
    );
    expect(html).toMatch(/<button type="submit" disabled="">/);
  });

  it("shows the agent's refusal on the field it names", () => {
    const html = render({
      draft: {
        ...emptyConnectionDraft(),
        name: 'local',
        bootstrapServers: 'b:1',
        securityProtocol: 'PLAINTEXT',
      },
      refusal: { name: 'another connection already has this name' },
    });
    expect(html).toMatch(
      /data-error-for="name">another connection already has this name/,
    );
    expect(html).toMatch(/<button type="submit" disabled="">/);
  });

  it('never prefills a credential, says only set or not set, and asks the browser not to fill it', () => {
    const draft = { ...draftFromSummary(stored), saslPassword: '' };
    const html = render({ list: [stored], draft });
    const password = inputOf(html, 'saslPassword');
    expect(password).toContain('type="password"');
    expect(password.toLowerCase()).toContain('autocomplete="new-password"');
    expect(password).toContain('value=""');
    expect(inputOf(html, 'tlsClientKey').toLowerCase()).toContain(
      'autocomplete="new-password"',
    );
    expect(html).toContain('data-stored="set"');
    expect(html).toContain('data-stored="not set"');
    expect(html).toContain('Stored: set. Leave this empty to keep it.');
    expect(html).toContain('Remove the stored value');
  });

  it('says before saving what a protocol change drops', () => {
    const html = render({
      list: [stored],
      draft: { ...draftFromSummary(stored), securityProtocol: 'SSL' },
    });
    expect(html).toContain(
      'Saving with SSL removes the SASL mechanism, the SASL username, the stored SASL password.',
    );
    expect(html).toContain('typing them again');
  });

  it('shows the report of a referenced delete and asks before confirming', () => {
    const html = render({
      list: [stored],
      report: {
        action: 'delete',
        name: 'eu',
        retype: [],
        error: {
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
          unchecked: [
            { root: '/home/u/code', directory: 'broken', reason: 'parse' },
            { root: '/home/u/gone', reason: 'rootUnavailable' },
          ],
        },
      },
    });
    expect(html).toContain('role="alertdialog"');
    expect(html).toContain('Delete eu?');
    expect(html).toContain('orders (/home/u/code/orders), its source');
    expect(html).toContain(`/home/u/code/broken: ${uncheckedWords.parse}`);
    expect(html).toContain(`/home/u/gone: ${uncheckedWords.rootUnavailable}`);
    expect(html).toContain('Delete anyway');
    expect(html).toContain('Keep it');
  });

  it('asks for a cleared credential again before confirming a rename', () => {
    const html = render({
      list: [stored],
      draft: draftFromSummary(stored),
      report: {
        action: 'rename',
        name: 'eu',
        retype: ['saslPassword'],
        error: {
          error: 'referenced',
          message: 'm',
          references: [],
          unchecked: [{ root: '/r', reason: 'truncated' }],
        },
      },
    });
    expect(html).toContain('Rename eu?');
    expect(html).toContain('SASL password was cleared');
  });
});

const reached: ProbeResult = {
  reachable: true,
  authenticated: true,
  checkedWith: 'confluent-kafka 2.16.2, Python',
};
const successWords = 'The broker answered and accepted this connection.';

const checked = (check: ConnectionCheck) =>
  render({ list: [stored], checks: new Map([['eu', check]]) });

/** What the check's own row says, as text. */
const said = (html: string) =>
  (/<div class="connection-check"[^>]*>(.*?)<\/div>/.exec(html)?.[1] ?? '')
    .replace(/<[^>]+>/g, ' ')
    .replace(/\s+/g, ' ');

describe('checking a connection on the screen', () => {
  it('has a topic field and a Test button on every row, with ids of their own', () => {
    const html = render({
      list: [stored, { ...stored, name: 'constructor' }],
      topics: new Map([['constructor', 'orders']]),
    });
    expect(html).toContain('Test checks a connection as it is saved');
    const ids = [...html.matchAll(/<label for="([^"]+)">Topic to check/g)].map(
      (match) => match[1],
    );
    expect(ids).toHaveLength(2);
    expect(new Set(ids).size).toBe(2);
    const inputs = ids.map(
      (id) => new RegExp(`<input[^>]*id="${id}"[^>]*>`).exec(html)?.[0],
    );
    expect(inputs[0]).toContain('value=""');
    expect(inputs[1]).toContain('value="orders"');
    for (const name of ['eu', 'constructor']) {
      expect(html).toContain(
        `<button type="button">Test<span class="visually-hidden"> ${name}</span></button>`,
      );
    }
    expect(html).not.toContain('role="status"');
  });

  it.each<[CheckBlocker, Partial<ConnectionsState>]>([
    ['offline', { online: false }],
    ['saving', { saving: true }],
    [
      'running',
      { checks: new Map([['eu', { topic: null, kind: 'running' }]]) },
    ],
    ['topic', { topics: new Map([['eu', 'my topic']]) }],
  ])('says why Test is disabled: %s', (blocker, state) => {
    const html = render({ list: [stored], ...state });
    const button =
      /<button type="button" disabled="" aria-describedby="([^"]+)">Test/.exec(
        html,
      );
    expect(button).not.toBeNull();
    expect(html).toContain(
      `id="${button?.[1]}" data-blocker="${blocker}">${blockerWords[blocker]}<`,
    );
  });

  it('says a check runs, and that the first one builds an image', () => {
    const html = checked({ topic: null, kind: 'running' });
    expect(html).toMatch(/<td colSpan="5"><div[^>]*role="status"/i);
    expect(said(html)).toContain(
      'Checking… The first check also builds an image, which can take several minutes.',
    );
  });

  it('says a check without a topic succeeded, and what made it', () => {
    const html = checked({ topic: null, kind: 'done', result: reached });
    expect(html).toContain('data-outcome="ok"');
    const text = said(html);
    expect(text).toContain(successWords);
    expect(text).toContain('Broker reached: yes');
    expect(text).toContain('Signed in: yes');
    expect(text).not.toContain('Topic');
    expect(text).toContain('Checked with confluent-kafka 2.16.2, Python.');
  });

  it('says a check with a topic succeeded', () => {
    const text = said(
      checked({
        topic: 'orders',
        kind: 'done',
        result: { ...reached, topic: 'present' },
      }),
    );
    expect(text).toContain(successWords);
    expect(text).toContain('Topic orders exists.');
    expect(text).toContain('Topic orders: exists');
  });

  it.each(Object.keys(failureTitles) as ProbeFailureKind[])(
    "shows the title and the agent's sentence of a failure: %s",
    (kind) => {
      const html = checked({
        topic: 'orders',
        kind: 'done',
        result: {
          reachable: false,
          authenticated: false,
          failure: { kind, message: `What to do about ${kind}.` },
          checkedWith: 'c',
        },
      });
      expect(html).toContain('data-outcome="failed"');
      const text = said(html);
      expect(text).toContain(failureTitles[kind]);
      expect(text).toContain(`What to do about ${kind}.`);
      expect(text).toContain('Broker reached: no');
      expect(text).toContain('Topic orders: not checked');
      expect(text).not.toContain(successWords);
    },
  );

  it('tells a missing topic from a rejected sign-in', () => {
    const text = said(
      checked({
        topic: 'orders',
        kind: 'done',
        result: {
          ...reached,
          topic: 'missing',
          failure: { kind: 'topicMissing', message: 'No such topic.' },
        },
      }),
    );
    expect(text).toContain('Signed in: yes');
    expect(text).toContain('Topic orders: missing');
    expect(text).not.toContain(successWords);
  });

  it('never takes a result for a success that does not claim all of it', () => {
    const cases: [ProbeResult, string | null][] = [
      [{ ...reached, reachable: false }, null],
      [{ ...reached, authenticated: false }, null],
      [{ ...reached, failure: { kind: 'tls', message: 'm' } }, null],
      [{ ...reached, topic: 'missing' }, 'orders'],
      [reached, 'orders'],
    ];
    for (const [result, topic] of cases) {
      expect(checkOutcome(result, topic)).toBe('failed');
      const html = checked({ topic, kind: 'done', result });
      expect(html).toContain('data-outcome="failed"');
      expect(html).not.toContain(successWords);
    }
    expect(
      said(
        checked({
          topic: null,
          kind: 'done',
          result: { ...reached, authenticated: false },
        }),
      ),
    ).toContain('The check did not succeed.');
  });

  it('shows what the check needs when Docker is not there', () => {
    const text = said(
      checked({
        topic: null,
        kind: 'refused',
        error: {
          error: 'prerequisites',
          message: 'm',
          sentences: ['Docker is not installed.'],
        },
      }),
    );
    expect(text).toContain('The check needs Docker, and it is not available.');
    expect(text).toContain('Docker is not installed.');
    expect(text).not.toContain(successWords);
  });

  it('says why a check was refused, or could not be asked for', () => {
    for (const kind of ['notFound', 'invalid', 'io'] as const) {
      const html = checked({
        topic: null,
        kind: 'refused',
        error: { error: kind, message: 'm' },
      });
      expect(html).toContain('data-outcome="failed"');
      expect(said(html)).toContain(refusalWords[kind]);
      expect(html).not.toContain(successWords);
    }
    const html = checked({
      topic: null,
      kind: 'problem',
      problem: { kind: 'unreachable' },
    });
    expect(said(html)).toContain('Agent not reachable. Nothing answered');
    expect(html).not.toContain(successWords);
  });

  it('no longer shows an earlier success while a new check runs', () => {
    const before = checked({ topic: null, kind: 'done', result: reached });
    const now = checked({ topic: null, kind: 'running' });
    expect(before).toContain(successWords);
    expect(now).not.toContain(successWords);
    expect(now).toContain('data-outcome="running"');
  });
});

describe('why Docker cannot reach the broker (#45)', () => {
  /** A probe answer from the shared fixtures, held to the schema first. */
  const probe = (name: string): ProbeResult => {
    const found = (
      shared.responses.probes.valid as { name: string; body: unknown }[]
    ).find((c) => c.name === name);
    if (found === undefined) throw new Error(`no probe ${name}`);
    expect(probeResultSchema.safeParse(found.body).success).toBe(true);
    return found.body as ProbeResult;
  };
  /** The check's row as text, with React's apostrophe entity read back. */
  const drawn = (result: ProbeResult) =>
    said(checked({ topic: null, kind: 'done', result })).replaceAll(
      '&#x27;',
      "'",
    );
  const localhostSentence =
    'Inside a container, localhost is the container itself, not this computer.';
  const advice =
    "An address can work from this computer and still not from a container. Make the broker advertise an address containers can reach, such as host.docker.internal, or on Linux use the pipeline's Host network mode if the address works from this computer.";

  /** Every sentence is drawn, after the agent's own, which stays. */
  const expectDrawn = (result: ProbeResult, sentences: string[]) => {
    const text = drawn(result);
    const message = result.failure?.message ?? '';
    expect(text).toContain(message);
    for (const sentence of sentences) {
      expect(text).toContain(sentence);
      expect(text.indexOf(message)).toBeLessThan(text.indexOf(sentence));
    }
  };

  it('names the one advertised address, and says what localhost is in a container', () => {
    const result = probe('advertised-listener-with-address');
    const sentences = networkExplanation(result);
    expect(sentences).toEqual([
      'The broker told the client to use localhost:9092, and a container cannot reach that address.',
      localhostSentence,
      advice,
    ]);
    expectDrawn(result, sentences);
  });

  it('names every advertised address, with no localhost sentence when none is one', () => {
    const result = probe('advertised-listener-with-several-addresses');
    const sentences = networkExplanation(result);
    expect(sentences).toEqual([
      'The broker told the client to use kafka_1:9092, [fd00::5]:9093 and 10.0.0.7:29092, and a container cannot reach those addresses.',
      advice,
    ]);
    expect(sentences).not.toContain(localhostSentence);
    expectDrawn(result, sentences);
  });

  it('says when the advertised address could not be read', () => {
    const result = probe('advertised-listener');
    const sentences = networkExplanation(result);
    expect(sentences).toEqual([
      'The address the broker advertised could not be read.',
      advice,
    ]);
    expectDrawn(result, sentences);
  });

  it('says this computer reaches a bootstrap address a container cannot, claiming no broker', () => {
    const result = probe('timeout-reachable-from-host');
    const sentences = networkExplanation(result);
    expect(sentences).toEqual([
      "This computer can connect to a bootstrap address, but a container cannot. The broker may listen only on this computer: make it reachable from Docker, or on Linux use the pipeline's Host network mode.",
    ]);
    expect(sentences.join(' ')).not.toMatch(/Kafka/);
    expectDrawn(result, sentences);
  });

  it('says this computer cannot reach a bootstrap address either', () => {
    const result = probe('dns-not-reachable-from-host');
    const sentences = networkExplanation(result);
    expect(sentences).toEqual([
      "This computer could not connect to a bootstrap address either, so the cause is not only Docker's network.",
    ]);
    expectDrawn(result, sentences);
  });

  it('says nothing more for a timeout without the fact, an auth failure or a success', () => {
    const timeout = probe('timeout-failure');
    expect(networkExplanation(timeout)).toEqual([]);
    expect(drawn(timeout)).toContain(timeout.failure?.message ?? 'no message');
    expect(networkExplanation(probe('auth-failure'))).toEqual([]);
    expect(networkExplanation(probe('cluster-reachable'))).toEqual([]);
  });
});
