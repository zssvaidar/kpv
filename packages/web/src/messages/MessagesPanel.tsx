// The message editor's section of the bottom panel (#28): the saved sets, and
// the open one with its name, its messages and Save. It draws the state its
// controller owns and reports what the person activates; it sends nothing
// itself, and asks before anything typed is dropped or a set is deleted.
//
// Payload, key and header values are textareas, because an input drops line
// breaks. A textarea also turns CRLF into LF, but only in what it reports
// once typed in: until then the draft holds the text as it was read.

import { useId } from 'react';

import './messages.css';

import { problemWords } from '../blocks/source-buffer.ts';
import {
  canLeaveSet,
  saveBlocker,
  stale,
  unsaved,
  type MessagesController,
  type MessagesState,
} from './controller.ts';
import {
  addHeader,
  canBeJson,
  isEmptyPayload,
  jsonState,
  messageIssues,
  removeHeader,
  withHeaderName,
  withHeaderValue,
  withKey,
  withValue,
  withValueType,
  type HeaderDraft,
  type MessageDraft,
  type SetDraft,
} from './model.ts';
import {
  deleteSetQuestion,
  discardSetQuestion,
  issueSentence,
  messagesErrorSentence,
  messagesWords,
  noticeWords,
  pasteNoteWords,
  saveBlockerWords,
} from './words.ts';

type MessagesActions = Omit<
  MessagesController,
  'current' | 'subscribe' | 'setOnline' | 'show' | 'paste'
>;

export function MessagesPanel(props: {
  state: MessagesState;
  actions: MessagesActions;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
  /** Asks the person a yes or no question. */
  confirm: (question: string) => boolean;
}) {
  const { state, actions, offline, confirm } = props;
  const prefix = useId();
  const { list, draft } = state;
  const isStale = stale(state);
  const isUnsaved = unsaved(state);
  // Everything that sends: one request at a time, and none while offline.
  const cannotSend = offline !== null || state.busy !== null;
  const offlineReason = offline === null ? undefined : `${prefix}-offline`;
  const leaving = (go: () => void) => {
    if (isUnsaved && !confirm(discardSetQuestion)) return;
    go();
  };
  return (
    <section className="messages-panel" aria-label={messagesWords.section}>
      <div className="messages-row">
        <h2>{messagesWords.section}</h2>
        <button type="button" onClick={() => actions.hide()}>
          {messagesWords.hide}
        </button>
        {offline === null ? null : (
          <span className="messages-reason" id={`${prefix}-offline`}>
            {offline}
          </span>
        )}
      </div>
      {state.problem === null ? null : (
        <p role="alert">{problemWords(state.problem)}</p>
      )}
      {state.failure === null ? null : (
        <p role="alert">{messagesErrorSentence(state.failure)}</p>
      )}
      {isStale ? <p role="alert">{messagesWords.stale}</p> : null}
      {isStale || (list === null && state.busy === null) ? (
        <div className="messages-row">
          <button
            type="button"
            disabled={cannotSend}
            aria-describedby={offlineReason}
            onClick={() => actions.check()}
          >
            {messagesWords.checkAgain}
          </button>
        </div>
      ) : null}
      <h3>{messagesWords.sets}</h3>
      {list === null ? (
        state.busy === 'listing' ? (
          <p role="status">{messagesWords.reading}</p>
        ) : null
      ) : list.sets.length === 0 ? (
        <p>{messagesWords.noSets}</p>
      ) : (
        <ul className="messages-list">
          {list.sets.map(({ name, count }) => (
            <li key={name} className="messages-row">
              <span className="messages-name">{name}</span>
              <small>{messagesWords.count(count)}</small>
              <button
                type="button"
                disabled={cannotSend}
                aria-label={`${messagesWords.openSet} ${name}`}
                aria-describedby={offlineReason}
                onClick={() => {
                  leaving(() => actions.openSet(name));
                }}
              >
                {messagesWords.openSet}
              </button>
              <button
                type="button"
                disabled={cannotSend}
                aria-label={`${messagesWords.deleteSet} ${name}`}
                aria-describedby={offlineReason}
                onClick={() => {
                  const drops = isUnsaved && state.origin === name;
                  if (confirm(deleteSetQuestion(name, drops))) {
                    actions.deleteSet(name);
                  }
                }}
              >
                {messagesWords.deleteSet}
              </button>
            </li>
          ))}
        </ul>
      )}
      <div className="messages-row">
        <button
          type="button"
          disabled={!canLeaveSet(state)}
          onClick={() => {
            leaving(() => actions.newSet());
          }}
        >
          {messagesWords.newSet}
        </button>
      </div>
      {draft === null ? null : (
        <SetEditor
          state={state}
          draft={draft}
          actions={actions}
          offline={offline}
          confirm={confirm}
          onClose={() => {
            leaving(() => actions.closeSet());
          }}
        />
      )}
    </section>
  );
}

function SetEditor(props: {
  state: MessagesState;
  draft: SetDraft;
  actions: MessagesActions;
  offline: string | null;
  confirm: (question: string) => boolean;
  onClose: () => void;
}) {
  const { state, draft, actions, offline, confirm, onClose } = props;
  const prefix = useId();
  const blocker = saveBlocker(state);
  const reason =
    offline ?? (blocker === null ? null : saveBlockerWords[blocker]);
  const isUnsaved = unsaved(state);
  // Stale again, a notice no longer holds; and once what was typed is what is
  // on disk, as after a save whose answer was lost, Save replaces nothing.
  const notice =
    state.notice === null ||
    stale(state) ||
    (state.notice === 'setChanged' && !isUnsaved)
      ? null
      : noticeWords[state.notice];
  // What is typed while a set is being opened would be lost, so it is not
  // taken; the controller ignores it as well.
  const locked = state.busy === 'opening';
  return (
    <div className="messages-draft">
      {notice === null ? null : <p role="status">{notice}</p>}
      {(state.pasted ?? []).map((note) => (
        <p key={note} role="status">
          {pasteNoteWords[note]}
        </p>
      ))}
      <div className="messages-row">
        <label htmlFor={`${prefix}-name`}>{messagesWords.name}</label>
        <input
          id={`${prefix}-name`}
          name="set-name"
          type="text"
          autoComplete="off"
          spellCheck={false}
          readOnly={locked}
          value={draft.name}
          aria-invalid={blocker === 'name' || blocker === 'nameTaken'}
          aria-describedby={reason === null ? undefined : `${prefix}-reason`}
          onChange={(event) => actions.setName(event.target.value)}
        />
      </div>
      {draft.messages.length === 0 ? <p>{messagesWords.noMessages}</p> : null}
      {draft.messages.map((message, index) => (
        <MessageEditor
          key={index}
          message={message}
          index={index}
          locked={locked}
          onChange={(change) => actions.editMessage(index, change)}
          onRemove={() => actions.removeMessage(index)}
        />
      ))}
      <div className="messages-row">
        <button
          type="button"
          disabled={locked}
          onClick={() => actions.addMessage()}
        >
          {messagesWords.addMessage}
        </button>
        <button
          type="button"
          disabled={reason !== null}
          aria-describedby={reason === null ? undefined : `${prefix}-reason`}
          onClick={() => actions.save()}
        >
          {state.busy === 'saving' ? messagesWords.saving : messagesWords.save}
        </button>
        {reason === null ? null : (
          <span className="messages-reason" id={`${prefix}-reason`}>
            {reason}
          </span>
        )}
        {state.baseline === null ? null : (
          <button
            type="button"
            disabled={!isUnsaved || !canLeaveSet(state)}
            onClick={() => {
              if (confirm(discardSetQuestion)) actions.discardEdits();
            }}
          >
            {messagesWords.discardEdits}
          </button>
        )}
        <button type="button" disabled={!canLeaveSet(state)} onClick={onClose}>
          {messagesWords.close}
        </button>
      </div>
    </div>
  );
}

type Change = (change: (draft: MessageDraft) => MessageDraft) => void;

function MessageEditor(props: {
  message: MessageDraft;
  index: number;
  locked: boolean;
  onChange: Change;
  onRemove: () => void;
}) {
  const { message, index, locked, onChange, onRemove } = props;
  const prefix = useId();
  const json = jsonState(message);
  const jsonAllowed = canBeJson(message);
  const issues = messageIssues(message).filter(
    (issue) => issue.kind !== 'json',
  );
  return (
    <fieldset className="message-editor" disabled={locked}>
      <legend>{messagesWords.message(index)}</legend>
      <div
        className="messages-row"
        role="radiogroup"
        aria-label={messagesWords.type}
      >
        {(['json', 'text'] as const).map((type) => {
          const refused = type === 'json' && !jsonAllowed;
          return (
            <label key={type}>
              <input
                type="radio"
                name={`${prefix}-type`}
                value={type}
                checked={message.valueType === type}
                disabled={refused}
                aria-describedby={refused ? `${prefix}-no-json` : undefined}
                onChange={() => {
                  onChange((draft) => withValueType(draft, type));
                }}
              />{' '}
              {messagesWords[type]}
            </label>
          );
        })}
        {jsonAllowed ? null : (
          <span className="messages-reason" id={`${prefix}-no-json`}>
            {messagesWords.noJsonForBase64}
          </span>
        )}
      </div>
      <div className="messages-row">
        <label htmlFor={`${prefix}-payload`}>{messagesWords.payload}</label>
        {message.value.base64 ? <Base64Mark /> : null}
      </div>
      <textarea
        id={`${prefix}-payload`}
        className="message-payload"
        name="payload"
        rows={6}
        spellCheck={false}
        value={message.value.text}
        aria-invalid={json.kind === 'invalid'}
        aria-describedby={
          json.kind === 'invalid' ? `${prefix}-json` : undefined
        }
        onChange={(event) => {
          const { value } = event.target;
          onChange((draft) => withValue(draft, value));
        }}
      />
      {json.kind === 'invalid' ? (
        <p className="message-json" id={`${prefix}-json`} role="status">
          {messagesWords.invalidJson} {json.detail}{' '}
          {messagesWords.plainTextSaves}
        </p>
      ) : null}
      {isEmptyPayload(message) ? (
        <p className="messages-mark">{messagesWords.emptyPayload}</p>
      ) : null}
      <div className="messages-row message-key">
        {message.key === null ? (
          <>
            <span>{messagesWords.noKey}</span>
            <button
              type="button"
              onClick={() => onChange((draft) => withKey(draft, ''))}
            >
              {messagesWords.addKey}
            </button>
          </>
        ) : (
          <>
            <label htmlFor={`${prefix}-key`}>{messagesWords.key}</label>
            <textarea
              id={`${prefix}-key`}
              name="key"
              rows={1}
              spellCheck={false}
              value={message.key.text}
              onChange={(event) => {
                const { value } = event.target;
                onChange((draft) => withKey(draft, value));
              }}
            />
            {message.key.base64 ? <Base64Mark /> : null}
            {message.key.text === '' ? (
              <small className="messages-mark">{messagesWords.emptyKey}</small>
            ) : null}
            <button
              type="button"
              onClick={() => onChange((draft) => withKey(draft, null))}
            >
              {messagesWords.removeKey}
            </button>
          </>
        )}
      </div>
      <h3>{messagesWords.headers}</h3>
      {message.headers.length === 0 ? null : (
        <ol className="messages-headers">
          {message.headers.map((header, at) => (
            <HeaderRow
              key={at}
              header={header}
              index={at}
              onChange={onChange}
            />
          ))}
        </ol>
      )}
      <div className="messages-row">
        <button type="button" onClick={() => onChange(addHeader)}>
          {messagesWords.addHeader}
        </button>
      </div>
      {issues.map((issue) => {
        const sentence = issueSentence(issue);
        return (
          <p key={sentence} role="status">
            {sentence}
          </p>
        );
      })}
      <div className="messages-row">
        <button type="button" onClick={onRemove}>
          {messagesWords.removeMessage}
        </button>
      </div>
    </fieldset>
  );
}

function HeaderRow(props: {
  header: HeaderDraft;
  index: number;
  onChange: Change;
}) {
  const { header, index, onChange } = props;
  return (
    <li className="messages-row">
      <input
        name="header-name"
        type="text"
        autoComplete="off"
        spellCheck={false}
        aria-label={messagesWords.headerName(index)}
        value={header.name}
        onChange={(event) => {
          const { value } = event.target;
          onChange((draft) => withHeaderName(draft, index, value));
        }}
      />
      <textarea
        name="header-value"
        rows={1}
        spellCheck={false}
        aria-label={messagesWords.headerValue(index)}
        value={header.value?.text ?? ''}
        onChange={(event) => {
          const { value } = event.target;
          onChange((draft) => withHeaderValue(draft, index, value));
        }}
      />
      {header.value === null ? (
        <em className="messages-mark">{messagesWords.noValue}</em>
      ) : null}
      {header.value?.base64 === true ? <Base64Mark /> : null}
      <button
        type="button"
        aria-label={`Remove header ${index + 1}`}
        onClick={() => onChange((draft) => removeHeader(draft, index))}
      >
        {messagesWords.removeHeader}
      </button>
    </li>
  );
}

const Base64Mark = () => (
  <small className="messages-mark">{messagesWords.base64}</small>
);
