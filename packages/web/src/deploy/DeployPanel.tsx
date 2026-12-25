// The deploy panel of an opened pipeline (#32, slice 2): the run's
// steps with their states, the live redacted tail in arrival order,
// and the final report's sentences. It draws the state its controller
// owns and reports what the person activates; it sends nothing itself.
// Only Recreate asks first (#33), because it stops a pipeline that runs.
// Deploy does not: it is the pipeline's own documented operation, and
// conflicts stop it in generation. Nor does Stop, which Deploy undoes. A
// cancel claims nothing until the finished event arrives.

import { useId, type ReactNode } from 'react';

import './deploy.css';

import { problemWords } from '../blocks/source-buffer.ts';
import type { StatusView } from '../status/controller.ts';
import type { DeployController, DeployState } from './controller.ts';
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
        </div>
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
