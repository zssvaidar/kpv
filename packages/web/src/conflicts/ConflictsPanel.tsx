// The conflict page of an opened pipeline (#44) or of an import (#97): every
// tracked source file by path with what the last check found, the two
// versions of each conflicting stage side by side, and the choices the agent
// takes. It draws the state its controller owns and reports what the person
// activates; it sends nothing itself. It edits no source and no
// configuration, and merges nothing.

import { useId } from 'react';

import './conflicts.css';

import type { ConflictChoice, ConflictFinding } from '@kpv/schema';

import { problemWords } from '../blocks/source-buffer.ts';
import { controlWords } from '../review/controls.ts';
import type {
  ConflictsController,
  ConflictsState,
  RefusedAction,
} from './controller.ts';
import { offeredChoices, resolveControl } from './controls.ts';
import {
  conflictErrorSentence,
  conflictReasonWords,
  conflictsWords,
  fileStateWords,
  keepSourceQuestion,
  opaqueWords,
  stagedChangeWords,
} from './words.ts';

type ConflictsActions = Pick<ConflictsController, 'hide' | 'load' | 'resolve'>;

/**
 * Sends one choice, asking first for Keep the source, which drops the
 * version the tool held; nothing is sent when the answer is no. Keep the
 * graph does not ask. Answers whether it sent.
 */
export function confirmAndResolve(
  confirm: (question: string) => boolean,
  resolve: ConflictsActions['resolve'],
  path: string,
  finding: ConflictFinding,
  choice: ConflictChoice,
): boolean {
  const blockId = finding.blockId;
  if (blockId === undefined) return false;
  if (
    choice === 'keepSource' &&
    !confirm(keepSourceQuestion(blockId, path, finding.source !== undefined))
  ) {
    return false;
  }
  resolve(path, blockId, choice);
  return true;
}

/**
 * Whether a version is an unreadable stage's, `{sha256, reason?}`, rather
 * than a stage's configuration: any version of an unreliable finding that
 * has a `sha256` key, whatever the key's type and whatever other keys there
 * are, so an unreadable version is never listed as settings, its hash
 * included. Its reason is used only when it is text.
 */
function opaqueVersion(
  finding: ConflictFinding,
  version: Record<string, unknown>,
): { reason: string | undefined } | null {
  if (finding.reliability !== 'unreliable') return null;
  if (!Object.hasOwn(version, 'sha256')) return null;
  return {
    reason: typeof version.reason === 'string' ? version.reason : undefined,
  };
}

/** What the panel says about the action the conflict gate refused. */
const refusedWords: Record<RefusedAction, string> = {
  apply: conflictsWords.refusedApply,
  save: conflictsWords.refusedSave,
  edit: conflictsWords.refusedEdit,
};

const noPaths: readonly string[] = [];

const valueText = (value: unknown): string =>
  typeof value === 'string'
    ? value
    : typeof value === 'object' && value !== null
      ? JSON.stringify(value)
      : String(value);

function Version(props: {
  label: string;
  finding: ConflictFinding;
  version: object | undefined;
  absent: string;
}) {
  const { finding, version } = props;
  const record = version as Record<string, unknown> | undefined;
  const opaque = record === undefined ? null : opaqueVersion(finding, record);
  return (
    <div className="conflicts-version">
      <h5>{props.label}</h5>
      {record === undefined ? (
        <p className="conflicts-message">{props.absent}</p>
      ) : opaque !== null ? (
        <p className="conflicts-message">{opaqueWords(opaque.reason)}</p>
      ) : Object.keys(record).length === 0 ? (
        <p className="conflicts-message">{conflictsWords.emptyVersion}</p>
      ) : (
        <dl className="conflicts-settings">
          {Object.entries(record).map(([setting, value]) => (
            <div key={setting}>
              <dt>{setting}</dt>
              <dd>
                <code>{valueText(value)}</code>
              </dd>
            </div>
          ))}
        </dl>
      )}
    </div>
  );
}

function Finding(props: {
  finding: ConflictFinding;
  disabled: boolean;
  reasonId: string | undefined;
  onChoose: (choice: ConflictChoice) => void;
}) {
  const { finding } = props;
  const choices = offeredChoices(finding);
  return (
    <li
      className="conflicts-finding"
      data-outcome={finding.outcome}
      data-reason={finding.reason}
    >
      <h4>
        {finding.blockId === undefined ? (
          conflictsWords.pipelineLevel
        ) : (
          <code>{finding.blockId}</code>
        )}
      </h4>
      <p>{conflictReasonWords[finding.reason]}</p>
      {finding.opaqueBlockId === undefined ? null : (
        <p>{conflictsWords.nextTo(finding.opaqueBlockId)}</p>
      )}
      {finding.outcome === 'conflict' ? (
        <div className="conflicts-versions">
          <Version
            label={conflictsWords.inGraph}
            finding={finding}
            version={finding.graph}
            absent={conflictsWords.noGraph}
          />
          <Version
            label={conflictsWords.inSource}
            finding={finding}
            version={finding.source}
            absent={conflictsWords.noSource}
          />
        </div>
      ) : null}
      {choices.length === 0 ? null : (
        <div className="conflicts-actions">
          {choices.map((choice) => (
            <button
              key={choice}
              type="button"
              disabled={props.disabled}
              aria-describedby={props.reasonId}
              onClick={() => props.onChoose(choice)}
            >
              {choice === 'keepGraph'
                ? conflictsWords.keepGraph
                : conflictsWords.keepSource}
            </button>
          ))}
        </div>
      )}
    </li>
  );
}

export function ConflictsPanel(props: {
  state: ConflictsState;
  actions: ConflictsActions;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
  confirm: (question: string) => boolean;
  /**
   * The paths the working copy has staged changes for, for the advice after
   * Keep the source; an import passes none, because its resolve stages a new
   * text itself.
   */
  stagedPaths?: readonly string[];
  /** Opens a file in the code view; without it a path is plain text. */
  onOpenFile?: (path: string) => void;
}) {
  const { state, actions, offline, confirm } = props;
  const stagedPaths = props.stagedPaths ?? noPaths;
  const onOpenFile = props.onOpenFile;
  const reasonId = useId();
  const control = resolveControl(offline, state.busy !== null);
  const report = state.report;
  const files = report?.files ?? [];
  const anything =
    report !== null &&
    (report.blocked ||
      files.some(
        (file) => file.findings.length > 0 || file.state !== 'parsed',
      ));
  const resolved = state.resolved;
  return (
    <section className="conflicts" aria-label={conflictsWords.title}>
      <div className="conflicts-head">
        <h2>{conflictsWords.title}</h2>
        <button type="button" onClick={() => actions.hide()}>
          {conflictsWords.close}
        </button>
        <button
          type="button"
          disabled={offline !== null || state.busy !== null}
          onClick={() => actions.load()}
        >
          {conflictsWords.checkAgain}
        </button>
      </div>
      {state.refused === null ? null : (
        <p className="conflicts-refusal" role="alert">
          {refusedWords[state.refused]}
        </p>
      )}
      {offline === null ? null : (
        <p className="conflicts-message" id={reasonId}>
          {controlWords.unavailable(offline)}
        </p>
      )}
      {state.problem === null ? null : (
        <p className="conflicts-message" role="alert">
          {problemWords(state.problem)}
        </p>
      )}
      {state.readFailure === null ? null : (
        <p className="conflicts-message" role="alert">
          {conflictErrorSentence(state.readFailure)}
        </p>
      )}
      {state.failure === null ? null : (
        <p className="conflicts-message" role="alert">
          {conflictErrorSentence(state.failure)}
        </p>
      )}
      {state.loading ? (
        <p className="conflicts-message">{conflictsWords.loading}</p>
      ) : null}
      {resolved === null ? null : (
        <div className="conflicts-resolved" role="status">
          <p>
            {conflictsWords.resolved({
              path: resolved.path,
              blockId: resolved.blockId,
              keptSource: resolved.choice === 'keepSource',
            })}
          </p>
          {resolved.choice === 'keepSource' &&
          stagedPaths.includes(resolved.path) ? (
            <p className="conflicts-staged">
              {stagedChangeWords(resolved.path)}
            </p>
          ) : null}
        </div>
      )}
      {report === null ? null : files.length === 0 ? (
        <p className="conflicts-message">{conflictsWords.noFiles}</p>
      ) : !anything ? (
        <p className="conflicts-message">{conflictsWords.nothingFound}</p>
      ) : (
        <ul className="conflicts-files">
          {files.map((file) => (
            <li key={file.path} data-state={file.state}>
              <h3>
                {file.state === 'missing' || onOpenFile === undefined ? (
                  <code>{file.path}</code>
                ) : (
                  <button
                    type="button"
                    className="conflicts-open"
                    onClick={() => onOpenFile(file.path)}
                  >
                    {file.path}
                  </button>
                )}
              </h3>
              {file.state === 'parsed' ? null : (
                <>
                  <p className="conflicts-message" role="alert">
                    {fileStateWords[file.state]}
                  </p>
                  {file.messages.length === 0 ? null : (
                    <ul className="conflicts-parser">
                      {file.messages.map((message, index) => (
                        <li key={index}>{message}</li>
                      ))}
                    </ul>
                  )}
                </>
              )}
              {file.findings.length === 0 ? null : (
                <ul className="conflicts-findings">
                  {file.findings.map((finding, index) => (
                    <Finding
                      key={`${finding.outcome}:${finding.reason}:${finding.blockId ?? ''}:${index}`}
                      finding={finding}
                      disabled={!control.enabled}
                      reasonId={control.reason === null ? undefined : reasonId}
                      onChoose={(choice) =>
                        confirmAndResolve(
                          confirm,
                          actions.resolve,
                          file.path,
                          finding,
                          choice,
                        )
                      }
                    />
                  ))}
                </ul>
              )}
            </li>
          ))}
        </ul>
      )}
      {offline !== null || control.reason === null ? null : (
        <p className="conflicts-reason" id={reasonId}>
          {control.reason}
        </p>
      )}
    </section>
  );
}
