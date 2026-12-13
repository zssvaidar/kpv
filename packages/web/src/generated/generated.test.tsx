// The generated-files view (#70, slice 3): the pure choice derivation,
// entry logic, confirm wording and words; the controller through the real
// typed client against a stand-in agent; the panel rendered to a string.
// There is no DOM in this harness, so click flows are held by the pure
// confirmChoiceSubmit the panel's submit calls.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type { GeneratedPreview, GeneratedPreviewFile } from '@kpv/schema';

import { fakeAgent, json } from '../picker/fake-agent.ts';
import {
  confirmChoiceSubmit,
  confirmQuestionFor,
  generatedEntry,
  offeredAction,
  pruneChoices,
  selectedChoices,
  toggledChoice,
} from './choices.ts';
import { createGeneratedController } from './controller.ts';
import type { GeneratedState } from './controller.ts';
import { GeneratedPanel } from './GeneratedPanel.tsx';
import {
  generatedErrorWords,
  generatedWords,
  previewStatusWords,
  problemKindWords,
  reasonWords,
  reportSentence,
  statusWords,
} from './words.ts';

const location = { root: '/home/user/code', directory: 'orders' };
const pipelineSha256 = 'a'.repeat(64);
const hash = 'b'.repeat(64);
const otherHash = 'c'.repeat(64);

const file = (fields: Partial<GeneratedPreviewFile>): GeneratedPreviewFile => ({
  path: 'main.py',
  status: 'modified',
  ...fields,
});

const previewOf = (
  files: GeneratedPreviewFile[],
  fields: Partial<GeneratedPreview> = {},
): GeneratedPreview => ({
  root: location.root,
  directory: location.directory,
  pipelineSha256,
  files,
  ...fields,
});

const modified = file({
  expectedSha256: hash,
  diskText: 'yours\n',
  generatedText: 'generated\n',
});

describe('which action a previewed file offers', () => {
  it('offers discard only for modified/unowned with hash and both texts', () => {
    expect(offeredAction(modified)).toBe('discard');
    expect(
      offeredAction(
        file({
          status: 'unowned',
          expectedSha256: hash,
          diskText: '',
          generatedText: 'g\n',
        }),
      ),
    ).toBe('discard');
    expect(offeredAction(file({ expectedSha256: hash }))).toBeNull();
    expect(
      offeredAction(file({ diskText: 'y\n', generatedText: 'g\n' })),
    ).toBeNull();
    expect(
      offeredAction(file({ expectedSha256: hash, diskText: 'y\n' })),
    ).toBeNull();
    expect(
      offeredAction(file({ expectedSha256: hash, generatedText: 'g\n' })),
    ).toBeNull();
  });

  it('offers delete only for orphaned with a hash', () => {
    expect(
      offeredAction(
        file({ status: 'orphaned', expectedSha256: hash, diskText: 'old\n' }),
      ),
    ).toBe('delete');
    expect(
      offeredAction(file({ status: 'orphaned', diskText: 'old\n' })),
    ).toBeNull();
    expect(
      offeredAction(
        file({
          status: 'orphaned',
          expectedSha256: hash,
          diskText: 'o\n',
          generatedText: 'g\n',
        }),
      ),
    ).toBe('delete');
  });

  it('offers nothing for not-regular, blocked or failed, whatever they carry', () => {
    for (const status of ['notRegularFile', 'blocked', 'failed'] as const) {
      expect(
        offeredAction(
          file({
            status,
            expectedSha256: hash,
            diskText: 'y\n',
            generatedText: 'g\n',
          }),
        ),
      ).toBeNull();
    }
  });

  it('sends only selected rows with the previewed hashes, keep by omission', () => {
    const preview = previewOf([
      modified,
      file({ path: 'old.py', status: 'orphaned', expectedSha256: otherHash }),
      file({
        path: 'kept.py',
        status: 'unowned',
        expectedSha256: otherHash,
        diskText: 'y\n',
        generatedText: 'g\n',
      }),
    ]);
    expect(
      selectedChoices(preview, { 'main.py': 'discard', 'old.py': 'delete' }),
    ).toEqual([
      { path: 'main.py', action: 'discard', expectedSha256: hash },
      { path: 'old.py', action: 'delete', expectedSha256: otherHash },
    ]);
    expect(selectedChoices(preview, {})).toEqual([]);
    // A selection the preview no longer offers sends nothing.
    expect(selectedChoices(preview, { 'main.py': 'delete' })).toEqual([]);
  });

  it('drops choices a re-preview drops, and toggles a selection', () => {
    const preview = previewOf([modified]);
    expect(
      pruneChoices({ 'main.py': 'discard', 'gone.py': 'delete' }, preview),
    ).toEqual({
      'main.py': 'discard',
    });
    expect(
      pruneChoices(
        { 'main.py': 'discard' },
        previewOf([file({ status: 'notRegularFile' })]),
      ),
    ).toEqual({});
    expect(toggledChoice({}, modified)).toEqual({ 'main.py': 'discard' });
    expect(toggledChoice({ 'main.py': 'discard' }, modified)).toEqual({});
    expect(toggledChoice({}, file({ status: 'notRegularFile' }))).toEqual({});
  });
});

describe('whether an opened pipeline offers the generated-files view', () => {
  it('is shown with conflicts, and hidden when clean or before a read', () => {
    expect(generatedEntry(previewOf([modified]), null)).toMatchObject({
      shown: true,
      conflicts: 1,
      label: generatedWords.review,
    });
    expect(generatedEntry(previewOf([]), null).shown).toBe(false);
    expect(generatedEntry(null, null).shown).toBe(false);
  });

  it('is shown when the last read failed with a typed error', () => {
    const entry = generatedEntry(null, {
      error: 'unavailable',
      message: 'm',
    });
    expect(entry).toEqual({
      shown: true,
      conflicts: 0,
      label: generatedWords.open,
    });
  });
});

describe('the confirm question', () => {
  it('names the discarded and deleted paths and what is lost', () => {
    expect(
      confirmQuestionFor([
        { path: 'a.py', action: 'discard', expectedSha256: hash },
        { path: 'b.py', action: 'delete', expectedSha256: hash },
      ]),
    ).toBe(
      'Discard a.py? Their on-disk text will be lost and replaced by the generated text. Delete b.py?',
    );
    expect(
      confirmQuestionFor([
        { path: 'b.py', action: 'delete', expectedSha256: hash },
      ]),
    ).toBe('Delete b.py?');
    expect(confirmQuestionFor([])).toBeNull();
    expect(confirmQuestionFor([{ path: 'a.py', action: 'keep' }])).toBeNull();
  });

  it('sends nothing when declined, and asks nothing for a plain regenerate', () => {
    let sent = 0;
    const submit = () => {
      sent += 1;
    };
    expect(
      confirmChoiceSubmit(
        [{ path: 'a.py', action: 'discard', expectedSha256: hash }],
        () => false,
        submit,
      ),
    ).toBe(false);
    expect(sent).toBe(0);
    expect(
      confirmChoiceSubmit(
        [{ path: 'a.py', action: 'discard', expectedSha256: hash }],
        (question) => question.includes('a.py'),
        submit,
      ),
    ).toBe(true);
    expect(sent).toBe(1);
    expect(
      confirmChoiceSubmit(
        [],
        () => {
          throw new Error('must not ask');
        },
        submit,
      ),
    ).toBe(true);
    expect(sent).toBe(2);
  });
});

describe('the words', () => {
  it('has a sentence for every enum value, typecheck holding the records', () => {
    for (const words of [
      previewStatusWords,
      statusWords,
      reasonWords,
      problemKindWords,
      generatedErrorWords,
    ]) {
      for (const sentence of Object.values(words)) {
        expect(sentence.length).toBeGreaterThan(0);
      }
    }
    expect(reasonWords.staleChoice).toBe('changed since shown, left as it is');
  });

  it('says a stale re-report plainly, with its status and reason', () => {
    expect(
      reportSentence({
        path: 'a.py',
        status: 'modified',
        reason: 'staleChoice',
      }),
    ).toContain('changed since shown, left as it is');
    expect(reportSentence({ path: 'a.py', status: 'discarded' })).toBe(
      statusWords.discarded,
    );
    expect(
      reportSentence({
        path: 'a.py',
        status: 'refused',
        reason: 'invalidChoice',
      }),
    ).toContain(reasonWords.invalidChoice);
  });
});

describe('the generated controller', () => {
  function started() {
    const agent = fakeAgent();
    const generated = createGeneratedController(agent.client, location);
    return { agent, generated };
  }

  async function previewed(files: GeneratedPreviewFile[] = [modified]) {
    const { agent, generated } = started();
    generated.setOnline(true);
    agent
      .next('GET', '/api/pipelines/generated/preview')
      .answer(json(200, previewOf(files)));
    await agent.settle();
    return { agent, generated };
  }

  it('reads nothing until online, then previews by root and directory', async () => {
    const { agent, generated } = started();
    generated.load();
    generated.submit();
    expect(agent.sent).toHaveLength(0);
    generated.setOnline(true);
    const sent = agent.next('GET', '/api/pipelines/generated/preview');
    expect(sent.query.get('root')).toBe(location.root);
    expect(sent.query.get('directory')).toBe(location.directory);
    sent.answer(json(200, previewOf([modified])));
    await agent.settle();
    expect(generated.current().preview?.pipelineSha256).toBe(pipelineSha256);
  });

  it('toggling sends nothing; submit sends the preview hash and selected rows only, then reloads', async () => {
    const orphan = file({
      path: 'old.py',
      status: 'orphaned',
      expectedSha256: otherHash,
    });
    const { agent, generated } = await previewed([modified, orphan]);
    generated.toggle(modified);
    generated.toggle(orphan);
    expect(agent.sent).toHaveLength(1);
    generated.submit();
    const resolve = agent.next('POST', '/api/pipelines/generated/resolve');
    expect(resolve.body).toEqual({
      ...location,
      pipelineSha256,
      choices: [
        { path: 'main.py', action: 'discard', expectedSha256: hash },
        { path: 'old.py', action: 'delete', expectedSha256: otherHash },
      ],
    });
    resolve.answer(
      json(200, {
        files: [
          { path: 'main.py', status: 'discarded' },
          { path: 'old.py', status: 'deleted' },
        ],
        manifestWritten: true,
      }),
    );
    await agent.settle();
    expect(generated.current().report?.manifestWritten).toBe(true);
    expect(generated.current().choices).toEqual({});
    // The preview is drawn again.
    agent
      .next('GET', '/api/pipelines/generated/preview')
      .answer(json(200, previewOf([])));
    await agent.settle();
    expect(generated.current().preview?.files).toEqual([]);
    // The report stays until the next submit.
    expect(generated.current().report?.files).toHaveLength(2);
  });

  it('sends nothing while busy, and a plain regenerate asks for no choices', async () => {
    const { agent, generated } = await previewed([]);
    generated.submit();
    generated.submit();
    const resolve = agent.next('POST', '/api/pipelines/generated/resolve');
    expect(resolve.body).toEqual({
      ...location,
      pipelineSha256,
      choices: [],
    });
    resolve.answer(json(200, { files: [], manifestWritten: true }));
    await agent.settle();
    agent.next('GET', '/api/pipelines/generated/preview');
  });

  it('on changed, drops the stale choices and draws the preview again', async () => {
    const { agent, generated } = await previewed();
    generated.toggle(modified);
    generated.submit();
    agent
      .next('POST', '/api/pipelines/generated/resolve')
      .answer(json(409, { error: 'changed', message: 'm' }));
    await agent.settle();
    expect(generated.current().failure?.error).toBe('changed');
    expect(generated.current().choices).toEqual({});
    agent
      .next('GET', '/api/pipelines/generated/preview')
      .answer(json(200, previewOf([modified])));
    await agent.settle();
    expect(generated.current().preview?.files).toHaveLength(1);
  });

  it('on invalid, shows the sentence and draws the preview again', async () => {
    const { agent, generated } = await previewed();
    generated.submit();
    agent
      .next('POST', '/api/pipelines/generated/resolve')
      .answer(json(400, { error: 'invalid', message: 'm' }));
    await agent.settle();
    expect(generated.current().failure?.error).toBe('invalid');
    agent.next('GET', '/api/pipelines/generated/preview');
  });

  it('a transport failure lands in problem, never a success claim', async () => {
    const { agent, generated } = await previewed();
    generated.submit();
    agent.next('POST', '/api/pipelines/generated/resolve').drop();
    await agent.settle();
    expect(generated.current().problem).toEqual({ kind: 'unreachable' });
    expect(generated.current().report).toBeNull();
    expect(generated.current().busy).toBe(false);
  });

  it('a typed read failure is kept for the entry to explain', async () => {
    const { agent, generated } = started();
    generated.setOnline(true);
    agent
      .next('GET', '/api/pipelines/generated/preview')
      .answer(json(503, { error: 'unavailable', message: 'm' }));
    await agent.settle();
    expect(generated.current().readFailure?.error).toBe('unavailable');
    expect(generated.current().preview).toBeNull();
  });
});

describe('the generated panel', () => {
  const state = (fields: Partial<GeneratedState> = {}): GeneratedState => ({
    online: true,
    open: true,
    loading: false,
    preview: previewOf([modified]),
    readFailure: null,
    problem: null,
    busy: false,
    choices: {},
    failure: null,
    report: null,
    ...fields,
  });
  const actions = {
    hide: () => undefined,
    load: () => undefined,
    toggle: () => undefined,
    submit: () => undefined,
  };
  const draw = (s: GeneratedState, offline: string | null = null) =>
    renderToStaticMarkup(
      <GeneratedPanel
        state={s}
        actions={actions}
        offline={offline}
        confirm={() => false}
      />,
    );

  it('shows a modified file with its diff labelled on-disk/yours vs generated/replacing', () => {
    const html = draw(
      state({
        preview: previewOf([
          file({
            path: 'main.py',
            expectedSha256: hash,
            diskText: 'yours\r\nsame\n',
            generatedText: 'generated\nsame\n',
          }),
        ]),
      }),
    );
    expect(html).toContain('main.py');
    expect(html).toContain(previewStatusWords.modified);
    expect(html).toContain(generatedWords.onDisk);
    expect(html).toContain(generatedWords.generatedLabel);
    expect(html).toContain('data-kind="removed"');
    expect(html).toContain('data-kind="added"');
    expect(html).toContain('yours');
    expect(html).toContain('generated');
    expect(html).toContain('CRLF');
    expect(html).toContain(generatedWords.discardChoice);
  });

  it('shows an orphan\u2019s on-disk lines and a delete choice', () => {
    const html = draw(
      state({
        preview: previewOf([
          file({
            path: 'old.py',
            status: 'orphaned',
            expectedSha256: hash,
            diskText: 'old line\nsecond\n',
          }),
        ]),
      }),
    );
    expect(html).toContain('old.py');
    expect(html).toContain('old line');
    expect(html).toContain('second');
    expect(html).toContain(generatedWords.deleteChoice);
    expect(html).not.toContain(generatedWords.discardChoice);
  });

  it('shows a not-regular file manual-only, with no choice controls', () => {
    const html = draw(
      state({
        preview: previewOf([file({ path: 'adir', status: 'notRegularFile' })]),
      }),
    );
    expect(html).toContain('adir');
    expect(html).toContain(generatedWords.manualOnly);
    expect(html).toContain(generatedWords.repreview);
    expect(html).not.toContain('type="checkbox"');
    expect(html).not.toContain(generatedWords.discardChoice);
    expect(html).not.toContain(generatedWords.deleteChoice);
  });

  it('offers no discard without both texts, and says why', () => {
    const html = draw(
      state({
        preview: previewOf([file({ path: 'bin.py', expectedSha256: hash })]),
      }),
    );
    expect(html).toContain(generatedWords.discardNotOffered);
    expect(html).not.toContain('type="checkbox"');
  });

  it('shows unavailable with its sentence and no choices', () => {
    const html = draw(
      state({
        preview: null,
        readFailure: { error: 'unavailable', message: 'm' },
      }),
    );
    expect(html).toContain('No generator is wired');
    expect(html).not.toContain('type="checkbox"');
  });

  it('renders a report honestly: outcomes, stale choices, manifest and problem', () => {
    const html = draw(
      state({
        report: {
          files: [
            { path: 'main.py', status: 'discarded' },
            { path: 'old.py', status: 'deleted' },
            { path: 'kept.py', status: 'modified', reason: 'staleChoice' },
          ],
          manifestWritten: false,
          problem: { kind: 'conflicts' },
        },
      }),
    );
    expect(html).toContain(statusWords.discarded);
    expect(html).toContain(statusWords.deleted);
    expect(html).toContain('changed since shown, left as it is');
    expect(html).toContain(generatedWords.manifestNotWritten);
    expect(html).toContain(problemKindWords.conflicts);
  });

  it('disables its controls while disconnected, with the connection state as the reason', () => {
    const html = draw(state(), 'Agent not reachable');
    expect(html).toContain(generatedWords.unavailable('Agent not reachable'));
    expect(html).toMatch(/type="checkbox"[^>]*disabled=""/);
    expect(html).toMatch(/disabled=""/);
  });
});
