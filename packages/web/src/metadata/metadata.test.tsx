// The sampled messages section (#31): the controller through the real typed
// client against a stand-in agent, and the section and metadata view
// rendered to a string. There is no DOM in this harness, so the actions are
// called directly, as the form and list would call them.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type {
  SampledMessage,
  SampleErrorKind,
  SampleResult,
} from '@kpv/schema';
import { sampleErrorKindSchema } from '@kpv/schema';

import { problemWords } from '../blocks/source-buffer.ts';
import { noConnectionNames } from '../panel/connection-names.ts';
import { fakeAgent, json, rejection } from '../picker/fake-agent.ts';
import { canSample, createSampleController } from './controller.ts';
import type { SampleState } from './controller.ts';
import { MessageMetadata } from './MessageMetadata.tsx';
import { SampledMessages } from './SampledMessages.tsx';
import { metadataWords, sampleErrorSentence } from './words.ts';

const initial = { connection: 'local', topic: 'orders' };
const path = '/api/connections/sample';

const message = (overrides: Partial<SampledMessage> = {}): SampledMessage => ({
  key: 'order-1',
  value: '{"id":1}',
  headers: [{ name: 'trace', value: 'abc' }],
  timestamp: '2026-03-04T05:06:07.089Z',
  partition: 2,
  offset: 41,
  truncated: false,
  valueBytes: 8,
  ...overrides,
});

const resultOf = (
  messages: SampledMessage[],
  outcome: SampleResult['outcome'] = 'count',
): SampleResult => ({ messages, outcome });

const escape = (text: string) =>
  text
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#x27;');

function started(client = true) {
  const agent = fakeAgent();
  const samples = createSampleController(client ? agent.client : null, initial);
  return { agent, samples };
}

describe('the sample controller', () => {
  it('a. sends exactly name and topic, then name, topic and count; then the list and a selection', async () => {
    const { agent, samples } = started();
    samples.setOnline(true);
    samples.sample();
    const first = agent.next('POST', path);
    expect(first.body).toEqual({ name: 'local', topic: 'orders' });
    first.answer(json(200, resultOf([message(), message({ offset: 42 })])));
    await agent.settle();
    expect(samples.current().result?.messages).toHaveLength(2);
    expect(samples.current().sampled).toEqual(initial);
    expect(samples.current().selected).toBeNull();
    samples.select(1);
    expect(samples.current().selected).toBe(1);

    samples.setCount('5');
    samples.sample();
    const second = agent.next('POST', path);
    expect(second.body).toEqual({ name: 'local', topic: 'orders', count: 5 });
    second.answer(json(200, resultOf([message({ offset: 50 })])));
    await agent.settle();
    expect(samples.current().selected).toBeNull();
    expect(agent.sent).toHaveLength(2);
  });

  it('a. sends the topic as typed, and ignores a selection outside the list', async () => {
    const { agent, samples } = started();
    samples.setOnline(true);
    samples.setTopic(' Orders.v2 ');
    samples.sample();
    expect(agent.next('POST', path).body).toEqual({
      name: 'local',
      topic: ' Orders.v2 ',
    });
    agent.next('POST', path).answer(json(200, resultOf([message()])));
    await agent.settle();
    samples.select(1);
    samples.select(-1);
    samples.select(0.5);
    expect(samples.current().selected).toBeNull();
  });

  it('b. sends nothing on show, coming online, a blank topic, a bad count, while busy or offline', () => {
    const { agent, samples } = started();
    samples.show();
    samples.sample();
    expect(agent.sent).toHaveLength(0);
    samples.setOnline(true);
    expect(agent.sent).toHaveLength(0);

    samples.setTopic('  ');
    expect(canSample(samples.current())).toBe(false);
    samples.sample();
    samples.setTopic('orders');
    samples.setConnection('');
    samples.sample();
    samples.setConnection('local');
    for (const count of ['0', '101', '1.5', 'x', '-1', '1e2']) {
      samples.setCount(count);
      expect(canSample(samples.current())).toBe(false);
      samples.sample();
    }
    expect(agent.sent).toHaveLength(0);

    samples.setCount('100');
    expect(canSample(samples.current())).toBe(true);
    samples.sample();
    samples.sample();
    expect(agent.sent).toHaveLength(1);
    expect(samples.current().busy).toBe(true);

    samples.setOnline(false);
    samples.sample();
    expect(agent.sent).toHaveLength(1);
    samples.hide();
    expect(samples.current().open).toBe(false);
  });

  it('b. sends nothing without a client', () => {
    const { agent, samples } = started(false);
    samples.setOnline(true);
    samples.sample();
    expect(agent.sent).toHaveLength(0);
  });

  it('c. drops a late answer after going offline, and keeps the result', async () => {
    const { agent, samples } = started();
    samples.setOnline(true);
    samples.sample();
    agent.next('POST', path).answer(json(200, resultOf([message()])));
    await agent.settle();
    samples.select(0);

    samples.sample();
    const late = agent.next('POST', path);
    samples.setOnline(false);
    expect(samples.current().busy).toBe(false);
    late.answer(json(200, resultOf([])));
    await agent.settle();
    expect(samples.current().result?.messages).toHaveLength(1);
    expect(samples.current().selected).toBe(0);
  });

  it('c. drops the first answer when a second sample was sent after it', async () => {
    const { agent, samples } = started();
    samples.setOnline(true);
    samples.sample();
    const first = agent.next('POST', path);
    samples.setOnline(false);
    samples.setOnline(true);
    samples.setTopic('payments');
    samples.sample();
    const second = agent.pending().find((held) => held !== first);
    second?.answer(json(200, resultOf([message({ offset: 7 })])));
    await agent.settle();
    first.answer(json(200, resultOf([message({ offset: 1 })])));
    await agent.settle();
    expect(samples.current().result?.messages[0]?.offset).toBe(7);
    expect(samples.current().sampled).toEqual({
      connection: 'local',
      topic: 'payments',
    });
  });

  it('keeps the old result on an error or a problem, and clears them on the next sample', async () => {
    const { agent, samples } = started();
    samples.setOnline(true);
    samples.sample();
    agent.next('POST', path).answer(json(200, resultOf([message()])));
    await agent.settle();
    samples.sample();
    agent
      .next('POST', path)
      .answer(json(404, { error: 'topicMissing', message: 'No such topic.' }));
    await agent.settle();
    expect(samples.current().failure?.error).toBe('topicMissing');
    expect(samples.current().result?.messages).toHaveLength(1);
    samples.sample();
    expect(samples.current().failure).toBeNull();
    agent.next('POST', path).drop();
    await agent.settle();
    expect(samples.current().problem).toEqual({ kind: 'unreachable' });
    expect(samples.current().result?.messages).toHaveLength(1);
    samples.sample();
    expect(samples.current().problem).toBeNull();
    expect(samples.current().result?.messages).toHaveLength(1);
  });
});

const stateOf = (fields: Partial<SampleState> = {}): SampleState => ({
  online: true,
  open: true,
  connection: 'local',
  topic: 'orders',
  count: '',
  busy: false,
  result: null,
  sampled: null,
  selected: null,
  failure: null,
  problem: null,
  ...fields,
});

const actions = {
  hide: () => undefined,
  setConnection: () => undefined,
  setTopic: () => undefined,
  setCount: () => undefined,
  sample: () => undefined,
  select: () => undefined,
};

const draw = (state: SampleState, offline: string | null = null) =>
  renderToStaticMarkup(
    <SampledMessages
      state={state}
      actions={actions}
      names={{ ...noConnectionNames, names: ['local', 'staging'] }}
      offline={offline}
    />,
  );

const metadata = (m: SampledMessage) =>
  renderToStaticMarkup(<MessageMetadata message={m} />);

describe('the sampled messages section', () => {
  it('d. renders each of the ten error kinds in its sentence', () => {
    const kinds: readonly SampleErrorKind[] = sampleErrorKindSchema.options;
    expect(kinds).toHaveLength(10);
    for (const kind of kinds) {
      const failure = { error: kind, message: `The agent says ${kind}.` };
      expect(draw(stateOf({ failure }))).toContain(
        escape(sampleErrorSentence(failure)),
      );
    }
  });

  it('d. renders a rejected and an unreachable answer in the shared problem words', async () => {
    for (const answer of ['reject', 'drop'] as const) {
      const { agent, samples } = started();
      samples.setOnline(true);
      samples.sample();
      const held = agent.next('POST', path);
      if (answer === 'reject') held.answer(rejection());
      else held.drop();
      await agent.settle();
      const problem = samples.current().problem;
      expect(problem).toEqual({
        kind: answer === 'reject' ? 'rejected' : 'unreachable',
      });
      if (problem === null) throw new Error('no problem');
      expect(draw(samples.current())).toContain(escape(problemWords(problem)));
    }
  });

  it('disables Sample while disconnected and shows why, keeping the result readable', () => {
    const html = draw(
      stateOf({ result: resultOf([message()]), sampled: initial, selected: 0 }),
      'Agent not reachable',
    );
    expect(html).toMatch(/<button type="submit" disabled=""[^>]*>Sample</);
    expect(html).toContain('Agent not reachable');
    expect(html).toContain('message-metadata');
    expect(html).toContain('order-1');
  });

  it('offers the read names, the current value when it is not among them, and a blank choice', () => {
    const html = draw(stateOf({ connection: 'gone' }));
    expect(html).toContain('<option value=""></option>');
    expect(html).toContain('<option value="local">local</option>');
    expect(html).toContain('<option value="gone" selected="">gone</option>');
  });

  it('lists the messages with partition / offset, the key preview and the selection', () => {
    const html = draw(
      stateOf({
        result: resultOf([message(), message({ key: null, offset: 42 })]),
        sampled: initial,
        selected: 1,
      }),
    );
    expect(html).toContain('<ol class="sampled-list">');
    expect(html).toContain('aria-pressed="false"');
    expect(html).toContain('aria-pressed="true"');
    expect(html).toContain('2 / 41');
    expect(html).toContain('2 / 42');
    expect(html).not.toContain(metadataWords.noneSelected);
    const list = html.indexOf('sampled-list');
    const detail = html.indexOf('message-metadata');
    expect(detail).toBeGreaterThan(list);
    expect(html.slice(list, detail)).toContain('</ol>');
  });

  it('offers a selected message to a message set only when it is given where to', () => {
    const selected = stateOf({
      result: resultOf([message()]),
      sampled: initial,
      selected: 0,
    });
    const drawWith = (state: SampleState) =>
      renderToStaticMarkup(
        <SampledMessages
          state={state}
          actions={actions}
          names={{ ...noConnectionNames, names: ['local'] }}
          offline={null}
          onUse={() => undefined}
        />,
      );
    expect(draw(selected)).not.toContain(metadataWords.use);
    expect(drawWith({ ...selected, selected: null })).not.toContain(
      metadataWords.use,
    );
    const html = drawWith(selected);
    const button = `<button type="button">${metadataWords.use}</button>`;
    expect(html.split(button)).toHaveLength(2);
    // After the metadata view, never inside it.
    expect(html).toContain(`${metadata(message())}${button}`);
  });

  it('i. says when nothing is selected, and when no messages arrived', () => {
    expect(
      draw(stateOf({ result: resultOf([message()]), sampled: initial })),
    ).toContain(metadataWords.noneSelected);
    const empty = draw(
      stateOf({ result: resultOf([], 'idle'), sampled: initial }),
    );
    expect(empty).toContain(metadataWords.noMessages);
    expect(empty).toContain('Sampling starts at the latest end');
    expect(metadata(message({ headers: [] }))).toContain(
      metadataWords.noHeaders,
    );
  });
});

describe('the message metadata view', () => {
  const full = message({
    key: 'order-1',
    headers: [
      { name: 'trace', value: 'abc' },
      { name: 'empty', value: '' },
      { name: 'none', value: null },
    ],
  });
  const bare = message({ key: null, headers: [] });
  const binary = message({
    key: 'AAE=',
    keyEncoding: 'base64',
    headers: [{ name: 'bin', value: 'AP8=', valueEncoding: 'base64' }],
  });

  it('e. holds no control or edit affordance', () => {
    for (const m of [full, bare, binary]) {
      const html = metadata(m);
      for (const forbidden of [
        /<input/,
        /<button/,
        /<textarea/,
        /<select/,
        /contenteditable/i,
        /<a[\s>]/,
        /tabindex/i,
        /onclick/i,
      ])
        expect(html).not.toMatch(forbidden);
    }
  });

  it('f. puts partition and offset in the Kafka band, key and headers in the message', () => {
    const html = metadata(full);
    const kafka = /<section class="metadata-kafka"[^>]*>(.*?)<\/section>/.exec(
      html,
    )?.[1];
    const own = /<section class="metadata-message"[^>]*>(.*?)<\/section>/.exec(
      html,
    )?.[1];
    if (kafka === undefined || own === undefined) throw new Error('sections');
    expect(kafka).toContain(metadataWords.partition);
    expect(kafka).toContain(metadataWords.offset);
    expect(kafka).toContain('2026-03-04 05:06:07.089 UTC');
    expect(kafka).toContain(metadataWords.timestampType);
    expect(kafka).not.toContain(metadataWords.key);
    expect(kafka).not.toContain(metadataWords.headers);
    expect(own).toContain(metadataWords.key);
    expect(own).toContain(metadataWords.headers);
    expect(own).not.toContain(metadataWords.partition);
    expect(own).not.toContain(metadataWords.offset);
    expect(html.indexOf('metadata-kafka')).toBeLessThan(
      html.indexOf('metadata-message'),
    );
  });

  it('g. tells a null key, an empty key and the text "null" apart', () => {
    const keyOf = (key: string | null) => {
      const html = metadata(message({ key, headers: [] }));
      return /<dt>Key<\/dt><dd>(.*?)<\/dd>/.exec(html)?.[1];
    };
    const forms = [keyOf(null), keyOf(''), keyOf('null')];
    expect(forms).toEqual([
      '<em>null</em>',
      '<em>(empty)</em>',
      '<code>null</code>',
    ]);
    expect(new Set(forms).size).toBe(3);
  });

  it('g. tells a header with no value, an empty one and the text "no value" apart', () => {
    const headerOf = (value: string | null) => {
      const html = metadata(message({ headers: [{ name: 'h', value }] }));
      return /<li>(.*?)<\/li>/.exec(html)?.[1];
    };
    const forms = [headerOf(null), headerOf(''), headerOf('no value')];
    expect(forms[0]).toContain('<em>no value</em>');
    expect(forms[1]).toContain('<code aria-label="empty value"></code>');
    expect(forms[2]).toContain('<code>no value</code>');
    expect(new Set(forms).size).toBe(3);
  });

  it('h. escapes markup, shows base64 exactly and marked, and keeps repeated names in order', () => {
    const html = metadata(
      message({
        headers: [
          { name: 'x', value: '<b>x</b>' },
          { name: 'dup', value: 'first' },
          { name: 'dup', value: 'second' },
        ],
      }),
    );
    expect(html).toContain('<code>&lt;b&gt;x&lt;/b&gt;</code>');
    expect(html).not.toContain('<b>x</b>');
    expect(html.indexOf('first')).toBeLessThan(html.indexOf('second'));
    expect(html).not.toContain(metadataWords.notDecoded);

    const marked = metadata(binary);
    expect(marked).toContain('<code>AAE=</code> <small>(base64)</small>');
    expect(marked).toContain('<code>AP8=</code> <small>(base64)</small>');
    expect(marked.split(metadataWords.notDecoded)).toHaveLength(2);
  });

  it('shows no payload', () => {
    expect(metadata(message({ value: 'PAYLOAD-TEXT' }))).not.toContain(
      'PAYLOAD-TEXT',
    );
  });
});
