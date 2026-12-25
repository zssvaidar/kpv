// The container log in the deploy panel (#34, slice 2): the lines of the
// opened pipeline's last (or running) run, with search, a severity filter
// and a marker for every gap. It draws the state its controller owns and
// reports what the person activates; it sends nothing itself. The lines
// stay when the agent is away (the controller keeps them); only reading
// again needs a connection.

import { useEffect, useMemo, useRef, useState } from 'react';

import type { DeployError } from '@kpv/schema';

import { problemWords } from '../blocks/source-buffer.ts';
import type { RequestProblem } from '../connection/describe.ts';
import type { LogFilter } from './logs.ts';
import { logRows } from './logs.ts';
import type { LogsController, LogsState } from './logs-controller.ts';
import {
  endedWords,
  logErrorWords,
  logWords,
  missingWords,
  severityFilterWords,
  severityWords,
} from './log-words.ts';
import { deployWords } from './words.ts';

type LogActions = Pick<LogsController, 'setFilter' | 'retry'>;

/** True when the bottom of a scrollable region is within 24 px of view. */
export function followsEnd(metrics: {
  scrollTop: number;
  clientHeight: number;
  scrollHeight: number;
}): boolean {
  return metrics.scrollHeight - metrics.scrollTop - metrics.clientHeight <= 24;
}

const failureSentence = (error: DeployError): string =>
  logErrorWords[error.error];

const problemSentence = (problem: RequestProblem): string =>
  problemWords(problem);

/**
 * What stands above the rows while there is no line, or null. It says only
 * what is known: an unread view with no read in flight (the read failed, the
 * agent is away, or none was sent yet) knows nothing of a log, and an ended
 * run is said by its own marker.
 */
function emptyWords({ view, reading }: LogsState): string | null {
  if (view.lines.length > 0) return null;
  if (reading) return logWords.reading;
  if (view.unread) return null;
  if (view.generation === null) return logWords.noRun;
  return view.ended === null ? logWords.noLines : null;
}

export function LogSection(props: {
  state: LogsState;
  actions: LogActions;
  offline: string | null;
}) {
  const { state, actions, offline } = props;
  const { view, filter } = state;
  const regionRef = useRef<HTMLDivElement | null>(null);
  const atEndRef = useRef(true);
  const [atEnd, setAtEnd] = useState(true);

  const rows = useMemo(() => logRows(view, filter), [view, filter]);

  useEffect(() => {
    const region = regionRef.current;
    if (region === null) return;
    if (atEndRef.current) {
      region.scrollTop = region.scrollHeight;
    }
  }, [rows]);

  const onScroll = () => {
    const region = regionRef.current;
    if (region === null) return;
    const next = followsEnd({
      scrollTop: region.scrollTop,
      clientHeight: region.clientHeight,
      scrollHeight: region.scrollHeight,
    });
    atEndRef.current = next;
    setAtEnd(next);
  };

  const jumpToNewest = () => {
    const region = regionRef.current;
    if (region === null) return;
    region.scrollTop = region.scrollHeight;
    atEndRef.current = true;
    setAtEnd(true);
  };

  const hasProblem = state.failure !== null || state.problem !== null;
  const empty = emptyWords(state);
  const noMatch =
    view.lines.length > 0 && !rows.some((row) => row.kind === 'line');
  return (
    <section className="log-section" aria-label={logWords.title}>
      <div className="log-head">
        <h3>{logWords.title}</h3>
        {hasProblem ? (
          <button
            type="button"
            disabled={offline !== null}
            onClick={() => {
              actions.retry();
            }}
          >
            {logWords.readAgain}
          </button>
        ) : null}
        {!atEnd ? (
          <button type="button" onClick={jumpToNewest}>
            {logWords.jumpToNewest}
          </button>
        ) : null}
      </div>

      {offline === null ? null : (
        <p className="log-message" role="status">
          {deployWords.unavailable(offline)}
        </p>
      )}
      {state.failure === null ? null : (
        <p className="log-message" role="alert">
          {failureSentence(state.failure)}
        </p>
      )}
      {state.problem === null ? null : (
        <p className="log-message" role="alert">
          {problemSentence(state.problem)}
        </p>
      )}

      <div className="log-controls">
        <label className="log-control">
          <span>{logWords.searchLabel}</span>
          <input
            type="search"
            value={filter.search}
            onChange={(event) => {
              actions.setFilter({ search: event.target.value });
            }}
          />
        </label>
        <label className="log-control">
          <span>{logWords.levelLabel}</span>
          <select
            value={filter.severity}
            onChange={(event) => {
              const value = event.target.value as LogFilter['severity'];
              actions.setFilter({ severity: value });
            }}
          >
            {(
              Object.keys(severityFilterWords) as Array<
                keyof typeof severityFilterWords
              >
            ).map((value) => (
              <option key={value} value={value}>
                {severityFilterWords[value]}
              </option>
            ))}
          </select>
        </label>
        <label className="log-control log-control-check">
          <input
            type="checkbox"
            checked={filter.hideUnknown}
            onChange={(event) => {
              actions.setFilter({ hideUnknown: event.target.checked });
            }}
          />
          <span>{logWords.hideUnknown}</span>
        </label>
      </div>
      <p className="log-hint">{logWords.levelHint}</p>

      {empty === null ? null : <p className="log-message">{empty}</p>}
      <div
        ref={regionRef}
        className="log-lines"
        role="region"
        tabIndex={0}
        aria-label={logWords.title}
        onScroll={onScroll}
      >
        {noMatch ? <p className="log-message">{logWords.noMatch}</p> : null}
        {rows.map((row, index) => {
          if (row.kind === 'newRun') {
            return (
              <p key={`new-run-${index}`} className="log-marker log-new-run">
                {logWords.newRun}
              </p>
            );
          }
          if (row.kind === 'missing') {
            const count = row.to - row.from + 1;
            return (
              <p
                key={`missing-${row.from}-${row.to}-${row.pending ? 'pending' : 'settled'}`}
                className={`log-marker log-missing${row.pending ? ' is-pending' : ' is-settled'}`}
              >
                {row.pending
                  ? missingWords.pending(count)
                  : missingWords.settled(count)}
              </p>
            );
          }
          if (row.kind === 'ended') {
            return (
              <p
                key={`ended-${row.reason}`}
                className="log-marker log-ended"
                data-reason={row.reason}
              >
                {endedWords[row.reason]}
              </p>
            );
          }
          const level = row.severity;
          return (
            <div
              key={`line-${row.line.seq}`}
              className={`log-line${level === 'unknown' ? '' : ` is-${level}`}`}
              data-seq={row.line.seq}
            >
              {level === 'unknown' ? null : (
                <span className={`log-level log-level-${level}`}>
                  {severityWords[level]}
                </span>
              )}
              <span className="log-text">{row.line.text}</span>
            </div>
          );
        })}
      </div>
    </section>
  );
}
