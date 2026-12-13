// The generated-files panel of an opened pipeline (#70, slice 3): every
// conflicted file by path with its status sentence, the discard diff (the
// review's diffLines, imported unchanged) or an orphan's on-disk text, the
// per-file choices the derivation offers, and the last resolve report. It
// draws the state its controller owns and reports what the person
// activates; it sends nothing itself, and asks the one confirm question
// before a destructive submit.

import { useId } from 'react';

import './generated.css';

import { problemWords } from '../blocks/source-buffer.ts';
import { splitLines } from '../review/diff.ts';
import { diffLines, endingLabel } from '../review/diff.ts';
import type { DiffRow } from '../review/diff.ts';
import {
  confirmChoiceSubmit,
  offeredAction,
  selectedChoices,
} from './choices.ts';
import type { GeneratedController, GeneratedState } from './controller.ts';
import {
  generatedErrorSentence,
  generatedWords,
  previewStatusWords,
  problemSentence,
  reasonWords,
  reportSentence,
} from './words.ts';

type GeneratedActions = Pick<
  GeneratedController,
  'hide' | 'load' | 'toggle' | 'submit'
>;

function DiffTable(props: { rows: DiffRow[] }) {
  if (props.rows.length === 0) {
    return <p className="generated-message">The file is empty.</p>;
  }
  return (
    <table className="generated-diff">
      <tbody>
        {props.rows.map((row, index) => (
          <tr key={index} data-kind={row.kind}>
            <td className="generated-number">
              {row.kind === 'added' ? '' : row.base}
            </td>
            <td className="generated-number">
              {row.kind === 'removed' ? '' : row.staged}
            </td>
            <td className="generated-marker">
              {row.kind === 'removed' ? '-' : row.kind === 'added' ? '+' : ' '}
            </td>
            <td className="generated-line">
              <code>{row.line.text}</code>
              {row.kind === 'same' ? null : (
                <span className="generated-ending">
                  {endingLabel[row.line.ending]}
                </span>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

export function GeneratedPanel(props: {
  state: GeneratedState;
  actions: GeneratedActions;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
  confirm: (question: string) => boolean;
}) {
  const { state, actions, offline, confirm } = props;
  const reasonId = useId();
  const preview = state.preview;
  const files = preview?.files ?? [];
  const selected =
    preview === null ? [] : selectedChoices(preview, state.choices);
  const blockedReason =
    offline !== null
      ? generatedWords.unavailable(offline)
      : state.busy
        ? generatedWords.busy
        : state.loading
          ? generatedWords.busy
          : null;
  const controlsDisabled = blockedReason !== null || preview === null;
  const submitDisabled = controlsDisabled;
  const report = state.report;
  return (
    <section className="generated" aria-label={generatedWords.title}>
      <div className="generated-head">
        <h2>{generatedWords.title}</h2>
        <span className="generated-count">
          {generatedWords.conflicts(files.length)}
        </span>
        <button type="button" onClick={() => actions.hide()}>
          Close
        </button>
      </div>
      {state.loading ? (
        <p className="generated-message">{generatedWords.loading}</p>
      ) : null}
      {state.problem === null ? null : (
        <p className="generated-message" role="alert">
          {problemWords(state.problem)}
        </p>
      )}
      {state.readFailure === null ? null : (
        <p className="generated-message" role="alert">
          {generatedErrorSentence(state.readFailure)}
        </p>
      )}
      {state.failure === null ? null : (
        <p className="generated-message" role="alert">
          {generatedErrorSentence(state.failure)}
        </p>
      )}
      {report === null ? null : (
        <div className="generated-report" role="status">
          {report.problem === undefined ? null : (
            <p>{problemSentence(report.problem)}</p>
          )}
          <p>
            {report.manifestWritten
              ? generatedWords.manifestWritten
              : generatedWords.manifestNotWritten}
          </p>
          <ul>
            {report.files.map((file) => (
              <li key={file.path} data-status={file.status}>
                <code>{file.path}</code>: {reportSentence(file)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {preview === null ? null : files.length === 0 ? (
        <p className="generated-message">{generatedWords.nothingConflicted}</p>
      ) : (
        <ul className="generated-files">
          {files.map((file) => {
            const offered = offeredAction(file);
            const chosen = state.choices[file.path] !== undefined;
            return (
              <li key={file.path} data-status={file.status}>
                <h3>
                  <code>{file.path}</code>{' '}
                  <span>{previewStatusWords[file.status]}</span>
                </h3>
                {file.reason === undefined ? null : (
                  <p className="generated-message">
                    {reasonWords[file.reason]}
                  </p>
                )}
                {file.kind === undefined ? null : (
                  <p className="generated-message">{file.kind}</p>
                )}
                {file.status === 'notRegularFile' ? (
                  <p className="generated-message">
                    {generatedWords.manualOnly}
                  </p>
                ) : null}
                {file.diskText !== undefined &&
                file.generatedText !== undefined ? (
                  <>
                    <p className="generated-diff-labels">
                      <span>{generatedWords.onDiskLost}</span>{' '}
                      <span>{generatedWords.generatedLabel}</span>
                    </p>
                    <DiffTable
                      rows={diffLines(file.diskText, file.generatedText)}
                    />
                  </>
                ) : file.status === 'orphaned' &&
                  file.diskText !== undefined ? (
                  <>
                    <p className="generated-diff-labels">
                      {generatedWords.orphanDisk}
                    </p>
                    <table className="generated-diff">
                      <tbody>
                        {splitLines(file.diskText).map((line, index) => (
                          <tr key={index} data-kind="removed">
                            <td className="generated-number">{index + 1}</td>
                            <td className="generated-number" />
                            <td className="generated-marker">-</td>
                            <td className="generated-line">
                              <code>{line.text}</code>
                              <span className="generated-ending">
                                {endingLabel[line.ending]}
                              </span>
                            </td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </>
                ) : (file.status === 'modified' || file.status === 'unowned') &&
                  offered === null ? (
                  <p className="generated-message">
                    {generatedWords.discardNotOffered}
                  </p>
                ) : null}
                {offered === null ? null : (
                  <label>
                    <input
                      type="checkbox"
                      checked={chosen}
                      disabled={blockedReason !== null}
                      aria-describedby={
                        blockedReason === null ? undefined : reasonId
                      }
                      onChange={() => actions.toggle(file)}
                    />{' '}
                    {offered === 'discard'
                      ? generatedWords.discardChoice
                      : generatedWords.deleteChoice}
                  </label>
                )}
              </li>
            );
          })}
        </ul>
      )}
      <div className="generated-actions">
        <button
          type="button"
          disabled={offline !== null || state.busy}
          aria-describedby={
            offline !== null || state.busy ? reasonId : undefined
          }
          onClick={() => actions.load()}
        >
          {generatedWords.repreview}
        </button>
        <button
          type="button"
          disabled={submitDisabled}
          aria-describedby={blockedReason === null ? undefined : reasonId}
          onClick={() => {
            confirmChoiceSubmit(selected, confirm, () => actions.submit());
          }}
        >
          {selected.length === 0
            ? generatedWords.regenerate
            : generatedWords.applyChoices}
        </button>
        {blockedReason === null ? null : (
          <span className="generated-reason" id={reasonId}>
            {blockedReason}
          </span>
        )}
      </div>
    </section>
  );
}
