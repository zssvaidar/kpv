// The save of an opened pipeline's graph edits (#78): whether there is
// anything to save, the control that saves it, and why the last save failed.
//
// Everything here comes from the pipelines controller's state; this file only
// renders it and hands the shell's pipeline to `save`. The sentence for each
// kind is in words.ts, and the page branches on the kind the agent sent,
// never on its message: `changed` is its own sentence, because the agent's
// covers a failed create too. A save the conflict gate refuses (#44) says so
// in its own sentence; the conflicts themselves are shown under Conflicts.

import type { Pipeline } from '@kpv/schema';

import { conflictErrorSentence } from '../conflicts/words.ts';
import { describeRequestProblem } from '../connection/describe.ts';
import type { PipelinesActions, PipelinesState } from './controller.ts';
import { unsavedEdits } from './controller.ts';
import { ErrorNotice } from './PipelinesScreen.tsx';
import { saveWords } from './words.ts';

export function SaveControls(props: {
  state: PipelinesState;
  actions: PipelinesActions;
  /** The pipeline as the graph has it now, with every edit made here. */
  pipeline: Pipeline;
  /** Why nothing can be sent, when there is no working connection. */
  offline: string | null;
}) {
  const { state, actions, pipeline, offline } = props;
  const unsaved = unsavedEdits(state, pipeline);
  const disabled = state.saving || offline !== null || !unsaved;
  return (
    <div className="pipeline-save">
      <button
        type="button"
        className="save-pipeline"
        disabled={disabled}
        onClick={() => {
          actions.save(pipeline);
        }}
      >
        {state.saving ? saveWords.saving : saveWords.save}
      </button>
      <span className="save-state" role="status" data-unsaved={unsaved}>
        {unsaved ? saveWords.unsaved : saveWords.saved}
      </span>
      {offline === null || !unsaved ? null : (
        <span className="save-offline">{saveWords.offline(offline)}</span>
      )}
      {state.saveFailure === null ? null : (
        <SaveFailureNotice failure={state.saveFailure} />
      )}
    </div>
  );
}

/** Why the last save failed, in the words of the kind the agent sent. */
function SaveFailureNotice(props: {
  failure: NonNullable<PipelinesState['saveFailure']>;
}) {
  const { failure } = props;
  switch (failure.kind) {
    case 'changed':
      return (
        <div className="pipelines-error" role="alert" data-error="changed">
          <strong>{saveWords.changedTitle}</strong> {saveWords.changed}
        </div>
      );
    case 'error':
      return <ErrorNotice error={failure.error} />;
    case 'conflict':
      return (
        <div className="pipelines-error" role="alert" data-error="conflict">
          {saveWords.conflict}
        </div>
      );
    case 'conflictError':
      return (
        <div className="pipelines-error" role="alert">
          {conflictErrorSentence(failure.error)}
        </div>
      );
    case 'problem': {
      const described = describeRequestProblem(failure.problem);
      return (
        <div className="pipelines-problem" role="alert">
          <strong>{described.label}</strong> {described.detail}
        </div>
      );
    }
  }
}
