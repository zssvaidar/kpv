// The network mode of an opened pipeline (#45), in the deploy panel. It is
// an edit like the graph's: switching it hands an EditResult to the shell,
// which keeps it as an unsaved change until Save writes the pipeline.yaml.
// It sends nothing, so it stays enabled while offline or while a run goes
// on. A deploy reads the saved file, so an unsaved mode is named.

import { useId } from 'react';

import type { Pipeline } from '@kpv/schema';

import {
  setNetworkMode,
  type EditResult,
  type NetworkMode,
} from '../graph/edit.ts';
import { networkModeHints, networkModeNames, networkWords } from './words.ts';

/** Whether a value is a mode: a key of the record itself, not of its
 * prototype. */
const isNetworkMode = (value: string): value is NetworkMode =>
  Object.hasOwn(networkModeNames, value);

/** Every mode, in the order the select offers them. */
const modes = Object.keys(networkModeNames).filter(isNetworkMode);

/**
 * The select alone, with no hooks, so a test can call it as a function.
 * A value that is not a mode does nothing.
 */
export function NetworkModeSelect(props: {
  pipeline: Pipeline;
  describedBy: string;
  onEdit: (result: EditResult) => void;
}) {
  const { pipeline } = props;
  return (
    <select
      value={pipeline.runtimeConfiguration.networkMode}
      aria-describedby={props.describedBy}
      onChange={(event) => {
        const mode = modes.find((each) => each === event.target.value);
        if (mode === undefined) return;
        props.onEdit(setNetworkMode(pipeline, mode));
      }}
    >
      {modes.map((mode) => (
        <option key={mode} value={mode}>
          {networkModeNames[mode]}
        </option>
      ))}
    </select>
  );
}

/** The mode's control with its hint, when a change applies, and whether
 * the mode shown is not the one a deploy would use yet. */
export function NetworkModeSection(props: {
  pipeline: Pipeline;
  /** The mode in the pipeline.yaml as last saved; null when not known. */
  savedMode: NetworkMode | null;
  onEdit: (result: EditResult) => void;
}) {
  const headingId = useId();
  const appliesId = useId();
  const mode = props.pipeline.runtimeConfiguration.networkMode;
  return (
    <section className="deploy-network" aria-labelledby={headingId}>
      <h3 id={headingId}>{networkWords.title}</h3>
      <label>
        {networkWords.title}{' '}
        <NetworkModeSelect
          pipeline={props.pipeline}
          describedBy={appliesId}
          onEdit={props.onEdit}
        />
      </label>
      <p>{networkModeHints[mode]}</p>
      <p id={appliesId}>{networkWords.applies}</p>
      {props.savedMode === null || props.savedMode === mode ? null : (
        <p>{networkWords.unsavedMode(props.savedMode)}</p>
      )}
    </section>
  );
}
