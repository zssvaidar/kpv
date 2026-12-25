// The runtime status badge and line (#35, slice 2). The badge is the
// state's word, with its sentence as the title; the line is the sentence
// itself and, when known, when it was derived. Pushes come only on
// change, so that time is the last answer or change, never "just now".

import type { StatusView } from './controller.ts';
import { checkedAt, stateWords, statusSentence, viewState } from './words.ts';

import './status.css';

export interface StatusProps {
  view: StatusView;
  /** The connection's label while disconnected, else null. */
  offline: string | null;
}

export function StatusBadge({ view, offline }: StatusProps) {
  const state = viewState(view);
  const words = stateWords[state];
  return (
    <span
      className="status-badge"
      data-state={state}
      data-tone={words.tone}
      title={statusSentence(view, offline)}
    >
      {words.label}
    </span>
  );
}

export function StatusLine({ view, offline }: StatusProps) {
  return (
    <div className="status-summary" role="status">
      {statusSentence(view, offline)}
      {view.kind === 'known' && (
        <>
          {' As of '}
          <time dateTime={view.status.derivedAt}>
            {checkedAt(view.status.derivedAt)}
          </time>
        </>
      )}
    </div>
  );
}
