// The message editor's section (#28) rendered to a string from the states its
// controller can be in. There is no DOM in this harness, so nothing is typed
// or pressed: what a press does is the controller's test.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type { MessagesErrorKind, StoredMessage } from '@kpv/schema';
import { messagesErrorKindSchema } from '@kpv/schema';

import {
  saveBlocker,
  type MessagesNotice,
  type MessagesState,
  type SaveBlocker,
} from './controller.ts';
import { MessagesPanel } from './MessagesPanel.tsx';
import {
  draftFromStored,
  jsonState,
  newMessage,
  withValue,
  withValueType,
  type MessageDraft,
} from './model.ts';
import {
  messagesErrorSentence,
  messagesWords,
  noticeWords,
  pasteNoteWords,
  saveBlockerWords,
} from './words.ts';

const a = 'a'.repeat(64);
const b = 'b'.repeat(64);

const ignore = () => undefined;
const actions = {
  hide: ignore,
  newSet: ignore,
  openSet: ignore,
  closeSet: ignore,
  setName: ignore,
  editMessage: ignore,
  addMessage: ignore,
  removeMessage: ignore,
  save: ignore,
  check: ignore,
  discardEdits: ignore,
  deleteSet: ignore,
};

const message = (change: Partial<StoredMessage> = {}): MessageDraft =>
  draftFromStored({
    key: null,
    value: 'hello',
    valueType: 'text',
    headers: [],
    ...change,
  });

/** The set 'orders' open and unsaved, with nothing in the way of a save. */
const stateOf = (change: Partial<MessagesState> = {}): MessagesState => ({
  online: true,
  open: true,
  list: {
    present: true,
    sha256: a,
    sets: [
      { name: 'orders', count: 1 },
      { name: 'refunds', count: 2 },
    ],
  },
  draft: { name: 'orders', messages: [message()] },
  origin: 'orders',
  baseline: { name: 'orders', messages: [] },
  base: a,
  busy: null,
  notice: null,
  pasted: null,
  failure: null,
  problem: null,
  ...change,
});

const holding = (...messages: MessageDraft[]) =>
  stateOf({ draft: { name: 'orders', messages } });

const draw = (state: MessagesState, offline: string | null = null) =>
  renderToStaticMarkup(
    <MessagesPanel
      state={state}
      actions={actions}
      offline={offline}
      confirm={() => true}
    />,
  );

/** What a person reads, without the markup. */
const text = (html: string) =>
  html
    .replace(/<[^>]*>/g, ' ')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'")
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&amp;/g, '&')
    .replace(/\s+/g, ' ');

/** The opening tag of the button with exactly these words. */
const button = (html: string, words: string) => {
  const found = new RegExp(`<button([^>]*)>${words}</button>`).exec(html);
  if (found === null) throw new Error(`no button ${words}`);
  return found[1] ?? '';
};

const radio = (html: string, type: string) =>
  new RegExp(`<input type="radio"[^>]*value="${type}"[^>]*>`).exec(html)?.[0] ??
  '';

describe('a message', () => {
  it('says why JSON does not parse, beside it, and that plain text saves it as it is', () => {
    const draft = withValueType(withValue(newMessage(), '{"id": }'), 'json');
    const state = jsonState(draft);
    if (state.kind !== 'invalid') throw new Error('valid');
    const read = text(draw(holding(draft)));
    expect(read).toContain(
      `${messagesWords.invalidJson} ${state.detail} ${messagesWords.plainTextSaves}`.replace(
        /\s+/g,
        ' ',
      ),
    );
    expect(read).toContain(saveBlockerWords.issues);
  });

  it('shows text that looks like JSON as text, with no JSON state', () => {
    for (const value of ['{"id":1}', '{"id": }']) {
      const html = draw(holding(message({ value })));
      expect(radio(html, 'text')).toContain('checked=""');
      expect(radio(html, 'json')).not.toContain('checked');
      expect(html).not.toContain('message-json');
      expect(button(html, messagesWords.save)).not.toContain('disabled');
    }
  });

  it('says nothing of JSON that parses', () => {
    const html = draw(holding(message({ value: '{}', valueType: 'json' })));
    expect(radio(html, 'json')).toContain('checked=""');
    expect(html).not.toContain('message-json');
  });

  it('marks an empty payload of either type, and only an empty one', () => {
    for (const valueType of ['json', 'text'] as const) {
      const html = draw(holding(message({ value: '', valueType })));
      expect(text(html)).toContain(messagesWords.emptyPayload);
      expect(html).not.toContain('message-json');
    }
    expect(text(draw(holding(message())))).not.toContain(
      messagesWords.emptyPayload,
    );
  });

  it('tells no key from an empty key', () => {
    const none = draw(holding(message({ key: null })));
    expect(text(none)).toContain(messagesWords.noKey);
    button(none, messagesWords.addKey);
    expect(none).not.toContain('name="key"');
    expect(none).not.toContain(messagesWords.removeKey);

    const empty = draw(holding(message({ key: '' })));
    expect(empty).toContain('name="key"');
    expect(text(empty)).toContain(messagesWords.emptyKey);
    button(empty, messagesWords.removeKey);
    expect(text(empty)).not.toContain(messagesWords.noKey);
  });

  it('keeps repeated headers as rows in order, and says when one has no value', () => {
    const html = draw(
      holding(
        message({
          headers: [
            { name: 'trace', value: 'second' },
            { name: 'trace', value: 'first' },
            { name: 'empty', value: '' },
          ],
        }),
      ),
    );
    expect(html.match(/name="header-name"[^>]*value="trace"/g)).toHaveLength(2);
    expect(html.indexOf('second</textarea>')).toBeGreaterThan(0);
    expect(html.indexOf('second</textarea>')).toBeLessThan(
      html.indexOf('first</textarea>'),
    );
    expect(html).not.toContain(messagesWords.noValue);
    expect(
      draw(holding(message({ headers: [{ name: 'none', value: null }] }))),
    ).toContain(messagesWords.noValue);
  });

  it('marks base64 fields, and disables JSON for a base64 payload with the reason', () => {
    const html = draw(
      holding(
        message({
          key: 'AAE=',
          keyEncoding: 'base64',
          value: '/wA=',
          valueEncoding: 'base64',
          headers: [{ name: 'bin', value: 'AP8=', valueEncoding: 'base64' }],
        }),
      ),
    );
    expect(html.split(messagesWords.base64)).toHaveLength(4);
    expect(radio(html, 'json')).toContain('disabled=""');
    expect(text(html)).toContain(messagesWords.noJsonForBase64);

    const plain = draw(holding(message()));
    expect(plain).not.toContain(messagesWords.base64);
    expect(radio(plain, 'json')).not.toContain('disabled');
  });

  it('says which header needs a name and which field is not text', () => {
    const read = text(
      draw(
        holding(
          message({
            key: 'a\0b',
            headers: [
              { name: 'ok', value: 'x' },
              { name: '', value: 'x' },
            ],
          }),
        ),
      ),
    );
    expect(read).toContain('Header 2 needs a name.');
    expect(read).toContain('The key holds a NUL');
    expect(read).toContain(saveBlockerWords.issues);
  });

  it('uses a textarea for every value, so line breaks are kept', () => {
    const html = draw(
      holding(
        message({
          key: 'k1\nk2',
          value: 'v1\nv2',
          headers: [{ name: 'h', value: 'h1\nh2' }],
        }),
      ),
    );
    expect(html).toContain('k1\nk2</textarea>');
    expect(html).toContain('v1\nv2</textarea>');
    expect(html).toContain('h1\nh2</textarea>');
  });
});

describe('the saved sets and Save', () => {
  it('lists each set with its count, Open and Delete', () => {
    const html = draw(stateOf({ draft: null, origin: null, baseline: null }));
    const read = text(html);
    expect(read).toContain('orders 1 message ');
    expect(read).toContain('refunds 2 messages ');
    expect(html).toContain('aria-label="Open refunds"');
    expect(html).toContain('aria-label="Delete refunds"');
    button(html, messagesWords.newSet);
    expect(html).not.toContain('name="set-name"');
  });

  it('offers Discard edits only when there is a version on disk to go back to', () => {
    expect(button(draw(stateOf()), messagesWords.discardEdits)).not.toContain(
      'disabled',
    );
    expect(draw(stateOf({ origin: null, baseline: null }))).not.toContain(
      messagesWords.discardEdits,
    );
  });

  const named = (name: string) => ({
    draft: { name, messages: [message()] },
  });
  const blocked: Record<SaveBlocker, Partial<MessagesState>> = {
    offline: { online: false },
    busy: { busy: 'listing' },
    noList: { list: null },
    stale: { base: b },
    name: named('my orders'),
    nameTaken: named('refunds'),
    issues: {
      draft: {
        name: 'orders',
        messages: [message({ value: '{', valueType: 'json' })],
      },
    },
    unchanged: { baseline: { name: 'orders', messages: [message()] } },
  };

  it.each(Object.keys(blocked) as SaveBlocker[])(
    'disables Save and says why: %s',
    (blocker) => {
      const state = stateOf(blocked[blocker]);
      expect(saveBlocker(state)).toBe(blocker);
      const html = draw(state);
      expect(button(html, messagesWords.save)).toContain('disabled=""');
      expect(text(html)).toContain(saveBlockerWords[blocker]);
    },
  );

  it('says that a name has no spaces, and enables Save with nothing in the way', () => {
    expect(saveBlockerWords.name).toContain('Spaces are not allowed');
    const html = draw(stateOf());
    expect(button(html, messagesWords.save)).not.toContain('disabled');
    for (const words of Object.values(saveBlockerWords)) {
      expect(text(html)).not.toContain(words);
    }
  });

  it('says a stale set is, with Check again, and no notice from before', () => {
    const html = draw(stateOf({ base: b, notice: 'othersChanged' }));
    expect(text(html)).toContain(messagesWords.stale);
    expect(button(html, messagesWords.checkAgain)).not.toContain('disabled');
    expect(text(html)).not.toContain(noticeWords.othersChanged);
    expect(draw(stateOf())).not.toContain(messagesWords.checkAgain);
  });

  it.each(Object.keys(noticeWords) as MessagesNotice[])(
    'says what the check found: %s',
    (notice) => {
      const read = text(draw(stateOf({ notice })));
      for (const [kind, words] of Object.entries(noticeWords)) {
        expect(read.includes(words)).toBe(kind === notice);
      }
    },
  );

  it('says Save replaces the version on disk only while there is something to save', () => {
    expect(noticeWords.setChanged).toContain(
      'Save now replaces the version on disk',
    );
    const same = stateOf({
      notice: 'setChanged',
      baseline: { name: 'orders', messages: [message()] },
    });
    expect(text(draw(same))).not.toContain(noticeWords.setChanged);
  });

  it('says what a pasted sample lost', () => {
    const read = text(
      draw(stateOf({ pasted: ['truncated', 'nullHeaderValue'] })),
    );
    expect(read).toContain(pasteNoteWords.truncated);
    expect(read).toContain(pasteNoteWords.nullHeaderValue);
  });

  it("says each refusal, an invalid one with the agent's own message", () => {
    const kinds: readonly MessagesErrorKind[] = messagesErrorKindSchema.options;
    for (const kind of kinds) {
      const failure = { error: kind, message: 'A key is over 4 KiB.' };
      const read = text(draw(stateOf({ failure })));
      expect(read).toContain(messagesErrorSentence(failure));
      expect(read.includes(failure.message)).toBe(kind === 'invalid');
    }
  });

  it('disables everything that sends while disconnected, and keeps typing', () => {
    const offline = 'Agent not reachable';
    const html = draw(stateOf({ online: false, base: b }), offline);
    expect(text(html)).toContain(offline);
    for (const words of [
      messagesWords.save,
      messagesWords.checkAgain,
      messagesWords.openSet,
      messagesWords.deleteSet,
    ]) {
      expect(button(html, words)).toContain('disabled=""');
    }
    expect(button(html, messagesWords.addMessage)).not.toContain('disabled');
    expect(html).not.toMatch(/<textarea[^>]*(disabled|readOnly|readonly)/);
    expect(html).not.toMatch(/<fieldset[^>]*disabled/);
  });
});
