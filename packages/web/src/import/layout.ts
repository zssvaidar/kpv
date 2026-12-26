// Where each block of an imported, mapped pipeline goes on the graph (#96,
// slice C). A mapped pipeline is not a Pipeline: it may lack a source or a
// destination and may hold opaque unsupported-code blocks, so the pipeline
// layout (graph/layout.ts) cannot read it. The row is the same though —
// every node the same size and the same gap apart, in source order — so the
// measurements come from the one place that holds them (graph/geometry.ts)
// and nothing here supplies a coordinate of its own.

import type { Edge, Node } from '@xyflow/react';
import { Position } from '@xyflow/react';

import type { MappedPipeline } from '@kpv/schema';

import type { DrawableBlock } from '../blocks/BlockNode.tsx';
import { nodeHeight, nodeWidth, xAtChainIndex } from '../graph/geometry.ts';

/** One mapped block and where it sits in the source order. */
export interface MappedNodeData extends Record<string, unknown> {
  block: DrawableBlock;
  index: number;
  /** The byte range of the source the block was mapped from. */
  range: { start: number; end: number };
}

export type MappedNode = Node<MappedNodeData, 'mapped'>;

/**
 * The node id of a mapped block: its own id, which the mapping keeps unique
 * within the pipeline, prefixed so it can never collide with the pipeline
 * graph's role-named ids. A block without an id (which the schema does not
 * allow, but which a node still draws) falls back to its place.
 */
export const mappedNodeId = (data: {
  block: { id?: string };
  index: number;
}): string => `mapped:${data.block.id ?? ''}:${data.index}`;

/** The nodes and edges of a mapped pipeline, laid out left to right. */
export function layoutMapped(mapped: MappedPipeline): {
  nodes: MappedNode[];
  edges: Edge[];
} {
  const nodes = mapped.blocks.map((entry, index): MappedNode => {
    const data: MappedNodeData = {
      block: entry.block,
      index,
      range: entry.range,
    };
    return {
      id: mappedNodeId(data),
      type: 'mapped',
      position: { x: xAtChainIndex(index), y: 0 },
      width: nodeWidth,
      height: nodeHeight,
      // An edit is made in the controls above the graph and staged by the
      // agent (#97): nothing is dragged, deleted or connected here.
      draggable: false,
      deletable: false,
      connectable: false,
      sourcePosition: Position.Right,
      targetPosition: Position.Left,
      data,
    };
  });
  const edges = nodes.slice(1).map((target, i): Edge => {
    // slice(1) is one shorter than nodes, so nodes[i] is always there.
    const source = nodes[i] as MappedNode;
    return {
      id: `${source.id}->${target.id}`,
      source: source.id,
      target: target.id,
    };
  });
  return { nodes, edges };
}
