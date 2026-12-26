// The import flow's screens (#96, slice C): what the pipeline list offers
// for an importable directory, the entry-point choice, the refusals, and the
// mapped result drawn with the controls that edit it (#97). Everything comes
// from the controllers (controller.ts, editing.ts); this file only renders
// their state and hands them the person's actions, as the pipeline list
// does. Every path, name and reason the agent sends is rendered as React
// text.

import './import.css';

import { useId, type ReactNode } from 'react';

import type {
  ImportCandidate,
  ImportDetection,
  ImportEditRefusal,
  ImportLanguageFound,
  ImportWarning,
  MappedPipeline,
} from '@kpv/schema';
import { mappedPipelineSchema } from '@kpv/schema';

import { blockKindLabel } from '../blocks/BlockNode.tsx';
import { describeRequestProblem } from '../connection/describe.ts';
import { stepTypes } from '../graph/edit.ts';
import type { Control } from '../review/controls.ts';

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
import type {
  ImportEditFailure,
  ImportEditingActions,
  ImportEditingState,
} from './editing.ts';
import { ImportedGraph } from './ImportedGraph.tsx';
import {
  changeTopicOffer,
  insertOffer,
  isKafkaBlock,
  notWrittenBack,
  removeOffer,
  selectedBlock,
  type OfferContext,
} from './offers.ts';
import {
  importEditErrorWords,
  importEditWords,
  importErrorTitles,
  importErrorWords,
  importLanguageWords,
  importLocationWords,
  importRefusalTitles,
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

/** A setting's value as text: a string as it is, anything else as JSON. */
const settingText = (value: unknown): string =>
  typeof value === 'string'
    ? value
    : typeof value === 'object' && value !== null
      ? JSON.stringify(value)
      : String(value);

/** A disabled control's reason, tied to it by `aria-describedby`. */
function Reason(props: { id: string; control: Control }) {
  if (props.control.reason === null) return null;
  return (
    <span className="import-reason" id={props.id}>
      {props.control.reason}
    </span>
  );
}

/** The `aria-describedby` of a control: its reason's id when disabled. */
const describedBy = (control: Control, id: string) =>
  control.reason === null ? {} : { 'aria-describedby': id };

/**
 * The parse result a refusal carries when the new text did not read back:
 * each block's id, type and topic, and the warnings. Never an unsupported
 * block's source text. Nothing when it does not pass the page's schema
 * check.
 */
function WouldReadAs(props: { refusal: ImportEditRefusal }) {
  if (props.refusal.pipeline === undefined) return null;
  const parsed = mappedPipelineSchema.safeParse(props.refusal.pipeline);
  if (!parsed.success) return null;
  const mapped = parsed.data as MappedPipeline;
  return (
    <div className="import-would-read">
      <h3>{importEditWords.wouldRead}</h3>
      <ul>
        {mapped.blocks.map((entry, index) => (
          <li key={index} data-block={entry.block.id}>
            <code>{entry.block.id}</code> {blockKindLabel[entry.block.type]}
            {isKafkaBlock(entry.block) ? (
              <>
                {' '}
                <code>{entry.block.topic}</code>
              </>
            ) : null}
          </li>
        ))}
      </ul>
      {mapped.warnings.length === 0 ? null : (
        <ul className="import-would-read-warnings">
          {mapped.warnings.map((warning, index) => (
            <li key={index}>{warning.message}</li>
          ))}
        </ul>
      )}
    </div>
  );
}

/** Why the last edit or read got no graph. */
export function ImportEditFailureNotice(props: { failure: ImportEditFailure }) {
  const { failure } = props;
  switch (failure.kind) {
    case 'error': {
      const { error } = failure;
      const refusal = error.error === 'refused' ? error.refusal : undefined;
      return (
        <div className="import-error" role="alert" data-error={error.error}>
          {refusal === undefined ? (
            <>
              <strong>{importErrorTitles[error.error]}</strong>{' '}
              {importEditErrorWords[error.error]}
            </>
          ) : (
            <>
              <strong data-reason={refusal.reason}>
                {importRefusalTitles[refusal.reason]}
              </strong>{' '}
              {refusal.message} {importEditErrorWords.refused}
            </>
          )}
          {error.error === 'changed' ? <p>{importEditWords.changed}</p> : null}
          {error.error === 'unavailable' ? (
            <p className="import-agent-sentence">{error.message}</p>
          ) : null}
          {error.reason === undefined ? null : (
            <p>{importRootReasonWords[error.reason]}</p>
          )}
          {refusal === undefined ? null : <WouldReadAs refusal={refusal} />}
        </div>
      );
    }
    case 'conflict':
      return (
        <div className="import-error" role="alert" data-error="conflict">
          {importEditWords.conflict}
        </div>
      );
    case 'invalid':
      return (
        <div className="import-error" role="alert" data-error="invalid">
          <strong>{importErrorTitles.invalid}</strong> {importEditWords.invalid}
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

/** The selected block: its id and type, its settings, and its controls. */
function SelectedBlock(props: {
  state: ImportEditingState;
  actions: ImportEditingActions;
  context: OfferContext;
}) {
  const { state, actions, context } = props;
  const topicId = useId();
  const changeId = useId();
  const removeId = useId();
  const block = selectedBlock(state.pipeline, state.selected);
  if (block === null) {
    return <p className="import-select-hint">{importEditWords.selectBlock}</p>;
  }
  const change = changeTopicOffer(context, block, state.topic);
  const remove = removeOffer(context, block);
  const settings = Object.entries(block).filter(
    ([key]) => key !== 'id' && key !== 'type' && key !== 'topic',
  );
  return (
    <fieldset className="import-block" data-block={block.id}>
      <legend>
        {importEditWords.blockLabel}: <code>{block.id}</code>{' '}
        {blockKindLabel[block.type]}
      </legend>
      {block.type === 'unsupportedCode' ? (
        <p className="import-opaque">{importEditWords.opaque}</p>
      ) : (
        <>
          {isKafkaBlock(block) ? (
            <label className="import-topic">
              {importEditWords.topicLabel}{' '}
              <input
                id={topicId}
                type="text"
                value={state.topic ?? block.topic}
                disabled={context.offline !== null}
                onChange={(event) => {
                  actions.typeTopic(event.target.value);
                }}
              />
            </label>
          ) : null}
          {settings.length === 0 ? (
            isKafkaBlock(block) ? null : (
              <span className="muted">{importEditWords.noSettings}</span>
            )
          ) : (
            <dl
              className="import-settings"
              aria-label={importEditWords.settingsLabel}
            >
              {settings.map(([key, value]) => (
                <div key={key}>
                  <dt>{key}</dt>
                  <dd>
                    <code>{settingText(value)}</code>
                  </dd>
                </div>
              ))}
            </dl>
          )}
        </>
      )}
      <button
        type="button"
        data-action="change-topic"
        disabled={!change.enabled}
        {...describedBy(change, changeId)}
        onClick={() => {
          actions.changeTopic();
        }}
      >
        {state.busy === 'edit'
          ? importEditWords.changing
          : importEditWords.changeTopic}
      </button>
      <button
        type="button"
        data-action="delete"
        disabled={!remove.enabled}
        {...describedBy(remove, removeId)}
        onClick={() => {
          actions.remove();
        }}
      >
        {state.busy === 'delete'
          ? importEditWords.removing
          : importEditWords.remove}
      </button>
      <Reason id={changeId} control={change} />
      <Reason id={removeId} control={remove} />
    </fieldset>
  );
}

/**
 * The editing controls of an imported pipeline (#97): the selected block's
 * topic and delete, a new Kafka destination after the last one, and the
 * controls an opened pipeline has that cannot be written back into source
 * code, shown disabled with that reason. Every disabled control carries its
 * reason through `aria-describedby`. A delete asks nothing first: it is
 * only staged, and the review discards it.
 */
export function ImportedEditControls(props: {
  state: ImportEditingState;
  actions: ImportEditingActions;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
}) {
  const { state, actions, offline } = props;
  const insertTopicId = useId();
  const insertId = useId();
  const otherId = useId();
  const context: OfferContext = {
    staged: state.graph.staged,
    language: state.graph.language,
    offline,
    busy: state.busy !== null,
  };
  const insert = insertOffer(context, state.pipeline, state.insertTopic);
  return (
    <div
      className="edit-controls import-edit-controls"
      aria-label="Edit the imported pipeline"
    >
      <SelectedBlock state={state} actions={actions} context={context} />
      <fieldset className="import-insert">
        <legend>{importEditWords.insertLegend}</legend>
        <label htmlFor={insertTopicId}>
          {importEditWords.insertTopicLabel}
        </label>
        <input
          id={insertTopicId}
          type="text"
          value={state.insertTopic}
          disabled={offline !== null}
          onChange={(event) => {
            actions.typeInsertTopic(event.target.value);
          }}
        />
        <button
          type="button"
          data-action="insert"
          disabled={!insert.enabled}
          {...describedBy(insert, insertId)}
          onClick={() => {
            actions.insert();
          }}
        >
          {state.busy === 'insert'
            ? importEditWords.inserting
            : importEditWords.insert}
        </button>
        <Reason id={insertId} control={insert} />
      </fieldset>
      <fieldset className="import-not-written" disabled>
        <legend>{importEditWords.otherLegend}</legend>
        {stepTypes.map((type) => (
          <button
            key={type}
            type="button"
            data-insert={type}
            disabled
            aria-describedby={otherId}
          >
            {blockKindLabel[type]}
          </button>
        ))}
        <button
          type="button"
          data-action="move-earlier"
          disabled
          aria-describedby={otherId}
        >
          {importEditWords.moveEarlier}
        </button>
        <button
          type="button"
          data-action="move-later"
          disabled
          aria-describedby={otherId}
        >
          {importEditWords.moveLater}
        </button>
        <Reason id={otherId} control={notWrittenBack} />
      </fieldset>
    </div>
  );
}

/**
 * The drawn import: the sentence that edits are staged and what the graph
 * shows, the step 4 summaries and panels handed in, the editing controls,
 * what the parser and the mapping reported, and the mapped pipeline in the
 * graph. Code outside every parser range is an opaque unsupported-code block
 * (#96 decision (a), slice A), so nothing in the file is invisible here.
 */
export function ImportedView(props: {
  imported: ImportedPipeline;
  actions: ImportActions;
  editing: ImportEditingState;
  editActions: ImportEditingActions;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
  /** The staged and conflicts summaries, above the panels. */
  summaries?: ReactNode;
  /** The conflicts and review panels, when open. */
  panels?: ReactNode;
}) {
  const { imported, actions, editing, editActions, offline } = props;
  const { pipeline } = editing;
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
      <p
        className="import-staging"
        role="note"
        data-staged={editing.graph.staged}
      >
        {importEditWords.staging}
        {editing.graph.staged === 'staged' ? (
          <> {importEditWords.staged}</>
        ) : editing.graph.staged === 'outdated' ? (
          <> {importEditWords.outdated}</>
        ) : null}{' '}
        <button
          type="button"
          className="import-redraw"
          disabled={offline !== null || editing.reading}
          onClick={() => {
            editActions.redraw();
          }}
        >
          {editing.reading ? importEditWords.reading : importEditWords.redraw}
        </button>
      </p>
      {props.summaries}
      {props.panels}
      {editing.note === null ? null : (
        <p className="import-note" role="status">
          {editing.note}
        </p>
      )}
      {editing.failure === null ? null : (
        <ImportEditFailureNotice failure={editing.failure} />
      )}
      <ImportedEditControls
        state={editing}
        actions={editActions}
        offline={offline}
      />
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
        <ImportedGraph
          pipeline={pipeline}
          selected={editing.selected}
          onSelect={(id) => {
            editActions.select(id);
          }}
        />
      )}
    </section>
  );
}
