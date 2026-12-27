// The staged-changes summary (#43): how many files are staged and how many
// snapshots there are, with the control that opens the review, the sentence
// when a pipeline's own pipeline.yaml is staged, and the one when the staged
// changes could not be read. Shown whenever any of them is (`reviewEntry`),
// so the snapshots stay reachable after an apply left nothing staged. An
// opened pipeline and an import (#97) show the same summary.

import type { WorkcopyReview } from '@kpv/schema';

import { codeWords } from '../blocks/source-buffer.ts';
import { entryWords, reviewEntry } from './controls.ts';
import { reviewWords } from './words.ts';

export function StagedSummary(props: {
  review: WorkcopyReview | null;
  onShow: () => void;
}) {
  const { review, onShow } = props;
  const entry = reviewEntry(review);
  if (!entry.shown) return null;
  const stagedPaths = review?.files.map((file) => file.path) ?? [];
  return (
    <div className="staged-summary" role="status">
      {entry.staged === 0 ? null : (
        <span>{reviewWords.staged(entry.staged)}</span>
      )}
      {entry.snapshots === 0 ? null : (
        <span>{entryWords.snapshotCount(entry.snapshots)}</span>
      )}
      {stagedPaths.some((path) => path.toLowerCase() === 'pipeline.yaml') ? (
        <span> pipeline.yaml: {codeWords.staged}</span>
      ) : null}
      {entry.unreadable ? <span>{reviewWords.unreadable}</span> : null}{' '}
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
