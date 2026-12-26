// The graph of an imported, mapped pipeline (#96, slice C).
//
// It renders from the mapped pipeline and the selected block's id, and
// nothing else: the nodes and edges are computed from it (layout.ts) and
// never kept as state, as the pipeline graph does, and the selection is
// handed in and reported out by block id (#97), with the pipeline graph's
// own `selectionAfter`. Each node is the block's own component (#10), so an
// opaque unsupported-code block is the dashed node that component already
// draws. Nothing here is dragged, deleted, connected or reconnected: an
// edit of an import is made in the controls above the graph, which stage it
// through the agent (editing.ts), never by changing the graph itself.

import '@xyflow/react/dist/style.css';
import '../graph/graph.css';

import type { NodeChange, NodeProps, NodeTypes } from '@xyflow/react';
import {
  Background,
  Controls,
  Handle,
  Position,
  ReactFlow,
} from '@xyflow/react';
import { useCallback, useMemo } from 'react';

import type { MappedPipeline } from '@kpv/schema';

import { BlockNodeView } from '../blocks/BlockNode.tsx';
import { nodeHeight, nodeWidth } from '../graph/geometry.ts';

import type { MappedNode } from './layout.ts';
import { layoutMapped } from './layout.ts';
import { minZoom, selectionAfter } from '../graph/PipelineGraph.tsx';

/**
 * The switches that keep the graph itself as it was drawn: no drag, no
 * delete key, no connection and no reconnection. Selection and focus stay,
 * so a block can be chosen with a pointer or a keyboard, and panning,
 * zooming and fitting stay.
 */
export const importedGraphProps = {
  nodesDraggable: false,
  nodesConnectable: false,
  edgesReconnectable: false,
  edgesFocusable: false,
  elementsSelectable: true,
  nodesFocusable: true,
  deleteKeyCode: null,
  selectionKeyCode: null,
  multiSelectionKeyCode: null,
  selectionOnDrag: false,
  selectNodesOnDrag: false,
  connectOnClick: false,
  ariaLabelConfig: {
    'node.a11yDescription.default':
      'Press enter or space to select a block. Its topic is changed and it is deleted with the controls above the graph; no block is moved here.',
    'node.a11yDescription.keyboardDisabled':
      'Press enter or space to select a block; the controls above the graph change it.',
    'edge.a11yDescription.default': 'A connection between two blocks.',
  },
} as const;

/** One mapped block's node: its block component between unconnectable handles. */
function MappedBlockNode(props: NodeProps<MappedNode>) {
  const { data } = props;
  return (
    <>
      {data.index === 0 ? null : (
        <Handle
          type="target"
          position={Position.Left}
          isConnectable={false}
          isConnectableStart={false}
          isConnectableEnd={false}
          className="block-handle"
        />
      )}
      <BlockNodeView block={data.block} />
      <Handle
        type="source"
        position={Position.Right}
        isConnectable={false}
        isConnectableStart={false}
        isConnectableEnd={false}
        className="block-handle"
      />
    </>
  );
}

const nodeTypes: NodeTypes = { mapped: MappedBlockNode };

export function ImportedGraph(props: {
  pipeline: MappedPipeline;
  /** The selected block's id. */
  selected: string | null;
  onSelect: (id: string | null) => void;
}) {
  const { pipeline, selected, onSelect } = props;
  const layout = useMemo(() => layoutMapped(pipeline), [pipeline]);
  const nodes = useMemo(
    () =>
      layout.nodes.map((node) => ({
        ...node,
        selected: selected !== null && node.data.block.id === selected,
        measured: { width: nodeWidth, height: nodeHeight },
      })),
    [layout, selected],
  );
  const onNodesChange = useCallback(
    (changes: NodeChange<MappedNode>[]) => {
      const current =
        nodes.find((node) => node.selected === true)?.id ?? null;
      const next = selectionAfter(current, changes);
      if (next === current) return;
      const block =
        next === null
          ? null
          : (nodes.find((node) => node.id === next)?.data.block.id ?? null);
      onSelect(block);
    },
    [nodes, onSelect],
  );
  return (
    <div className="pipeline-graph imported-graph" data-imported="true">
      <ReactFlow<MappedNode>
        nodes={nodes}
        edges={layout.edges}
        nodeTypes={nodeTypes}
        onNodesChange={onNodesChange}
        fitView
        minZoom={minZoom}
        {...importedGraphProps}
      >
        <Background />
        <Controls showInteractive={false} />
      </ReactFlow>
    </div>
  );
}
