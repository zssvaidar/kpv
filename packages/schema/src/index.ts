// @kpv/schema is the pipeline model for the TypeScript side of kpv, plus the
// envelope the agent pushes over its WebSocket channel, the answer its
// directory browsing endpoint gives, and what its project root and pipeline
// endpoints take and answer.
//
// Everything about either comes from a JSON Schema in schema/, which is the
// single source of truth: the types and the Zod schemas in ./generated are
// generated from schema/pipeline.schema.json, schema/channel.schema.json,
// schema/directory.schema.json, schema/roots.schema.json,
// schema/pipelines.schema.json, schema/connection.schema.json and
// schema/source.schema.json and schema/parser.schema.json by
// `pnpm run generate` and are never hand-edited. This file only decides what
// the package exposes.

/** The name of this package, which the web skeleton reports. */
export const schemaPackageName = '@kpv/schema';

// The generated TypeScript types: Pipeline and one interface or alias per
// block type and per definition in the schema.
export type * from './generated/pipeline-types.js';

// The generated Zod schemas: pipelineSchema plus one per definition, including
// processingStepSchema, the discriminated union over the block types.
export * from './generated/pipeline-zod.js';

// The authoritative JSON Schema itself, for a JSON Schema validator.
export { pipelineJsonSchema } from './generated/pipeline-json-schema.js';

// The channel envelope (#5): the message the agent pushes over the WebSocket
// channel, and the one command a client may send back. Generated from
// schema/channel.schema.json, the same file the agent's Go structs come from.
export type * from './generated/channel-types.js';
export * from './generated/channel-zod.js';
export { channelJsonSchema } from './generated/channel-json-schema.js';

// The directory browsing answer (#7): a page of a directory, or the error a
// request that could not be served gets. Generated from
// schema/directory.schema.json, the same file the agent's Go structs come from.
export type * from './generated/directory-types.js';
export * from './generated/directory-zod.js';
export { directoryJsonSchema } from './generated/directory-json-schema.js';

// The project root endpoints (#63): the list of authorized roots, the body a
// POST or DELETE sends, what a POST answers, and the error a request that
// could not be served gets. Generated from schema/roots.schema.json, the same
// file the agent's Go structs come from.
export type * from './generated/roots-types.js';
export * from './generated/roots-zod.js';
export { rootsJsonSchema } from './generated/roots-json-schema.js';

// The pipeline endpoints (#48): the pipeline list, an opened pipeline, the
// body a create sends, the body a save sends with what it answers (#78), and
// the error a request that could not be served gets.
// Generated from schema/pipelines.schema.json, the same file the agent's Go
// structs come from.
export type * from './generated/pipelines-types.js';
export * from './generated/pipelines-zod.js';
export { pipelinesJsonSchema } from './generated/pipelines-json-schema.js';

// The connection endpoints (#24): a Kafka connection record with its
// credentials, an update and a delete, the list and the name list without
// credentials, and the error a request that could not be served gets.
// Generated from schema/connection.schema.json, the same file the agent's Go
// structs come from.
export type * from './generated/connection-types.js';
export * from './generated/connection-zod.js';
export { connectionJsonSchema } from './generated/connection-json-schema.js';

// The source file endpoints (#87): one source file of a pipeline with its
// hash, the body a write sends, what a write answers, and the error a request
// that could not be served gets. Generated from schema/source.schema.json, the
// same file the agent's Go structs come from.
export type * from './generated/source-types.js';
export * from './generated/source-zod.js';
export { sourceJsonSchema } from './generated/source-json-schema.js';

// The parser contract (#37): what a parser reports about one source file, its
// stages, the regions it could not read and its warnings. Generated from
// schema/parser.schema.json, the same file the agent's Go structs come from.
export type * from './generated/parser-types.js';
export * from './generated/parser-zod.js';
export { parserJsonSchema } from './generated/parser-json-schema.js';

// The working-copy endpoints (#43): the working copies, a review, an apply or
// restore report, a snapshot, or an error.
export type * from './generated/workcopy-types.js';
export * from './generated/workcopy-zod.js';
export { workcopyJsonSchema } from './generated/workcopy-json-schema.js';

// The generated-files preview and resolve endpoints (#70): the conflicts a
// regeneration will not overwrite, the resolve request and its report, or an
// error.
export type * from './generated/generated-types.js';
export * from './generated/generated-zod.js';
export { generatedJsonSchema } from './generated/generated-json-schema.js';

// The deploy endpoint (#32): a deploy request, the synchronous deploy
// report, or an error.
export type * from './generated/deploy-types.js';
export * from './generated/deploy-zod.js';
export { deployJsonSchema } from './generated/deploy-json-schema.js';

// The import endpoints (#96): the importable list, a detection, an import
// request and its mapped answer, or an error.
export type * from './generated/import-types.js';
export * from './generated/import-zod.js';
export { importJsonSchema } from './generated/import-json-schema.js';

// The replay endpoint (#29): a replay request, the result with every
// message's per-stage capture and the run's divergences from the deployed
// runtime, or an error.
export type * from './generated/replay-types.js';
export * from './generated/replay-zod.js';
export { replayJsonSchema } from './generated/replay-json-schema.js';
// The conflict query and resolve endpoints (#44): the report of what the last
// detection made of a pipeline's graph and its source, a resolve request and
// what it answers, or an error.
export type * from './generated/conflicts-types.js';
export * from './generated/conflicts-zod.js';
export { conflictsJsonSchema } from './generated/conflicts-json-schema.js';

// The messages endpoints (#28): a pipeline's saved message sets file, the
// set list, one set, a save or delete request and its answer, or an error.
export type * from './generated/messages-types.js';
export * from './generated/messages-zod.js';
export { messagesJsonSchema } from './generated/messages-json-schema.js';

// The connection combination rules the schema states in prose, which the Go
// agent implements again in internal/connections/rules.go.
export type {
  ConnectionIssue,
  ConnectionRule,
  ConnectionRuleViolation,
  ConnectionValidationError,
} from './connection-rules.js';
export {
  connectionIssues,
  connectionRuleViolations,
  connectionZodSchema,
  protocolAllowsSasl,
  protocolAllowsTls,
  saslFields,
  tlsFields,
  validateConnection,
} from './connection-rules.js';

// Validation: the schema plus the annotation rules it carries.
export type { PipelineValidationError } from './validate.js';
export { pipelineZodSchema, validatePipeline } from './validate.js';
export type { AnnotationViolation } from './unique-by.js';
export { uniqueByViolations } from './unique-by.js';
