// The deploy panel of an opened pipeline (#32, slice 2): the run's
// steps with their states, the live redacted tail in arrival order,
// and the final report's sentences. It draws the state its controller
// owns and reports what the person activates; it sends nothing itself
// and asks no confirm question — deploy is the pipeline's own
// documented operation, conflicts stop it in generation, and a cancel
// claims nothing until the finished event arrives.

import { useId, type ReactNode } from 'react';

import './deploy.css';

import { problemWords } from '../blocks/source-buffer.ts';
import type { DeployController, DeployState } from './controller.ts';
import {
  deployErrorSentence,
  deployWords,
  problemSentence,
  stepStateWords,
  stepWords,
} from './words.ts';

type DeployActions = Pick<DeployController, 'hide' | 'deploy' | 'cancel'>;

export function DeployPanel(props: {
  state: DeployState;
  actions: DeployActions;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
  /** Drawn after the actions, e.g. the container log (#34). */
  children?: ReactNode;
}) {
  const { state, actions, offline } = props;
  const reasonId = useId();
  const deployDisabled = offline !== null || state.running;
  const deployReason =
    offline !== null
      ? deployWords.unavailable(offline)
      : state.running
        ? deployWords.alreadyRunning
        : null;
  const cancelDisabled = offline !== null || state.cancelling;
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
            <p>{deployWords.deployed}</p>
          ) : (
            <p>{problemSentence(state.report.problem)}</p>
          )}
        </div>
      )}
      <div className="deploy-actions">
        <button
          type="button"
          disabled={deployDisabled}
          aria-describedby={deployReason === null ? undefined : reasonId}
          onClick={() => actions.deploy()}
        >
          {deployWords.deploy}
        </button>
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
        {deployReason === null &&
        !(cancelDisabled && offline !== null) ? null : (
          <span className="deploy-reason" id={reasonId}>
            {deployReason ?? deployWords.unavailable(offline ?? '')}
          </span>
        )}
      </div>
      {props.children ?? null}
    </section>
  );
}
