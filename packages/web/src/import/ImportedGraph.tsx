// The graph of an imported, mapped pipeline (#96, slice C), drawn read-only.
//
// It renders from the mapped pipeline and nothing else: the nodes and edges
// are computed from it (layout.ts) and never kept as state, as the pipeline
// graph does. Each node is the block's own component (#10), so an opaque
// unsupported-code block is the dashed node that component already draws.
// Nothing here can be dragged, deleted, connected or edited: writing an edit
// back into the source is #97, and until it exists the drawn import is
// something to read.

import '@xyflow/react/dist/style.css';
import '../graph/graph.css';

import type { NodeProps, NodeTypes } from '@xyflow/react';
import {
  Background,
  Controls,
  Handle,
  Position,
  ReactFlow,
} from '@xyflow/react';
import { useMemo } from 'react';

import type { MappedPipeline } from '@kpv/schema';

import { BlockNodeView } from '../blocks/BlockNode.tsx';
import { nodeHeight, nodeWidth } from '../graph/geometry.ts';

import type { MappedNode } from './layout.ts';
import { layoutMapped } from './layout.ts';
import { minZoom } from '../graph/PipelineGraph.tsx';

/**
 * The switches that make this a view and nothing more: no drag, no delete
 * key, no connection and no reconnection. Selection and focus stay, so the
 * blocks can be read with a keyboard, and panning, zooming and fitting stay.
 */
export const readOnlyProps = {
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
      'Press enter or space to select a block. An imported pipeline is read-only, so no block can be moved, deleted or edited here.',
    'node.a11yDescription.keyboardDisabled':
      'Press enter or space to select a block. An imported pipeline is read-only.',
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

export function ImportedGraph(props: { pipeline: MappedPipeline }) {
  const { pipeline } = props;
  const layout = useMemo(() => layoutMapped(pipeline), [pipeline]);
  const nodes = useMemo(
    () =>
      layout.nodes.map((node) => ({
        ...node,
        measured: { width: nodeWidth, height: nodeHeight },
      })),
    [layout],
  );
  return (
    <div className="pipeline-graph imported-graph" data-imported="true">
      <ReactFlow<MappedNode>
        nodes={nodes}
        edges={layout.edges}
        nodeTypes={nodeTypes}
        fitView
        minZoom={minZoom}
        {...readOnlyProps}
      >
        <Background />
        <Controls showInteractive={false} />
      </ReactFlow>
    </div>
  );
}
