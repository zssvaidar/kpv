import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type { EnvTracking, EnvTrackingReason } from '@kpv/schema';

import { EnvTrackingNotice } from './EnvTrackingNotice.tsx';
import { pipelinesFixtures } from './fixtures.ts';
import { envTrackingReasonWords, envTrackingWords } from './words.ts';

const text = (html: string) =>
  html
    .replace(/<[^>]*>/g, ' ')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'")
    .replace(/\s+/g, ' ');

function fixtureTracking(name: string): EnvTracking {
  const found = pipelinesFixtures.documents.valid.find((c) => c.name === name);
  if (found === undefined) throw new Error(name);
  return found.body.envTracking;
}

const render = (tracking: EnvTracking) =>
  renderToStaticMarkup(<EnvTrackingNotice tracking={tracking} />);

describe('whether git tracks the pipeline .env (#73)', () => {
  it('warns from a tracked fixture, naming .gitignore and git rm --cached', () => {
    const tracking = fixtureTracking('env-tracked');
    expect(tracking.state).toBe('tracked');
    const html = render(tracking);
    const words = text(html);
    expect(html).toContain('role="alert"');
    expect(words).toContain('git tracks .env');
    expect(words).toContain(
      'Listing .env in .gitignore does not stop git from committing a file it already tracks',
    );
    expect(words).toContain('connection credentials a deploy writes there');
    expect(words).toContain('run git rm --cached .env');
    expect(words).toContain('yourself');
  });

  it('says in one sentence that it could not check, with the reason in words', () => {
    const tracking = fixtureTracking('env-cannot-tell');
    expect(tracking.state).toBe('cannotTell');
    const html = render(tracking);
    expect(html).not.toContain('role="alert"');
    expect(text(html).trim()).toBe(
      envTrackingWords.cannotTell(tracking.reason as EnvTrackingReason),
    );
    expect(text(html)).toContain(
      'kpv could not check whether git tracks .env: the repository uses a split index',
    );
  });

  it('has words for every reason, each its own', () => {
    const reasons = Object.keys(envTrackingReasonWords) as EnvTrackingReason[];
    expect(reasons).toHaveLength(13);
    const sentences = new Set(
      reasons.map((reason) =>
        text(render({ state: 'cannotTell', reason })).trim(),
      ),
    );
    expect(sentences.size).toBe(reasons.length);
  });

  it('shows nothing for notTracked and noRepository', () => {
    for (const name of ['an-opened-pipeline', 'a-root-that-is-the-pipeline']) {
      const tracking = fixtureTracking(name);
      expect(['notTracked', 'noRepository']).toContain(tracking.state);
      expect(render(tracking)).toBe('');
    }
  });
});
