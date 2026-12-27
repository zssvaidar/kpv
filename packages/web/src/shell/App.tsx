// The layout shell: a status bar, then the three regions every later screen
// fills in -- the graph area (#9), the side panel (#12, #13) and the bottom
// panel. The graph area's entry screen is the pipeline list (#48): opening an
// entry, or creating a pipeline, draws it (#9), and the side panel shows
// which block is selected in it, with the controls to edit the chain (#11),
// and the form that configures it: for the Kafka source or destination (#12),
// and for a processing step of any type (#13, #88). An entry that did not
// open says why in place of the graph. Edits are kept here, in memory, as the
// pipeline the graph draws, and written back to the pipeline's pipeline.yaml
// by Save (#78), which sends the pipeline as it is here and the hash the open
// answered, so a file changed on disk since it was opened is never written
// over. Whether there is anything to save is a comparison with what was last
// written (`unsavedEdits`), so an edit that puts the pipeline back as it was
// counts as nothing to save, and going back to the list with edits unsaved
// asks first. So is what was typed into a form and not
// yet saved into that pipeline, per block, so selecting another block keeps
// it.
//
// The status bar also leads to the Kafka connection screen (#24), which takes
// the graph area's place until it is closed: connections are their own
// screen, never part of the block side panel. The Kafka forms name one by
// a select of the connection names the agent lists (#12), read again each
// time a Kafka block's form is shown.
//
// A custom-code block shows its step's file in an editor on its node (#14).
// The files are read and written here (sources.ts), never by the node: each
// distinct path once when an opened pipeline is drawn and again when the
// person asks to reload, and written only when they save. What was typed is
// held here, in memory; deleting the last step naming a file with unsaved
// code, going back to the list (the way to open another pipeline) or
// reloading that file asks first, and the file on disk is never deleted.
//
// An opened pipeline also has the full-file code view (#15, code/): a control
// switches the graph area to it and back, keeping its tabs and Monaco editors
// mounted (hidden) so their text, cursor, scroll and undo history survive
// the switch. It is offered only for a pipeline opened from disk — never for
// a fixture — and its files are the same shared buffers the nodes show, read
// and written here through the same controller. A custom-code node's control
// opens its file there. The tree's listings are the code controller's
// (code/controller.ts), created per opened pipeline beside the sources one.
//
// The pipeline list also offers importing an existing project (#96, slice
// C): a directory under an authorized root that holds no pipeline.yaml. The
// flow takes the graph area — what detection found, the ranked entry-point
// candidates with nothing chosen for the person, and then the mapped result
// drawn with the controls that edit it (#97, import/editing.ts): a topic
// changed, a Kafka destination added or a stage deleted is staged by the
// agent and written into the project only when the person applies it in the
// review. Leaving keeps nothing on the page, and asks nothing: what was
// staged stays staged, and importing the entry point again shows it.
//
// An opened pipeline's saved message sets (#28, messages/) are edited in the
// bottom panel, below the sampled messages, one of which can be pasted into a
// set. What is typed there belongs to the pipeline's location rather than to
// the opened entry, so a Save of the pipeline keeps it, and going back to the
// list asks about it with everything else unsaved.
//
// An opened pipeline also has the replay inspector (#30, replay/) in the
// bottom panel, after the message editor: the person chooses one of the
// saved message sets and presses Run, which executes the pipeline's own code
// on this computer. Only Run sends a replay; opening the section, choosing a
// set and coming online read only the list of sets. It is one controller per
// opened entry, so a Save of the pipeline closes it and drops its result: a
// result never outlives the pipeline.yaml it was run from. A fixture
// pipeline has none.
//
// The connection state is in the status bar on every screen, and when there
// is no working connection the graph area says why in words, so a dead or
// refusing agent never looks like an empty screen. An opened pipeline stays
// drawn below those words, so code typed and not yet saved stays in view,
// with its Save disabled until the agent is back.
//
// An opened pipeline's runtime status (#35, status/) is a badge on every
// node and a line beside the deploy entry, from one status controller per
// session over the monitor; a fixture pipeline has neither.

import {
  useEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';

import type { Pipeline, PipelineList, SampledMessage } from '@kpv/schema';

import type { AgentClient } from '../api/client.ts';
import { ConnectionsView } from '../connections/ConnectionsScreen.tsx';
import {
  createConnectionsController,
  type ConnectionsController,
} from '../connections/controller.ts';
import {
  droppedPaths,
  sourcePaths,
  stepsNaming,
  unsavedDroppedBy,
} from '../blocks/source-buffer.ts';
import {
  createCodeTreeController,
  type CodeTreeController,
} from '../code/controller.ts';
import { CodeView } from '../code/CodeView.tsx';
import { describeConnection } from '../connection/describe.ts';
import type {
  ConnectionMonitor,
  ConnectionState,
} from '../connection/monitor.ts';
import type { EditResult } from '../graph/edit.ts';
import { EditControls } from '../graph/EditControls.tsx';
import { blockForNode, nodeId, placedBlocks } from '../graph/layout.ts';
import type { CodeSources } from '../graph/PipelineGraph.tsx';
import { PipelineGraph } from '../graph/PipelineGraph.tsx';
import { SelectionSummary } from '../graph/SelectionSummary.tsx';
import {
  createConnectionNamesController,
  type ConnectionNamesController,
} from '../panel/connection-names.ts';
import type { KafkaDraft, KafkaRole } from '../panel/kafka-form.ts';
import { saveDraft } from '../panel/kafka-form.ts';
import { KafkaBlockForm, UnsavedElsewhere } from '../panel/KafkaBlockForm.tsx';
import type { StepDraft } from '../panel/step-form.ts';
import { saveStepDraft, stepFor } from '../panel/step-form.ts';
import { StepBlockForm } from '../panel/StepBlockForm.tsx';
import { DirectoryPicker } from '../picker/DirectoryPicker.tsx';
import {
  createPipelinesController,
  unsavedEdits,
  type OpenedPipeline,
  type PipelinesController,
} from '../pipelines/controller.ts';
import { EnvTrackingNotice } from '../pipelines/EnvTrackingNotice.tsx';
import {
  OpenFailureView,
  pickerAnchor,
  PipelinesView,
} from '../pipelines/PipelinesScreen.tsx';
import { SaveControls } from '../pipelines/SaveControls.tsx';
import { saveWords } from '../pipelines/words.ts';
import {
  createReviewController,
  type ReviewController,
} from '../review/controller.ts';
import {
  createGeneratedController,
  type GeneratedController,
} from '../generated/controller.ts';
import {
  createImportController,
  type ImportController,
} from '../import/controller.ts';
import { createImportEditing, type ImportEditing } from '../import/editing.ts';
import { ImportedView, ImportFlowView } from '../import/ImportFlow.tsx';
import { generatedEntry } from '../generated/choices.ts';
import {
  createConflictsController,
  type ConflictsController,
} from '../conflicts/controller.ts';
import { ConflictsPanel } from '../conflicts/ConflictsPanel.tsx';
import { ConflictsSummary } from '../conflicts/ConflictsSummary.tsx';
import { GeneratedPanel } from '../generated/GeneratedPanel.tsx';
import { generatedErrorSentence, generatedWords } from '../generated/words.ts';
import {
  createDeployController,
  type DeployController,
} from '../deploy/controller.ts';
import { DeployPanel } from '../deploy/DeployPanel.tsx';
import { findingCounts, findingMarks } from '../deploy/findings.ts';
import { deployWords, lastRunFindings } from '../deploy/words.ts';
import {
  createLogsController,
  type LogsController,
} from '../deploy/logs-controller.ts';
import { LogSection } from '../deploy/LogSection.tsx';
import { logWords } from '../deploy/log-words.ts';
import {
  createSampleController,
  type SampleController,
} from '../metadata/controller.ts';
import { SampledMessages } from '../metadata/SampledMessages.tsx';
import {
  createMessagesController,
  unsaved as messagesUnsaved,
  type MessagesController,
} from '../messages/controller.ts';
import { MessagesPanel } from '../messages/MessagesPanel.tsx';
import { discardSetQuestion, messagesWords } from '../messages/words.ts';
import { createReplayAgent } from '../replay/agent.ts';
import {
  createReplayController,
  type ReplayController,
} from '../replay/controller.ts';
import { InspectorPanel } from '../replay/InspectorPanel.tsx';
import { replayControlWords } from '../replay/words.ts';
import { metadataWords } from '../metadata/words.ts';
import { ReviewPanel } from '../review/ReviewPanel.tsx';
import { StagedSummary } from '../review/StagedSummary.tsx';
import {
  createStatusController,
  statusKey,
  type StatusController,
  type StatusTarget,
  type StatusView,
  type StatusViews,
} from '../status/controller.ts';
import { StatusBadge, StatusLine } from '../status/StatusBadge.tsx';
import { createSourcesController, type SourcesController } from './sources.ts';

/**
 * What the configuration forms hold that the pipeline does not, by the node
 * id of the block it is for: 'source', 'destination' or 'step:<id>'.
 */
type Drafts = Partial<Record<string, KafkaDraft | StepDraft>>;

const withoutDraft = (drafts: Drafts, node: string): Drafts => {
  const next = { ...drafts };
  delete next[node];
  return next;
};

/** The drafts whose block is still in the pipeline: a deleted step's go. */
const keptDrafts = (pipeline: Pipeline, drafts: Drafts): Drafts =>
  Object.fromEntries(
    Object.entries(drafts).filter(
      ([node]) => blockForNode(pipeline, node) !== null,
    ),
  );

const stepNode = (id: string): string => `step:${id}`;

const noSubscription = () => () => undefined;
const noPaths: readonly string[] = [];
const noViews: StatusViews = new Map();
const checking: StatusView = { kind: 'checking' };

/**
 * Whether the graph area shows the pipeline list, whatever the connection:
 * the pipelines screen with no import, no failed open and no fixture.
 * Nothing opened is checked by `statusTargets` itself.
 */
export const showsList = (shown: {
  screen: 'pipelines' | 'connections';
  importing: boolean;
  openFailure: boolean;
  fixture: boolean;
}): boolean =>
  shown.screen !== 'connections' &&
  !shown.importing &&
  !shown.openFailure &&
  !shown.fixture;

/**
 * The pipelines whose runtime status the page shows (#35): the opened
 * entry, with whether its row in the list shares its id with another
 * (false when the list has no row for it). With nothing opened, every
 * readable entry with an id, in list order, while the list is shown;
 * else none, which releases them. A reconnect keeps them: nothing here
 * depends on being connected.
 */
export function statusTargets(
  opened: OpenedPipeline | null,
  list: PipelineList | null,
  listShown: boolean,
): StatusTarget[] {
  if (opened === null) {
    if (!listShown || list === null) return [];
    return list.roots.flatMap((root) =>
      root.pipelines.flatMap((entry): StatusTarget[] =>
        !entry.readable ||
        entry.unreadable !== undefined ||
        entry.id === undefined
          ? []
          : [
              {
                location:
                  entry.directory === undefined
                    ? { root: entry.root }
                    : { root: entry.root, directory: entry.directory },
                pipelineId: entry.id,
                duplicate: entry.duplicateId !== undefined,
              },
            ],
      ),
    );
  }
  const { location } = opened;
  const row = list?.roots
    .flatMap((root) => root.pipelines)
    .find(
      (entry) =>
        entry.root === location.root && entry.directory === location.directory,
    );
  return [
    {
      location,
      pipelineId: opened.pipeline.id,
      duplicate: row?.duplicateId !== undefined,
    },
  ];
}

/**
 * What the message sets' controller belongs to (#28): the opened pipeline's
 * root and directory, not the opened entry. A Save of the pipeline replaces
 * the entry and leaves these equal, so the controller, and the messages typed
 * and not yet saved in it, stay.
 */
export const messagesKey = (
  opened: OpenedPipeline | null,
): readonly [root: string | undefined, directory: string | undefined] => [
  opened?.location.root,
  opened?.location.directory,
];

/**
 * What the log controller belongs to (#34): the opened pipeline's location
 * and pipeline id, not the opened entry. A Save of the pipeline replaces the
 * entry and leaves these equal, so the controller, and the log it holds, stay.
 */
export const logsKey = (
  opened: OpenedPipeline | null,
): readonly [
  root: string | undefined,
  directory: string | undefined,
  id: string | undefined,
] => [opened?.location.root, opened?.location.directory, opened?.pipeline.id];

/** What the person is asked before typed code is dropped. */
export const discardQuestion = (paths: readonly string[]): string =>
  `Discard the unsaved code in ${paths.join(', ')}? The file${paths.length === 1 ? '' : 's'} on disk stay${paths.length === 1 ? 's' : ''} as last saved.`;

/**
 * What the person is asked before leaving a pipeline that holds anything
 * unsaved: edits to the pipeline (#78), typed code (#14), a message set
 * (#28), or any of them in one question. `null` when there is nothing to ask
 * about.
 */
export const leaveQuestion = (
  edits: boolean,
  paths: readonly string[],
  messages = false,
): string | null => {
  if (messages) {
    const others = leaveQuestion(edits, paths);
    return others === null
      ? discardSetQuestion
      : `${others} The unsaved changes to the message set are discarded too.`;
  }
  if (!edits) return paths.length === 0 ? null : discardQuestion(paths);
  if (paths.length === 0) return saveWords.discard;
  return `Discard the unsaved changes to this pipeline and the unsaved code in ${paths.join(', ')}? pipeline.yaml and the file${paths.length === 1 ? '' : 's'} on disk stay as last saved.`;
};

export function App(props: {
  client: AgentClient | null;
  monitor: ConnectionMonitor;
}) {
  const { client, monitor } = props;
  const state = useSyncExternalStore(
    monitor.subscribe,
    monitor.current,
    monitor.current,
  );
  return <Shell state={state} client={client} monitor={monitor} />;
}

/**
 * The shell for one connection state, so it can be rendered without an agent.
 * A test hands it a pipeline to draw, or a pipelines controller in the state
 * it wants to show; the page builds the controller from the client.
 */
export function Shell(props: {
  state: ConnectionState;
  client: AgentClient | null;
  pipeline?: Pipeline | null;
  pipelines?: PipelinesController;
  connections?: ConnectionsController;
  connectionNames?: ConnectionNamesController;
  /** Which screen the graph area starts on; the pipelines by default. */
  screen?: 'pipelines' | 'connections';
  /** The custom-code files; by default one controller per opened pipeline. */
  sources?: SourcesController;
  /** Asks the person a yes or no question; `window.confirm` by default. */
  confirm?: (question: string) => boolean;
  /** The staged-changes review; by default one per opened pipeline. */
  review?: ReviewController;
  /** The code view's tree and tabs (#15); by default one per opened pipeline. */
  codeTree?: CodeTreeController;
  /** The generated-files view (#70); by default one per opened pipeline. */
  generated?: GeneratedController;
  /** The conflict page (#44); by default one per opened pipeline. */
  conflicts?: ConflictsController;
  /** The channel's socket owner; the deploy controller registers on it
   * (#32, slice 2). By default the deploy controller is one per opened
   * pipeline over it, and none without it. */
  monitor?: ConnectionMonitor | null;
  /** The deploy view (#32); by default one per opened pipeline. */
  deploy?: DeployController;
  /** The container log view (#34); by default one per opened pipeline. */
  logs?: LogsController;
  /** The sampled messages section (#31); by default one per opened pipeline. */
  samples?: SampleController;
  /** The message editor (#28); by default one per opened location. */
  messages?: MessagesController;
  /** The replay inspector (#30); by default one per opened pipeline. */
  replay?: ReplayController;
  /**
   * The import flow (#96, slice C); by default one per session, beside the
   * pipelines controller. It lists the importable directories the list
   * offers an import for and owns the flow that imports one.
   */
  imports?: ImportController;
  /**
   * Editing the drawn import (#97); by default one per drawn import, which
   * owns the import's review and conflicts controllers.
   */
  importEditing?: ImportEditing;
  /** The runtime status (#35); by default one per session over the
   * monitor, and none without it, so no badge or line is drawn. */
  statuses?: StatusController;
}) {
  const { state, client } = props;
  const [screen, setScreen] = useState(props.screen ?? 'pipelines');
  const [ownConnections] = useState(() =>
    props.connections === undefined
      ? createConnectionsController(client)
      : null,
  );
  const connectionsController = props.connections ?? ownConnections;
  if (connectionsController === null) {
    throw new Error('the shell has no connections controller');
  }
  const connectionsState = useSyncExternalStore(
    connectionsController.subscribe,
    connectionsController.current,
    connectionsController.current,
  );
  const [ownNames] = useState(() =>
    props.connectionNames === undefined
      ? createConnectionNamesController(client)
      : null,
  );
  const namesController = props.connectionNames ?? ownNames;
  if (namesController === null) {
    throw new Error('the shell has no connection names controller');
  }
  const namesState = useSyncExternalStore(
    namesController.subscribe,
    namesController.current,
    namesController.current,
  );
  const [ownImports] = useState(() =>
    props.imports === undefined ? createImportController(client) : null,
  );
  const imports = props.imports ?? ownImports;
  if (imports === null) {
    throw new Error('the shell has no import controller');
  }
  const importState = useSyncExternalStore(
    imports.subscribe,
    imports.current,
    imports.current,
  );
  const [ownController] = useState(() =>
    props.pipelines === undefined ? createPipelinesController(client) : null,
  );
  const pipelines = props.pipelines ?? ownController;
  if (pipelines === null) {
    throw new Error('the shell has no pipelines controller');
  }
  const listed = useSyncExternalStore(
    pipelines.subscribe,
    pipelines.current,
    pipelines.current,
  );
  const connectedNow = state.status === 'connected';
  useEffect(() => {
    pipelines.setOnline(connectedNow);
  }, [pipelines, connectedNow]);
  useEffect(() => {
    connectionsController.setOnline(connectedNow);
  }, [connectionsController, connectedNow]);
  useEffect(() => {
    namesController.setOnline(connectedNow);
  }, [namesController, connectedNow]);
  useEffect(() => {
    imports.setOnline(connectedNow);
  }, [imports, connectedNow]);
  // Editing the drawn import (#97): one object per drawn import, which the
  // import controller keeps as one object until the person leaves it.
  // Leaving it asks nothing: what was staged stays staged, and importing the
  // entry point again shows it.
  const importedNow = importState.imported;
  const importEditing = useMemo(
    () =>
      importedNow === null
        ? null
        : (props.importEditing ?? createImportEditing(client, importedNow)),
    [props.importEditing, importedNow, client],
  );
  useEffect(() => {
    importEditing?.setOnline(connectedNow);
  }, [importEditing, connectedNow]);
  const importEditingState = useSyncExternalStore(
    importEditing?.subscribe ?? noSubscription,
    () => importEditing?.current() ?? null,
    () => importEditing?.current() ?? null,
  );
  const importReview = importEditing?.review ?? null;
  const importReviewState = useSyncExternalStore(
    importReview?.subscribe ?? noSubscription,
    () => importReview?.current() ?? null,
    () => importReview?.current() ?? null,
  );
  const importConflicts = importEditing?.conflicts ?? null;
  const importConflictsState = useSyncExternalStore(
    importConflicts?.subscribe ?? noSubscription,
    () => importConflicts?.current() ?? null,
    () => importConflicts?.current() ?? null,
  );
  const opened = props.pipeline ?? listed.opened?.pipeline ?? null;
  // The files of the opened pipeline's custom-code blocks: one controller
  // per opened entry, so another entry starts with none read.
  const openedEntry = listed.opened;
  const sources = useMemo(
    () =>
      props.sources ??
      (openedEntry === null
        ? null
        : createSourcesController(client, openedEntry.location)),
    [props.sources, openedEntry, client],
  );
  useEffect(() => {
    sources?.setOnline(connectedNow);
  }, [sources, connectedNow]);
  // The code view's tree and tabs (#15): one per opened entry, like the
  // sources, and gone with it. Opening a tab reads through the sources
  // controller above, so the tab and the node naming the path share one
  // buffer; discarding a closed tab's typed code reloads that buffer.
  const codeTree = useMemo(
    () =>
      props.codeTree ??
      (openedEntry === null || sources === null
        ? null
        : createCodeTreeController(
            client,
            openedEntry.location,
            (path) => {
              sources.load([path]);
            },
            (path) => {
              sources.reload(path);
            },
          )),
    [props.codeTree, openedEntry, client, sources],
  );
  useEffect(() => {
    codeTree?.setOnline(connectedNow);
  }, [codeTree, connectedNow]);
  // Which of the graph area's two views is shown, and whether the code view
  // has been opened for this pipeline yet. Once opened it stays mounted
  // (hidden behind the graph), so its Monaco editors keep their state. The
  // pair belongs to the opened entry, like the edits below, so another
  // pipeline starts on the graph with none opened.
  const [viewState, setViewState] = useState<{
    entry: typeof openedEntry;
    view: 'graph' | 'code';
    opened: boolean;
  } | null>(null);
  const area =
    viewState?.entry === openedEntry
      ? viewState
      : { entry: openedEntry, view: 'graph' as const, opened: false };
  const areaView = area.view;
  const codeOpened = area.opened;
  const setAreaView = (view: 'graph' | 'code') => {
    setViewState({
      entry: openedEntry,
      view,
      opened: area.opened || view === 'code',
    });
  };
  const showCodeView = () => {
    setViewState({ entry: openedEntry, view: 'code', opened: true });
  };
  // Opens a pipeline file in its code view tab, as a custom-code node's
  // "Open in code view" does; the conflict page's file buttons use it too.
  const openInCodeView = (path: string) => {
    if (codeTree?.openTab(path) === true) showCodeView();
  };
  const unsavedCode = useSyncExternalStore(
    sources?.subscribe ?? noSubscription,
    () => sources?.current().unsaved ?? noPaths,
    () => sources?.current().unsaved ?? noPaths,
  );
  const confirmQuestion = props.confirm;
  const ask = useMemo(
    () => confirmQuestion ?? ((question: string) => window.confirm(question)),
    [confirmQuestion],
  );
  // The conflicts between the opened pipeline's source files and the graph
  // the agent holds for this session (#44): one controller per opened
  // entry, like the generated files below, read when it is drawn. Made
  // before the review, whose refused apply hands it its report.
  const conflicts = useMemo(
    () =>
      props.conflicts ??
      (openedEntry === null
        ? null
        : createConflictsController(client, openedEntry.location)),
    [props.conflicts, openedEntry, client],
  );
  useEffect(() => {
    conflicts?.setOnline(connectedNow);
  }, [conflicts, connectedNow]);
  const conflictsState = useSyncExternalStore(
    conflicts?.subscribe ?? noSubscription,
    () => conflicts?.current() ?? null,
    () => conflicts?.current() ?? null,
  );
  // The review reaches it through a ref, so a new conflicts controller does
  // not rebuild the review.
  const conflictsRef = useRef(conflicts);
  conflictsRef.current = conflicts;
  // A save the conflict gate refused shows its report. The report object
  // marks one refusal: the controller takes the same object once, so a
  // second run of this effect is nothing.
  const saveFailure = listed.saveFailure;
  useEffect(() => {
    if (saveFailure?.kind === 'conflict') {
      conflicts?.refusedBy('save', saveFailure.report);
    }
  }, [conflicts, saveFailure]);
  // After an apply or restore wrote these paths, every buffer held for one
  // is read again, so no editor shows the text from before as read. Typed
  // code in one is dropped only after asking; a buffer kept is then saved
  // against a hash the file no longer has, which the save reports. The
  // tracked source files changed too, so the conflicts are checked again.
  const rereadWritten = useRef((paths: readonly string[]) => {
    void paths;
  });
  rereadWritten.current = (paths) => {
    conflicts?.load();
    if (sources === null) return;
    const held = paths.filter(
      (path) => sources.current().buffers[path] !== undefined,
    );
    const unsaved = held.filter((path) =>
      sources.current().unsaved.includes(path),
    );
    const dropTyped = unsaved.length === 0 || ask(discardQuestion(unsaved));
    for (const path of held) {
      if (dropTyped || !unsaved.includes(path)) sources.reload(path);
    }
  };
  // The staged changes of the opened pipeline (#43): one review per opened
  // entry, read when it is drawn and after every action.
  const review = useMemo(
    () =>
      props.review ??
      (openedEntry === null
        ? null
        : createReviewController(
            client,
            openedEntry.location,
            (paths) => {
              rereadWritten.current(paths);
            },
            (report) => {
              conflictsRef.current?.refusedBy('apply', report);
            },
          )),
    [props.review, openedEntry, client],
  );
  useEffect(() => {
    review?.setOnline(connectedNow);
  }, [review, connectedNow]);
  const reviewState = useSyncExternalStore(
    review?.subscribe ?? noSubscription,
    () => review?.current() ?? null,
    () => review?.current() ?? null,
  );
  // The generated-file conflicts of the opened pipeline (#70): one
  // controller per opened entry, read when it is drawn and after a resolve.
  const generated = useMemo(
    () =>
      props.generated ??
      (openedEntry === null
        ? null
        : createGeneratedController(client, openedEntry.location)),
    [props.generated, openedEntry, client],
  );
  useEffect(() => {
    generated?.setOnline(connectedNow);
  }, [generated, connectedNow]);
  const generatedState = useSyncExternalStore(
    generated?.subscribe ?? noSubscription,
    () => generated?.current() ?? null,
    () => generated?.current() ?? null,
  );
  // The deploy of the opened pipeline (#32, slice 2): one controller
  // per opened entry, like review/generated, registered on the monitor
  // (the channel's only socket owner) for that pipeline's id, and
  // disposed — unregistered and unsubscribed — when it is replaced.
  const monitor = props.monitor ?? null;
  const deploy = useMemo(
    () =>
      props.deploy ??
      (openedEntry === null || monitor === null
        ? null
        : createDeployController(
            client,
            openedEntry.location,
            monitor,
            openedEntry.pipeline.id,
          )),
    [props.deploy, openedEntry, monitor, client],
  );
  useEffect(() => {
    deploy?.setOnline(connectedNow);
  }, [deploy, connectedNow]);
  useEffect(
    () => () => {
      deploy?.dispose();
    },
    [deploy],
  );
  const deployState = useSyncExternalStore(
    deploy?.subscribe ?? noSubscription,
    () => deploy?.current() ?? null,
    () => deploy?.current() ?? null,
  );
  // The container log (#34, slice 2): one controller per location and
  // pipeline id (`logsKey`), not per opened entry, so a Save of the pipeline
  // keeps the log. Active only while the deploy panel is open, and none
  // without a monitor.
  const [logsRoot, logsDirectory, logsId] = logsKey(openedEntry);
  const logs = useMemo(
    () =>
      props.logs !== undefined
        ? props.logs
        : monitor === null || logsRoot === undefined || logsId === undefined
          ? null
          : createLogsController(
              client,
              logsDirectory === undefined
                ? { root: logsRoot }
                : { root: logsRoot, directory: logsDirectory },
              monitor,
              logsId,
            ),
    [props.logs, client, monitor, logsRoot, logsDirectory, logsId],
  );
  useEffect(() => {
    logs?.setOnline(connectedNow);
  }, [logs, connectedNow]);
  useEffect(() => {
    logs?.setShown(deployState?.open ?? false);
  }, [logs, deployState?.open]);
  useEffect(() => () => logs?.dispose(), [logs]);
  const logsState = useSyncExternalStore(
    logs?.subscribe ?? noSubscription,
    () => logs?.current() ?? null,
    () => logs?.current() ?? null,
  );
  // The runtime status (#35): one controller per session over the
  // monitor, holding the channel subscription of each pipeline shown. A
  // Save replaces the opened entry with equal targets, which sends
  // nothing.
  const [ownStatuses] = useState(() =>
    props.statuses === undefined && monitor !== null
      ? createStatusController(client, monitor)
      : null,
  );
  const statuses = props.statuses ?? ownStatuses;
  useEffect(() => {
    statuses?.setOnline(connectedNow);
  }, [statuses, connectedNow]);
  const statusViews = useSyncExternalStore(
    statuses?.subscribe ?? noSubscription,
    () => statuses?.current() ?? noViews,
    () => statuses?.current() ?? noViews,
  );
  const listedList = listed.list;
  const listShown = showsList({
    screen,
    importing: importState.flow !== null || importState.imported !== null,
    openFailure: listed.openFailure !== null,
    fixture: props.pipeline != null,
  });
  const targets = useMemo(
    () => statusTargets(openedEntry, listedList, listShown),
    [openedEntry, listedList, listShown],
  );
  useEffect(() => {
    statuses?.setTargets(targets);
  }, [statuses, targets]);
  const openedStatus =
    statuses === null || openedEntry === null || props.pipeline != null
      ? null
      : (statusViews.get(
          statusKey(openedEntry.location, openedEntry.pipeline.id),
        ) ?? checking);
  // The sampled messages of the opened pipeline (#31): one controller per
  // opened entry, its form filled from the pipeline's source. It sends only
  // when the person asks with Sample.
  const samples = useMemo(
    () =>
      props.samples ??
      (openedEntry === null
        ? null
        : createSampleController(client, {
            connection: openedEntry.pipeline.source.connection ?? '',
            topic: openedEntry.pipeline.source.topic,
          })),
    [props.samples, openedEntry, client],
  );
  useEffect(() => {
    samples?.setOnline(connectedNow);
  }, [samples, connectedNow]);
  const sampleState = useSyncExternalStore(
    samples?.subscribe ?? noSubscription,
    () => samples?.current() ?? null,
    () => samples?.current() ?? null,
  );
  // The saved message sets (#28): one controller per location, not per opened
  // entry like the ones above. A Save of the pipeline replaces the entry, and
  // with it they would drop a set typed and not yet saved; its root and
  // directory stay the same strings (messagesKey). Going back to the list
  // drops it, after asking.
  const [messagesRoot, messagesDirectory] = messagesKey(openedEntry);
  const messages = useMemo(
    () =>
      props.messages ??
      (messagesRoot === undefined
        ? null
        : createMessagesController(
            client,
            messagesDirectory === undefined
              ? { root: messagesRoot }
              : { root: messagesRoot, directory: messagesDirectory },
          )),
    [props.messages, client, messagesRoot, messagesDirectory],
  );
  useEffect(() => {
    messages?.setOnline(connectedNow);
  }, [messages, connectedNow]);
  const messagesState = useSyncExternalStore(
    messages?.subscribe ?? noSubscription,
    () => messages?.current() ?? null,
    () => messages?.current() ?? null,
  );
  // The replay inspector (#30): one controller per opened entry, as the
  // sampled messages' is, so a Save of the pipeline closes it and its result
  // goes with the pipeline.yaml it was run from. Only its Run sends a replay.
  const replay = useMemo(
    () =>
      props.replay ??
      (openedEntry === null
        ? null
        : createReplayController(
            createReplayAgent(client, openedEntry.location),
          )),
    [props.replay, openedEntry, client],
  );
  useEffect(() => {
    replay?.setOnline(connectedNow);
  }, [replay, connectedNow]);
  const replayState = useSyncExternalStore(
    replay?.subscribe ?? noSubscription,
    () => replay?.current() ?? null,
    () => replay?.current() ?? null,
  );
  // A set just saved in the message editor can be chosen at once: the list
  // of sets is read again whenever the editor's list changes. A closed
  // section sends nothing.
  const messagesList = messagesState?.list;
  useEffect(() => {
    replay?.readSets();
  }, [replay, messagesList]);
  const stagedFiles = reviewState?.review?.files;
  const stagedPaths = useMemo(
    () => stagedFiles?.map((file) => file.path) ?? noPaths,
    [stagedFiles],
  );
  // The pipeline as edited, the selected node, why the last edit was refused
  // and the Kafka forms' unsaved input, owned here so the side panel can read
  // them. They belong to the pipeline they were made in, so another pipeline
  // starts as it was handed in, unselected.
  const [edits, setEdits] = useState<{
    opened: Pipeline;
    pipeline: Pipeline;
    node: string | null;
    notice: string | null;
    drafts: Drafts;
  } | null>(null);
  const current =
    edits !== null && edits.opened === opened
      ? edits
      : opened === null
        ? null
        : { opened, pipeline: opened, node: null, notice: null, drafts: {} };
  const pipeline = current?.pipeline ?? null;
  const selected = current?.node ?? null;
  useEffect(() => {
    if (sources !== null && pipeline !== null) {
      sources.load(sourcePaths(pipeline));
    }
  }, [sources, pipeline]);
  // The paths a step names are the code view's other openable files (#15),
  // besides the ones its listings hold.
  useEffect(() => {
    if (codeTree !== null && pipeline !== null) {
      codeTree.setStepPaths(sourcePaths(pipeline));
    }
  }, [codeTree, pipeline]);
  const onSelect = (node: string | null) => {
    if (current !== null) setEdits({ ...current, node });
  };
  const onEdit = (result: EditResult) => {
    if (current === null) return;
    if (!result.ok) {
      setEdits({ ...current, notice: result.reason });
      return;
    }
    // A file no step names any more is dropped with its buffer, after
    // asking when it holds unsaved code; nothing is deleted on disk.
    if (sources !== null) {
      const dropped = droppedPaths(current.pipeline, result.pipeline);
      const lost = unsavedDroppedBy(
        current.pipeline,
        result.pipeline,
        unsavedCode,
      );
      if (lost.length > 0 && !ask(discardQuestion(lost))) return;
      if (dropped.length > 0) sources.forget(dropped);
    }
    // A new step is selected; a deleted one no longer can be.
    const node =
      result.stepId !== undefined
        ? `step:${result.stepId}`
        : blockForNode(result.pipeline, current.node) === null
          ? null
          : current.node;
    setEdits({
      ...current,
      pipeline: result.pipeline,
      node,
      notice: null,
      drafts: keptDrafts(result.pipeline, current.drafts),
    });
  };
  const onDraft = (role: KafkaRole, draft: KafkaDraft | null) => {
    if (current === null) return;
    const drafts =
      draft === null
        ? withoutDraft(current.drafts, role)
        : { ...current.drafts, [role]: draft };
    setEdits({ ...current, drafts });
  };
  const onSave = (draft: KafkaDraft) => {
    if (current === null) return;
    // The same validated path as every graph edit. Refused, what was typed
    // stays as it was, with the reason; saved, the form matches the pipeline.
    const result = saveDraft(current.pipeline, draft);
    if (!result.ok) {
      setEdits({ ...current, notice: result.reason });
      return;
    }
    setEdits({
      ...current,
      pipeline: result.pipeline,
      notice: null,
      drafts: withoutDraft(current.drafts, draft.role),
    });
  };
  const onStepDraft = (id: string, draft: StepDraft | null) => {
    if (current === null) return;
    const drafts =
      draft === null
        ? withoutDraft(current.drafts, stepNode(id))
        : { ...current.drafts, [stepNode(id)]: draft };
    setEdits({ ...current, drafts });
  };
  const onStepSave = (draft: StepDraft) => {
    if (current === null) return;
    const result = saveStepDraft(current.pipeline, draft);
    if (!result.ok) {
      setEdits({ ...current, notice: result.reason });
      return;
    }
    setEdits({
      ...current,
      pipeline: result.pipeline,
      notice: null,
      drafts: withoutDraft(current.drafts, stepNode(draft.id)),
    });
  };
  // The Kafka block the selection is, if it is one.
  const kafkaRole: KafkaRole | null =
    selected === 'source' || selected === 'destination' ? selected : null;
  // Whenever a Kafka form or the sampled messages section is shown, and
  // whenever the connection screen has read its list again (after each
  // change it makes), the select offers the names as they are now.
  const kafkaFormShown = kafkaRole !== null && current !== null;
  const sampleShown = sampleState?.open === true;
  const connectionList = connectionsState.list;
  useEffect(() => {
    if (kafkaFormShown || sampleShown) namesController.refresh();
  }, [
    namesController,
    kafkaFormShown,
    sampleShown,
    kafkaRole,
    screen,
    connectionList,
  ]);
  const kafkaDraft = (role: KafkaRole): KafkaDraft | null => {
    const draft = current?.drafts[role];
    return draft !== undefined && 'role' in draft ? draft : null;
  };
  // The processing step the selection is, if it is one.
  const placed = pipeline === null ? null : blockForNode(pipeline, selected);
  const stepId =
    placed?.role === 'step' &&
    pipeline !== null &&
    stepFor(pipeline, placed.block.id) !== null
      ? placed.block.id
      : null;
  const stepDraft = (id: string): StepDraft | null => {
    const draft = current?.drafts[stepNode(id)];
    return draft !== undefined && 'type' in draft ? draft : null;
  };
  // Every other block with unsaved input, in pipeline order.
  const unsavedElsewhere =
    pipeline === null
      ? []
      : placedBlocks(pipeline)
          .map(nodeId)
          .filter(
            (node) => node !== selected && current?.drafts[node] !== undefined,
          );
  const description = describeConnection(state);
  const connected = state.status === 'connected';
  const language = pipeline?.language ?? 'python';
  const offline = connected ? null : description.label;
  const code = useMemo((): CodeSources | undefined => {
    if (sources === null) return undefined;
    return {
      subscribe: sources.subscribe,
      buffer: (path) => sources.current().buffers[path],
      language,
      offline,
      onChange: (path, text) => {
        sources.edit(path, text);
      },
      onSave: (path) => {
        sources.save(path);
      },
      onReload: (path) => {
        const unsaved = sources.current().unsaved.includes(path);
        if (unsaved && !ask(discardQuestion([path]))) return;
        sources.reload(path);
      },
      stagedPaths,
      ...(review === null
        ? {}
        : {
            onReview: () => {
              review.show();
            },
          }),
      ...(codeTree === null || listed.opened === null
        ? {}
        : {
            onOpenInCodeView: openInCodeView,
          }),
    };
  }, [
    sources,
    language,
    offline,
    ask,
    stagedPaths,
    review,
    codeTree,
    listed.opened,
  ]);
  // The custom-code blocks whose file holds unsaved code, as the side panel
  // lists them beside the forms.
  const unsavedCodeNodes =
    pipeline === null
      ? []
      : stepsNaming(pipeline, unsavedCode).filter((node) => node !== selected);
  // The same element for the same view, so the nodes redraw only when the
  // status or the connection changes.
  const statusBadge = useMemo(
    () =>
      openedStatus === null ? null : (
        <StatusBadge view={openedStatus} offline={offline} />
      ),
    [openedStatus, offline],
  );
  // What the last run found, by node id (#36), placed on the pipeline as
  // edited; none when there is nothing to mark.
  const lastFindings = deployState?.report?.findings ?? null;
  const findingsByNode = useMemo(() => {
    if (pipeline === null || lastFindings === null) return null;
    if (lastFindings.length === 0) return null;
    const marks = findingMarks(pipeline, lastFindings);
    return marks.size === 0 ? null : marks;
  }, [pipeline, lastFindings]);
  const statusLine =
    openedStatus === null ? null : (
      <StatusLine view={openedStatus} offline={offline} />
    );
  const graph =
    pipeline === null ? null : (
      <PipelineGraph
        key={
          listed.opened === null
            ? pipeline.id
            : `${listed.opened.location.root}\u0000${listed.opened.location.directory ?? ''}`
        }
        pipeline={pipeline}
        selected={selected}
        onSelect={onSelect}
        onEdit={onEdit}
        {...(code === undefined ? {} : { code })}
        {...(statusBadge === null ? {} : { status: statusBadge })}
        {...(findingsByNode === null ? {} : { findings: findingsByNode })}
      />
    );
  // How many files are staged and how many snapshots there are, with the
  // control that opens the review (review/StagedSummary.tsx), the same
  // summary an import shows.
  const stagedSummary =
    review === null ? null : (
      <StagedSummary
        review={reviewState?.review ?? null}
        onShow={() => {
          review.show();
        }}
      />
    );
  // Save (#78): writes the pipeline as it is here into its pipeline.yaml,
  // with whether there is anything to save. Shown while disconnected too,
  // with Save disabled and the connection state as the reason, as the code
  // editor's Save is (#14).
  const saveControls =
    listed.opened === null || pipeline === null ? null : (
      <SaveControls
        state={listed}
        actions={pipelines}
        pipeline={pipeline}
        offline={offline}
      />
    );
  // Whether git tracks the opened pipeline's .env (#73): a warning when it
  // does, one sentence when the agent could not tell, nothing otherwise.
  const envNotice =
    listed.opened === null ? null : (
      <EnvTrackingNotice tracking={listed.opened.envTracking} />
    );
  const reviewPanel =
    review === null || reviewState === null || !reviewState.open ? null : (
      <ReviewPanel
        state={reviewState}
        actions={review}
        offline={offline}
        confirm={ask}
      />
    );
  // The generated-file conflicts (#70), beside the staged summary: shown
  // when a preview has conflicts or the last read failed (generatedEntry),
  // hidden before a read answers and when clean. The summary sits above
  // the graph/code switch, so it is reachable from either view; the code
  // tree itself gets no second entry point.
  const genEntry = generatedEntry(
    generatedState?.preview ?? null,
    generatedState?.readFailure ?? null,
  );
  const generatedSummary =
    generated === null || !genEntry.shown ? null : (
      <div className="generated-summary" role="status">
        {genEntry.conflicts === 0 ? null : (
          <span>{generatedWords.conflicts(genEntry.conflicts)}</span>
        )}
        {genEntry.conflicts > 0 ||
        generatedState?.readFailure == null ? null : (
          <span>{generatedErrorSentence(generatedState.readFailure)}</span>
        )}{' '}
        <button
          type="button"
          onClick={() => {
            generated.show();
          }}
        >
          {genEntry.label}
        </button>
      </div>
    );
  // The conflict page (#44), beside the generated summary
  // (conflicts/ConflictsSummary.tsx), the same summary an import shows.
  const conflictsSummary =
    conflicts === null ? null : (
      <ConflictsSummary
        report={conflictsState?.report ?? null}
        readFailure={conflictsState?.readFailure ?? null}
        onShow={() => {
          conflicts.show();
        }}
      />
    );
  const conflictsPanel =
    conflicts === null ||
    conflictsState === null ||
    !conflictsState.open ? null : (
      <ConflictsPanel
        state={conflictsState}
        actions={conflicts}
        offline={offline}
        confirm={ask}
        stagedPaths={stagedPaths}
        onOpenFile={openInCodeView}
      />
    );
  const generatedPanel =
    generated === null ||
    generatedState === null ||
    !generatedState.open ? null : (
      <GeneratedPanel
        state={generatedState}
        actions={generated}
        offline={offline}
        confirm={ask}
      />
    );
  // The deploy entry (#32, slice 2), beside the staged and generated
  // summaries: shown for an opened pipeline (never a fixture, which has
  // no deploy controller). While an operation runs it says which step and
  // its button opens the panel; otherwise its button is Deploy itself.
  // Stop and Recreate (#33) are only in the panel.
  const deploySummary =
    deploy === null || deployState === null ? null : (
      <div className="deploy-summary" role="status">
        {deployState.running && deployState.currentStep !== null ? (
          <span>{deployWords.running(deployState.currentStep)}</span>
        ) : null}
        {/* What the last run found, also when the panel is closed (#36). */}
        {!deployState.running &&
        deployState.report !== null &&
        deployState.report.findings.length > 0 ? (
          <span>
            {lastRunFindings(findingCounts(deployState.report.findings))}
          </span>
        ) : null}{' '}
        {deployState.running ? (
          <button
            type="button"
            onClick={() => {
              deploy.show();
            }}
          >
            {deployWords.show}
          </button>
        ) : (
          <button
            type="button"
            disabled={offline !== null}
            onClick={() => {
              deploy.deploy();
            }}
          >
            {deployWords.deploy}
          </button>
        )}{' '}
        {deployState.open ? null : (
          <button
            type="button"
            onClick={() => {
              deploy.show();
            }}
          >
            {logWords.button}
          </button>
        )}
      </div>
    );
  const deployPanel =
    deploy === null || deployState === null || !deployState.open ? null : (
      <DeployPanel
        state={deployState}
        actions={deploy}
        offline={offline}
        status={openedStatus}
        confirm={ask}
        pipeline={pipeline}
        savedMode={listed.saved?.runtimeConfiguration.networkMode ?? null}
        onEdit={onEdit}
        onSelectBlock={(node) => {
          // The selection is shown on the graph, so the code view gives way.
          onSelect(node);
          setAreaView('graph');
        }}
      >
        {logs !== null && logsState !== null ? (
          <LogSection state={logsState} actions={logs} offline={offline} />
        ) : null}
      </DeployPanel>
    );
  // The sampled messages entry (#31): one button that opens the section in
  // the bottom panel; hidden with no controller and while it is open.
  const sampleSummary =
    samples === null || sampleState === null || sampleState.open ? null : (
      <div className="sample-summary">
        <button
          type="button"
          onClick={() => {
            samples.show();
          }}
        >
          {metadataWords.show}
        </button>
      </div>
    );
  // The message editor's entry (#28), as the sampled messages' is.
  const messagesSummary =
    messages === null || messagesState === null || messagesState.open ? null : (
      <div className="messages-summary">
        <button
          type="button"
          onClick={() => {
            messages.show();
          }}
        >
          {messagesWords.show}
        </button>
      </div>
    );
  // The replay inspector's entry (#30), as the message editor's is. It is
  // shown with or without a result, because Run is inside the section.
  const replaySummary =
    replay === null || replayState === null || replayState.open ? null : (
      <div className="replay-summary">
        <button
          type="button"
          onClick={() => {
            replay.show();
          }}
        >
          {replayControlWords.show}
        </button>
      </div>
    );
  // The graph/code switch (#15): only for a pipeline opened from disk, never
  // for a fixture, which has neither an entry nor a sources controller here.
  // The code view, once opened, stays mounted in its own wrapper below and
  // the graph in its, so switching only toggles `hidden` and neither side's
  // editors lose their state. Monaco itself loads when a tab first mounts.
  const viewSwitch =
    listed.opened === null || codeTree === null || sources === null ? null : (
      <div
        className="pipeline-view-switch"
        role="group"
        aria-label="Pipeline view"
      >
        <button
          type="button"
          aria-pressed={areaView === 'graph'}
          onClick={() => {
            setAreaView('graph');
          }}
        >
          Graph
        </button>
        <button
          type="button"
          aria-pressed={areaView === 'code'}
          onClick={showCodeView}
        >
          Code
        </button>
      </div>
    );
  const codeViewElement =
    codeTree === null || sources === null ? null : (
      <CodeView
        key={`${listed.opened?.location.root ?? ''}\u0000${listed.opened?.location.directory ?? ''}`}
        tree={codeTree}
        sources={sources}
        offline={offline}
        confirmDiscard={(path) => ask(discardQuestion([path]))}
        visible={areaView === 'code'}
      />
    );
  const graphOrCode = (
    <>
      <div hidden={areaView !== 'graph'}>{graph}</div>
      {codeOpened && codeViewElement !== null ? (
        <div hidden={areaView !== 'code'}>{codeViewElement}</div>
      ) : null}
    </>
  );
  // A drawn import's staged changes and conflicts (#97), above its graph in
  // both shell branches: the summaries, and the panels when open. Nothing of
  // a pipeline's: no save, deploy, generated files, code view, messages or
  // replay. The conflicts panel opens no file, and gives no advice about a
  // staged change after Keep the source, because a resolve in an import
  // stages a new text itself.
  const importSummaries =
    importReview === null || importConflicts === null ? null : (
      <>
        <StagedSummary
          review={importReviewState?.review ?? null}
          onShow={() => {
            importReview.show();
          }}
        />
        <ConflictsSummary
          report={importConflictsState?.report ?? null}
          readFailure={importConflictsState?.readFailure ?? null}
          onShow={() => {
            importConflicts.show();
          }}
        />
      </>
    );
  const importPanels = (
    <>
      {importConflicts === null ||
      importConflictsState === null ||
      !importConflictsState.open ? null : (
        <ConflictsPanel
          state={importConflictsState}
          actions={importConflicts}
          offline={offline}
          confirm={ask}
        />
      )}
      {importReview === null ||
      importReviewState === null ||
      !importReviewState.open ? null : (
        <ReviewPanel
          state={importReviewState}
          actions={importReview}
          offline={offline}
          confirm={ask}
        />
      )}
    </>
  );
  const notice = (
    <section
      className="connection-notice"
      data-tone={description.tone}
      data-state={state.status}
      role="alert"
    >
      <h1>{description.label}</h1>
      <p>{description.detail}</p>
    </section>
  );
  return (
    <div className="shell">
      <header className="status-bar">
        <span className="product">kpv</span>
        <span
          className="connection"
          data-tone={description.tone}
          role="status"
          aria-live="polite"
        >
          {description.label}
        </span>
        <button
          type="button"
          className="to-connections"
          aria-pressed={screen === 'connections'}
          onClick={() => {
            setScreen(screen === 'connections' ? 'pipelines' : 'connections');
            if (screen !== 'connections') connectionsController.refresh();
          }}
        >
          Kafka connections
        </button>
      </header>
      <main className="graph-area" aria-label="Graph area">
        {connected && screen === 'connections' ? (
          <ConnectionsView
            state={connectionsState}
            actions={connectionsController}
            onClose={() => {
              setScreen('pipelines');
            }}
          />
        ) : connected &&
          importState.imported !== null &&
          importEditing !== null &&
          importEditingState !== null ? (
          <ImportedView
            imported={importState.imported}
            actions={imports}
            editing={importEditingState}
            editActions={importEditing}
            offline={offline}
            summaries={importSummaries}
            panels={importPanels}
          />
        ) : connected && importState.flow !== null ? (
          <ImportFlowView state={importState} actions={imports} />
        ) : connected && pipeline !== null ? (
          <>
            {listed.opened === null ? null : (
              <button
                type="button"
                className="back-to-pipelines"
                onClick={() => {
                  const question = leaveQuestion(
                    unsavedEdits(listed, pipeline),
                    unsavedCode,
                    messagesState !== null && messagesUnsaved(messagesState),
                  );
                  if (question !== null && !ask(question)) return;
                  pipelines.close();
                }}
              >
                Back to the pipelines
              </button>
            )}
            {saveControls}
            {envNotice}
            {stagedSummary}
            {generatedSummary}
            {conflictsSummary}
            {deploySummary}
            {statusLine}
            {sampleSummary}
            {messagesSummary}
            {replaySummary}
            {conflictsPanel}
            {reviewPanel}
            {generatedPanel}
            {deployPanel}
            {viewSwitch}
            {graphOrCode}
          </>
        ) : connected && listed.openFailure !== null ? (
          <OpenFailureView state={listed} actions={pipelines} />
        ) : connected ? (
          <PipelinesView
            state={listed}
            actions={pipelines}
            imports={{ state: importState, actions: imports }}
            {...(statuses === null ? {} : { statuses: statusViews })}
          />
        ) : importState.imported !== null &&
          importEditing !== null &&
          importEditingState !== null ? (
          // A drawn import stays drawn while disconnected, below the words
          // saying why, as an opened pipeline does. Its edits are staged by
          // the agent as they are made, so nothing on it is lost; its
          // controls are disabled with the connection state as the reason.
          <>
            {notice}
            <ImportedView
              imported={importState.imported}
              actions={imports}
              editing={importEditingState}
              editActions={importEditing}
              offline={offline}
              summaries={importSummaries}
              panels={importPanels}
            />
          </>
        ) : graph !== null && listed.opened !== null ? (
          <>
            {notice}
            {saveControls}
            {envNotice}
            {stagedSummary}
            {generatedSummary}
            {conflictsSummary}
            {deploySummary}
            {statusLine}
            {sampleSummary}
            {messagesSummary}
            {replaySummary}
            {conflictsPanel}
            {reviewPanel}
            {generatedPanel}
            {deployPanel}
            {viewSwitch}
            {graphOrCode}
          </>
        ) : (
          notice
        )}
      </main>
      <aside className="side-panel" aria-label="Side panel">
        {pipeline === null ? null : (
          <>
            <SelectionSummary pipeline={pipeline} selected={selected} />
            {current === null || current.notice === null ? null : (
              <p className="edit-notice" role="status">
                {current.notice}
              </p>
            )}
            {connected ? (
              <EditControls
                pipeline={pipeline}
                selected={selected}
                onEdit={onEdit}
              />
            ) : null}
            {connected && kafkaRole !== null && current !== null ? (
              <KafkaBlockForm
                key={kafkaRole}
                pipeline={pipeline}
                role={kafkaRole}
                draft={kafkaDraft(kafkaRole)}
                onDraft={onDraft}
                onSave={onSave}
                connections={namesState}
                onReloadConnections={() => {
                  namesController.refresh();
                }}
              />
            ) : null}
            {connected && stepId !== null && current !== null ? (
              <StepBlockForm
                key={stepNode(stepId)}
                pipeline={pipeline}
                stepId={stepId}
                draft={stepDraft(stepId)}
                onDraft={onStepDraft}
                onSave={onStepSave}
              />
            ) : null}
            <UnsavedElsewhere
              pipeline={pipeline}
              nodes={unsavedElsewhere}
              codeNodes={unsavedCodeNodes}
              onShow={onSelect}
            />
          </>
        )}
        <h2 id={pickerAnchor}>Project directory</h2>
        <DirectoryPicker client={client} connection={state} />
      </aside>
      <footer className="bottom-panel" aria-label="Bottom panel">
        <span>Agent: {description.label}</span>
        {description.detail === '' ? null : (
          <span className="muted"> {description.detail}</span>
        )}
        {samples === null ||
        sampleState === null ||
        !sampleState.open ? null : (
          <SampledMessages
            state={sampleState}
            actions={samples}
            names={namesState}
            offline={offline}
            {...(messages === null
              ? {}
              : {
                  onUse: (message: SampledMessage) => {
                    messages.paste(message);
                  },
                })}
          />
        )}
        {messages === null ||
        messagesState === null ||
        !messagesState.open ? null : (
          <MessagesPanel
            state={messagesState}
            actions={messages}
            offline={offline}
            confirm={ask}
          />
        )}
        {replay === null || replayState === null || !replayState.open ? null : (
          <InspectorPanel
            state={replayState}
            actions={replay}
            offline={offline}
          />
        )}
      </footer>
    </div>
  );
}
