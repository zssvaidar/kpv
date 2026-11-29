// Whether git tracks the opened pipeline's .env (#73), as the agent read it
// from the repository's index. tracked is a warning, cannotTell one
// sentence with the reason in words, and notTracked and noRepository show
// nothing.

import type { EnvTracking } from '@kpv/schema';

import { envTrackingWords } from './words.ts';

export function EnvTrackingNotice({ tracking }: { tracking: EnvTracking }) {
  if (tracking.state === 'tracked') {
    return (
      <section
        className="env-tracking"
        data-state="tracked"
        role="alert"
        aria-labelledby="env-tracking-heading"
      >
        <h2 id="env-tracking-heading">{envTrackingWords.trackedTitle}</h2>
        <p>{envTrackingWords.tracked}</p>
        <p>{envTrackingWords.untrack}</p>
      </section>
    );
  }
  if (tracking.state === 'cannotTell') {
    return (
      <p className="env-tracking" data-state="cannotTell" role="status">
        {envTrackingWords.cannotTell(tracking.reason ?? 'corrupt')}
      </p>
    );
  }
  return null;
}
