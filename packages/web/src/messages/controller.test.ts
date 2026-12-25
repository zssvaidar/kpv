// The message editor's controller (#28) through the real typed client against
// a stand-in agent that answers when the test says, so ordering, lost answers
// and conflicts are exact.

import { afterEach, describe, expect, it } from 'vitest';

import type { MessagesList, SampledMessage, StoredMessage } from '@kpv/schema';

import {
  fakeAgent,
  json,
  type FakeAgent,
  type HeldRequest,
} from '../picker/fake-agent.ts';
import {
  createMessagesController,
  saveBlocker,
  stale,
  unsaved,
  type MessagesController,
} from './controller.ts';
import { withValue, withValueType } from './model.ts';

const location = { root: '/home/user/code', directory: 'orders' };
const listPath = '/api/pipelines/messages';
const setPath = '/api/pipelines/messages/set';
const a = 'a'.repeat(64);
const b = 'b'.repeat(64);
const c = 'c'.repeat(64);

const stored = (value: string, change: Partial<StoredMessage> = {}) => ({
  key: null,
  value,
  valueType: 'text' as const,
  headers: [],
  ...change,
});

const listOf = (sha256: string | null, ...names: string[]): MessagesList =>
  sha256 === null
    ? { present: false, sets: [] }
    : {
        present: true,
        sha256,
        sets: names.map((name) => ({ name, count: 1 })),
      };

const setOf = (name: string, sha256: string, ...messages: StoredMessage[]) => ({
  name,
  messages,
  sha256,
});

const refusal = (error: string, sha256?: string) => ({
  error,
  message: `The agent says ${error}.`,
  ...(sha256 === undefined ? {} : { sha256 }),
});

const sample = (change: Partial<SampledMessage> = {}): SampledMessage => ({
  key: 'k',
  value: '{"id":1}',
  headers: [],
  timestamp: '2026-03-04T05:06:07.089Z',
  partition: 0,
  offset: 1,
  truncated: false,
  valueBytes: 8,
  ...change,
});

let agent: FakeAgent;
let messages: MessagesController;

const answer = async (
  method: string,
  path: string,
  status: number,
  body: unknown,
): Promise<HeldRequest> => {
  const held = agent.next(method, path);
  held.answer(json(status, body));
  await agent.settle();
  return held;
};

const list = (body: MessagesList) => answer('GET', listPath, 200, body);
const read = (body: unknown) => answer('GET', setPath, 200, body);
const saves = () => agent.sent.filter((request) => request.method === 'PUT');

async function start(first: MessagesList) {
  agent = fakeAgent();
  messages = createMessagesController(agent.client, location);
  messages.setOnline(true);
  messages.show();
  await list(first);
}

/** A set 'orders' holding one text message 'one', opened at the hash a. */
async function opened(...others: string[]) {
  await start(listOf(a, 'orders', ...others));
  messages.openSet('orders');
  await read(setOf('orders', a, stored('one')));
}

const type = (text: string) => {
  messages.editMessage(0, (draft) => withValue(draft, text));
};

const typed = () => messages.current().draft?.messages[0]?.value.text;
const blocker = () => saveBlocker(messages.current());

afterEach(() => {
  // Only one request runs at a time, whatever the case did.
  expect(agent.pending().length).toBeLessThanOrEqual(1);
});

describe('opening, editing and saving', () => {
  it('opens a set, saves it with exactly the request fields, and keeps the list in place', async () => {
    await opened('refunds');
    expect(agent.sent[1]?.query.get('name')).toBe('orders');
    expect(messages.current()).toMatchObject({
      origin: 'orders',
      base: a,
      busy: null,
    });
    expect(blocker()).toBe('unchanged');

    type('two');
    messages.addMessage();
    expect(unsaved(messages.current())).toBe(true);
    expect(blocker()).toBeNull();
    messages.save();
    expect(messages.current().busy).toBe('saving');
    const sent = await answer('PUT', setPath, 200, { sha256: b });
    expect(sent.body).toStrictEqual({
      ...location,
      name: 'orders',
      messages: [stored('two'), stored('')],
      expectedSha256: a,
    });
    const state = messages.current();
    expect(state.base).toBe(b);
    expect(state.list).toEqual({
      present: true,
      sha256: b,
      sets: [
        { name: 'orders', count: 2 },
        { name: 'refunds', count: 1 },
      ],
    });
    expect(blocker()).toBe('unchanged');
    // Nothing is read again after a save.
    expect(agent.pending()).toEqual([]);
  });

  it('sends expectedAbsent for the first save, and the hash it answered for the next', async () => {
    await start(listOf(null));
    messages.newSet();
    expect(blocker()).toBe('name');
    messages.setName('orders');
    messages.save();
    const first = await answer('PUT', setPath, 200, { sha256: a });
    expect(first.body).toStrictEqual({
      ...location,
      name: 'orders',
      messages: [stored('')],
      expectedAbsent: true,
    });
    expect(messages.current().list).toEqual(listOf(a, 'orders'));

    type('one');
    messages.save();
    const second = await answer('PUT', setPath, 200, { sha256: b });
    expect(second.body).toStrictEqual({
      ...location,
      name: 'orders',
      messages: [stored('one')],
      expectedSha256: a,
    });
  });

  it('keeps what is typed while a save is running, unsaved', async () => {
    await opened();
    type('sent');
    messages.save();
    type('typed after');
    // Nothing that would drop the draft works meanwhile.
    messages.newSet();
    messages.closeSet();
    messages.openSet('orders');
    messages.save();
    await answer('PUT', setPath, 200, { sha256: b });
    expect(typed()).toBe('typed after');
    expect(messages.current().baseline?.messages[0]?.value.text).toBe('sent');
    expect(unsaved(messages.current())).toBe(true);
    messages.save();
    const next = await answer('PUT', setPath, 200, { sha256: c });
    expect(next.body).toMatchObject({ expectedSha256: b });
    expect(saves()).toHaveLength(2);
  });

  it('saves a second set under a changed name, and refuses a name another set has', async () => {
    await opened('refunds');
    messages.setName('refunds');
    expect(blocker()).toBe('nameTaken');
    messages.save();
    expect(saves()).toHaveLength(0);

    messages.setName('orders 2');
    expect(blocker()).toBe('name');
    messages.setName('orders-2');
    expect(blocker()).toBeNull();
    messages.save();
    const sent = await answer('PUT', setPath, 200, { sha256: b });
    expect(sent.body).toMatchObject({ name: 'orders-2', expectedSha256: a });
    expect(messages.current().origin).toBe('orders-2');
    expect(messages.current().list?.sets.map((set) => set.name)).toEqual([
      'orders',
      'refunds',
      'orders-2',
    ]);
    // The set it came from is another set now.
    messages.setName('orders');
    expect(blocker()).toBe('nameTaken');
  });

  it('blocks a save of invalid JSON until the type is text, the text unchanged', async () => {
    await opened();
    const text = '{"id": }\r\n';
    messages.editMessage(0, (draft) =>
      withValueType(withValue(draft, text), 'json'),
    );
    expect(blocker()).toBe('issues');
    messages.save();
    expect(saves()).toHaveLength(0);
    messages.editMessage(0, (draft) => withValueType(draft, 'text'));
    expect(typed()).toBe(text);
    messages.save();
    const sent = await answer('PUT', setPath, 200, { sha256: b });
    expect(sent.body).toMatchObject({ messages: [stored(text)] });
  });

  it('adds and removes messages, ignores an index outside the set, and discards edits', async () => {
    await opened();
    messages.addMessage();
    messages.editMessage(5, (draft) => withValue(draft, 'nowhere'));
    messages.removeMessage(0);
    expect(messages.current().draft?.messages).toHaveLength(1);
    expect(typed()).toBe('');
    messages.discardEdits();
    expect(typed()).toBe('one');
    expect(unsaved(messages.current())).toBe(false);

    messages.newSet();
    messages.setName('kept');
    messages.discardEdits();
    expect(messages.current().draft?.name).toBe('kept');
    messages.closeSet();
    expect(messages.current().draft).toBeNull();
  });

  it('keeps the draft before until the opened set answers, and changes nothing meanwhile', async () => {
    await opened('refunds');
    type('mine');
    messages.openSet('refunds');
    expect(messages.current().busy).toBe('opening');
    type('ignored');
    messages.setName('ignored');
    messages.addMessage();
    messages.removeMessage(0);
    messages.paste(sample());
    expect(messages.current().draft?.name).toBe('orders');
    expect(messages.current().draft?.messages).toHaveLength(1);
    expect(typed()).toBe('mine');
    // Read at another hash than the list: the list is read again.
    await read(setOf('refunds', b, stored('two')));
    expect(messages.current()).toMatchObject({ origin: 'refunds', base: b });
    expect(messages.current().busy).toBe('listing');
    await list(listOf(b, 'orders', 'refunds'));
    expect(stale(messages.current())).toBe(false);
  });
});

describe('a file changed on disk', () => {
  /** Types 'mine' and has its save refused, with the list then read as now. */
  async function refusedSave(
    error: string,
    now: MessagesList,
    sha256?: string,
  ) {
    type('mine');
    messages.save();
    await answer(
      'PUT',
      setPath,
      error === 'notFound' ? 404 : 409,
      refusal(error, sha256),
    );
    expect(messages.current().failure?.error).toBe(error);
    await list(now);
    expect(messages.current().failure?.error).toBe(error);
    expect(stale(messages.current())).toBe(true);
    expect(blocker()).toBe('stale');
    // The new hash is known, but the draft was not checked at it.
    const before = saves().length;
    messages.save();
    expect(saves()).toHaveLength(before);
    expect(typed()).toBe('mine');
  }

  it('by another set: check() finds this one the same, and the save goes through', async () => {
    await opened('refunds');
    await refusedSave('changed', listOf(b, 'orders', 'refunds'), b);
    messages.check();
    await list(listOf(b, 'orders', 'refunds'));
    await read(setOf('orders', b, stored('one')));
    expect(messages.current()).toMatchObject({
      notice: 'othersChanged',
      base: b,
      failure: null,
      busy: null,
    });
    expect(typed()).toBe('mine');
    messages.save();
    const sent = await answer('PUT', setPath, 200, { sha256: c });
    expect(sent.body).toMatchObject({
      messages: [stored('mine')],
      expectedSha256: b,
    });
    expect(messages.current().notice).toBeNull();
  });

  it('in this set: the draft is kept, and discarding goes to the version on disk', async () => {
    await opened();
    await refusedSave('changed', listOf(b, 'orders'), b);
    messages.check();
    await list(listOf(b, 'orders'));
    await read(setOf('orders', b, stored('theirs')));
    expect(messages.current()).toMatchObject({ notice: 'setChanged', base: b });
    expect(typed()).toBe('mine');
    expect(blocker()).toBeNull();
    messages.discardEdits();
    expect(typed()).toBe('theirs');
    expect(blocker()).toBe('unchanged');
  });

  it('by deleting this set: the draft is kept as a new set', async () => {
    await opened('refunds');
    await refusedSave('changed', listOf(b, 'refunds'), b);
    messages.check();
    await list(listOf(b, 'refunds'));
    await answer('GET', setPath, 404, refusal('notFound'));
    expect(messages.current()).toMatchObject({
      notice: 'setGone',
      origin: null,
      baseline: null,
      base: b,
      failure: null,
    });
    expect(typed()).toBe('mine');
    messages.save();
    const sent = await answer('PUT', setPath, 200, { sha256: c });
    expect(sent.body).toMatchObject({ name: 'orders', expectedSha256: b });
  });

  it('by deleting the file: check() then saves it with expectedAbsent', async () => {
    await opened();
    await refusedSave('notFound', listOf(null));
    messages.check();
    await list(listOf(null));
    await answer('GET', setPath, 404, refusal('notFound'));
    expect(messages.current()).toMatchObject({ notice: 'setGone', base: null });
    messages.save();
    const sent = await answer('PUT', setPath, 200, { sha256: c });
    expect(sent.body).toMatchObject({ expectedAbsent: true });
  });

  it('by creating the file first: a new set only takes the new hash', async () => {
    await start(listOf(null));
    messages.newSet();
    messages.setName('mine');
    await refusedSave('exists', listOf(b, 'orders'));
    messages.check();
    await list(listOf(b, 'orders'));
    expect(agent.pending()).toEqual([]);
    expect(messages.current()).toMatchObject({
      base: b,
      notice: null,
      failure: null,
    });
    messages.save();
    const sent = await answer('PUT', setPath, 200, { sha256: c });
    expect(sent.body).toMatchObject({ name: 'mine', expectedSha256: b });
  });

  it('again between the two reads of check(): the draft stays stale', async () => {
    await opened();
    await refusedSave('changed', listOf(b, 'orders'), b);
    messages.check();
    await list(listOf(b, 'orders'));
    await read(setOf('orders', c, stored('theirs')));
    expect(messages.current()).toMatchObject({
      base: a,
      notice: null,
      busy: null,
    });
    expect(blocker()).toBe('stale');
    // The set gone while the list still holds it is the same race.
    messages.check();
    await list(listOf(c, 'orders'));
    await answer('GET', setPath, 404, refusal('notFound'));
    expect(messages.current().origin).toBe('orders');
    expect(blocker()).toBe('stale');
    expect(saves()).toHaveLength(1);
    expect(typed()).toBe('mine');
  });

  it('by the answer to a save that was lost: check() finds it saved', async () => {
    await opened();
    type('mine');
    messages.save();
    messages.setOnline(false);
    expect(messages.current().busy).toBeNull();
    expect(blocker()).toBe('offline');
    // The agent had written it; the answer arrives too late to be used.
    await answer('PUT', setPath, 200, { sha256: b });
    expect(messages.current().base).toBe(a);

    messages.setOnline(true);
    await list(listOf(b, 'orders'));
    expect(blocker()).toBe('stale');
    messages.check();
    await list(listOf(b, 'orders'));
    await read(setOf('orders', b, stored('mine')));
    expect(typed()).toBe('mine');
    expect(unsaved(messages.current())).toBe(false);
    expect(blocker()).toBe('unchanged');
    expect(saves()).toHaveLength(1);
  });
});

describe('deleting a set', () => {
  it('deletes another set, and the open one then saves without a conflict', async () => {
    await opened('refunds');
    type('mine');
    messages.deleteSet('refunds');
    const sent = await answer('DELETE', setPath, 200, { sha256: b });
    expect(sent.body).toStrictEqual({
      ...location,
      name: 'refunds',
      expectedSha256: a,
    });
    expect(messages.current().list).toEqual(listOf(b, 'orders'));
    expect(typed()).toBe('mine');
    expect(blocker()).toBeNull();
    messages.save();
    const saved = await answer('PUT', setPath, 200, { sha256: c });
    expect(saved.body).toMatchObject({ expectedSha256: b });
  });

  it('closes the open set when that is the one deleted, and leaves a file with no sets', async () => {
    await opened();
    messages.deleteSet('orders');
    await answer('DELETE', setPath, 200, { sha256: b });
    expect(messages.current().draft).toBeNull();
    expect(messages.current().list).toEqual(listOf(b));
    messages.newSet();
    expect(messages.current().base).toBe(b);
  });

  it('reads the list again when it is refused, and leaves a stale draft stale', async () => {
    await opened('refunds');
    messages.deleteSet('refunds');
    await answer('DELETE', setPath, 409, refusal('changed', b));
    await list(listOf(b, 'orders', 'refunds'));
    expect(messages.current().failure?.error).toBe('changed');
    expect(stale(messages.current())).toBe(true);
    messages.deleteSet('refunds');
    await answer('DELETE', setPath, 200, { sha256: c });
    expect(messages.current().base).toBe(a);
    expect(stale(messages.current())).toBe(true);
  });
});

describe('pasting a sample', () => {
  it('adds it to the open set, with its notes', async () => {
    await opened();
    messages.hide();
    messages.paste(
      sample({ truncated: true, headers: [{ name: 'h', value: null }] }),
    );
    const state = messages.current();
    expect(state.open).toBe(true);
    expect(state.pasted).toEqual(['truncated', 'nullHeaderValue']);
    expect(state.draft?.messages).toHaveLength(2);
    expect(state.draft?.messages[1]).toMatchObject({
      value: { text: '{"id":1}' },
      valueType: 'text',
      headers: [{ name: 'h', value: { text: '' } }],
    });
    expect(state.origin).toBe('orders');
    await list(listOf(a, 'orders'));
    messages.paste(sample());
    expect(messages.current().pasted).toEqual([]);
  });

  it('starts a new set with none open, which takes the hash of the first list read', async () => {
    agent = fakeAgent();
    messages = createMessagesController(agent.client, location);
    messages.setOnline(true);
    expect(agent.sent).toHaveLength(0);
    messages.paste(sample());
    expect(messages.current()).toMatchObject({
      open: true,
      origin: null,
      baseline: null,
      pasted: [],
      draft: { name: '', messages: [{ value: { text: '{"id":1}' } }] },
    });
    await list(listOf(a, 'orders'));
    expect(stale(messages.current())).toBe(false);
    messages.setName('sampled');
    messages.save();
    const sent = await answer('PUT', setPath, 200, { sha256: b });
    expect(sent.body).toMatchObject({ name: 'sampled', expectedSha256: a });
  });
});

describe('the connection and the answers', () => {
  it('sends nothing while disconnected, keeps typing working, and reads the list on return', async () => {
    await opened();
    messages.setOnline(false);
    type('offline');
    messages.save();
    messages.check();
    messages.openSet('orders');
    messages.deleteSet('orders');
    messages.show();
    expect(agent.pending()).toEqual([]);
    expect(typed()).toBe('offline');
    messages.hide();
    messages.setOnline(true);
    expect(messages.current().busy).toBe('listing');
    await list(listOf(a, 'orders'));
    expect(blocker()).toBeNull();
  });

  it('drops a late answer to a list, an open, a delete and a check', async () => {
    await opened();
    const late: [() => void, string, string, unknown][] = [
      [() => messages.show(), 'GET', listPath, listOf(c)],
      [
        () => messages.openSet('orders'),
        'GET',
        setPath,
        setOf('orders', c, stored('late')),
      ],
      [() => messages.deleteSet('orders'), 'DELETE', setPath, { sha256: c }],
      [() => messages.check(), 'GET', listPath, listOf(c)],
    ];
    for (const [ask, method, path, body] of late) {
      ask();
      messages.setOnline(false);
      await answer(method, path, 200, body);
      expect(messages.current().list).toEqual(listOf(a, 'orders'));
      expect(typed()).toBe('one');
      messages.setOnline(true);
      await list(listOf(a, 'orders'));
    }
  });

  it('keeps the draft when a request gets no usable answer, and says which', async () => {
    await opened();
    type('mine');
    messages.save();
    agent.next('PUT', setPath).drop();
    await agent.settle();
    expect(messages.current().problem).toEqual({ kind: 'unreachable' });
    expect(typed()).toBe('mine');
    messages.save();
    expect(messages.current().problem).toBeNull();
    await answer('PUT', setPath, 400, refusal('invalid'));
    expect(messages.current().failure?.error).toBe('invalid');
    // Not a refusal that says the list is out of date.
    expect(agent.pending()).toEqual([]);
    expect(blocker()).toBeNull();
  });

  it('names a missing list, and check() reads it', async () => {
    agent = fakeAgent();
    messages = createMessagesController(agent.client, location);
    messages.setOnline(true);
    messages.show();
    await answer('GET', listPath, 500, refusal('io'));
    messages.newSet();
    messages.setName('orders');
    expect(blocker()).toBe('noList');
    messages.check();
    expect(blocker()).toBe('busy');
    await list(listOf(a));
    expect(blocker()).toBeNull();
  });

  it('sends nothing without a client', () => {
    agent = fakeAgent();
    messages = createMessagesController(null, location);
    messages.setOnline(true);
    messages.show();
    messages.newSet();
    messages.save();
    messages.check();
    expect(messages.current().busy).toBeNull();
  });
});
