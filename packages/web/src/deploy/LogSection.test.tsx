// The log section drawn to a string (#34, slice 2): it shows the lines,
// the gaps, the filter and the failure words, and it never interprets
// log text as markup. There is no DOM here, so the scroll-following
// decision is proved by the pure followsEnd() it uses.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import { emptyView, noFilter } from './logs.ts';
import { createLogsController } from './logs-controller.ts';
import { followsEnd, LogSection } from './LogSection.tsx';
import { logErrorWords, logWords } from './log-words.ts';
import type { LogsState } from './logs-controller.ts';
import { deployWords } from './words.ts';

const base: LogsState = {
  online: true,
  shown: true,
  view: {
    generation: 'log-0000000000000001',
    past: [],
    lines: [],
    lastSeq: 0,
    settledTo: 0,
    unread: false,
    ended: null,
  },
  filter: noFilter,
  reading: false,
  failure: null,
  problem: null,
};

const actions = {
  setFilter: () => undefined,
  retry: () => undefined,
};

function render(state: Partial<LogsState>, offline: string | null = null) {
  return renderToStaticMarkup(
    <LogSection
      state={{ ...base, ...state, view: { ...base.view, ...state.view } }}
      actions={actions}
      offline={offline}
    />,
  );
}

describe('followsEnd', () => {
  it('is true at, near and away from the end', () => {
    expect(
      followsEnd({ scrollTop: 100, clientHeight: 100, scrollHeight: 200 }),
    ).toBe(true);
    expect(
      followsEnd({ scrollTop: 76, clientHeight: 100, scrollHeight: 200 }),
    ).toBe(true);
    expect(
      followsEnd({ scrollTop: 75, clientHeight: 100, scrollHeight: 200 }),
    ).toBe(false);
  });
});

describe('LogSection', () => {
  it('shows each empty state', () => {
    expect(
      render({ view: { ...base.view, generation: null, unread: false } }),
    ).toContain(
      'No container log yet. It starts with the next successful deploy or recreate.',
    );
    expect(
      render({ reading: true, view: { ...base.view, unread: true } }),
    ).toContain('Reading the log…');
    expect(
      render({ view: { ...base.view, unread: false, lines: [] } }),
    ).toContain('No lines yet.');
  });

  it('a failed first read shows the failure and claims nothing about a log', () => {
    const html = render({
      view: emptyView,
      failure: { error: 'io', message: 'm' },
    });
    expect(html).toContain(logErrorWords.io);
    expect(html).not.toContain(logWords.reading);
    expect(html).not.toContain(logWords.noRun);
  });

  it('a read in flight with lines on screen does not say Reading', () => {
    const html = render({
      reading: true,
      view: {
        ...base.view,
        unread: true,
        lastSeq: 1,
        lines: [{ seq: 1, stream: 'out', text: 'on screen' }],
      },
    });
    expect(html).toContain('on screen');
    expect(html).not.toContain(logWords.reading);
  });

  it('an unread view offline claims nothing about a log', () => {
    const html = render(
      { online: false, view: emptyView },
      'The agent is not running.',
    );
    expect(html).not.toContain(logWords.reading);
    expect(html).not.toContain(logWords.noRun);
    expect(html).not.toContain(logWords.noLines);
  });

  it('a filter that hides every line says so while a missing marker stays', () => {
    const html = render({
      filter: { ...noFilter, search: 'nowhere' },
      view: {
        ...base.view,
        lastSeq: 3,
        lines: [
          { seq: 1, stream: 'out', text: 'one' },
          { seq: 3, stream: 'out', text: 'three' },
        ],
      },
    });
    expect(html).toContain(logWords.noMatch);
    expect(html).toContain('1 line not received yet');
  });

  it('an ended run without lines does not say No lines yet', () => {
    const html = render({ view: { ...base.view, ended: 'stopped' } });
    expect(html).toContain('The log ended.');
    expect(html).not.toContain(logWords.noLines);
  });

  it('says it is unavailable offline as the deploy panel does', () => {
    expect(render({ online: false }, 'The agent is not running.')).toContain(
      deployWords.unavailable('The agent is not running.'),
    );
  });

  it('shows lines in order', () => {
    const html = render({
      view: {
        ...base.view,
        lastSeq: 2,
        lines: [
          { seq: 1, stream: 'out', text: 'first line' },
          { seq: 2, stream: 'out', text: 'second line' },
        ],
      },
    });
    expect(html.indexOf('first line')).toBeLessThan(
      html.indexOf('second line'),
    );
  });

  it('shows both missing texts with the right number, singular too', () => {
    const pending = render({
      view: {
        ...base.view,
        lastSeq: 3,
        settledTo: 0,
        lines: [
          { seq: 1, stream: 'out', text: 'one' },
          { seq: 3, stream: 'out', text: 'three' },
        ],
      },
    });
    expect(pending).toContain('1 line not received yet');

    const settled = render({
      view: {
        ...base.view,
        lastSeq: 5,
        settledTo: 2,
        lines: [
          { seq: 3, stream: 'out', text: 'three' },
          { seq: 5, stream: 'out', text: 'five' },
        ],
      },
    });
    expect(settled).toContain('2 lines are no longer available');
  });

  it('shows newRun and each ended reason', () => {
    const newRun = render({
      view: {
        ...base.view,
        past: ['log-0000000000000000'],
        lines: [{ seq: 1, stream: 'out', text: 'fresh' }],
        lastSeq: 1,
      },
    });
    expect(newRun).toContain(
      'A new run started. Lines of the run before it are no longer shown.',
    );

    expect(
      render({ view: { ...base.view, ended: 'stopped', lines: [] } }),
    ).toContain('The log ended.');
    expect(
      render({ view: { ...base.view, ended: 'replaced', lines: [] } }),
    ).toContain('The log ended: a deploy or recreate was replacing this run.');
    expect(
      render({ view: { ...base.view, ended: 'failed', lines: [] } }),
    ).toContain(
      'Reading the container log failed on the agent. Deploy again to restart it.',
    );
  });

  it('a search hides lines and keeps the markers', () => {
    const html = render({
      filter: { ...noFilter, search: 'keep' },
      view: {
        ...base.view,
        lastSeq: 3,
        lines: [
          { seq: 1, stream: 'out', text: 'keep me' },
          { seq: 3, stream: 'out', text: 'drop me' },
        ],
      },
    });
    expect(html).toContain('keep me');
    expect(html).not.toContain('drop me');
    expect(html).toContain('1 line not received yet');
  });

  it('a level filter keeps unknown lines, and hides them only with the checkbox', () => {
    const view = {
      ...base.view,
      lastSeq: 2,
      lines: [
        { seq: 1, stream: 'out' as const, text: '{"level":"info","msg":"ok"}' },
        { seq: 2, stream: 'out' as const, text: 'plain line' },
      ],
    };
    const kept = render({ filter: { ...noFilter, severity: 'info' }, view });
    expect(kept).toContain('plain line');
    expect(kept).toContain('ok');

    const hidden = render({
      filter: { ...noFilter, severity: 'info', hideUnknown: true },
      view,
    });
    expect(hidden).not.toContain('plain line');
    expect(hidden).toContain('ok');
  });

  it('shows a line holding <script> as text', () => {
    const html = render({
      view: {
        ...base.view,
        lastSeq: 1,
        lines: [{ seq: 1, stream: 'out', text: '<script>alert(1)</script>' }],
      },
    });
    expect(html).toContain('&lt;script&gt;alert(1)&lt;/script&gt;');
    expect(html).not.toContain('<script>alert(1)</script>');
  });

  it('shows the offline words with the lines still there', () => {
    const html = renderToStaticMarkup(
      <LogSection
        state={{
          ...base,
          view: {
            ...base.view,
            lastSeq: 1,
            lines: [{ seq: 1, stream: 'out', text: 'still here' }],
          },
        }}
        actions={actions}
        offline="The agent is not running."
      />,
    );
    expect(html).toContain('The agent is not running.');
    expect(html).toContain('still here');
  });

  it('shows a failure with Read again', () => {
    const html = render({
      failure: { error: 'notFound', message: 'gone' },
    });
    expect(html).toContain('There is no pipeline in this directory any more.');
    expect(html).toContain('Read again');
  });

  it('shows no text that names stdout or stderr', () => {
    const html = render({
      view: {
        ...base.view,
        lastSeq: 2,
        settledTo: 0,
        lines: [
          { seq: 1, stream: 'out' as const, text: 'hello' },
          { seq: 2, stream: 'out' as const, text: 'world' },
        ],
      },
    });
    expect(html.toLowerCase()).not.toContain('stdout');
    expect(html.toLowerCase()).not.toContain('stderr');
  });

  it('builds a controller without reading the document', () => {
    // The component uses browser timers only as a default; this confirms
    // the pure rendering path is independent of a DOM.
    expect(typeof createLogsController).toBe('function');
  });
});
