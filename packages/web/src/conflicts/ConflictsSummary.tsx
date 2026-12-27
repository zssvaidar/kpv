// The conflicts summary (#44): shown when a file has a finding or is not
// parsed, when the apply is blocked, or when the last read failed with a
// kind worth saying (`conflictsEntry`), with the control that opens the
// conflict panel. An opened pipeline and an import (#97) show the same
// summary.

import type { ConflictError, ConflictReport } from '@kpv/schema';

import { conflictsEntry } from './controls.ts';
import { conflictErrorSentence, entryWords } from './words.ts';

export function ConflictsSummary(props: {
  report: ConflictReport | null;
  readFailure: ConflictError | null;
  onShow: () => void;
}) {
  const { report, readFailure, onShow } = props;
  const entry = conflictsEntry(report, readFailure);
  if (!entry.shown) return null;
  return (
    <div className="conflicts-summary" role="status">
      {entry.conflicts === 0 ? null : (
        <span>{entryWords.count(entry.conflicts)}</span>
      )}
      {entry.blocking ? <span>{entryWords.blocking}</span> : null}
      {report !== null || readFailure === null ? null : (
        <span>{conflictErrorSentence(readFailure)}</span>
      )}{' '}
      <button
        type="button"
        onClick={() => {
          onShow();
        }}
      >
        {entry.label}
      </button>
    </div>
  );
}
