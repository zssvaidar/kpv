// The sampled messages section of the bottom panel (#31): a form naming the
// connection, topic and count, the Sample button, the list the last sample
// answered, and the selected message's metadata below it. It draws the state
// its controller owns and reports what the person activates; it sends
// nothing itself. The metadata view is a sibling of the form and the list,
// never inside either, so nothing in it is part of a control; the button that
// hands the selected message to the message editor (#28) comes after it.

import { useId } from 'react';

import type { SampledMessage } from '@kpv/schema';

import './metadata.css';

import { problemWords } from '../blocks/source-buffer.ts';
import type { ConnectionNamesState } from '../panel/connection-names.ts';
import { canSample } from './controller.ts';
import type { SampleController, SampleState } from './controller.ts';
import { MessageMetadata } from './MessageMetadata.tsx';
import { keyPreview } from './render.ts';
import { metadataWords, outcomeWords, sampleErrorSentence } from './words.ts';

type SampleActions = Pick<
  SampleController,
  'hide' | 'setConnection' | 'setTopic' | 'setCount' | 'sample' | 'select'
>;

export function SampledMessages(props: {
  state: SampleState;
  actions: SampleActions;
  names: ConnectionNamesState;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
  /** Takes the selected message into a message set (#28). */
  onUse?: (message: SampledMessage) => void;
}) {
  const { state, actions, names, offline, onUse } = props;
  const prefix = useId();
  const listed = names.names ?? [];
  const choices =
    state.connection === '' || listed.includes(state.connection)
      ? listed
      : [...listed, state.connection];
  const disabled = offline !== null || !canSample(state);
  const result = state.result;
  const messages = result?.messages ?? [];
  const selected =
    state.selected === null ? undefined : messages[state.selected];
  return (
    <section className="sampled-messages" aria-label={metadataWords.section}>
      <div className="sampled-head">
        <h2>{metadataWords.section}</h2>
        <button type="button" onClick={() => actions.hide()}>
          {metadataWords.hide}
        </button>
      </div>
      <form
        className="sampled-form"
        onSubmit={(event) => {
          event.preventDefault();
          actions.sample();
        }}
      >
        <label htmlFor={`${prefix}-connection`}>
          {metadataWords.connection}
        </label>
        <select
          id={`${prefix}-connection`}
          name="connection"
          value={state.connection}
          onChange={(event) => actions.setConnection(event.target.value)}
        >
          <option value="" />
          {choices.map((name) => (
            <option key={name} value={name}>
              {name}
            </option>
          ))}
        </select>
        <label htmlFor={`${prefix}-topic`}>{metadataWords.topic}</label>
        <input
          id={`${prefix}-topic`}
          name="topic"
          type="text"
          value={state.topic}
          onChange={(event) => actions.setTopic(event.target.value)}
        />
        <label htmlFor={`${prefix}-count`}>{metadataWords.count}</label>
        <input
          id={`${prefix}-count`}
          name="count"
          type="text"
          inputMode="numeric"
          value={state.count}
          onChange={(event) => actions.setCount(event.target.value)}
        />
        <button
          type="submit"
          disabled={disabled}
          aria-describedby={offline === null ? undefined : `${prefix}-reason`}
        >
          {state.busy ? metadataWords.sampling : metadataWords.sample}
        </button>
        {offline === null ? null : (
          <span className="sampled-reason" id={`${prefix}-reason`}>
            {offline}
          </span>
        )}
      </form>
      {state.problem === null ? null : (
        <p className="sampled-message" role="alert">
          {problemWords(state.problem)}
        </p>
      )}
      {state.failure === null ? null : (
        <p className="sampled-message" role="alert">
          {sampleErrorSentence(state.failure)}
        </p>
      )}
      {result === null ? null : (
        <p className="sampled-message" role="status">
          {outcomeWords[result.outcome]}
        </p>
      )}
      {state.sampled === null ? null : (
        <p className="sampled-from">
          {metadataWords.connection}: <code>{state.sampled.connection}</code>{' '}
          {metadataWords.topic}: <code>{state.sampled.topic}</code>
        </p>
      )}
      {result === null ? null : messages.length === 0 ? (
        <p className="sampled-message">{metadataWords.noMessages}</p>
      ) : (
        <ol className="sampled-list">
          {messages.map((message, index) => (
            <li key={index}>
              <button
                type="button"
                aria-pressed={state.selected === index}
                onClick={() => actions.select(index)}
              >
                <small className="sampled-position">
                  {message.partition} / {message.offset}
                </small>{' '}
                <span>{keyPreview(message)}</span>
              </button>
            </li>
          ))}
        </ol>
      )}
      {selected === undefined ? (
        result === null || messages.length === 0 ? null : (
          <p className="sampled-message">{metadataWords.noneSelected}</p>
        )
      ) : (
        <>
          <MessageMetadata message={selected} />
          {onUse === undefined ? null : (
            <button type="button" onClick={() => onUse(selected)}>
              {metadataWords.use}
            </button>
          )}
        </>
      )}
    </section>
  );
}
