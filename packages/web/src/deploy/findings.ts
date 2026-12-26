// What the last run's validation found (#36), placed on the pipeline the
// page shows. Pure: no React, nothing kept. A finding names a block by its
// bare id, and source, destination and step ids may equal each other, so
// the kind says which roles it can be about and every block of such a role
// with that id is returned: the page does not guess which one it is.

import type { DeployFinding, DeployFindingKind, Pipeline } from '@kpv/schema';

import {
  nodeId,
  placedBlocks,
  type BlockRole,
  type PlacedBlock,
} from '../graph/layout.ts';

/** The roles a finding of each kind can be about. Exhaustive, so a new
 * kind fails typecheck rather than marking nothing. */
const findingRoles: Record<DeployFindingKind, readonly BlockRole[]> = {
  schema: ['source', 'step', 'destination'],
  connection: ['source', 'destination'],
  requiredConfig: ['step'],
  syntax: ['step'],
  syntaxUnchecked: ['step'],
  source: ['step'],
};

/** Errors, then warnings, each in the order the agent sent them. The input
 * is not changed. */
export function orderedFindings(
  findings: readonly DeployFinding[],
): DeployFinding[] {
  return [
    ...findings.filter((finding) => finding.level === 'error'),
    ...findings.filter((finding) => finding.level === 'warning'),
  ];
}

/** Every block of the pipeline the finding can be about: by its kind's
 * roles and its blockId. Empty without a blockId, or when no such block
 * is in the pipeline now. */
export function findingBlocks(
  pipeline: Pipeline,
  finding: DeployFinding,
): PlacedBlock[] {
  const { blockId } = finding;
  if (blockId === undefined) return [];
  const roles = findingRoles[finding.kind];
  return placedBlocks(pipeline).filter(
    (placed) => roles.includes(placed.role) && placed.block.id === blockId,
  );
}

export interface FindingCounts {
  errors: number;
  warnings: number;
}

/** How many errors and warnings there are. */
export function findingCounts(
  findings: readonly DeployFinding[],
): FindingCounts {
  let errors = 0;
  let warnings = 0;
  for (const finding of findings) {
    if (finding.level === 'error') errors += 1;
    else warnings += 1;
  }
  return { errors, warnings };
}

/** What the graph marks on one node. */
export interface FindingMark extends FindingCounts {
  /** The findings' messages, errors first. */
  messages: string[];
}

/** The marks by node id: every block a finding can be about gets it. A
 * finding with no block, or with none in the pipeline now, marks nothing. */
export function findingMarks(
  pipeline: Pipeline,
  findings: readonly DeployFinding[],
): ReadonlyMap<string, FindingMark> {
  const marks = new Map<string, FindingMark>();
  for (const finding of orderedFindings(findings)) {
    for (const placed of findingBlocks(pipeline, finding)) {
      const id = nodeId(placed);
      const mark = marks.get(id) ?? { errors: 0, warnings: 0, messages: [] };
      if (finding.level === 'error') mark.errors += 1;
      else mark.warnings += 1;
      mark.messages.push(finding.message);
      marks.set(id, mark);
    }
  }
  return marks;
}
