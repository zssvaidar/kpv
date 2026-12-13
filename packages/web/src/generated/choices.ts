// The pure choices of the generated-files view (#70, slice 3): which
// action a previewed file offers, which selections survive a re-preview,
// the confirm question, and whether the summary entry is shown. Everything
// here derives from a preview file's status and field presence only; the
// server revalidates every choice at resolve.

import type {
  GeneratedChoice,
  GeneratedError,
  GeneratedPreview,
  GeneratedPreviewFile,
} from '@kpv/schema';

import { generatedWords } from './words.ts';

/** The destructive actions a selection can hold; keep is omission. */
export type SelectedAction = 'discard' | 'delete';

/** The person's selections, by path. */
export type ChoiceSelections = Readonly<
  Partial<Record<string, SelectedAction>>
>;

/**
 * The action a previewed file offers: discard only for a modified or
 * unowned file with its hash and both texts, delete only for an orphaned
 * file with its hash, and nothing otherwise \u2014 not-regular, blocked and
 * failed files, and discard candidates without both texts, are keep/manual
 * only. No blind discard anywhere.
 */
export function offeredAction(
  file: GeneratedPreviewFile,
): SelectedAction | null {
  if (
    (file.status === 'modified' || file.status === 'unowned') &&
    file.expectedSha256 !== undefined &&
    file.diskText !== undefined &&
    file.generatedText !== undefined
  ) {
    return 'discard';
  }
  if (file.status === 'orphaned' && file.expectedSha256 !== undefined) {
    return 'delete';
  }
  return null;
}

/**
 * The selections a preview still supports: a selection whose file the
 * re-preview dropped, or whose offered action changed, is gone, so a stale
 * selection never survives a reload.
 */
export function pruneChoices(
  choices: ChoiceSelections,
  preview: GeneratedPreview,
): ChoiceSelections {
  const kept: Record<string, SelectedAction> = {};
  for (const file of preview.files) {
    const selected = choices[file.path];
    if (selected !== undefined && offeredAction(file) === selected) {
      kept[file.path] = selected;
    }
  }
  return kept;
}

/**
 * The resolve choices to send for the selections held against a preview:
 * only the selected discard/delete rows, each with the hash the preview
 * showed. Keep is omission, never a keep row.
 */
export function selectedChoices(
  preview: GeneratedPreview,
  choices: ChoiceSelections,
): GeneratedChoice[] {
  const sent: GeneratedChoice[] = [];
  for (const file of preview.files) {
    const selected = choices[file.path];
    if (
      selected !== undefined &&
      offeredAction(file) === selected &&
      file.expectedSha256 !== undefined
    ) {
      sent.push({
        path: file.path,
        action: selected,
        expectedSha256: file.expectedSha256,
      });
    }
  }
  return sent;
}

/** Toggling one file's selection: on when unselected, off when selected. */
export function toggledChoice(
  choices: ChoiceSelections,
  file: GeneratedPreviewFile,
): ChoiceSelections {
  const offered = offeredAction(file);
  if (offered === null) return choices;
  const next: Record<string, SelectedAction> = {};
  for (const [path, action] of Object.entries(choices)) {
    if (action !== undefined) next[path] = action;
  }
  if (next[file.path] === offered) {
    delete next[file.path];
  } else {
    next[file.path] = offered;
  }
  return next;
}

/**
 * The one confirm question for a submit with destructive selections,
 * naming the affected paths and actions; null when there is nothing
 * destructive to confirm (a plain regenerate asks nothing).
 */
export function confirmQuestionFor(
  choices: readonly GeneratedChoice[],
): string | null {
  const discards = choices
    .filter((choice) => choice.action === 'discard')
    .map((choice) => choice.path);
  const deletes = choices
    .filter((choice) => choice.action === 'delete')
    .map((choice) => choice.path);
  const parts: string[] = [];
  if (discards.length > 0) {
    parts.push(
      `Discard ${discards.join(', ')}? Their on-disk text will be lost and replaced by the generated text.`,
    );
  }
  if (deletes.length > 0) {
    parts.push(`Delete ${deletes.join(', ')}?`);
  }
  return parts.length === 0 ? null : parts.join(' ');
}

/**
 * Submitting exactly as the panel's submit control does: with destructive
 * selections, ask the one confirm question first and send only on yes;
 * with none, send at once and ask nothing.
 */
export function confirmChoiceSubmit(
  choices: readonly GeneratedChoice[],
  confirm: (question: string) => boolean,
  submit: () => void,
): boolean {
  const question = confirmQuestionFor(choices);
  if (question !== null && !confirm(question)) return false;
  submit();
  return true;
}

export interface GeneratedEntry {
  shown: boolean;
  conflicts: number;
  /** The control's words. */
  label: string;
}

/**
 * Whether an opened pipeline offers the generated-files view, and what its
 * summary says: shown when the preview has conflicts, or the last read
 * failed with a typed error (so unavailable/unreadable explain themselves
 * instead of a missing surface); hidden before a read answers and when
 * clean.
 */
export function generatedEntry(
  preview: GeneratedPreview | null,
  readFailure: GeneratedError | null,
): GeneratedEntry {
  const conflicts = preview?.files.length ?? 0;
  return {
    shown: conflicts > 0 || readFailure !== null,
    conflicts,
    label: conflicts > 0 ? generatedWords.review : generatedWords.open,
  };
}
