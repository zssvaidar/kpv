// The deploy panel of an opened pipeline (#32, slice 2): the run's
// steps with their states, the live redacted tail in arrival order,
// and the final report's sentences. It draws the state its controller
// owns and reports what the person activates; it sends nothing itself.
// Only Recreate asks first (#33), because it stops a pipeline that runs.
// Deploy does not: it is the pipeline's own documented operation, and
// conflicts stop it in generation. Nor does Stop, which Deploy undoes. A
// cancel claims nothing until the finished event arrives. The network mode
// (#45) is an edit like the graph's, handed to the shell to save, and the
// report says which mode the last run used and what it wrote differently.

import { useId, type ReactNode } from 'react';

import type { DeployFinding, DeployNetworking, Pipeline } from '@kpv/schema';

import './deploy.css';

import { blockKindLabel } from '../blocks/BlockNode.tsx';
import { problemWords } from '../blocks/source-buffer.ts';
import type { EditResult, NetworkMode } from '../graph/edit.ts';
import { nodeId } from '../graph/layout.ts';
import type { StatusView } from '../status/controller.ts';
import type { DeployController, DeployState } from './controller.ts';
import { findingBlocks, orderedFindings } from './findings.ts';
import { NetworkModeSection } from './NetworkMode.tsx';
import {
  confirmRecreate,
  operationOf,
  recreateLeft,
  restartBlocked,
} from './restart.ts';
import {
  completedWords,
  deployErrorSentence,
  deployWords,
  findingLevelWords,
  findingWords,
  networkWords,
  problemSentence,
  stepStateWords,
  stepWords,
} from './words.ts';

type DeployActions = Pick<
  DeployController,
  'hide' | 'deploy' | 'stop' | 'recreate' | 'cancel'
>;

export function DeployPanel(props: {
  state: DeployState;
  actions: DeployActions;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
  /** The opened pipeline's runtime status; null when there is none. */
  status: StatusView | null;
  /** Asks the question before a recreate; yes sends it. */
  confirm: (question: string) => boolean;
  /** The pipeline as edited, which the findings are placed on; null when
   * none is shown. */
  pipeline: Pipeline | null;
  /** Selects a node of the graph, from a finding's block. */
  onSelectBlock: (node: string) => void;
  /** The mode in the pipeline.yaml as last saved, which is what a deploy
   * uses; null when there is none. */
  savedMode: NetworkMode | null;
  /** Hands the shell a network mode edit (#45), as the graph does. */
  onEdit: (result: EditResult) => void;
  /** Drawn after the actions, e.g. the container log (#34). */
  children?: ReactNode;
}) {
  const { state, actions, offline, status } = props;
  const reasonId = useId();
  const stopReasonId = useId();
  const recreateReasonId = useId();
  // The reason all three buttons share, shown once.
  const sharedReason =
    offline !== null
      ? deployWords.unavailable(offline)
      : state.running
        ? deployWords.alreadyRunning
        : null;
  // Each button's own reason, shown only when there is no shared one.
  const ownReason = (operation: 'stop' | 'recreate') =>
    sharedReason === null ? restartBlocked(operation, status) : null;
  const stopReason = ownReason('stop');
  const recreateReason = ownReason('recreate');
  const cancelDisabled = offline !== null || state.cancelling;
  const left = state.report === null ? null : recreateLeft(state.report);
  return (
    <section className="deploy-panel" aria-label={deployWords.title}>
      <div className="deploy-head">
        <h2>{deployWords.title}</h2>
        <button type="button" onClick={() => actions.hide()}>
          {deployWords.close}
        </button>
      </div>
      {props.pipeline === null ? null : (
        <NetworkModeSection
          pipeline={props.pipeline}
          savedMode={props.savedMode}
          onEdit={props.onEdit}
        />
      )}
      {state.problem === null ? null : (
        <p className="deploy-message" role="alert">
          {problemWords(state.problem)}
        </p>
      )}
      {state.failure === null ? null : (
        <p className="deploy-message" role="alert">
          {deployErrorSentence(state.failure)}
        </p>
      )}
      <ol className="deploy-steps">
        {state.steps.map((row) => (
          <li key={row.step} data-status={row.status}>
            {stepWords[row.step]}: {stepStateWords[row.status]}
          </li>
        ))}
      </ol>
      {state.tail.length === 0 ? (
        <p className="deploy-message">{deployWords.noOutput}</p>
      ) : (
        <pre className="deploy-tail">{state.tail.join('\n')}</pre>
      )}
      {state.report === null ? null : (
        <div className="deploy-report" role="status">
          {state.report.problem === undefined ? (
            <p>{completedWords[operationOf(state.report)]}</p>
          ) : (
            <p>{problemSentence(state.report.problem)}</p>
          )}
          {left === null ? null : <p>{left}</p>}
          {state.report.networking === undefined ? null : (
            <NetworkingReport
              networking={state.report.networking}
              environmentOk={state.report.steps.some(
                (row) => row.step === 'environment' && row.status === 'ok',
              )}
            />
          )}
        </div>
      )}
      {/* Outside the report: a live region holds no buttons. */}
      {state.report === null || state.report.findings.length === 0 ? null : (
        <FindingList
          findings={state.report.findings}
          pipeline={props.pipeline}
          onSelectBlock={props.onSelectBlock}
        />
      )}
      <div className="deploy-actions">
        <button
          type="button"
          disabled={sharedReason !== null}
          aria-describedby={sharedReason === null ? undefined : reasonId}
          onClick={() => actions.deploy()}
        >
          {deployWords.deploy}
        </button>
        <button
          type="button"
          disabled={sharedReason !== null || stopReason !== null}
          aria-describedby={
            sharedReason !== null
              ? reasonId
              : stopReason !== null
                ? stopReasonId
                : undefined
          }
          onClick={() => actions.stop()}
        >
          {deployWords.stop}
        </button>
        {stopReason === null ? null : (
          <span className="deploy-reason" id={stopReasonId}>
            {stopReason}
          </span>
        )}
        <button
          type="button"
          disabled={sharedReason !== null || recreateReason !== null}
          aria-describedby={
            sharedReason !== null
              ? reasonId
              : recreateReason !== null
                ? recreateReasonId
                : undefined
          }
          onClick={() => {
            confirmRecreate(props.confirm, () => actions.recreate());
          }}
        >
          {deployWords.recreate}
        </button>
        {recreateReason === null ? null : (
          <span className="deploy-reason" id={recreateReasonId}>
            {recreateReason}
          </span>
        )}
        {state.running ? (
          <button
            type="button"
            disabled={cancelDisabled}
            aria-describedby={
              cancelDisabled && offline !== null ? reasonId : undefined
            }
            onClick={() => actions.cancel()}
          >
            {deployWords.cancel}
          </button>
        ) : null}
        {sharedReason === null ? null : (
          <span className="deploy-reason" id={reasonId}>
            {sharedReason}
          </span>
        )}
      </div>
      {props.children ?? null}
    </section>
  );
}

/** The last run's network mode and the broker addresses it wrote
 * differently (#45), in the agent's order. With none, that nothing changed
 * is said only when the environment step wrote the .env. */
function NetworkingReport(props: {
  networking: DeployNetworking;
  environmentOk: boolean;
}) {
  const { networking } = props;
  return (
    <>
      <p>{networkWords.lastRunMode(networking.mode)}</p>
      {networking.translations.length > 0 ? (
        <>
          <p>{networkWords.translated}</p>
          <ul>
            {networking.translations.map((translation, i) => (
              // A block can have several, so the index is the key.
              <li key={i}>{networkWords.translation(translation)}</li>
            ))}
          </ul>
        </>
      ) : props.environmentOk ? (
        <p>{networkWords.noTranslation}</p>
      ) : null}
    </>
  );
}

/** What the last run's validation found (#36): errors first, each with
 * its level as a word, the block it is about and the agent's sentence. */
function FindingList(props: {
  findings: readonly DeployFinding[];
  pipeline: Pipeline | null;
  onSelectBlock: (node: string) => void;
}) {
  const headingId = useId();
  return (
    <section className="deploy-findings" aria-labelledby={headingId}>
      <h3 id={headingId}>{findingWords.title}</h3>
      <p>{findingWords.note}</p>
      <ol>
        {orderedFindings(props.findings).map((finding, i) => (
          // Two findings can be identical, so the index is the key.
          <li key={i} data-level={finding.level}>
            <span className="deploy-finding-level">
              {findingLevelWords[finding.level]}
            </span>{' '}
            <FindingBlock
              finding={finding}
              pipeline={props.pipeline}
              onSelectBlock={props.onSelectBlock}
            />
            : {finding.message}
          </li>
        ))}
      </ol>
    </section>
  );
}

/** The block a finding is about: text for the whole pipeline or for an id
 * the pipeline shown does not have, else a button per block it can be,
 * naming the type when there is more than one. */
function FindingBlock(props: {
  finding: DeployFinding;
  pipeline: Pipeline | null;
  onSelectBlock: (node: string) => void;
}) {
  const { finding, pipeline } = props;
  if (finding.blockId === undefined) {
    return <span>{findingWords.wholePipeline}</span>;
  }
  const blocks = pipeline === null ? [] : findingBlocks(pipeline, finding);
  if (blocks.length === 0) {
    return (
      <span>
        {finding.blockId} {findingWords.notShown}
      </span>
    );
  }
  const id = finding.blockId;
  return (
    <>
      {blocks.map((placed, i) => {
        const kind = blockKindLabel[placed.block.type];
        const node = nodeId(placed);
        return (
          <span key={node}>
            {i === 0 ? null : ' '}
            <button
              type="button"
              className="deploy-finding-block"
              aria-label={findingWords.selectBlock(kind, id)}
              onClick={() => {
                props.onSelectBlock(node);
              }}
            >
              {blocks.length === 1 ? id : `${kind} ${id}`}
            </button>
          </span>
        );
      })}
    </>
  );
}
