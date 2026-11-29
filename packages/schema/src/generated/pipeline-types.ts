// Code generated from schema/pipeline.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/pipeline-types.ts is stale.
/**
 * A stable, human-readable identifier, unique among its siblings: starts with a letter, then letters, digits, hyphens or underscores.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "identifier".
 */
export type Identifier = string;
/**
 * The language the pipeline's processing code is written in and generated for. The three languages the MVP supports.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "language".
 */
export type Language = 'python' | 'typescript' | 'go';
/**
 * A Kafka topic name, using the characters Kafka itself accepts.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "kafkaTopic".
 */
export type KafkaTopic = string;
/**
 * The name of the Kafka connection this block reads from. The connection itself, its bootstrap servers and its credentials, is kept by the agent outside the pipeline file (#24), so this file names it and holds nothing else of it. Absent means the block names no connection yet. A name no stored connection has is still valid here: the schema cannot see the store.
 */
export type KafkaConnectionName = string;
/**
 * Payload formats the MVP supports. A block that leaves it out is read as json.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "messageFormat".
 */
export type MessageFormat = 'json' | 'text';
/**
 * One processing block between source and destination. A closed discriminated union on type: an unknown type matches no branch and fails validation instead of parsing as a partial object.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "processingStep".
 */
export type ProcessingStep =
  FilterStep | TransformStep | ValidateStep | CustomCodeStep;
/**
 * A language-neutral expression over the message payload, evaluated by generated code.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "expression".
 */
export type Expression = string;
/**
 * A dotted path into a JSON payload, for example order.total.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "fieldPath".
 */
export type FieldPath = string;
/**
 * The name of the Kafka connection this block writes to. The connection itself, its bootstrap servers and its credentials, is kept by the agent outside the pipeline file (#24), so this file names it and holds nothing else of it. Absent means the block names no connection yet. A name no stored connection has is still valid here: the schema cannot see the store.
 */
export type KafkaConnectionName1 = string;
/**
 * Payload formats the MVP supports. A block that leaves it out is read as json.
 */
export type MessageFormat1 = 'json' | 'text';
/**
 * The name of a Kafka connection kept by the agent outside the pipeline file (#24): a letter or digit, then letters, digits, dots, underscores or hyphens, at most 64 characters. schema/connection.schema.json $defs/connectionName holds the same rule for the connection's own name, and generation fails when the two differ.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "kafkaConnectionName".
 */
export type KafkaConnectionName2 = string;
/**
 * Any block a mapped pipeline can hold: the six pipeline blocks and the opaque unsupported-code block. A closed discriminated union on type.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "graphBlock".
 */
export type GraphBlock =
  | KafkaSourceBlock1
  | FilterStep
  | TransformStep
  | ValidateStep
  | CustomCodeStep
  | KafkaDestinationBlock1
  | UnsupportedCodeBlock;
/**
 * A stable, human-readable identifier, unique among its siblings: starts with a letter, then letters, digits, hyphens or underscores.
 */
export type Identifier1 = string;

/**
 * A linear Kafka message-processing pipeline: one Kafka source, zero or more ordered processing steps, and one Kafka destination. This file is the single source of truth for the pipeline model; the Go structs in the agent and the TypeScript types and Zod schema in @kpv/schema are generated from it and must never be hand-edited.
 */
export interface Pipeline {
  id: Identifier;
  /**
   * What the user calls the pipeline, shown in the pipeline list. Optional, so a pipeline written without one stays valid. Creating a pipeline derives its id from it (#48); the two are not kept in step afterwards.
   */
  name?: string;
  language: Language;
  source: KafkaSourceBlock;
  /**
   * Ordered processing steps between source and destination. Absent and empty both mean a pipeline that only moves messages from its source to its destination.
   */
  processingSteps?: ProcessingStep[];
  destination: KafkaDestinationBlock;
  runtimeConfiguration: RuntimeConfiguration;
}
/**
 * The single Kafka source block the pipeline consumes from.
 */
export interface KafkaSourceBlock {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a step of another type matches no branch of the union.
   */
  type: 'kafkaSource';
  topic: KafkaTopic;
  connection?: KafkaConnectionName;
  /**
   * Consumer group to join. Absent means the agent generates one per pipeline.
   */
  consumerGroupId?: string;
  /**
   * Where to start when the consumer group has no committed offset.
   */
  autoOffsetReset?: 'earliest' | 'latest';
  messageFormat?: MessageFormat;
}
/**
 * Block table: Filter. Decides whether a message continues through the pipeline.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "filterStep".
 */
export interface FilterStep {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a step of another type matches no branch of the union.
   */
  type: 'filter';
  configuration: FilterConfiguration;
  customCode?: CustomCodeReference;
}
export interface FilterConfiguration {
  expression: Expression;
  /**
   * True keeps matching messages, false drops them.
   */
  keepOnMatch?: boolean;
}
/**
 * Points at user-owned code that implements a step. Optional on every step: a step without it is fully described by its configuration.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "customCodeReference".
 */
export interface CustomCodeReference {
  /**
   * Path of the file holding the code, relative to the pipeline directory (the one holding pipeline.yaml), segments separated by /. Relative by construction: it cannot start with a dot or a slash. The agent reads and writes it only when no segment is empty, . or .., or starts with a dot, and it does not end with /.
   */
  path: string;
  /**
   * Name of the function or class inside that file, when the file holds more than one.
   */
  symbol?: string;
}
/**
 * Block table: Transform / Map. Modifies a message payload.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "transformStep".
 */
export interface TransformStep {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a step of another type matches no branch of the union.
   */
  type: 'transform';
  configuration: TransformConfiguration;
  customCode?: CustomCodeReference;
}
export interface TransformConfiguration {
  /**
   * Target fields and the expressions that produce them.
   *
   * @minItems 1
   */
  mappings: [FieldMapping, ...FieldMapping[]];
  /**
   * True emits only mapped fields, false merges them into the incoming payload.
   */
  dropUnmappedFields?: boolean;
}
export interface FieldMapping {
  targetField: FieldPath;
  expression: Expression;
}
/**
 * Block table: Validate. Checks message conditions and handles invalid messages according to configured behavior.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "validateStep".
 */
export interface ValidateStep {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a step of another type matches no branch of the union.
   */
  type: 'validate';
  configuration: ValidateConfiguration;
  customCode?: CustomCodeReference;
}
export interface ValidateConfiguration {
  /**
   * Conditions a message must satisfy. Inferred payload fields are suggestions, so a rule is only checked when it is stated here.
   *
   * @minItems 1
   */
  rules: [ValidationRule, ...ValidationRule[]];
  /**
   * What happens to a message that fails a rule: drop it, route it to deadLetterTopic, or fail the pipeline.
   */
  onInvalid: 'drop' | 'deadLetter' | 'fail';
  deadLetterTopic?: KafkaTopic;
}
export interface ValidationRule {
  field: FieldPath;
  /**
   * The field must be present.
   */
  required?: boolean;
  /**
   * The JSON type the field must have, when it matters.
   */
  fieldType?: 'string' | 'number' | 'boolean' | 'object' | 'array';
}
/**
 * Block table: Custom Code. Executes user-defined Python, TypeScript or Go processing logic.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "customCodeStep".
 */
export interface CustomCodeStep {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a step of another type matches no branch of the union.
   */
  type: 'customCode';
  configuration: CustomCodeConfiguration;
  customCode?: CustomCodeReference;
}
export interface CustomCodeConfiguration {
  /**
   * Name of the function the generated runtime calls for each message.
   */
  entrypoint: string;
  /**
   * How long one message may spend in this step.
   */
  timeoutMs?: number;
}
/**
 * The single Kafka destination block the pipeline produces to.
 */
export interface KafkaDestinationBlock {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a step of another type matches no branch of the union.
   */
  type: 'kafkaDestination';
  topic: KafkaTopic;
  connection?: KafkaConnectionName1;
  /**
   * Producer acknowledgement setting, using Kafka's own values.
   */
  acks?: '0' | '1' | 'all';
  /**
   * Keep the original message key unless custom code replaced it.
   */
  preserveKey?: boolean;
  messageFormat?: MessageFormat1;
}
/**
 * How the pipeline's container is run locally.
 */
export interface RuntimeConfiguration {
  /**
   * docker is explicit Docker networking, which is what a pipeline should normally use; host is a local-development escape hatch. Required, because which one a pipeline needs is not something to guess.
   */
  networkMode: 'docker' | 'host';
  /**
   * Project-relative .env file the agent passes to the container.
   */
  envFile?: string;
  /**
   * Names of environment variables the agent injects at runtime. Names only, so secrets never land in the pipeline file.
   */
  environmentVariableNames?: string[];
  /**
   * Log level the generated runtime starts with.
   */
  logLevel?: 'debug' | 'info' | 'warn' | 'error';
}
/**
 * Block table: Kafka Source. Configures the input topic and consumer behavior. Cluster connection settings live outside the pipeline file.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "kafkaSourceBlock".
 */
export interface KafkaSourceBlock1 {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a step of another type matches no branch of the union.
   */
  type: 'kafkaSource';
  topic: KafkaTopic;
  connection?: KafkaConnectionName;
  /**
   * Consumer group to join. Absent means the agent generates one per pipeline.
   */
  consumerGroupId?: string;
  /**
   * Where to start when the consumer group has no committed offset.
   */
  autoOffsetReset?: 'earliest' | 'latest';
  messageFormat?: MessageFormat;
}
/**
 * Block table: Kafka Destination. Configures the output topic and producer behavior.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "kafkaDestinationBlock".
 */
export interface KafkaDestinationBlock1 {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a step of another type matches no branch of the union.
   */
  type: 'kafkaDestination';
  topic: KafkaTopic;
  connection?: KafkaConnectionName1;
  /**
   * Producer acknowledgement setting, using Kafka's own values.
   */
  acks?: '0' | '1' | 'all';
  /**
   * Keep the original message key unless custom code replaced it.
   */
  preserveKey?: boolean;
  messageFormat?: MessageFormat1;
}
/**
 * The opaque block (#42): a region of an imported source file that maps onto no block, kept as its exact text so nothing is lost. It is drawn as the dashed unsupported-code node (#10). It exists only in a mappedPipeline: processingStep does not include it, so a pipeline.yaml, code generation and deploy never meet one. It is not a stage a parser reports, so parser.schema.json's parserStageType leaves it out.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "unsupportedCodeBlock".
 */
export interface UnsupportedCodeBlock {
  id: Identifier;
  /**
   * Type discriminator. Exactly one value, so a block of another type matches no branch of the union.
   */
  type: 'unsupportedCode';
  /**
   * The source bytes of the block's range, byte for byte as UTF-8 text: never normalized, re-encoded or trimmed.
   */
  sourceText: string;
  /**
   * Why the region was not mapped onto a block, for a person to read: the parser's reason for an unrecognized region, when it gave one.
   */
  reason?: string;
}
/**
 * A region of the source a mapped pipeline was made from, as integer byte offsets into its exact UTF-8 bytes: start inclusive, end exclusive, the same counting as parser.schema.json's parserRange.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "blockRange".
 */
export interface BlockRange {
  /**
   * The byte offset of the region's first byte.
   */
  start: number;
  /**
   * The byte offset just past the region's last byte.
   */
  end: number;
}
/**
 * One block of a mapped pipeline and the byte range of the source it came from, which is the only part of the source an edit to this block rewrites (#97).
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "mappedBlock".
 */
export interface MappedBlock {
  block: GraphBlock;
  range: BlockRange;
}
/**
 * Something to tell a person about the mapping. The parser's warnings come first, unchanged and in their order; then the mapping's own, each naming the opaque block a stage became and why (blockId).
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "mappedWarning".
 */
export interface MappedWarning {
  /**
   * The warning, for a person to read.
   */
  message: string;
  range?: BlockRange;
  blockId?: Identifier1;
}
/**
 * A parsed source file mapped onto graph blocks (#42), which is what the graph draws for an imported pipeline. Unlike a Pipeline it may lack a source or a destination and may hold opaque unsupported-code blocks, so it is never written as a pipeline.yaml. The rules a schema cannot state are the mapping's (agent/internal/mapping): block ids are unique, blocks are in source order and their ranges do not overlap, and every opaque block's sourceText is exactly the source bytes of its range.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "mappedPipeline".
 */
export interface MappedPipeline {
  language: Language;
  /**
   * Every block, in source order. Empty when the source could not be parsed at all.
   */
  blocks: MappedBlock[];
  /**
   * The parser's warnings, unchanged and in order, then the mapping's own.
   */
  warnings: MappedWarning[];
}
/**
 * How the pipeline's own container is run. Values of secrets are never stored here, only the names of the variables the agent injects.
 *
 * This interface was referenced by `Pipeline`'s JSON-Schema
 * via the `definition` "runtimeConfiguration".
 */
export interface RuntimeConfiguration1 {
  /**
   * docker is explicit Docker networking, which is what a pipeline should normally use; host is a local-development escape hatch. Required, because which one a pipeline needs is not something to guess.
   */
  networkMode: 'docker' | 'host';
  /**
   * Project-relative .env file the agent passes to the container.
   */
  envFile?: string;
  /**
   * Names of environment variables the agent injects at runtime. Names only, so secrets never land in the pipeline file.
   */
  environmentVariableNames?: string[];
  /**
   * Log level the generated runtime starts with.
   */
  logLevel?: 'debug' | 'info' | 'warn' | 'error';
}
