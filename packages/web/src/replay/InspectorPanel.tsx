// The replay stage inspector panel (#30, slice 1): draws the state its
// controller owns — one message and one stage at a time, the stage's captured
// input and output side by side with the bounded field comparison, the
// recorded status/error/timeout/not-run/validation words, the result's
// divergences, and the key and headers of the message that was replayed. It
// sends nothing and re-executes nothing: every status, attribution and
// action word comes from the #29 capture record. Rendering is pure, so tests
// render it to a static string without a DOM.
//
// Kafka metadata (topic, partition, offset, timestamp) is deliberately not
// rendered here: that presentation is #31's, in this same region.

import { useId } from 'react';

import type { ReplayPayload, ReplayStage } from '@kpv/schema';

import './replay.css';

import type { ReplayController, ReplayState } from './controller.ts';
import { comparePayloads, printLines, RENDER_LINES } from './diff.ts';
import type { Comparison, ComparisonWhy, JsonLine } from './diff.ts';
import {
  atHardCap,
  clamp,
  renderCapKey,
  stageList,
  type Side,
  type StageEntry,
} from './selection.ts';
import {
  comparisonWords,
  divergenceKindWords,
  errorKindWords,
  lineMarker,
  notRunReasonWords,
  outcomeWords,
  replayControlWords,
  statusWords,
  stepTypeWords,
  validationActionWords,
} from './words.ts';

export type { ReplayController } from './controller.ts';

/** Unused import guard: the panel takes any ReplayController-shaped actions. */
export type ReplayActions = Pick<
  ReplayController,
  'run' | 'stepStage' | 'stepMessage' | 'selectStage' | 'expand'
>;

const changeMarker = (change: JsonLine['change']): string =>
  change === 'added'
    ? '+'
    : change === 'removed'
      ? '-'
      : change === 'changed'
        ? '~'
        : ' ';

const linePrefix = (line: JsonLine): string =>
  line.key !== undefined
    ? `${JSON.stringify(line.key)}: `
    : line.index !== undefined
      ? `[${line.index}]: `
      : '';

const plainNote = (why: ComparisonWhy): string => {
  switch (why) {
    case 'text':
      return comparisonWords.textPlain;
    case 'format-mismatch':
      return comparisonWords.formatMismatch;
    case 'too-large':
    case 'too-deep':
    case 'too-many-nodes':
      return comparisonWords.boundsPlain;
  }
};

function CapFooter(props: {
  side: Side;
  shown: number;
  total: number | 'unknown';
  cap: number;
  capped: boolean;
  actions: ReplayActions;
}) {
  if (!props.capped) return null;
  const hard = atHardCap(props.cap);
  return (
    <div className="replay-cap">
      <span>{lineMarker(props.shown, props.total, hard)}</span>
      {hard ? null : (
        <button type="button" onClick={() => props.actions.expand(props.side)}>
          {replayControlWords.expand}
        </button>
      )}
    </div>
  );
}

function JsonDiffSide(props: {
  lines: JsonLine[];
  cap: number;
  side: Side;
  actions: ReplayActions;
}) {
  const shown = props.lines.slice(0, props.cap);
  return (
    <>
      <table className="replay-diff">
        <tbody>
          {shown.map((line, index) => (
            <tr
              key={index}
              data-change={line.change}
              className={`replay-change-${line.change}`}
            >
              <td className="replay-marker">{changeMarker(line.change)}</td>
              <td className="replay-line">
                <code>
                  {'  '.repeat(line.depth)}
                  {linePrefix(line)}
                  {line.text}
                </code>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
      <CapFooter
        side={props.side}
        shown={shown.length}
        total={props.lines.length}
        cap={props.cap}
        capped={props.lines.length > shown.length}
        actions={props.actions}
      />
    </>
  );
}

function PlainSide(props: {
  payload: ReplayPayload | undefined;
  cap: number;
  side: Side;
  actions: ReplayActions;
}) {
  const printed = printLines(props.payload, props.cap);
  return (
    <>
      <pre className="replay-text">
        <code>
          {printed.lines.map((line, index) => (
            <span className="replay-text-line" key={index}>
              {line}
              {'\n'}
            </span>
          ))}
        </code>
      </pre>
      <CapFooter
        side={props.side}
        shown={printed.lines.length}
        total={printed.total}
        cap={props.cap}
        capped={printed.capped}
        actions={props.actions}
      />
    </>
  );
}

function MissingPayload(props: { stage: ReplayStage; side: Side }) {
  if (props.side === 'input') {
    return (
      <p className="replay-missing">{replayControlWords.noInputPayload}</p>
    );
  }
  const { stage } = props;
  if (stage.status === 'filtered') {
    return <p className="replay-missing">{statusWords.filtered}</p>;
  }
  if (stage.status === 'error') {
    return (
      <p className="replay-missing">
        {stage.errorKind === undefined
          ? statusWords.error
          : errorKindWords[stage.errorKind]}
      </p>
    );
  }
  if (stage.status === 'timeout') {
    return <p className="replay-missing">{statusWords.timeout}</p>;
  }
  if (stage.status === 'notRun') {
    return (
      <p className="replay-missing">
        {stage.notRunReason === undefined
          ? statusWords.notRun
          : notRunReasonWords[stage.notRunReason]}
      </p>
    );
  }
  return (
    <p className="replay-missing">No output was captured for this stage.</p>
  );
}

function StageWords(props: { stage: ReplayStage }) {
  const { stage } = props;
  return (
    <div className="replay-stage-words">
      <p className="replay-stage-status" data-status={stage.status}>
        {statusWords[stage.status]}
      </p>
      {stage.status === 'error' && stage.errorKind !== undefined ? (
        <p className="replay-error-kind" data-error-kind={stage.errorKind}>
          {errorKindWords[stage.errorKind]}
        </p>
      ) : null}
      {stage.status === 'notRun' && stage.notRunReason !== undefined ? (
        <p className="replay-not-run" data-not-run-reason={stage.notRunReason}>
          {notRunReasonWords[stage.notRunReason]}
        </p>
      ) : null}
      {stage.validationAction !== undefined ? (
        <p
          className="replay-validation"
          data-validation-action={stage.validationAction}
        >
          {validationActionWords[stage.validationAction]}
        </p>
      ) : null}
    </div>
  );
}

function ComparisonHeader(props: { comparison: Comparison }) {
  const { comparison } = props;
  if (comparison.kind === 'identical') {
    return (
      <p className="replay-comparison" data-comparison={comparison.reason}>
        {comparison.reason === 'json-equal'
          ? comparisonWords.identicalJson
          : comparisonWords.identicalText}
      </p>
    );
  }
  if (comparison.kind === 'field-diff') {
    return (
      <p className="replay-comparison" data-comparison="field-diff">
        {comparisonWords.fieldDiff}
      </p>
    );
  }
  return (
    <p className="replay-comparison" data-comparison={comparison.why}>
      {plainNote(comparison.why)}
    </p>
  );
}

function StageSides(props: {
  stage: ReplayStage;
  selectionMessage: number;
  selectionStage: number;
  renderCap: Record<string, number>;
  actions: ReplayActions;
}) {
  const { stage, renderCap, actions } = props;
  const comparison =
    stage.input !== undefined && stage.output !== undefined
      ? comparePayloads(stage.input, stage.output)
      : null;
  const capFor = (side: Side): number =>
    renderCap[
      renderCapKey(
        { message: props.selectionMessage, stage: props.selectionStage },
        side,
      )
    ] ?? RENDER_LINES;
  const inputCap = capFor('input');
  const outputCap = capFor('output');
  return (
    <>
      {comparison === null ? null : (
        <ComparisonHeader comparison={comparison} />
      )}
      <div className="replay-sides">
        <div className="replay-side replay-input">
          <h4>{replayControlWords.inputHeading}</h4>
          {stage.input === undefined ? (
            <MissingPayload stage={stage} side="input" />
          ) : comparison !== null && comparison.kind === 'field-diff' ? (
            <JsonDiffSide
              lines={comparison.input}
              cap={inputCap}
              side="input"
              actions={actions}
            />
          ) : (
            <PlainSide
              payload={stage.input}
              cap={inputCap}
              side="input"
              actions={actions}
            />
          )}
        </div>
        <div className="replay-side replay-output">
          <h4>{replayControlWords.outputHeading}</h4>
          {stage.output === undefined ? (
            <MissingPayload stage={stage} side="output" />
          ) : comparison !== null && comparison.kind === 'field-diff' ? (
            <JsonDiffSide
              lines={comparison.output}
              cap={outputCap}
              side="output"
              actions={actions}
            />
          ) : (
            <PlainSide
              payload={stage.output}
              cap={outputCap}
              side="output"
              actions={actions}
            />
          )}
        </div>
      </div>
    </>
  );
}

function ZeroStageSides(props: {
  output: ReplayPayload | undefined;
  selectionMessage: number;
  selectionStage: number;
  renderCap: Record<string, number>;
  actions: ReplayActions;
}) {
  const cap =
    props.renderCap[
      renderCapKey(
        { message: props.selectionMessage, stage: props.selectionStage },
        'output',
      )
    ] ?? RENDER_LINES;
  return (
    <div className="replay-sides replay-zero-stage">
      <div className="replay-side replay-output">
        <h4>{replayControlWords.outputHeading}</h4>
        {props.output === undefined ? (
          <p className="replay-missing">
            No output was captured for this message.
          </p>
        ) : (
          <PlainSide
            payload={props.output}
            cap={cap}
            side="output"
            actions={props.actions}
          />
        )}
      </div>
    </div>
  );
}

function MetaBlock(props: { state: ReplayState; messageIndex: number }) {
  const input = props.state.inputsForResult[props.messageIndex];
  if (input === undefined) return null;
  return (
    <div className="replay-meta">
      <p className="replay-key">
        <span>{replayControlWords.keyHeading}: </span>
        {input.key === null ? (
          replayControlWords.noKey
        ) : input.key === '' ? (
          replayControlWords.emptyValue
        ) : (
          <code>{input.key}</code>
        )}
        {input.key !== null && input.keyEncoding === 'base64' ? (
          <span className="replay-encoding"> {replayControlWords.base64}</span>
        ) : null}
      </p>
      {input.headers.length === 0 ? null : (
        <div className="replay-headers">
          <span>{replayControlWords.headersHeading}:</span>
          <ul>
            {input.headers.map((header, index) => (
              <li key={index}>
                <code>{header.name}</code>
                {': '}
                {header.value === null ? (
                  replayControlWords.noValue
                ) : header.value === '' ? (
                  replayControlWords.emptyValue
                ) : (
                  <code>{header.value}</code>
                )}
                {header.value !== null && header.valueEncoding === 'base64' ? (
                  <span className="replay-encoding">
                    {' '}
                    {replayControlWords.base64}
                  </span>
                ) : null}
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}

function Stages(props: {
  entries: StageEntry[];
  selection: { message: number; stage: number };
  actions: ReplayActions;
}) {
  return (
    <div className="replay-stage-nav">
      <button
        type="button"
        disabled={props.selection.stage <= 0}
        onClick={() => props.actions.stepStage(-1)}
      >
        {replayControlWords.previousStage}
      </button>
      <ol className="replay-stages">
        {props.entries.map((entry, index) => (
          <li key={index}>
            <button
              type="button"
              data-status={entry.status}
              aria-current={
                index === props.selection.stage ? 'step' : undefined
              }
              onClick={() => props.actions.selectStage(index)}
            >
              <code>{entry.stepId}</code>{' '}
              <span>{stepTypeWords[entry.stepType]}</span>{' '}
              <span>{entry.label}</span>
              {entry.reason === undefined ? null : (
                <span className="replay-stage-reason"> — {entry.reason}</span>
              )}
            </button>
          </li>
        ))}
      </ol>
      <button
        type="button"
        disabled={props.selection.stage >= props.entries.length - 1}
        onClick={() => props.actions.stepStage(1)}
      >
        {replayControlWords.nextStage}
      </button>
    </div>
  );
}

export function InspectorPanel(props: {
  state: ReplayState;
  actions: ReplayActions;
}) {
  const { state, actions } = props;
  const reasonId = useId();
  const result = state.result;
  const selection =
    result === null ? state.selection : clamp(result, state.selection);
  const message =
    result === null ? undefined : result.messages[selection.message];
  const stage = message?.stages[selection.stage];
  const entries = message === undefined ? [] : stageList(message);
  return (
    <section className="replay" aria-label={replayControlWords.title}>
      <div className="replay-head">
        <h2>{replayControlWords.title}</h2>
        {state.setName === null ? null : (
          <span className="replay-set-name">{state.setName}</span>
        )}
        <button
          type="button"
          disabled={state.runUnavailable !== null}
          aria-describedby={
            state.runUnavailable === null ? undefined : reasonId
          }
          onClick={() => actions.run()}
        >
          {replayControlWords.run}
        </button>
        {state.running ? (
          <span className="replay-running" role="status">
            {replayControlWords.running}
          </span>
        ) : null}
        {state.runUnavailable === null ? null : (
          <span className="replay-reason" id={reasonId}>
            {state.runUnavailable}
          </span>
        )}
      </div>
      {state.failure === null ? null : (
        <p className="replay-failure" role="alert">
          {state.failure}
        </p>
      )}
      {result === null ? (
        <p className="replay-empty">{replayControlWords.noResult}</p>
      ) : (
        <>
          {result.divergences.length === 0 ? null : (
            <div className="replay-divergences">
              <h3>{replayControlWords.divergenceHeading}</h3>
              <ul>
                {result.divergences.map((divergence, index) => (
                  <li key={index} data-kind={divergence.kind}>
                    <span className="replay-divergence-kind">
                      {divergenceKindWords[divergence.kind]}
                    </span>
                    : {divergence.message}
                    {divergence.stepIds === undefined
                      ? null
                      : ` (${divergence.stepIds.join(', ')})`}
                  </li>
                ))}
              </ul>
            </div>
          )}
          {result.messages.length === 0 ? (
            <p className="replay-empty">{replayControlWords.emptyResult}</p>
          ) : message === undefined ? null : (
            <>
              {result.messages.length > 1 ? (
                <div className="replay-message-nav">
                  <button
                    type="button"
                    disabled={selection.message <= 0}
                    onClick={() => actions.stepMessage(-1)}
                  >
                    {replayControlWords.previousMessage}
                  </button>
                  <span>
                    {replayControlWords.messageLabel(
                      selection.message + 1,
                      result.messages.length,
                    )}
                  </span>
                  <button
                    type="button"
                    disabled={selection.message >= result.messages.length - 1}
                    onClick={() => actions.stepMessage(1)}
                  >
                    {replayControlWords.nextMessage}
                  </button>
                </div>
              ) : null}
              <p className="replay-outcome" data-outcome={message.outcome}>
                {outcomeWords[message.outcome]}
              </p>
              {message.stages.length === 0 ? (
                <>
                  <p className="replay-no-stages">
                    {replayControlWords.noStages}
                  </p>
                  <ZeroStageSides
                    output={message.output}
                    selectionMessage={selection.message}
                    selectionStage={selection.stage}
                    renderCap={state.renderCap}
                    actions={actions}
                  />
                </>
              ) : entries.length > 0 && stage !== undefined ? (
                <>
                  <Stages
                    entries={entries}
                    selection={selection}
                    actions={actions}
                  />
                  <div
                    className="replay-stage"
                    data-step-id={stage.stepId}
                    data-step-type={stage.stepType}
                  >
                    <h3>
                      <code>{stage.stepId}</code>{' '}
                      <span>{stepTypeWords[stage.stepType]}</span>
                    </h3>
                    <StageWords stage={stage} />
                    <StageSides
                      stage={stage}
                      selectionMessage={selection.message}
                      selectionStage={selection.stage}
                      renderCap={state.renderCap}
                      actions={actions}
                    />
                  </div>
                </>
              ) : null}
              <MetaBlock state={state} messageIndex={message.index} />
            </>
          )}
        </>
      )}
    </section>
  );
}
