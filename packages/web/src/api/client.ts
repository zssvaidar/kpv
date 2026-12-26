// The one typed client for the agent. Every call the page makes to the agent
// goes through here: ESLint refuses `fetch` and `WebSocket` anywhere else in
// this package.
//
// The token is given to `createAgentClient` once, held in its closure, and put
// on every request by the one function that sends anything. No method takes
// headers, a URL or an init object, and nothing that sends a request is
// exported, so there is no call site that could leave the token off.
//
// What an answer means
//
// The agent answers every failed check -- missing token, wrong token,
// disallowed origin -- with one uniform `404` and a fixed body, never `401`
// or `403` (#4). So the client tells "refusing us" from "not there" by the
// only thing that differs: whether a response arrived at all.
//
//   - a response: the agent is there. A `404` that is not the endpoint's own
//     typed error is a rejection, which the page shows as an authentication
//     problem.
//   - no response, the request itself failing: the agent is not there. In
//     development the proxy keeps this true by dropping the connection rather
//     than answering for an agent that is gone.
//
// A known consequence, not a bug to chase: the rejection is deliberately the
// same answer the agent gives a path it never served, so a request to a route
// this agent does not have -- a typo, or a route newer than the agent -- is
// reported here as an authentication problem too. The agent's design is that
// nothing can tell the two apart without already being authorized, and this
// client does not try: it keys on the status and on the endpoint's own error
// shape, never on the wording of either 404's body.

import type {
  AuthorizedRoot,
  ConflictError,
  ConflictReport,
  ConflictResolveRequest,
  ConflictResolved,
  Connection,
  ConnectionDelete,
  ConnectionList,
  ConnectionNameList,
  ConnectionSummary,
  ConnectionUpdate,
  ConnectionsError,
  CreatePipelineRequest,
  DeployError,
  DeployLogs,
  DeployReport,
  DeployRequest,
  DeployStatus,
  DirectoryError,
  DirectoryListing,
  GeneratedError,
  GeneratedPreview,
  GeneratedReport,
  GeneratedResolveRequest,
  ImportAnswer,
  ImportDetection,
  ImportEditError,
  ImportEditRequest,
  ImportError,
  ImportGraph,
  ImportRequest,
  ImportableList,
  MessagesError,
  MessagesList,
  MessagesSet,
  MessagesSetDeleteRequest,
  MessagesSetWriteRequest,
  MessagesWritten,
  Pipeline,
  PipelineDocument,
  PipelineList,
  PipelineLocation,
  PipelineSaved,
  PipelinesError,
  ProbeRequest,
  ProbeResult,
  ReplayError,
  ReplayRequest,
  ReplayResult,
  RootList,
  RootsError,
  SampleError,
  SampleRequest,
  SampleResult,
  SavePipelineRequest,
  SourceError,
  SourceFile,
  SourceFiles,
  SourceFilesError,
  SourceWriteRequest,
  SourceWritten,
  WorkcopyDiscarded,
  WorkcopyError,
  WorkcopyList,
  WorkcopyReport,
  WorkcopyReview,
  WorkcopyRevisionRequest,
  WorkcopySnapshotRemoved,
  WorkcopySnapshotRequest,
} from '@kpv/schema';
import {
  authorizedRootSchema,
  conflictErrorSchema,
  conflictReportSchema,
  conflictResolvedSchema,
  connectionListSchema,
  connectionNameListSchema,
  connectionSummarySchema,
  connectionsErrorSchema,
  deployErrorSchema,
  deployLogsSchema,
  deployReportSchema,
  deployStatusSchema,
  directoryErrorSchema,
  directoryListingSchema,
  generatedErrorSchema,
  generatedPreviewSchema,
  generatedReportSchema,
  importAnswerSchema,
  importDetectionSchema,
  importEditErrorSchema,
  importErrorSchema,
  importGraphSchema,
  importableListSchema,
  messagesErrorSchema,
  messagesListSchema,
  messagesSetSchema,
  messagesWrittenSchema,
  pipelineDocumentSchema,
  pipelineListSchema,
  pipelineSavedSchema,
  pipelinesErrorSchema,
  probeResultSchema,
  replayErrorSchema,
  replayResultSchema,
  rootListSchema,
  rootsErrorSchema,
  sampleErrorSchema,
  sampleResultSchema,
  sourceErrorSchema,
  sourceFileSchema,
  sourceFilesErrorSchema,
  sourceFilesSchema,
  sourceWrittenSchema,
  workcopyDiscardedSchema,
  workcopyErrorSchema,
  workcopyListSchema,
  workcopyReportSchema,
  workcopyReviewSchema,
  workcopySnapshotRemovedSchema,
} from '@kpv/schema';

/**
 * What the client needs of a generated Zod schema: to parse an answer. The
 * schemas are @kpv/schema's, generated from schema/ like the types are; this
 * names only the part of them used, so the package needs no Zod of its own.
 */
interface Parser<T> {
  safeParse(
    value: unknown,
  ): { success: true; data: T } | { success: false; error: unknown };
}

/** What any call to the agent comes back as. */
export type AgentResult<T, E = never> =
  | { kind: 'ok'; value: T }
  /** An answer arrived and it was the uniform rejection: an auth problem. */
  | { kind: 'rejected' }
  /** No answer arrived at all: the agent is not there. */
  | { kind: 'unreachable' }
  /** The endpoint answered with its own typed error. */
  | { kind: 'error'; status: number; error: E }
  /** An answer arrived that is none of the above. */
  | { kind: 'failed'; status: number };

/** The rejection the agent answers every failed check with (#4). */
export const rejectionStatus = 404;

/** The query parameter a WebSocket handshake carries the token in. */
const tokenParameter = 'token';

/** What the client needs from the page, so a test can supply its own. */
export interface ClientEnvironment {
  /** The page's origin; requests go to its `/api`. */
  origin: string;
  fetch: typeof fetch;
  WebSocket: new (url: string) => WebSocket;
}

export interface DirectoryQuery {
  /** An absolute path; the agent's default is the home directory. */
  path?: string;
  /** How many entries at most, 1 to 1000. */
  limit?: number;
}

/**
 * Which source file to read: the pipeline's root and directory as the list
 * gave them, and the file's path inside the pipeline directory, the one
 * holding pipeline.yaml (a custom-code block's `customCode.path`).
 */
export interface SourceLocation extends PipelineLocation {
  path: string;
}

/**
 * Which directory inside a pipeline to list (#91): the pipeline's root and
 * directory as the list gave them, and a directory path inside the pipeline
 * directory, absent for the pipeline directory itself.
 */
export interface SourceFilesLocation extends PipelineLocation {
  path?: string;
}

/**
 * Which importable directory to detect in or import from (#96): the root as
 * the importable list gave it, and the directory inside it, absent when the
 * root itself is the directory. It is the same addressing the open route
 * takes.
 */
export type ImportLocation = PipelineLocation;

/**
 * One import (#96): the directory, and the entry point to parse — a path a
 * fresh detection of that same directory offers as a candidate. The agent
 * re-detects and refuses anything else, so nothing the page remembers from
 * an older detection is parsed.
 */
export interface ImportEntryPoint extends ImportLocation {
  entryPoint: string;
}

/**
 * A source file write (#87): the text, and exactly one of the hash the read
 * answered and `expectedAbsent` for a file that does not exist yet. The
 * generated `SourceWriteRequest` states that pairing only in words, so this
 * type holds it.
 */
export type SourceWrite = SourceLocation &
  Pick<SourceWriteRequest, 'text'> &
  (
    | { expectedSha256: string; expectedAbsent?: never }
    | { expectedAbsent: true; expectedSha256?: never }
  );

/**
 * A save of an opened pipeline (#78): the pipeline as the graph has it now,
 * and the hash the open, or the last save, answered. There is no
 * unconditional write, so the hash is not optional.
 */
export interface PipelineSave extends PipelineLocation {
  pipeline: Pipeline;
  expectedSha256: string;
}

/** Which saved message set (#28): the pipeline and the set's name. */
export interface MessageSetLocation extends PipelineLocation {
  name: string;
}

/**
 * A save of one message set (#28): the whole set, and exactly one of the
 * hash of the messages file it was read at and `expectedAbsent` for a
 * pipeline with no messages file yet. The hash is the file's, not the set's.
 * The generated `MessagesSetWriteRequest` states that pairing only in words,
 * so this type holds it.
 */
export type MessageSetWrite = MessageSetLocation &
  Pick<MessagesSetWriteRequest, 'messages'> &
  (
    | { expectedSha256: string; expectedAbsent?: never }
    | { expectedAbsent: true; expectedSha256?: never }
  );

/** A delete of one message set (#28), which always needs the file's hash. */
export interface MessageSetDelete extends MessageSetLocation {
  expectedSha256: string;
}

/**
 * A replay of one saved message set (#30): the pipeline and the set's name.
 * The page replays only saved sets: a saved message has no timestamp,
 * partition or offset, which the messages form of the request requires.
 */
export interface ReplaySetRequest extends PipelineLocation {
  setName: string;
}

/** Apply or discard (#43): the pipeline and the revision the review had. */
export interface WorkcopyRevision extends PipelineLocation {
  revision: string;
}

/** Restore or remove a snapshot (#43): the pipeline and the snapshot. */
export interface WorkcopySnapshot extends PipelineLocation {
  snapshot: string;
}

/** The agent's API, as the page sees it. */
export interface AgentClient {
  /**
   * Whether the agent is there and accepting us: `GET /api/health`, with the
   * body ignored. Its answer is not described in schema/, so nothing of it is
   * read beyond the status.
   */
  probe(): Promise<AgentResult<null>>;
  /** One page of a directory: `GET /api/directories` (#7). */
  listDirectories(
    query?: DirectoryQuery,
  ): Promise<AgentResult<DirectoryListing, DirectoryError>>;
  /** The authorized project roots: `GET /api/roots` (#63). */
  listRoots(): Promise<AgentResult<RootList, RootsError>>;
  /**
   * Authorizes a directory as a project root: `POST /api/roots` (#63). The
   * answer is the real path that was authorized.
   */
  authorizeRoot(path: string): Promise<AgentResult<AuthorizedRoot, RootsError>>;
  /**
   * Revokes a project root: `DELETE /api/roots` (#63). The answer is the set
   * of roots left. Nothing on disk is touched.
   */
  revokeRoot(path: string): Promise<AgentResult<RootList, RootsError>>;
  /**
   * Every pipeline under the authorized roots: `GET /api/pipelines` (#48),
   * read from disk again for every call.
   */
  listPipelines(): Promise<AgentResult<PipelineList, PipelinesError>>;
  /**
   * One pipeline, by its root and directory as the list gave them:
   * `GET /api/pipelines/open` (#48). The page never builds a path. The
   * answer's `pipeline` is a plain object; the caller parses it with the
   * pipeline schema before drawing it. Its `envTracking` says whether git
   * tracks the pipeline's root `.env` (#73), and the create answer carries
   * it too.
   */
  openPipeline(
    location: PipelineLocation,
  ): Promise<AgentResult<PipelineDocument, PipelinesError>>;
  /**
   * Creates a pipeline in a listed root: `POST /api/pipelines` (#48). The
   * answer is the new pipeline, opened.
   */
  createPipeline(
    request: CreatePipelineRequest,
  ): Promise<AgentResult<PipelineDocument, PipelinesError>>;
  /**
   * Writes an opened pipeline's edits back to its `pipeline.yaml`:
   * `PUT /api/pipelines` (#78). The answer is the hash of the bytes written,
   * which the next save sends. A `pipeline.yaml` that no longer has
   * `expectedSha256` is the `changed` error with the hash it has now, and
   * nothing is written; a pipeline the agent's schema check refuses is
   * `invalid` with its problems. Nothing of the pipeline comes back. While
   * a tracked source file does not parse the save is refused with the
   * `ConflictError` `conflict` and its report (#44): `isConflictRefusal`.
   */
  savePipeline(
    save: PipelineSave,
  ): Promise<AgentResult<PipelineSaved, PipelinesError | ConflictError>>;
  /**
   * One source file of a pipeline, its exact text and the SHA-256 of its
   * bytes: `GET /api/pipelines/source` (#87). The error's `error` is the
   * kind: `notFound`, `link`, `tooLarge`, `notText` and the rest.
   */
  readSource(
    location: SourceLocation,
  ): Promise<AgentResult<SourceFile, SourceError>>;
  /**
   * Writes a source file: `PUT /api/pipelines/source` (#87). The answer is
   * the new hash, which the next write sends. A file that no longer has
   * `expectedSha256` is the `changed` error with its current hash; one that
   * exists when `expectedAbsent` was sent is `exists`. Nothing is written
   * then.
   */
  writeSource(
    write: SourceWrite,
  ): Promise<AgentResult<SourceWritten, SourceError>>;
  /**
   * One directory inside a pipeline, its entries sorted by name with each
   * entry's kind and a file's size, and how many dot-led names were left
   * out: `GET /api/pipelines/files` (#91). `path` is absent for the
   * pipeline directory itself. The error's `error` is the kind:
   * `notDirectory` for a path that is a file, `notFound` for one that is
   * not there, and the rest.
   */
  listSourceFiles(
    location: SourceFilesLocation,
  ): Promise<AgentResult<SourceFiles, SourceFilesError>>;
  /**
   * The directories that may be imported: `GET /api/imports` (#96). Each
   * stored root with the directories in it holding no `pipeline.yaml` (the
   * root itself carries no `directory`); a directory holding one is a
   * listed pipeline, opened as #48 opens it, and is not here.
   */
  listImportable(): Promise<AgentResult<ImportableList, ImportError>>;
  /**
   * What detection finds in one importable directory:
   * `GET /api/imports/detect` (#96, #41). The languages it holds and the
   * ranked entry-point candidates with their reasons; nothing is chosen,
   * and an outcome that is not `found` carries its own sentence. Nothing
   * is parsed and nothing is written.
   */
  detectImport(
    location: ImportLocation,
  ): Promise<AgentResult<ImportDetection, ImportError>>;
  /**
   * Imports one entry point: `POST /api/imports` (#96). The answer is the
   * project file's mapped pipeline; its `pipeline` is a plain object the
   * caller parses with the mapped-pipeline schema. The page draws an import
   * through `importGraph`, which also says what is staged (#97). Nothing
   * is written into the project and nothing is kept: the agent re-detects,
   * re-parses and re-maps on every request.
   */
  importEntryPoint(
    request: ImportEntryPoint,
  ): Promise<AgentResult<ImportAnswer, ImportError>>;
  /**
   * The graph of one imported entry point: `POST /api/imports/graph` (#97).
   * It is drawn from the text the import's working copy stages for the
   * entry point when one is staged, else from the project's own text, and
   * says which (`staged`); its `sha256` is what the next edit names. The
   * answer's `pipeline` is a plain object the caller parses with the
   * mapped-pipeline schema. Nothing is written into the project.
   */
  importGraph(
    request: ImportEntryPoint,
  ): Promise<AgentResult<ImportGraph, ImportEditError>>;
  /**
   * One graph edit of an imported entry point: `POST /api/imports/edit`
   * (#97). The edit is written back into the text the graph was drawn from
   * and staged in the import's working copy; the answer is the new graph,
   * with a `note` after an insert. Nothing is written into the project
   * before the working copy is applied. A text that is no longer the one
   * the edit names is `changed`, an edit the write-back does not write back
   * is `refused` with its `refusal`; an edit the file's conflict report
   * stops is the `ConflictError` `conflict` with its report
   * (`isConflictRefusal`), and `isImportEditError` tells the two apart.
   */
  editImport(
    request: ImportEditRequest,
  ): Promise<AgentResult<ImportGraph, ImportEditError | ConflictError>>;
  /**
   * Every stored Kafka connection without its credentials:
   * `GET /api/connections` (#24). A summary says only whether each
   * credential is set.
   */
  listConnections(): Promise<AgentResult<ConnectionList, ConnectionsError>>;
  /**
   * The name of every stored connection and nothing else:
   * `GET /api/connections/names` (#24), what #12's select is filled from. A
   * block naming a connection not in it names one that does not exist.
   */
  listConnectionNames(): Promise<
    AgentResult<ConnectionNameList, ConnectionsError>
  >;
  /**
   * Creates a connection: `POST /api/connections` (#24). The credentials in
   * the request are sent once and never come back.
   */
  createConnection(
    connection: Connection,
  ): Promise<AgentResult<ConnectionSummary, ConnectionsError>>;
  /**
   * Changes the connection named `current`: `PUT /api/connections` (#24). A
   * credential left out is kept, one given replaces it, one in `remove` is
   * removed. A rename some pipeline names answers `referenced` until it is
   * sent with `confirm`.
   */
  updateConnection(
    update: ConnectionUpdate,
  ): Promise<AgentResult<ConnectionSummary, ConnectionsError>>;
  /**
   * Deletes a connection: `DELETE /api/connections` (#24), answering what is
   * left. A connection some pipeline names answers `referenced` until it is
   * sent with `confirm`.
   */
  deleteConnection(
    request: ConnectionDelete,
  ): Promise<AgentResult<ConnectionList, ConnectionsError>>;
  /**
   * Checks one stored connection: `POST /api/connections/probe` (#25). The
   * request names the connection and, optionally, a topic; no credential is
   * ever sent, because the check uses the connection as stored. Answered at
   * 200 with a `ProbeResult` whenever the check ran, a failed check
   * included; a check that never ran is the typed `ConnectionsError`
   * (`prerequisites` when Docker is unavailable).
   */
  probeConnection(
    request: ProbeRequest,
  ): Promise<AgentResult<ProbeResult, ConnectionsError>>;
  /**
   * Reads a bounded sample of live messages from a topic through a stored
   * connection: `POST /api/connections/sample` (#31). The agent waits for 10
   * messages when `count` is left out and refuses more than 100 as `invalid`.
   * The answer holds the messages' contents, so a caller keeps it in memory
   * only.
   */
  sampleConnection(
    request: SampleRequest,
  ): Promise<AgentResult<SampleResult, SampleError>>;
  /**
   * The saved message sets of a pipeline by name and count, and the hash of
   * the file they are in: `GET /api/pipelines/messages` (#28). A pipeline
   * with no messages file has `present` false, which is not an error.
   */
  listMessageSets(
    location: PipelineLocation,
  ): Promise<AgentResult<MessagesList, MessagesError>>;
  /**
   * One saved message set, whole, and the hash of the file it was read from:
   * `GET /api/pipelines/messages/set` (#28). An unknown name is `notFound`.
   */
  readMessageSet(
    location: MessageSetLocation,
  ): Promise<AgentResult<MessagesSet, MessagesError>>;
  /**
   * Saves one message set: `PUT /api/pipelines/messages/set` (#28). The
   * answer is the file's new hash, which the next write sends. A set with
   * the name is replaced without saying so. A file that no longer has
   * `expectedSha256` is the `changed` error with its current hash, whichever
   * set changed; one that exists when `expectedAbsent` was sent is `exists`,
   * and one that is gone is `notFound`. Nothing is written then.
   */
  saveMessageSet(
    write: MessageSetWrite,
  ): Promise<AgentResult<MessagesWritten, MessagesError>>;
  /**
   * Deletes one message set: `DELETE /api/pipelines/messages/set` (#28),
   * answering the file's new hash. The file stays when its last set goes.
   */
  deleteMessageSet(
    request: MessageSetDelete,
  ): Promise<AgentResult<MessagesWritten, MessagesError>>;
  /**
   * Replays one saved message set through the pipeline's processing steps:
   * `POST /api/pipelines/replay` (#29, #30). This runs the pipeline's own
   * custom code on this computer, from pipeline.yaml, the code and the set as
   * they are saved on disk; nothing is sent to Kafka. It may take a minute
   * and still answer 200, and the agent runs at most two at once, refusing
   * more as `busy`. `notFound` also means there is no saved set of this
   * name, and `unreadable` the saved messages file. The answer holds message
   * contents, so a caller keeps it in memory only.
   */
  replayPipeline(
    request: ReplaySetRequest,
  ): Promise<AgentResult<ReplayResult, ReplayError>>;
  /**
   * Every working copy the tool has staged changes in, with whether its
   * pipeline is still listed: `GET /api/workcopies` (#43). Nothing here
   * stages; only the tool does, in the agent.
   */
  listWorkcopies(): Promise<AgentResult<WorkcopyList, WorkcopyError>>;
  /**
   * What is staged for one listed pipeline, each file with the project file
   * as it is now, and its snapshots: `GET /api/workcopies/review` (#43).
   */
  reviewWorkcopy(
    location: PipelineLocation,
  ): Promise<AgentResult<WorkcopyReview, WorkcopyError>>;
  /**
   * Applies what the review with this revision showed:
   * `POST /api/workcopies/apply` (#43). Sent only when the person activates
   * apply. `changed` means the review is out of date and nothing was
   * written; `drift` lists every file that differs, with nothing written.
   * The conflict gate (#44) answers a `ConflictError` instead: `conflict`
   * with the report it refused on (`isConflictRefusal`), or another kind.
   */
  applyWorkcopy(
    request: WorkcopyRevision,
  ): Promise<AgentResult<WorkcopyReport, WorkcopyError | ConflictError>>;
  /** Puts a snapshot back: `POST /api/workcopies/restore` (#43). */
  restoreSnapshot(
    request: WorkcopySnapshot,
  ): Promise<AgentResult<WorkcopyReport, WorkcopyError>>;
  /**
   * Removes the working copy: `POST /api/workcopies/discard` (#43). The
   * project is not touched.
   */
  discardWorkcopy(
    request: WorkcopyRevision,
  ): Promise<AgentResult<WorkcopyDiscarded, WorkcopyError>>;
  /**
   * The generated-file conflicts of one listed pipeline, each with the
   * hash of its disk bytes and, for a discard, both texts:
   * `GET /api/pipelines/generated/preview` (#70). The error's `error` is
   * the kind: `unavailable` when no generator is wired for the pipeline's
   * language, and the rest as in slice 2's table.
   */
  previewGenerated(
    location: PipelineLocation,
  ): Promise<AgentResult<GeneratedPreview, GeneratedError>>;
  /**
   * Resolves one listed pipeline's generated files by the person's
   * per-file choices against the preview's `pipelineSha256`:
   * `POST /api/pipelines/generated/resolve` (#70). Answered with a report
   * at 200 whenever the resolve ran; a stale `pipelineSha256` is the
   * `changed` error and nothing was written.
   */
  resolveGenerated(
    request: GeneratedResolveRequest,
  ): Promise<AgentResult<GeneratedReport, GeneratedError>>;
  /**
   * What the last check made of one listed pipeline's tracked source files
   * against the graph the agent holds for this session:
   * `GET /api/pipelines/conflicts` (#44). Every tracked file is checked
   * again. Never sends `path`, so it starts tracking nothing; a report with
   * no files is the normal answer for an ordinary pipeline.
   */
  queryConflicts(
    location: PipelineLocation,
  ): Promise<AgentResult<ConflictReport, ConflictError>>;
  /**
   * Resolves stages by the person's choices:
   * `POST /api/pipelines/conflicts/resolve` (#44). Every resolution is
   * applied or none is; the answer carries the report as it now stands.
   */
  resolveConflicts(
    request: ConflictResolveRequest,
  ): Promise<AgentResult<ConflictResolved, ConflictError>>;
  /**
   * Deploys one listed pipeline: `POST /api/pipelines/deploy` (#32).
   * Answered with the final report at 200 whenever the deploy ran —
   * the run meanwhile streams on the channel — or a typed `DeployError`
   * (`busy` when one is already running for this pipeline).
   */
  deployPipeline(
    location: PipelineLocation,
  ): Promise<AgentResult<DeployReport, DeployError>>;
  /**
   * Stops one listed pipeline: `POST /api/pipelines/down` (#33). Its
   * container and network are removed; its files stay. Answered as
   * `deployPipeline` is, with a report whose one step is `down`; a
   * pipeline with nothing to stop is a success.
   */
  stopPipeline(
    location: PipelineLocation,
  ): Promise<AgentResult<DeployReport, DeployError>>;
  /**
   * Stops one listed pipeline and starts it again from its files as they
   * are now: `POST /api/pipelines/recreate` (#33). Answered as
   * `deployPipeline` is, with a report whose steps are a deploy's and
   * `down` before `up`.
   */
  recreatePipeline(
    location: PipelineLocation,
  ): Promise<AgentResult<DeployReport, DeployError>>;
  /**
   * The state of one listed pipeline's deploy: `GET
   * /api/pipelines/deploy` (#32, slice 2). The channel has no replay,
   * so this is how a late subscriber reconciles: the running tail, or
   * the last finished report.
   */
  deployStatus(
    location: PipelineLocation,
  ): Promise<AgentResult<DeployStatus, DeployError>>;
  /**
   * The container log of one listed pipeline: `GET /api/pipelines/logs`
   * (#34, slice 2). The current or last follower generation's retained
   * lines, already redacted by the agent; live lines arrive on the
   * channel's log messages, and this snapshot is how the viewer fills
   * what the channel cannot replay. Location failures are the status
   * query's `DeployError` kinds.
   */
  deployLogs(
    location: PipelineLocation,
  ): Promise<AgentResult<DeployLogs, DeployError>>;
  /**
   * Cancels the deploy running for one listed pipeline: `POST
   * /api/pipelines/deploy/cancel` (#32, slice 2). Answered with the
   * status as it stood; the finished channel event carrying the
   * cancelled report is the confirmation. Nothing running answers
   * `notFound`.
   */
  cancelDeploy(
    location: PipelineLocation,
  ): Promise<AgentResult<DeployStatus, DeployError>>;
  /** Removes one snapshot: `DELETE /api/workcopies/snapshot` (#43). */
  removeSnapshot(
    request: WorkcopySnapshot,
  ): Promise<AgentResult<WorkcopySnapshotRemoved, WorkcopyError>>;
  /** Opens the push channel: `GET /api/channel` (#5), the token in the URL. */
  openChannel(): WebSocket;
}

/** The methods a request is sent with. */
type Method = 'GET' | 'POST' | 'PUT' | 'DELETE';

/** The environment of the page this runs in. */
export function browserEnvironment(): ClientEnvironment {
  return {
    origin: window.location.origin,
    fetch: window.fetch.bind(window),
    WebSocket: window.WebSocket,
  };
}

/** Creates the client. `token` is held here and nowhere else. */
export function createAgentClient(
  token: string,
  environment: ClientEnvironment,
): AgentClient {
  // The one function that sends a request. The token goes in a header rather
  // than the URL, so it is not in any URL a request was made to. A request
  // with a body is a roots route's RootRequest (#63), a pipeline create or
  // save (#48, #78),
  // a connection create, update or delete (#24), a source write (#87), a
  // message set save or delete (#28), an import or an import edit (#96,
  // #97) or a replay (#30), which the agent takes
  // only as application/json; the browser adds the page's Origin to a POST,
  // PUT or DELETE itself, which those routes require.
  async function send(
    path: string,
    method: Method = 'GET',
    body?: RequestBody,
  ): Promise<Response | undefined> {
    const headers: Record<string, string> = {
      Authorization: `Bearer ${token}`,
    };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
    try {
      return await environment.fetch(new URL(path, environment.origin), {
        method,
        headers,
        ...(body === undefined ? {} : { body: JSON.stringify(body) }),
        credentials: 'omit',
        cache: 'no-store',
        redirect: 'error',
      });
    } catch {
      return undefined;
    }
  }

  async function call<T, E>(
    path: string,
    value: Parser<T>,
    error: Parser<E> | undefined,
    method: Method = 'GET',
    request?: RequestBody,
  ): Promise<AgentResult<T, E>> {
    const answer = await send(path, method, request);
    if (answer === undefined) {
      return { kind: 'unreachable' };
    }
    const body = await readJSON(answer);
    if (answer.ok) {
      const parsed = value.safeParse(body);
      return parsed.success
        ? { kind: 'ok', value: parsed.data }
        : { kind: 'failed', status: answer.status };
    }
    const typed = error?.safeParse(body);
    if (typed?.success === true) {
      return { kind: 'error', status: answer.status, error: typed.data };
    }
    if (answer.status === rejectionStatus) {
      return { kind: 'rejected' };
    }
    return { kind: 'failed', status: answer.status };
  }

  return {
    async probe() {
      const answer = await send('/api/health');
      if (answer === undefined) {
        return { kind: 'unreachable' };
      }
      await answer.body?.cancel();
      if (answer.ok) {
        return { kind: 'ok', value: null };
      }
      return answer.status === rejectionStatus
        ? { kind: 'rejected' }
        : { kind: 'failed', status: answer.status };
    },

    listDirectories(query = {}) {
      const params = new URLSearchParams();
      if (query.path !== undefined) {
        params.set('path', query.path);
      }
      if (query.limit !== undefined) {
        params.set('limit', String(query.limit));
      }
      const search = params.size > 0 ? `?${params.toString()}` : '';
      return call(`/api/directories${search}`, listingParser, errorParser);
    },

    listRoots() {
      return call('/api/roots', rootListParser, rootsErrorParser);
    },

    authorizeRoot(path) {
      return call(
        '/api/roots',
        authorizedRootParser,
        rootsErrorParser,
        'POST',
        {
          path,
        },
      );
    },

    revokeRoot(path) {
      return call('/api/roots', rootListParser, rootsErrorParser, 'DELETE', {
        path,
      });
    },

    listPipelines() {
      return call('/api/pipelines', pipelineListParser, pipelinesErrorParser);
    },

    openPipeline(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      return call(
        `/api/pipelines/open?${params.toString()}`,
        pipelineDocumentParser,
        pipelinesErrorParser,
      );
    },

    createPipeline(request) {
      return call(
        '/api/pipelines',
        pipelineDocumentParser,
        pipelinesErrorParser,
        'POST',
        {
          root: request.root,
          name: request.name,
          language: request.language,
          sourceTopic: request.sourceTopic,
          destinationTopic: request.destinationTopic,
          networkMode: request.networkMode,
        },
      );
    },

    savePipeline(save) {
      const body: SavePipelineRequest = {
        root: save.root,
        pipeline: save.pipeline,
        expectedSha256: save.expectedSha256,
      };
      if (save.directory !== undefined) {
        body.directory = save.directory;
      }
      return call(
        '/api/pipelines',
        pipelineSavedParser,
        pipelinesOrConflictErrorParser,
        'PUT',
        body,
      );
    },

    readSource(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      params.set('path', location.path);
      return call(
        `/api/pipelines/source?${params.toString()}`,
        sourceFileParser,
        sourceErrorParser,
      );
    },

    listSourceFiles(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      if (location.path !== undefined) {
        params.set('path', location.path);
      }
      return call(
        `/api/pipelines/files?${params.toString()}`,
        sourceFilesParser,
        sourceFilesErrorParser,
      );
    },

    listImportable() {
      return call('/api/imports', importableListParser, importErrorParser);
    },

    detectImport(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      return call(
        `/api/imports/detect?${params.toString()}`,
        importDetectionParser,
        importErrorParser,
      );
    },

    importEntryPoint(request) {
      const body: ImportRequest =
        request.directory === undefined
          ? { root: request.root, entryPoint: request.entryPoint }
          : {
              root: request.root,
              directory: request.directory,
              entryPoint: request.entryPoint,
            };
      return call(
        '/api/imports',
        importAnswerParser,
        importErrorParser,
        'POST',
        body,
      );
    },

    importGraph(request) {
      return call(
        '/api/imports/graph',
        importGraphParser,
        importEditErrorParser,
        'POST',
        importBody(request),
      );
    },

    editImport(request) {
      const body: ImportEditRequest = {
        ...importBody(request),
        sha256: request.sha256,
        action: request.action,
      };
      // Each action sends only the fields it has: an edit its block and
      // settings, an insert its type and settings, a delete its block. The
      // agent refuses any other field as invalid.
      if (request.action !== 'insert' && request.blockId !== undefined) {
        body.blockId = request.blockId;
      }
      if (request.action === 'insert' && request.type !== undefined) {
        body.type = request.type;
      }
      if (request.action !== 'delete' && request.settings !== undefined) {
        body.settings = request.settings;
      }
      return call(
        '/api/imports/edit',
        importGraphParser,
        importEditOrConflictErrorParser,
        'POST',
        body,
      );
    },

    writeSource(write) {
      const body: SourceWriteRequest = {
        root: write.root,
        path: write.path,
        text: write.text,
      };
      if (write.directory !== undefined) {
        body.directory = write.directory;
      }
      if (write.expectedSha256 !== undefined) {
        body.expectedSha256 = write.expectedSha256;
      } else {
        body.expectedAbsent = true;
      }
      return call(
        '/api/pipelines/source',
        sourceWrittenParser,
        sourceErrorParser,
        'PUT',
        body,
      );
    },

    listConnections() {
      return call(
        '/api/connections',
        connectionListParser,
        connectionsErrorParser,
      );
    },

    listConnectionNames() {
      return call(
        '/api/connections/names',
        connectionNameListParser,
        connectionsErrorParser,
      );
    },

    createConnection(connection) {
      return call(
        '/api/connections',
        connectionSummaryParser,
        connectionsErrorParser,
        'POST',
        connection,
      );
    },

    updateConnection(update) {
      return call(
        '/api/connections',
        connectionSummaryParser,
        connectionsErrorParser,
        'PUT',
        update,
      );
    },

    deleteConnection(request) {
      return call(
        '/api/connections',
        connectionListParser,
        connectionsErrorParser,
        'DELETE',
        request,
      );
    },

    probeConnection(request) {
      const body: ProbeRequest = { name: request.name };
      if (request.topic !== undefined) {
        body.topic = request.topic;
      }
      return call(
        '/api/connections/probe',
        probeResultParser,
        connectionsErrorParser,
        'POST',
        body,
      );
    },

    sampleConnection(request) {
      const body: SampleRequest = {
        name: request.name,
        topic: request.topic,
      };
      if (request.count !== undefined) {
        body.count = request.count;
      }
      return call(
        '/api/connections/sample',
        sampleResultParser,
        sampleErrorParser,
        'POST',
        body,
      );
    },

    listMessageSets(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      return call(
        `/api/pipelines/messages?${params.toString()}`,
        messagesListParser,
        messagesErrorParser,
      );
    },

    readMessageSet(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      params.set('name', location.name);
      return call(
        `/api/pipelines/messages/set?${params.toString()}`,
        messagesSetParser,
        messagesErrorParser,
      );
    },

    saveMessageSet(write) {
      const body: MessagesSetWriteRequest = {
        root: write.root,
        name: write.name,
        messages: write.messages,
      };
      if (write.directory !== undefined) {
        body.directory = write.directory;
      }
      if (write.expectedSha256 !== undefined) {
        body.expectedSha256 = write.expectedSha256;
      } else {
        body.expectedAbsent = true;
      }
      return call(
        '/api/pipelines/messages/set',
        messagesWrittenParser,
        messagesErrorParser,
        'PUT',
        body,
      );
    },

    deleteMessageSet(request) {
      const body: MessagesSetDeleteRequest = {
        root: request.root,
        name: request.name,
        expectedSha256: request.expectedSha256,
      };
      if (request.directory !== undefined) {
        body.directory = request.directory;
      }
      return call(
        '/api/pipelines/messages/set',
        messagesWrittenParser,
        messagesErrorParser,
        'DELETE',
        body,
      );
    },

    replayPipeline(request) {
      const body: ReplayRequest = {
        root: request.root,
        setName: request.setName,
      };
      if (request.directory !== undefined) {
        body.directory = request.directory;
      }
      return call(
        '/api/pipelines/replay',
        replayResultParser,
        replayErrorParser,
        'POST',
        body,
      );
    },

    listWorkcopies() {
      return call('/api/workcopies', workcopyListParser, workcopyErrorParser);
    },

    reviewWorkcopy(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      return call(
        `/api/workcopies/review?${params.toString()}`,
        workcopyReviewParser,
        workcopyErrorParser,
      );
    },

    applyWorkcopy(request) {
      return call(
        '/api/workcopies/apply',
        workcopyReportParser,
        workcopyOrConflictErrorParser,
        'POST',
        revisionBody(request),
      );
    },

    restoreSnapshot(request) {
      return call(
        '/api/workcopies/restore',
        workcopyReportParser,
        workcopyErrorParser,
        'POST',
        snapshotBody(request),
      );
    },

    discardWorkcopy(request) {
      return call(
        '/api/workcopies/discard',
        workcopyDiscardedParser,
        workcopyErrorParser,
        'POST',
        revisionBody(request),
      );
    },

    removeSnapshot(request) {
      return call(
        '/api/workcopies/snapshot',
        workcopySnapshotRemovedParser,
        workcopyErrorParser,
        'DELETE',
        snapshotBody(request),
      );
    },

    previewGenerated(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      return call(
        `/api/pipelines/generated/preview?${params.toString()}`,
        generatedPreviewParser,
        generatedErrorParser,
      );
    },

    resolveGenerated(request) {
      const body: GeneratedResolveRequest =
        request.directory === undefined
          ? {
              root: request.root,
              pipelineSha256: request.pipelineSha256,
              choices: request.choices,
            }
          : {
              root: request.root,
              directory: request.directory,
              pipelineSha256: request.pipelineSha256,
              choices: request.choices,
            };
      return call(
        '/api/pipelines/generated/resolve',
        generatedReportParser,
        generatedErrorParser,
        'POST',
        body,
      );
    },

    queryConflicts(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      return call(
        `/api/pipelines/conflicts?${params.toString()}`,
        conflictReportParser,
        conflictErrorParser,
      );
    },

    resolveConflicts(request) {
      const resolutions = request.resolutions.map((resolution) => ({
        path: resolution.path,
        blockId: resolution.blockId,
        choice: resolution.choice,
      })) as ConflictResolveRequest['resolutions'];
      const body: ConflictResolveRequest =
        request.directory === undefined
          ? { root: request.root, resolutions }
          : { root: request.root, directory: request.directory, resolutions };
      return call(
        '/api/pipelines/conflicts/resolve',
        conflictResolvedParser,
        conflictErrorParser,
        'POST',
        body,
      );
    },

    deployPipeline(location) {
      return call(
        '/api/pipelines/deploy',
        deployReportParser,
        deployErrorParser,
        'POST',
        deployLocationBody(location),
      );
    },

    stopPipeline(location) {
      return call(
        '/api/pipelines/down',
        deployReportParser,
        deployErrorParser,
        'POST',
        deployLocationBody(location),
      );
    },

    recreatePipeline(location) {
      return call(
        '/api/pipelines/recreate',
        deployReportParser,
        deployErrorParser,
        'POST',
        deployLocationBody(location),
      );
    },

    deployStatus(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      return call(
        `/api/pipelines/deploy?${params.toString()}`,
        deployStatusParser,
        deployErrorParser,
      );
    },

    deployLogs(location) {
      const params = new URLSearchParams({ root: location.root });
      if (location.directory !== undefined) {
        params.set('directory', location.directory);
      }
      return call(
        `/api/pipelines/logs?${params.toString()}`,
        deployLogsParser,
        deployErrorParser,
      );
    },

    cancelDeploy(location) {
      return call(
        '/api/pipelines/deploy/cancel',
        deployStatusParser,
        deployErrorParser,
        'POST',
        deployLocationBody(location),
      );
    },

    openChannel() {
      const url = new URL('/api/channel', environment.origin);
      url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
      // A browser's WebSocket cannot set a header, so the handshake is the
      // one request that carries the token in its URL (#5).
      url.searchParams.set(tokenParameter, token);
      return new environment.WebSocket(url.href);
    },
  };
}

// The listing's generated Zod schema parses to its own inferred type, which
// differs from the generated interface only in how an optional field is
// spelled under exactOptionalPropertyTypes (`parent?: string | undefined`
// against `parent?: string`), so it is asserted rather than assigned. Both are
// generated from schema/directory.schema.json, and a parse succeeds only on a
// value that schema accepts, which never has a key set to undefined. The
// error's schema has no optional field and is assigned unasserted. The roots
// answers are the same: a root's reason and a roots error's root are
// optional, so those two are asserted for the same reason, from
// schema/roots.schema.json.
const listingParser =
  directoryListingSchema as unknown as Parser<DirectoryListing>;
const errorParser: Parser<DirectoryError> = directoryErrorSchema;
const rootListParser = rootListSchema as unknown as Parser<RootList>;
const authorizedRootParser: Parser<AuthorizedRoot> = authorizedRootSchema;
const rootsErrorParser = rootsErrorSchema as unknown as Parser<RootsError>;
// The pipeline answers likewise, from schema/pipelines.schema.json: an
// entry's id, name and the like, a location's directory and an error's
// details are optional.
const pipelineListParser =
  pipelineListSchema as unknown as Parser<PipelineList>;
const pipelineDocumentParser =
  pipelineDocumentSchema as unknown as Parser<PipelineDocument>;
const pipelineSavedParser =
  pipelineSavedSchema as unknown as Parser<PipelineSaved>;
const pipelinesErrorParser =
  pipelinesErrorSchema as unknown as Parser<PipelinesError>;

// The connection answers likewise, from schema/connection.schema.json: a
// summary's mechanism, username and certificates and an error's details are
// optional.
const connectionListParser =
  connectionListSchema as unknown as Parser<ConnectionList>;
const connectionNameListParser: Parser<ConnectionNameList> =
  connectionNameListSchema;
const connectionSummaryParser =
  connectionSummarySchema as unknown as Parser<ConnectionSummary>;
const connectionsErrorParser =
  connectionsErrorSchema as unknown as Parser<ConnectionsError>;
// The probe answer likewise (#25): its topic and failure are optional.
const probeResultParser = probeResultSchema as unknown as Parser<ProbeResult>;
// The sample answers likewise (#31): a message's and a header's encodings
// and an error's problems are optional.
const sampleResultParser =
  sampleResultSchema as unknown as Parser<SampleResult>;
const sampleErrorParser = sampleErrorSchema as unknown as Parser<SampleError>;

// The source answers likewise, from schema/source.schema.json: a file's and
// a write's directory and an error's reason and hash are optional.
const sourceFileParser = sourceFileSchema as unknown as Parser<SourceFile>;
const sourceWrittenParser =
  sourceWrittenSchema as unknown as Parser<SourceWritten>;
const sourceErrorParser = sourceErrorSchema as unknown as Parser<SourceError>;
// The files answers likewise (#91): a listing's directory and path and an
// entry's size are optional.
const sourceFilesParser = sourceFilesSchema as unknown as Parser<SourceFiles>;
const sourceFilesErrorParser =
  sourceFilesErrorSchema as unknown as Parser<SourceFilesError>;

// The message set answers likewise, from schema/messages.schema.json (#28): a
// list's hash, a message's and a header's encodings and an error's reason
// and hash are optional.
const messagesListParser =
  messagesListSchema as unknown as Parser<MessagesList>;
const messagesSetParser = messagesSetSchema as unknown as Parser<MessagesSet>;
const messagesWrittenParser: Parser<MessagesWritten> = messagesWrittenSchema;
const messagesErrorParser =
  messagesErrorSchema as unknown as Parser<MessagesError>;

// The replay answers likewise, from schema/replay.schema.json (#29): a
// stage's payloads and reasons, a message's output, a divergence's step ids
// and an error's reason are optional.
const replayResultParser =
  replayResultSchema as unknown as Parser<ReplayResult>;
const replayErrorParser = replayErrorSchema as unknown as Parser<ReplayError>;

// The working-copy answers likewise, from schema/workcopy.schema.json: a
// location's directory, a review's revision, a file's texts and an error's
// details are optional.
const workcopyListParser =
  workcopyListSchema as unknown as Parser<WorkcopyList>;
const workcopyReviewParser =
  workcopyReviewSchema as unknown as Parser<WorkcopyReview>;
const workcopyReportParser =
  workcopyReportSchema as unknown as Parser<WorkcopyReport>;
const workcopyDiscardedParser =
  workcopyDiscardedSchema as unknown as Parser<WorkcopyDiscarded>;
const workcopySnapshotRemovedParser =
  workcopySnapshotRemovedSchema as unknown as Parser<WorkcopySnapshotRemoved>;
const workcopyErrorParser =
  workcopyErrorSchema as unknown as Parser<WorkcopyError>;

// The generated-files answers likewise, from schema/generated.schema.json:
// a preview's directory and a file's hash, texts, reason and kind, a
// report's problem and an error's reason are optional.
const generatedPreviewParser =
  generatedPreviewSchema as unknown as Parser<GeneratedPreview>;
const generatedReportParser =
  generatedReportSchema as unknown as Parser<GeneratedReport>;
const generatedErrorParser =
  generatedErrorSchema as unknown as Parser<GeneratedError>;

// The deploy answers likewise, from schema/deploy.schema.json (#32): a
// step's output, a report's problem, a status's id/step/report and an
// error's reason/sentences are optional.
const deployReportParser =
  deployReportSchema as unknown as Parser<DeployReport>;
const deployStatusParser =
  deployStatusSchema as unknown as Parser<DeployStatus>;
// A log snapshot's generation, firstSeq and ended are optional (#34).
const deployLogsParser = deployLogsSchema as unknown as Parser<DeployLogs>;
const deployErrorParser = deployErrorSchema as unknown as Parser<DeployError>;

// The import answers likewise, from schema/import.schema.json (#96): a
// list root's reason, a detection's message, a candidate's reasons beyond
// the first and an error's reason are optional. An answer's `pipeline` is
// a plain object here, as an opened pipeline's document is: whoever draws
// it parses it with the mapped-pipeline schema first.
const importableListParser =
  importableListSchema as unknown as Parser<ImportableList>;
const importDetectionParser =
  importDetectionSchema as unknown as Parser<ImportDetection>;
const importAnswerParser =
  importAnswerSchema as unknown as Parser<ImportAnswer>;
const importErrorParser = importErrorSchema as unknown as Parser<ImportError>;
// The graph and edit answers (#97): a graph's note and an error's reason and
// refusal are optional; a graph's and a refusal's `pipeline` are plain
// objects, parsed with the mapped-pipeline schema by whoever draws them.
const importGraphParser = importGraphSchema as unknown as Parser<ImportGraph>;
const importEditErrorParser =
  importEditErrorSchema as unknown as Parser<ImportEditError>;

// The conflict answers likewise, from schema/conflicts.schema.json (#44): a
// report's directory, a file's hash, a finding's block ids and versions and
// an error's reason and report are optional.
const conflictReportParser =
  conflictReportSchema as unknown as Parser<ConflictReport>;
const conflictResolvedParser =
  conflictResolvedSchema as unknown as Parser<ConflictResolved>;
const conflictErrorParser =
  conflictErrorSchema as unknown as Parser<ConflictError>;

/**
 * A parser that tries `first`, then `second`. For a route that answers its
 * own error or a `ConflictError`: several kinds are in both, and those stay
 * the route's own, so the route's parser goes first.
 */
function eitherParser<A, B>(
  first: Parser<A>,
  second: Parser<B>,
): Parser<A | B> {
  return {
    safeParse(value) {
      const one = first.safeParse(value);
      return one.success ? one : second.safeParse(value);
    },
  };
}

const workcopyOrConflictErrorParser = eitherParser(
  workcopyErrorParser,
  conflictErrorParser,
);
const pipelinesOrConflictErrorParser = eitherParser(
  pipelinesErrorParser,
  conflictErrorParser,
);
const importEditOrConflictErrorParser = eitherParser(
  importEditErrorParser,
  conflictErrorParser,
);

/**
 * Whether an error is the conflict gate's refusal: kind `conflict` with the
 * report it refused on. What the page branches on, never the status or the
 * message.
 */
export function isConflictRefusal(
  error: unknown,
): error is ConflictError & { error: 'conflict'; report: ConflictReport } {
  if (typeof error !== 'object' || error === null) {
    return false;
  }
  const candidate = error as { error?: unknown; report?: unknown };
  return candidate.error === 'conflict' && candidate.report !== undefined;
}

/**
 * Whether an apply's error is the route's own `WorkcopyError`, by the same
 * parser that read it first; otherwise it is a `ConflictError`.
 */
export const isWorkcopyError = (
  error: WorkcopyError | ConflictError,
): error is WorkcopyError => workcopyErrorParser.safeParse(error).success;

/**
 * Whether an import edit's error is the route's own `ImportEditError`, by
 * the same parser that read it first; otherwise it is a `ConflictError`.
 */
export const isImportEditError = (
  error: ImportEditError | ConflictError,
): error is ImportEditError => importEditErrorParser.safeParse(error).success;

/**
 * Whether a save's error is the route's own `PipelinesError`, by the same
 * parser that read it first; otherwise it is a `ConflictError`.
 */
export const isPipelinesError = (
  error: PipelinesError | ConflictError,
): error is PipelinesError => pipelinesErrorParser.safeParse(error).success;

/** An import's body, field by field, the directory only when there is one. */
const importBody = (request: ImportEntryPoint): ImportRequest =>
  request.directory === undefined
    ? { root: request.root, entryPoint: request.entryPoint }
    : {
        root: request.root,
        directory: request.directory,
        entryPoint: request.entryPoint,
      };

const deployLocationBody = (location: PipelineLocation): PipelineLocation =>
  location.directory === undefined
    ? { root: location.root }
    : { root: location.root, directory: location.directory };

const revisionBody = (request: WorkcopyRevision): WorkcopyRevisionRequest =>
  request.directory === undefined
    ? { root: request.root, revision: request.revision }
    : {
        root: request.root,
        directory: request.directory,
        revision: request.revision,
      };

const snapshotBody = (request: WorkcopySnapshot): WorkcopySnapshotRequest =>
  request.directory === undefined
    ? { root: request.root, snapshot: request.snapshot }
    : {
        root: request.root,
        directory: request.directory,
        snapshot: request.snapshot,
      };

/**
 * What a request body is: a RootRequest, a CreatePipelineRequest, a
 * connection create, update or delete, a source file write, a message set
 * save or delete (#28), an import request (#96), an import edit (#97), a
 * replay request (#30), or a conflict resolve (#44).
 */
type RequestBody =
  | { path: string }
  | CreatePipelineRequest
  | SavePipelineRequest
  | SourceWriteRequest
  | MessagesSetWriteRequest
  | MessagesSetDeleteRequest
  | WorkcopyRevisionRequest
  | WorkcopySnapshotRequest
  | GeneratedResolveRequest
  | ConflictResolveRequest
  | DeployRequest
  | ImportRequest
  | ImportEditRequest
  | ReplayRequest
  | Connection
  | ConnectionUpdate
  | ConnectionDelete
  | ProbeRequest;

async function readJSON(answer: Response): Promise<unknown> {
  try {
    return (await answer.json()) as unknown;
  } catch {
    return undefined;
  }
}
