// The import flow's screens (#96, slice C): what the pipeline list offers
// for an importable directory, the entry-point choice, the refusals, and the
// mapped result drawn read-only. Everything comes from the controller
// (controller.ts); this file only renders its state and hands it the
// person's actions, as the pipeline list does. Every path, name and reason
// the agent sends is rendered as React text.

import './import.css';

import { useId } from 'react';

import type {
  ImportCandidate,
  ImportDetection,
  ImportLanguageFound,
  ImportWarning,
} from '@kpv/schema';

import { blockKindLabel } from '../blocks/BlockNode.tsx';
import { describeRequestProblem } from '../connection/describe.ts';
import { stepTypes } from '../graph/edit.ts';

import type {
  ImportActions,
  ImportFailure,
  ImportState,
  ImportedPipeline,
} from './controller.ts';
import {
  importableIn,
  offeredCandidates,
  sameDirectory,
} from './controller.ts';
import { ImportedGraph } from './ImportedGraph.tsx';
import {
  importErrorTitles,
  importErrorWords,
  importLanguageWords,
  importLocationWords,
  importRootReasonWords,
  importWarningWords,
  importWords,
} from './words.ts';

/**
 * What the pipeline list offers for one root: a line per importable
 * directory with the control that starts its import. A root with none — one
 * that is unavailable, is itself a pipeline, or whose directories all hold a
 * pipeline.yaml — renders nothing at all, so a directory that is a pipeline
 * is only ever offered the list's own Open (#48).
 */
export function ImportOffers(props: {
  root: string;
  state: ImportState;
  actions: ImportActions;
}) {
  const { root, state, actions } = props;
  const directories = importableIn(state.list, root);
  if (directories.length === 0) return null;
  return (
    <ul className="import-offers" aria-label="Directories that can be imported">
      {directories.map((location) => {
        const busy =
          state.flow !== null &&
          sameDirectory(state.flow.location, location) &&
          state.flow.detecting;
        return (
          <li className="import-offer" key={location.directory ?? ''}>
            <span className="import-directory">
              {location.directory ?? importWords.rootItself}
            </span>{' '}
            <span className="muted">no pipeline.yaml</span>{' '}
            <button
              type="button"
              onClick={() => {
                actions.start(location);
              }}
              disabled={!state.online || busy}
            >
              {busy ? importWords.offering : importWords.offer}
            </button>
          </li>
        );
      })}
    </ul>
  );
}

/** A refusal: what the agent said, or why the page refused its answer. */
export function ImportFailureNotice(props: { failure: ImportFailure }) {
  const { failure } = props;
  switch (failure.kind) {
    case 'error':
      return (
        <div
          className="import-error"
          role="alert"
          data-error={failure.error.error}
        >
          <strong>{importErrorTitles[failure.error.error]}</strong>{' '}
          {importErrorWords[failure.error.error]}
          {failure.error.error === 'unavailable' ? (
            <p className="import-agent-sentence">{failure.error.message}</p>
          ) : null}
          {failure.error.reason === undefined ? null : (
            <p>{importRootReasonWords[failure.error.reason]}</p>
          )}
        </div>
      );
    case 'invalid':
      return (
        <div className="import-error" role="alert" data-error="invalid">
          <strong>{importErrorTitles.invalid}</strong> The agent sent a mapped
          pipeline this page cannot read, so nothing was drawn.
        </div>
      );
    case 'problem': {
      const described = describeRequestProblem(failure.problem);
      return (
        <div className="import-problem" role="alert">
          <strong>{described.label}</strong> {described.detail}
        </div>
      );
    }
  }
}

/** The languages detection found, with how it found each one. */
function LanguagesFound(props: { languages: ImportLanguageFound[] }) {
  const { languages } = props;
  if (languages.length === 0) {
    return <p className="muted">{importWords.noLanguages}</p>;
  }
  return (
    <ul className="import-languages" aria-label={importWords.languagesLabel}>
      {languages.map((found) => (
        <li key={found.language} data-language={found.language}>
          {importLanguageWords[found.language]}
          {found.manifests.length === 0
            ? ''
            : ` · ${found.manifests.join(', ')}`}{' '}
          <span className="muted">
            {found.sourceFiles === 1
              ? '1 source file'
              : `${found.sourceFiles} source files`}
          </span>
        </li>
      ))}
    </ul>
  );
}

/** What the walk skipped, each entry with its path and why. */
function SkippedEntries(props: { warnings: ImportWarning[] }) {
  const { warnings } = props;
  if (warnings.length === 0) return null;
  return (
    <>
      <h3>{importWords.warningsLabel}</h3>
      <ul className="import-warnings">
        {warnings.map((warning, index) => (
          <li key={index} data-kind={warning.kind}>
            <code>{warning.path}</code> {importWarningWords[warning.kind]}
          </li>
        ))}
      </ul>
    </>
  );
}

/**
 * The ranked candidates as radio choices, in the detection's own order and
 * with nothing preselected: `chosen` is null until the person picks one,
 * however few there are, so one candidate is shown and confirmed like
 * several.
 */
function CandidateChoice(props: {
  candidates: ImportCandidate[];
  chosen: string | null;
  disabled: boolean;
  onChoose: (path: string) => void;
}) {
  const { candidates, chosen, disabled, onChoose } = props;
  const name = useId();
  return (
    <fieldset className="import-candidates">
      <legend>{importWords.candidatesLabel}</legend>
      <p className="muted">
        {candidates.length === 1 ? importWords.chooseOne : importWords.choose}
      </p>
      {candidates.map((candidate, rank) => (
        <label
          className="import-candidate"
          key={candidate.path}
          data-rank={rank + 1}
          data-chosen={candidate.path === chosen}
        >
          <input
            type="radio"
            name={name}
            value={candidate.path}
            checked={candidate.path === chosen}
            disabled={disabled}
            onChange={() => {
              onChoose(candidate.path);
            }}
          />{' '}
          <code>{candidate.path}</code>{' '}
          <span className="muted">
            {importLanguageWords[candidate.language]}
          </span>
          <ul className="import-reasons" aria-label={importWords.reasonsLabel}>
            {candidate.reasons.map((reason, index) => (
              <li key={index}>{reason}</li>
            ))}
          </ul>
        </label>
      ))}
    </fieldset>
  );
}

/** A detection with nothing to choose: its own sentence, and it stops there. */
function NothingToChoose(props: { detection: ImportDetection }) {
  const { detection } = props;
  return (
    <div
      className="import-stopped"
      role="alert"
      data-outcome={detection.outcome}
    >
      <strong>
        {detection.outcome === 'noCandidate'
          ? importErrorTitles.noCandidate
          : importErrorTitles.noSupportedLanguage}
      </strong>{' '}
      {detection.message ??
        (detection.outcome === 'noCandidate'
          ? importErrorWords.noCandidate
          : importErrorWords.noSupportedLanguage)}
    </div>
  );
}

/**
 * The flow for one importable directory, in the graph area: what detection
 * found, the entry-point choice, and whatever refused it. It is shown until
 * the import is drawn or the person leaves.
 */
export function ImportFlowView(props: {
  state: ImportState;
  actions: ImportActions;
}) {
  const { state, actions } = props;
  const flow = state.flow;
  if (flow === null) return null;
  const candidates = offeredCandidates(flow.detection);
  const stops =
    flow.detection !== null && flow.detection.outcome !== 'found'
      ? flow.detection
      : null;
  return (
    <section className="import-flow" aria-labelledby="import-heading">
      <h1 id="import-heading">{importWords.heading}</h1>
      <p className="import-where">{importLocationWords(flow.location)}</p>
      {flow.detecting ? (
        <p className="muted" role="status">
          {importWords.detecting}
        </p>
      ) : null}
      {flow.failure === null ? null : (
        <ImportFailureNotice failure={flow.failure} />
      )}
      {flow.detection === null ? null : (
        <>
          <h2>{importWords.languagesLabel}</h2>
          <LanguagesFound languages={flow.detection.languages} />
          {flow.detection.stopped ? (
            <p className="import-truncated" role="note">
              {importWords.stopped}
            </p>
          ) : null}
          {stops === null ? null : <NothingToChoose detection={stops} />}
          {candidates.length === 0 ? null : (
            <>
              <CandidateChoice
                candidates={candidates}
                chosen={flow.chosen}
                disabled={flow.importing || !state.online}
                onChoose={(path) => {
                  actions.choose(path);
                }}
              />
              <button
                type="button"
                className="import-submit"
                disabled={
                  flow.chosen === null || flow.importing || !state.online
                }
                onClick={() => {
                  actions.confirm();
                }}
              >
                {flow.importing ? importWords.importing : importWords.submit}
              </button>
            </>
          )}
          <SkippedEntries warnings={flow.detection.warnings} />
        </>
      )}
      <button
        type="button"
        className="import-cancel"
        onClick={() => {
          actions.cancel();
        }}
      >
        {candidates.length === 0 ? importWords.back : importWords.cancel}
      </button>
    </section>
  );
}

/**
 * The editing controls of an imported pipeline: the same controls the side
 * panel offers for an opened one (graph/EditControls.tsx), every one of them
 * disabled, with the reason said beside them. Writing a graph edit back into
 * the source is #97; until it exists there is nothing for them to do.
 */
export function ImportedEditControls() {
  const id = useId();
  return (
    <div
      className="edit-controls import-read-only"
      aria-label="Edit the imported pipeline"
      aria-describedby={id}
    >
      <p className="import-read-only-reason" id={id} role="note">
        <strong>{importWords.readOnlyTitle}</strong> {importWords.readOnly}
      </p>
      <fieldset disabled>
        <legend>Insert a step after this block</legend>
        {stepTypes.map((type) => (
          <button key={type} type="button" data-insert={type} disabled>
            {blockKindLabel[type]}
          </button>
        ))}
      </fieldset>
      <fieldset disabled>
        <legend>This step</legend>
        <button type="button" data-action="move-earlier" disabled>
          Move earlier
        </button>
        <button type="button" data-action="move-later" disabled>
          Move later
        </button>
        <button type="button" data-action="delete" disabled>
          Delete step
        </button>
      </fieldset>
    </div>
  );
}

/**
 * The drawn import: the read-only notice with the disabled controls, what
 * the parser and the mapping reported, and the mapped pipeline in the graph.
 * Code outside every parser range is an opaque unsupported-code block
 * (#96 decision (a), slice A), so nothing in the file is invisible here.
 */
export function ImportedView(props: {
  imported: ImportedPipeline;
  actions: ImportActions;
}) {
  const { imported, actions } = props;
  const { pipeline } = imported;
  const opaque = pipeline.blocks.filter(
    (entry) => entry.block.type === 'unsupportedCode',
  ).length;
  return (
    <section className="imported-pipeline" aria-labelledby="imported-heading">
      <button
        type="button"
        className="import-cancel"
        onClick={() => {
          actions.cancel();
        }}
      >
        {importWords.back}
      </button>
      <h1 id="imported-heading">
        {importWords.drawn(imported.entryPoint, imported.language)}
      </h1>
      <p className="import-where">{importLocationWords(imported.location)}</p>
      <ImportedEditControls />
      {pipeline.warnings.length === 0 ? null : (
        <div className="import-mapped-warnings" role="note">
          <h2>{importWords.mappedWarningsLabel}</h2>
          <ul>
            {pipeline.warnings.map((warning, index) => (
              <li key={index} data-block={warning.blockId}>
                {warning.message}
                {warning.range === undefined ? null : (
                  <span className="muted">
                    {' '}
                    (bytes {warning.range.start} to {warning.range.end})
                  </span>
                )}
              </li>
            ))}
          </ul>
        </div>
      )}
      {opaque === 0 ? null : (
        <p className="import-opaque-note" role="note">
          {importWords.opaqueNote}
        </p>
      )}
      {pipeline.blocks.length === 0 ? (
        <p className="import-nothing-drawn" role="status">
          {importWords.noBlocks}
        </p>
      ) : (
        <ImportedGraph pipeline={pipeline} />
      )}
    </section>
  );
}
