#!/usr/bin/env node
// Generates every artifact derived from the JSON Schemas in schema/.
//
// A JSON Schema is the single source of truth for the model it describes.
// Nothing below is hand-written afterwards: `pnpm run generate` rewrites all of
// it, and `pnpm run generate:check` (which CI runs) regenerates and fails when
// the committed output differs, which is also what catches a hand-edit.
//
// There are fourteen schemas, and they are separate files because they describe
// separate things:
//   - schema/pipeline.schema.json   the pipeline model
//   - schema/channel.schema.json    the envelope the agent pushes over the
//                                   WebSocket channel (#5), which carries a
//                                   pipeline id but is not a pipeline
//   - schema/directory.schema.json  what the directory browsing endpoint
//                                   answers (#7), a listing or an error
//   - schema/roots.schema.json      what the project root endpoints take and
//                                   answer (#63): the root list, a request,
//                                   an authorized root or an error
//   - schema/pipelines.schema.json  what the pipeline endpoints take and
//                                   answer (#48): the pipeline list, an
//                                   opened pipeline, a create request or an
//                                   error
//   - schema/connection.schema.json what the connection endpoints take and
//                                   answer (#24): a connection record with
//                                   its credentials, an update, a delete,
//                                   the list without credentials, the name
//                                   list, or an error
//   - schema/source.schema.json     what the source file endpoints take and
//                                   answer (#87): a pipeline's source file,
//                                   a write, its answer or an error
//   - schema/parser.schema.json     what a parser reports about a source
//                                   file (#37): its stages, the regions it
//                                   could not read, and its warnings
//   - schema/workcopy.schema.json   what the working-copy endpoints take and
//                                   answer (#43): the working copies, a
//                                   review, an apply or restore report, a
//                                   snapshot, or an error
//   - schema/generated.schema.json  what the generated-files preview and
//                                   resolve endpoints take and answer (#70):
//                                   the preview, a resolve request and
//                                   report, or an error
//   - schema/deploy.schema.json     what the deploy endpoint takes and
//                                   answers (#32): a request, the deploy
//                                   report, or an error
//   - schema/import.schema.json     what the import endpoints take and
//                                   answer (#96): a request, the importable
//                                   list, a detection, an answer, or an error
//   - schema/replay.schema.json     what the replay endpoint takes and
//                                   answers (#29): a request, the result, or
//                                   an error
//   - schema/conflicts.schema.json  what the conflict query and resolve
//                                   endpoints take and answer (#44): the
//                                   report, a resolve request and what it
//                                   answers, or an error
//   - schema/messages.schema.json   a pipeline's saved message sets file and
//                                   what the messages endpoints take and
//                                   answer (#28): the list, a set, a write or
//                                   delete, its answer, or an error
// Each one generates the same four artifacts: TypeScript types, Zod schemas,
// the raw schema as a module, and Go structs plus a copy of the schema the Go
// module can embed.
//
// One artifact is not from a schema: acorn's dist/acorn.mjs, at the exact
// version the root package.json pins, is copied to
// agent/internal/tsparser/acorn.mjs, which the TypeScript parser sidecar
// (#39) embeds and sends to node ahead of its own script.
//
// Generators, pinned so the step is reproducible:
//   - json-schema-to-typescript  -> TypeScript interfaces  (root devDependency)
//   - json-schema-to-zod         -> Zod schemas            (root devDependency)
//   - go-jsonschema              -> Go structs             (tool directive in agent/go.mod)
//
// Two notes on the generated Zod:
//   - a `default` becomes `.default(...)`, so parsing fills the value in. That
//     makes a defaulted property optional on input, which is only the same
//     thing the JSON Schema says while no required property carries a default;
//     the check below refuses a schema where one does, because that is exactly
//     where Zod and a JSON Schema validator would start disagreeing.
//   - every `$ref` becomes a reference to the matching generated constant
//     instead of an inlined copy, which keeps one named schema per definition.

import { execFileSync } from 'node:child_process';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import process from 'node:process';
import { fileURLToPath } from 'node:url';

import { compile } from 'json-schema-to-typescript';
import { jsonSchemaToZod } from 'json-schema-to-zod';
import { format, resolveConfig } from 'prettier';

const repoRoot = dirname(dirname(fileURLToPath(import.meta.url)));
const tsOutDir = join(repoRoot, 'packages', 'schema', 'src', 'generated');

/**
 * Every schema and where its output goes. `prefix` names the TypeScript files
 * and the raw-schema constant; `rootName` is the root type on both sides, and
 * the Zod constant for the root is `<camelCase rootName>Schema`, which is how
 * `pipelineSchema` keeps the name it has always had.
 */
const schemas = [
  {
    file: 'pipeline.schema.json',
    prefix: 'pipeline',
    rootName: 'Pipeline',
    rootConst: 'pipelineSchema',
    rawConst: 'pipelineJsonSchema',
    goPackage: 'pipeline',
    goDir: join('agent', 'internal', 'pipeline'),
    // The mapped pipeline (#42) and its opaque block are definitions a
    // Pipeline does not refer to, and the graph needs their types.
    unreachableDefinitions: true,
  },
  {
    file: 'channel.schema.json',
    prefix: 'channel',
    rootName: 'ChannelMessage',
    rootConst: 'channelMessageSchema',
    rawConst: 'channelJsonSchema',
    goPackage: 'channel',
    goDir: join('agent', 'internal', 'channel'),
    // The status payload (#35) is a definition the open channelPayload does
    // not refer to, and a client needs its type as much as the envelope's,
    // so the TypeScript side is generated for every definition.
    unreachableDefinitions: true,
  },
  {
    file: 'directory.schema.json',
    prefix: 'directory',
    rootName: 'DirectoryListing',
    rootConst: 'directoryListingSchema',
    rawConst: 'directoryJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    // The error answer is a definition nothing in the listing refers to, and
    // a client needs its type as much as the listing's, so the TypeScript
    // side is generated for every definition rather than only the reachable
    // ones.
    unreachableDefinitions: true,
  },
  {
    file: 'roots.schema.json',
    prefix: 'roots',
    rootName: 'RootList',
    rootConst: 'rootListSchema',
    rawConst: 'rootsJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    // httpapi already holds the directory schema's models_gen.go, so this one
    // gets a file of its own beside it.
    goFile: 'roots_models_gen.go',
    // The request, the authorized answer and the error are definitions the
    // list does not refer to, and a client needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'pipelines.schema.json',
    prefix: 'pipelines',
    rootName: 'PipelineList',
    rootConst: 'pipelineListSchema',
    rawConst: 'pipelinesJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'pipelines_models_gen.go',
    // The open answer, the create request and the error are definitions the
    // list does not refer to, and a client needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'connection.schema.json',
    prefix: 'connection',
    rootName: 'ConnectionList',
    rootConst: 'connectionListSchema',
    rawConst: 'connectionJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'connections_models_gen.go',
    // internal/connections validates a connection against the schema itself,
    // and httpapi may not import embed, so that package gets a copy of its
    // own to embed. It gets no Go structs: the generated Connection holds the
    // credentials as strings, and the store holds them as secrets.Secret.
    extraSchemaCopies: [join('agent', 'internal', 'connections')],
    // The record, the update, the delete, the name list and the error are
    // definitions the list does not refer to, and a client needs them all.
    unreachableDefinitions: true,
  },
  {
    file: 'source.schema.json',
    prefix: 'source',
    rootName: 'SourceFile',
    rootConst: 'sourceFileSchema',
    rawConst: 'sourceJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'sources_models_gen.go',
    // The write request, its answer and the error are definitions the read
    // answer does not refer to, and a client needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'parser.schema.json',
    prefix: 'parser',
    rootName: 'ParserResult',
    rootConst: 'parserResultSchema',
    rawConst: 'parserJsonSchema',
    goPackage: 'parser',
    goDir: join('agent', 'internal', 'parser'),
  },
  {
    file: 'workcopy.schema.json',
    prefix: 'workcopy',
    rootName: 'WorkcopyList',
    rootConst: 'workcopyListSchema',
    rawConst: 'workcopyJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'workcopies_models_gen.go',
    // The review, the requests, the report and the error are definitions the
    // list does not refer to, and a client needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'generated.schema.json',
    prefix: 'generated',
    rootName: 'GeneratedPreview',
    rootConst: 'generatedPreviewSchema',
    rawConst: 'generatedJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'generated_models_gen.go',
    // The resolve request, the report and the error are definitions the
    // preview does not refer to, and a client needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'deploy.schema.json',
    prefix: 'deploy',
    rootName: 'DeployRequest',
    rootConst: 'deployRequestSchema',
    rawConst: 'deployJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'deploy_models_gen.go',
    // The report, its steps and problem and the error are definitions the
    // request does not refer to, and a client needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'import.schema.json',
    prefix: 'import',
    rootName: 'ImportRequest',
    rootConst: 'importRequestSchema',
    rawConst: 'importJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'import_models_gen.go',
    // The list, the detection, the answer and the error are definitions the
    // request does not refer to, and a client needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'replay.schema.json',
    prefix: 'replay',
    rootName: 'ReplayRequest',
    rootConst: 'replayRequestSchema',
    rawConst: 'replayJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'replay_models_gen.go',
    // The result, its message entries, stages, payloads, divergences and
    // the error are definitions the request does not refer to, and a
    // client needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'conflicts.schema.json',
    prefix: 'conflicts',
    rootName: 'ConflictResolveRequest',
    rootConst: 'conflictResolveRequestSchema',
    rawConst: 'conflictsJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'conflicts_models_gen.go',
    // The report, its files and findings, what a resolve answers and the
    // error are definitions the request does not refer to, and a client
    // needs every one of them.
    unreachableDefinitions: true,
  },
  {
    file: 'messages.schema.json',
    prefix: 'messages',
    rootName: 'MessagesFile',
    rootConst: 'messagesFileSchema',
    rawConst: 'messagesJsonSchema',
    goPackage: 'httpapi',
    goDir: join('agent', 'internal', 'httpapi'),
    goFile: 'messages_models_gen.go',
    // The list, the set, the requests, the answer and the error are
    // definitions the file does not refer to, and a client needs every one
    // of them.
    unreachableDefinitions: true,
  },
];

const banner = (schemaFile, relativeSelf) =>
  [
    `// Code generated from schema/${schemaFile} by scripts/generate-schema.mjs.`,
    `// DO NOT EDIT. Run \`pnpm run generate\` instead; CI fails when ${relativeSelf} is stale.`,
    '',
  ].join('\n');

// --- helpers over one schema -------------------------------------------------

/**
 * The helpers that need to see one schema's `$defs`, bound to that schema.
 * They are a closure rather than top-level functions so that two schemas
 * cannot see each other's definitions: a `$ref` is local by construction.
 */
const helpersFor = (schema) => {
  const defs = schema.$defs ?? {};

  const defNameOf = (ref) => {
    const match = /^#\/\$defs\/([^/]+)$/.exec(ref);
    if (match === null) {
      throw new Error(
        `only local #/$defs/<name> references are supported, got ${ref}`,
      );
    }
    const name = match[1];
    if (!(name in defs)) {
      throw new Error(`dangling reference ${ref}`);
    }
    return name;
  };

  const constNameOf = (defName) => `${defName}Schema`;

  /** Every #/$defs/<name> reached from a node, however deeply nested. */
  const referencedDefs = (node, found = new Set()) => {
    if (Array.isArray(node)) {
      for (const item of node) referencedDefs(item, found);
      return found;
    }
    if (node === null || typeof node !== 'object') return found;
    for (const [key, value] of Object.entries(node)) {
      if (key === '$ref' && typeof value === 'string') {
        found.add(defNameOf(value));
        continue;
      }
      referencedDefs(value, found);
    }
    return found;
  };

  /** Definitions ordered so a constant is always declared before it is used. */
  const orderedDefNames = () => {
    const ordered = [];
    const state = new Map();
    const visit = (name, trail) => {
      const seen = state.get(name);
      if (seen === 'done') return;
      if (seen === 'visiting') {
        throw new Error(
          `cycle through $defs: ${[...trail, name].join(' -> ')}`,
        );
      }
      state.set(name, 'visiting');
      for (const dep of referencedDefs(defs[name])) {
        visit(dep, [...trail, name]);
      }
      state.set(name, 'done');
      ordered.push(name);
    };
    for (const name of Object.keys(defs)) visit(name, []);
    return ordered;
  };

  /**
   * Recognizes `oneOf` over references whose branches all pin the same property
   * to a single value, which is what makes the union discriminated. Returns the
   * discriminator and the branch definition names, or null.
   */
  const discriminatedUnionOf = (node) => {
    if (!Array.isArray(node.oneOf) || node.oneOf.length < 2) return null;
    const branches = [];
    let property = null;
    for (const branch of node.oneOf) {
      if (
        branch === null ||
        typeof branch !== 'object' ||
        Object.keys(branch).length !== 1 ||
        typeof branch.$ref !== 'string'
      ) {
        return null;
      }
      const branchName = defNameOf(branch.$ref);
      const target = defs[branchName];
      const discriminators = Object.entries(target.properties ?? {}).filter(
        ([name, subSchema]) =>
          Array.isArray(subSchema.enum) &&
          subSchema.enum.length === 1 &&
          (target.required ?? []).includes(name),
      );
      if (discriminators.length !== 1) return null;
      const [name] = discriminators[0];
      if (property === null) property = name;
      else if (property !== name) return null;
      branches.push(branchName);
    }
    return { property, branches };
  };

  return {
    defs,
    defNameOf,
    constNameOf,
    orderedDefNames,
    discriminatedUnionOf,
  };
};

/**
 * A required property with a `default` would be optional in the generated Zod
 * and required in the schema, so the two sides would disagree about a document
 * that leaves it out. Refuse it instead of generating the disagreement.
 */
const assertNoDefaultOnRequired = (node, path) => {
  if (Array.isArray(node)) {
    node.forEach((item, index) => {
      assertNoDefaultOnRequired(item, `${path}/${index}`);
    });
    return;
  }
  if (node === null || typeof node !== 'object') return;
  const required = Array.isArray(node.required) ? node.required : [];
  for (const [name, sub] of Object.entries(node.properties ?? {})) {
    if (
      required.includes(name) &&
      sub !== null &&
      typeof sub === 'object' &&
      'default' in sub
    ) {
      throw new Error(
        `${path}/properties/${name} is required and has a default; ` +
          'a required property must not carry one',
      );
    }
  }
  for (const [key, value] of Object.entries(node)) {
    assertNoDefaultOnRequired(value, `${path}/${key}`);
  }
};

/**
 * The channel envelope carries a pipeline id, and the pipeline model defines
 * what an identifier is. The two files cannot share a `$ref` (a reference is
 * local, which is what keeps each schema self-contained and embeddable), so the
 * pattern is written twice and this is what keeps the copy honest: a change to
 * the identifier pattern on either side fails generation instead of quietly
 * letting the channel accept an id the model rejects.
 */
const assertThePipelineIDPatternMatches = (byFile) => {
  const identifier = byFile['pipeline.schema.json']?.$defs?.identifier?.pattern;
  const carried = byFile['channel.schema.json']?.$defs?.pipelineId?.pattern;
  if (identifier === undefined || carried === undefined) {
    throw new Error(
      'the identifier pattern or the channel pipelineId pattern is gone, so nothing is holding the two schemas to the same ids',
    );
  }
  if (identifier !== carried) {
    throw new Error(
      [
        'the channel envelope and the pipeline model disagree about what a pipeline id is:',
        `  schema/pipeline.schema.json $defs/identifier/pattern  ${identifier}`,
        `  schema/channel.schema.json  $defs/pipelineId/pattern   ${carried}`,
        'Make them the same, so a message cannot name an id no pipeline can have.',
      ].join('\n'),
    );
  }
};

/**
 * The pipeline list reports an unavailable root with the same reasons the
 * roots endpoints do, so the page can say it in the same words. The two enums
 * are in separate files for the reason the id pattern is, and this keeps the
 * copy honest the same way.
 */
const assertTheRootReasonsMatch = (byFile) => {
  const roots = byFile['roots.schema.json']?.$defs?.rootUnavailableReason?.enum;
  const listed =
    byFile['pipelines.schema.json']?.$defs?.pipelineRootReason?.enum;
  if (!Array.isArray(roots) || !Array.isArray(listed)) {
    throw new Error(
      'the roots rootUnavailableReason or the pipelines pipelineRootReason enum is gone, so nothing is holding them to the same reasons',
    );
  }
  if (JSON.stringify(roots) !== JSON.stringify(listed)) {
    throw new Error(
      [
        'the pipeline list and the roots endpoints disagree about why a root is unavailable:',
        `  schema/roots.schema.json     $defs/rootUnavailableReason/enum  ${JSON.stringify(roots)}`,
        `  schema/pipelines.schema.json $defs/pipelineRootReason/enum     ${JSON.stringify(listed)}`,
      ].join('\n'),
    );
  }
};

/**
 * A pipeline's Kafka block names a connection, and the connection schema
 * defines what a connection's name is. The two files cannot share a `$ref`,
 * so the rule is written twice and this keeps the copies the same: a name one
 * accepts and the other refuses would make a reference no connection can
 * satisfy, or a connection no pipeline can name.
 */
const assertTheConnectionNameRulesMatch = (byFile) => {
  const rule = (node) =>
    node === undefined
      ? undefined
      : JSON.stringify({
          type: node.type,
          minLength: node.minLength,
          maxLength: node.maxLength,
          pattern: node.pattern,
        });
  const named = rule(
    byFile['pipeline.schema.json']?.$defs?.kafkaConnectionName,
  );
  const own = rule(byFile['connection.schema.json']?.$defs?.connectionName);
  if (named === undefined || own === undefined) {
    throw new Error(
      'the pipeline kafkaConnectionName or the connection connectionName definition is gone, so nothing is holding the two schemas to the same names',
    );
  }
  if (named !== own) {
    throw new Error(
      [
        'a pipeline and the connection store disagree about what a connection name is:',
        `  schema/pipeline.schema.json   $defs/kafkaConnectionName  ${named}`,
        `  schema/connection.schema.json $defs/connectionName       ${own}`,
        'Make them the same, so a pipeline cannot name a connection no connection can be called.',
      ].join('\n'),
    );
  }
};

/**
 * The connectivity probe may name a topic, and the pipeline model defines
 * what a topic is. The two files cannot share a `$ref`, so the rule is written
 * twice and this keeps the copies the same: a topic a probe could ask about
 * and a pipeline could not use, or the other way round, would be two answers
 * to one question.
 */
const assertTheTopicRulesMatch = (byFile) => {
  const rule = (node) =>
    node === undefined
      ? undefined
      : JSON.stringify({
          type: node.type,
          minLength: node.minLength,
          maxLength: node.maxLength,
          pattern: node.pattern,
        });
  const pipeline = rule(byFile['pipeline.schema.json']?.$defs?.kafkaTopic);
  const probe = rule(byFile['connection.schema.json']?.$defs?.connectionTopic);
  if (pipeline === undefined || probe === undefined) {
    throw new Error(
      'the pipeline kafkaTopic or the connection connectionTopic definition is gone, so nothing is holding the two schemas to the same topics',
    );
  }
  if (pipeline !== probe) {
    throw new Error(
      [
        'a pipeline and the connectivity probe disagree about what a topic is:',
        `  schema/pipeline.schema.json   $defs/kafkaTopic      ${pipeline}`,
        `  schema/connection.schema.json $defs/connectionTopic  ${probe}`,
        'Make them the same, so a probe cannot ask about a topic no pipeline can use.',
      ].join('\n'),
    );
  }
};

/**
 * A reference check reports a pipeline the list could not read with the
 * list's own reason, so the connection schema's unchecked reasons start with
 * the pipeline list's unreadable kinds, in the same order.
 */
const assertTheUncheckedReasonsMatch = (byFile) => {
  const kinds = byFile['pipelines.schema.json']?.$defs?.unreadableKind?.enum;
  const reasons =
    byFile['connection.schema.json']?.$defs?.uncheckedReason?.enum;
  if (!Array.isArray(kinds) || !Array.isArray(reasons)) {
    throw new Error(
      'the pipelines unreadableKind or the connection uncheckedReason enum is gone, so nothing is holding them to the same reasons',
    );
  }
  if (
    JSON.stringify(reasons.slice(0, kinds.length)) !== JSON.stringify(kinds)
  ) {
    throw new Error(
      [
        'the connection reference check and the pipeline list disagree about why a pipeline did not load:',
        `  schema/pipelines.schema.json  $defs/unreadableKind/enum   ${JSON.stringify(kinds)}`,
        `  schema/connection.schema.json $defs/uncheckedReason/enum  ${JSON.stringify(reasons)}`,
      ].join('\n'),
    );
  }
};

/**
 * The source endpoints address a file by a custom-code block's path and
 * answer an unavailable root as the open route does, so the source schema
 * copies the pipeline schema's customCodeReference path rule and the pipeline
 * endpoints' root reasons. The files cannot share a `$ref`, and this keeps the
 * copies the same.
 */
const assertTheSourceCopiesMatch = (byFile) => {
  const rule = (node) =>
    node === undefined
      ? undefined
      : JSON.stringify({
          type: node.type,
          minLength: node.minLength,
          maxLength: node.maxLength,
          pattern: node.pattern,
        });
  const named = rule(
    byFile['pipeline.schema.json']?.$defs?.customCodeReference?.properties
      ?.path,
  );
  const own = rule(byFile['source.schema.json']?.$defs?.sourcePath);
  const opened =
    byFile['pipelines.schema.json']?.$defs?.pipelineRootReason?.enum;
  const reasons = byFile['source.schema.json']?.$defs?.sourceRootReason?.enum;
  if (
    named === undefined ||
    own === undefined ||
    !Array.isArray(opened) ||
    !Array.isArray(reasons)
  ) {
    throw new Error(
      'the pipeline customCodeReference path, the source sourcePath, the pipelines pipelineRootReason or the source sourceRootReason is gone, so nothing is holding the copies to the same rules',
    );
  }
  if (named !== own) {
    throw new Error(
      [
        'a custom-code block and the source endpoints disagree about what a source path is:',
        `  schema/pipeline.schema.json $defs/customCodeReference/properties/path  ${named}`,
        `  schema/source.schema.json   $defs/sourcePath                           ${own}`,
      ].join('\n'),
    );
  }
  if (JSON.stringify(opened) !== JSON.stringify(reasons)) {
    throw new Error(
      [
        'the source endpoints and the open route disagree about why a root is unavailable:',
        `  schema/pipelines.schema.json $defs/pipelineRootReason/enum  ${JSON.stringify(opened)}`,
        `  schema/source.schema.json    $defs/sourceRootReason/enum    ${JSON.stringify(reasons)}`,
      ].join('\n'),
    );
  }
};

/**
 * The working-copy endpoints (#43) name a staged file by the source
 * endpoints' path rule and say why a root is unavailable in their words, and
 * the files cannot share a `$ref`; this keeps the two copies the same.
 */
const assertTheWorkcopyCopiesMatch = (byFile) => {
  const rule = (node) =>
    node === undefined
      ? undefined
      : JSON.stringify({
          type: node.type,
          minLength: node.minLength,
          maxLength: node.maxLength,
          pattern: node.pattern,
        });
  const source = rule(byFile['source.schema.json']?.$defs?.sourcePath);
  const own = rule(byFile['workcopy.schema.json']?.$defs?.workcopyPath);
  const reasons = byFile['source.schema.json']?.$defs?.sourceRootReason?.enum;
  const copied =
    byFile['workcopy.schema.json']?.$defs?.workcopyRootReason?.enum;
  if (
    source === undefined ||
    own === undefined ||
    !Array.isArray(reasons) ||
    !Array.isArray(copied)
  ) {
    throw new Error(
      'the source sourcePath or sourceRootReason, or the workcopy workcopyPath or workcopyRootReason, is gone, so nothing is holding the copies to the same rules',
    );
  }
  if (source !== own || JSON.stringify(reasons) !== JSON.stringify(copied)) {
    throw new Error(
      [
        'the working-copy endpoints and the source endpoints disagree:',
        `  schema/source.schema.json   $defs/sourcePath ${source}, $defs/sourceRootReason ${JSON.stringify(reasons)}`,
        `  schema/workcopy.schema.json $defs/workcopyPath ${own}, $defs/workcopyRootReason ${JSON.stringify(copied)}`,
      ].join('\n'),
    );
  }
};

/**
 * The generated-files endpoints (#70) say why a root is unavailable in the
 * open route's words, and the files cannot share a `$ref`; this keeps the
 * copy the same.
 */
const assertTheGeneratedCopiesMatch = (byFile) => {
  const opened =
    byFile['pipelines.schema.json']?.$defs?.pipelineRootReason?.enum;
  const copied =
    byFile['generated.schema.json']?.$defs?.generatedRootReason?.enum;
  if (!Array.isArray(opened) || !Array.isArray(copied)) {
    throw new Error(
      'the pipelines pipelineRootReason or the generated generatedRootReason is gone, so nothing is holding the copies to the same reasons',
    );
  }
  if (JSON.stringify(opened) !== JSON.stringify(copied)) {
    throw new Error(
      [
        'the generated-files endpoints and the open route disagree about why a root is unavailable:',
        `  schema/pipelines.schema.json $defs/pipelineRootReason/enum  ${JSON.stringify(opened)}`,
        `  schema/generated.schema.json $defs/generatedRootReason/enum  ${JSON.stringify(copied)}`,
      ].join('\n'),
    );
  }
};

/**
 * The deploy endpoint (#32) says why a root is unavailable in the open
 * route's words, and the files cannot share a `$ref`; this keeps the copy
 * the same.
 */
const assertTheDeployCopiesMatch = (byFile) => {
  const opened =
    byFile['pipelines.schema.json']?.$defs?.pipelineRootReason?.enum;
  const copied = byFile['deploy.schema.json']?.$defs?.deployRootReason?.enum;
  if (!Array.isArray(opened) || !Array.isArray(copied)) {
    throw new Error(
      'the pipelines pipelineRootReason or the deploy deployRootReason is gone, so nothing is holding the copies to the same reasons',
    );
  }
  if (JSON.stringify(opened) !== JSON.stringify(copied)) {
    throw new Error(
      [
        'the deploy endpoint and the open route disagree about why a root is unavailable:',
        `  schema/pipelines.schema.json $defs/pipelineRootReason/enum  ${JSON.stringify(opened)}`,
        `  schema/deploy.schema.json     $defs/deployRootReason/enum    ${JSON.stringify(copied)}`,
      ].join('\n'),
    );
  }
};

/**
 * The deploy status carries the runtime state and its reason (#35) in the
 * deploy schema's words, copied from the channel schema's canonical enums
 * because the files cannot share a `$ref`; this keeps both copies the same,
 * so a state or reason the channel publishes cannot be one the deploy status
 * rejects, or the other way round.
 */
const assertTheStatusCopiesMatch = (byFile) => {
  const states = byFile['channel.schema.json']?.$defs?.runtimeState?.enum;
  const copiedStates =
    byFile['deploy.schema.json']?.$defs?.deployRuntimeState?.enum;
  const reasons = byFile['channel.schema.json']?.$defs?.statusReason?.enum;
  const copiedReasons =
    byFile['deploy.schema.json']?.$defs?.deployStatusReason?.enum;
  if (
    !Array.isArray(states) ||
    !Array.isArray(copiedStates) ||
    !Array.isArray(reasons) ||
    !Array.isArray(copiedReasons)
  ) {
    throw new Error(
      'the channel runtimeState or statusReason, or the deploy deployRuntimeState or deployStatusReason, is gone, so nothing is holding the copies to the same runtime states and reasons',
    );
  }
  if (
    JSON.stringify(states) !== JSON.stringify(copiedStates) ||
    JSON.stringify(reasons) !== JSON.stringify(copiedReasons)
  ) {
    throw new Error(
      [
        'the deploy status and the channel status payload disagree about runtime states or reasons:',
        `  schema/channel.schema.json $defs/runtimeState/enum        ${JSON.stringify(states)}`,
        `  schema/deploy.schema.json  $defs/deployRuntimeState/enum  ${JSON.stringify(copiedStates)}`,
        `  schema/channel.schema.json $defs/statusReason/enum        ${JSON.stringify(reasons)}`,
        `  schema/deploy.schema.json  $defs/deployStatusReason/enum  ${JSON.stringify(copiedReasons)}`,
      ].join('\n'),
    );
  }
};

/**
 * The import endpoints (#96) say why a root is unavailable in the open
 * route's words, and the edit route (#97) names a block by the pipeline
 * model's identifier rule; the files cannot share a `$ref`, so this keeps
 * both copies the same.
 */
const assertTheImportCopiesMatch = (byFile) => {
  const opened =
    byFile['pipelines.schema.json']?.$defs?.pipelineRootReason?.enum;
  const copied = byFile['import.schema.json']?.$defs?.importRootReason?.enum;
  if (!Array.isArray(opened) || !Array.isArray(copied)) {
    throw new Error(
      'the pipelines pipelineRootReason or the import importRootReason is gone, so nothing is holding the copies to the same reasons',
    );
  }
  if (JSON.stringify(opened) !== JSON.stringify(copied)) {
    throw new Error(
      [
        'the import endpoints and the open route disagree about why a root is unavailable:',
        `  schema/pipelines.schema.json $defs/pipelineRootReason/enum  ${JSON.stringify(opened)}`,
        `  schema/import.schema.json     $defs/importRootReason/enum    ${JSON.stringify(copied)}`,
      ].join('\n'),
    );
  }
  const rule = (node) =>
    node === undefined
      ? undefined
      : JSON.stringify({
          type: node.type,
          minLength: node.minLength,
          maxLength: node.maxLength,
          pattern: node.pattern,
        });
  const identifier = rule(byFile['pipeline.schema.json']?.$defs?.identifier);
  const editBlockId = rule(
    byFile['import.schema.json']?.$defs?.importEditBlockId,
  );
  if (identifier === undefined || editBlockId === undefined) {
    throw new Error(
      'the pipeline identifier or the import importEditBlockId is gone, so nothing is holding the copies to the same rule',
    );
  }
  if (identifier !== editBlockId) {
    throw new Error(
      [
        'the import edit route and the pipeline model disagree about what a block id is:',
        `  schema/pipeline.schema.json $defs/identifier         ${identifier}`,
        `  schema/import.schema.json   $defs/importEditBlockId  ${editBlockId}`,
      ].join('\n'),
    );
  }
};

/**
 * The replay endpoint (#29) says why a root is unavailable in the open
 * route's words, and takes the messages it replays in the sampler's own
 * shape (#26), so a sampled message can be replayed unchanged. The files
 * cannot share a `$ref`; this keeps both copies the same.
 */
const assertTheReplayCopiesMatch = (byFile) => {
  const opened =
    byFile['pipelines.schema.json']?.$defs?.pipelineRootReason?.enum;
  const copied = byFile['replay.schema.json']?.$defs?.replayRootReason?.enum;
  if (!Array.isArray(opened) || !Array.isArray(copied)) {
    throw new Error(
      'the pipelines pipelineRootReason or the replay replayRootReason is gone, so nothing is holding the copies to the same reasons',
    );
  }
  if (JSON.stringify(opened) !== JSON.stringify(copied)) {
    throw new Error(
      [
        'the replay endpoint and the open route disagree about why a root is unavailable:',
        `  schema/pipelines.schema.json $defs/pipelineRootReason/enum  ${JSON.stringify(opened)}`,
        `  schema/replay.schema.json     $defs/replayRootReason/enum    ${JSON.stringify(copied)}`,
      ].join('\n'),
    );
  }
  // The message a replay takes is the message a sample answers: every
  // property of the sampler's shapes, with the same rules, so a sampled
  // message validates as a replay message as it stands. The two honesty
  // fields the sampler always sets are optional here, which is the only
  // difference and is why `required` is not compared.
  //
  // The rules are compared, not the prose: a description says the same
  // thing in each file's own words, and a reference points at each file's
  // own copy of the shape it names, which this normalization folds away so
  // that the shapes themselves are what is compared.
  const rules = (value) => {
    const seen = JSON.stringify(value, (key, member) =>
      key === 'description' ? undefined : member,
    );
    return seen
      .replaceAll('#/$defs/sampled', '#/$defs/SHARED-')
      .replaceAll('#/$defs/replay', '#/$defs/SHARED-')
      .replaceAll('SHARED-Header', 'SHARED-header')
      .replaceAll('SHARED-Encoding', 'SHARED-encoding');
  };
  for (const [sampledName, replayName] of [
    ['sampledMessage', 'replayMessage'],
    ['sampledHeader', 'replayHeader'],
  ]) {
    const sampled = byFile['connection.schema.json']?.$defs?.[sampledName];
    const replayed = byFile['replay.schema.json']?.$defs?.[replayName];
    if (
      sampled?.properties === undefined ||
      replayed?.properties === undefined
    ) {
      throw new Error(
        `the connection ${sampledName} or the replay ${replayName} is gone, so nothing is holding the copies to the same message shape`,
      );
    }
    for (const [name, value] of Object.entries(sampled.properties)) {
      const here = rules(value);
      const there =
        replayed.properties[name] === undefined
          ? '(absent)'
          : rules(replayed.properties[name]);
      if (here !== there) {
        throw new Error(
          [
            `the replay endpoint and the sampler disagree about a message's ${name}:`,
            `  schema/connection.schema.json $defs/${sampledName}/properties/${name}  ${here}`,
            `  schema/replay.schema.json     $defs/${replayName}/properties/${name}   ${there}`,
          ].join('\n'),
        );
      }
    }
  }
  const sampledEncoding =
    byFile['connection.schema.json']?.$defs?.sampledEncoding?.enum;
  const replayEncoding =
    byFile['replay.schema.json']?.$defs?.replayEncoding?.enum;
  if (JSON.stringify(sampledEncoding) !== JSON.stringify(replayEncoding)) {
    throw new Error(
      'the replay endpoint and the sampler disagree about how a byte field is spelled',
    );
  }
};

/**
 * The conflict endpoints (#44) say why a root is unavailable in the open
 * route's words, name a source file by the source endpoints' path rule and a
 * block by the pipeline model's identifier rule, and the files cannot share a
 * `$ref`; this keeps the three copies the same.
 */
const assertTheConflictCopiesMatch = (byFile) => {
  const opened =
    byFile['pipelines.schema.json']?.$defs?.pipelineRootReason?.enum;
  const copied =
    byFile['conflicts.schema.json']?.$defs?.conflictRootReason?.enum;
  const rule = (node) =>
    node === undefined
      ? undefined
      : JSON.stringify({
          type: node.type,
          minLength: node.minLength,
          maxLength: node.maxLength,
          pattern: node.pattern,
        });
  const sourcePath = rule(byFile['source.schema.json']?.$defs?.sourcePath);
  const ownPath = rule(byFile['conflicts.schema.json']?.$defs?.conflictPath);
  const identifier = rule(byFile['pipeline.schema.json']?.$defs?.identifier);
  const ownBlockId = rule(
    byFile['conflicts.schema.json']?.$defs?.conflictBlockId,
  );
  if (
    !Array.isArray(opened) ||
    !Array.isArray(copied) ||
    sourcePath === undefined ||
    ownPath === undefined ||
    identifier === undefined ||
    ownBlockId === undefined
  ) {
    throw new Error(
      'one of the pipelines pipelineRootReason, the conflicts conflictRootReason, the source sourcePath, the conflicts conflictPath, the pipeline identifier or the conflicts conflictBlockId is gone, so nothing is holding the copies to the same rules',
    );
  }
  if (JSON.stringify(opened) !== JSON.stringify(copied)) {
    throw new Error(
      [
        'the conflict endpoints and the open route disagree about why a root is unavailable:',
        `  schema/pipelines.schema.json $defs/pipelineRootReason/enum  ${JSON.stringify(opened)}`,
        `  schema/conflicts.schema.json  $defs/conflictRootReason/enum  ${JSON.stringify(copied)}`,
      ].join('\n'),
    );
  }
  if (sourcePath !== ownPath) {
    throw new Error(
      [
        'the conflict endpoints and the source endpoints disagree about what a source path is:',
        `  schema/source.schema.json    $defs/sourcePath    ${sourcePath}`,
        `  schema/conflicts.schema.json $defs/conflictPath  ${ownPath}`,
      ].join('\n'),
    );
  }
  if (identifier !== ownBlockId) {
    throw new Error(
      [
        'the conflict endpoints and the pipeline model disagree about what a block id is:',
        `  schema/pipeline.schema.json  $defs/identifier       ${identifier}`,
        `  schema/conflicts.schema.json $defs/conflictBlockId  ${ownBlockId}`,
      ].join('\n'),
    );
  }
};

/**
 * The messages endpoints (#28) hash their file as the source endpoints do,
 * say why a root is unavailable in their words, and store a message's bytes
 * and headers in the sampler's spelling (#26), so a sampled header pastes as
 * it stands. The files cannot share a `$ref`; this keeps the copies the same.
 */
const assertTheMessagesCopiesMatch = (byFile) => {
  const source = byFile['source.schema.json']?.$defs;
  const sampled = byFile['connection.schema.json']?.$defs;
  const own = byFile['messages.schema.json']?.$defs;
  const hash = (node) =>
    node === undefined
      ? undefined
      : JSON.stringify({ type: node.type, pattern: node.pattern });
  const pairs = [
    [
      'source.schema.json $defs/sourceSha256',
      hash(source?.sourceSha256),
      'messages.schema.json $defs/messagesSha256',
      hash(own?.messagesSha256),
    ],
    [
      'source.schema.json $defs/sourceRootReason/enum',
      JSON.stringify(source?.sourceRootReason?.enum),
      'messages.schema.json $defs/messagesRootReason/enum',
      JSON.stringify(own?.messagesRootReason?.enum),
    ],
    [
      'connection.schema.json $defs/sampledEncoding/enum',
      JSON.stringify(sampled?.sampledEncoding?.enum),
      'messages.schema.json $defs/storedEncoding/enum',
      JSON.stringify(own?.storedEncoding?.enum),
    ],
  ];
  // A header is compared by its rules, not its prose, with each file's
  // reference to its own encoding folded away, as the replay check does.
  const header = (node) =>
    node === undefined
      ? undefined
      : JSON.stringify(
          {
            type: node.type,
            additionalProperties: node.additionalProperties,
            required: node.required,
            properties: node.properties,
          },
          (key, member) => (key === 'description' ? undefined : member),
        )
          .replaceAll('#/$defs/sampledEncoding', '#/$defs/SHARED-encoding')
          .replaceAll('#/$defs/storedEncoding', '#/$defs/SHARED-encoding');
  pairs.push([
    'connection.schema.json $defs/sampledHeader',
    header(sampled?.sampledHeader),
    'messages.schema.json $defs/storedHeader',
    header(own?.storedHeader),
  ]);
  for (const [thereName, there, hereName, here] of pairs) {
    if (there === undefined || here === undefined) {
      throw new Error(
        `${thereName} or ${hereName} is gone, so nothing is holding the copies to the same rules`,
      );
    }
    if (there !== here) {
      throw new Error(
        [
          'the messages endpoints disagree with the rule they copy:',
          `  schema/${thereName}  ${there}`,
          `  schema/${hereName}  ${here}`,
        ].join('\n'),
      );
    }
  }
};

/**
 * A parser stage is a pipeline step, so the contract's stage types copy the
 * step type discriminators of the pipeline schema: every definition there
 * whose required `type` is pinned to one value. The files cannot share a
 * `$ref`, and this keeps the copy the same set, so a new block type cannot be
 * added to the model without the parsers being able to report it.
 */
const assertTheParserStageTypesMatch = (byFile) => {
  const defs = byFile['pipeline.schema.json']?.$defs ?? {};
  // The opaque unsupportedCode block (#42) is pinned the same way, but it is
  // what the mapping makes of a region no parser recognized, never a stage a
  // parser reports, so it is left out.
  const discriminators = Object.values(defs)
    .filter(
      (node) =>
        Array.isArray(node?.properties?.type?.enum) &&
        node.properties.type.enum.length === 1 &&
        (node.required ?? []).includes('type'),
    )
    .map((node) => node.properties.type.enum[0])
    .filter((discriminator) => discriminator !== 'unsupportedCode');
  const copied = byFile['parser.schema.json']?.$defs?.parserStageType?.enum;
  if (discriminators.length === 0 || !Array.isArray(copied)) {
    throw new Error(
      'the pipeline step discriminators or the parser parserStageType enum is gone, so nothing is holding the parser contract to the step types',
    );
  }
  const sorted = (list) => JSON.stringify([...list].sort());
  if (
    sorted(discriminators) !== sorted(copied) ||
    new Set(copied).size !== copied.length
  ) {
    throw new Error(
      [
        'the parser contract and the pipeline model disagree about what a step type is:',
        `  schema/pipeline.schema.json the type discriminators  ${sorted(discriminators)}`,
        `  schema/parser.schema.json   $defs/parserStageType/enum  ${JSON.stringify(copied)}`,
      ].join('\n'),
    );
  }
};

// --- Zod ---------------------------------------------------------------------

const zodModuleFor = (schema, spec) => {
  const {
    defs,
    defNameOf,
    constNameOf,
    orderedDefNames,
    discriminatedUnionOf,
  } = helpersFor(schema);

  const parserOverride = (node) =>
    typeof node?.$ref === 'string'
      ? constNameOf(defNameOf(node.$ref))
      : undefined;

  const zodExpression = (node) =>
    jsonSchemaToZod(node, { module: 'none', parserOverride });

  const parts = [
    banner(spec.file, `packages/schema/src/generated/${spec.prefix}-zod.ts`),
    `import { z } from 'zod';`,
    '',
  ];
  for (const name of orderedDefNames()) {
    const node = defs[name];
    const union = discriminatedUnionOf(node);
    let expression;
    if (union === null) {
      expression = zodExpression(node);
    } else {
      const members = union.branches.map(constNameOf).join(', ');
      expression = `z.discriminatedUnion(${JSON.stringify(union.property)}, [${members}])`;
      if (typeof node.description === 'string') {
        expression += `.describe(${JSON.stringify(node.description)})`;
      }
    }
    parts.push(`export const ${constNameOf(name)} = ${expression};`, '');
  }
  const root = { ...schema };
  delete root.$schema;
  delete root.$id;
  delete root.$defs;
  parts.push(`export const ${spec.rootConst} = ${zodExpression(root)};`, '');
  return parts.join('\n');
};

// --- raw schema as a TypeScript module ---------------------------------------

const rawSchemaModuleFor = (schema, spec) =>
  [
    banner(
      spec.file,
      `packages/schema/src/generated/${spec.prefix}-json-schema.ts`,
    ),
    '/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */',
    `export const ${spec.rawConst}: Readonly<Record<string, unknown>> =`,
    `  ${JSON.stringify(schema, null, 2)};`,
    '',
  ].join('\n');

// --- writing -----------------------------------------------------------------

const prettierFor = async (filePath, source) => {
  const config = await resolveConfig(filePath);
  return format(source, { ...config, filepath: filePath });
};

const written = [];

const writeFormatted = async (filePath, source) => {
  mkdirSync(dirname(filePath), { recursive: true });
  writeFileSync(filePath, await prettierFor(filePath, source));
  written.push(filePath);
};

const generate = async (spec, schema, schemaSource) => {
  const schemaPath = join(repoRoot, 'schema', spec.file);

  await writeFormatted(
    join(tsOutDir, `${spec.prefix}-types.ts`),
    banner(spec.file, `packages/schema/src/generated/${spec.prefix}-types.ts`) +
      (await compile(schema, spec.rootName, {
        bannerComment: '',
        additionalProperties: false,
        declareExternallyReferenced: true,
        enableConstEnums: false,
        format: false,
        unknownAny: true,
        unreachableDefinitions: spec.unreachableDefinitions === true,
      })),
  );
  await writeFormatted(
    join(tsOutDir, `${spec.prefix}-zod.ts`),
    zodModuleFor(schema, spec),
  );
  await writeFormatted(
    join(tsOutDir, `${spec.prefix}-json-schema.ts`),
    rawSchemaModuleFor(schema, spec),
  );

  // The Go module cannot embed a file outside itself, so the schema is copied
  // in verbatim and embedded from there. The staleness check keeps the copy
  // honest.
  const goDir = join(repoRoot, spec.goDir);
  const goSchemaCopy = join(goDir, spec.file);
  mkdirSync(goDir, { recursive: true });
  writeFileSync(goSchemaCopy, schemaSource);
  written.push(goSchemaCopy);
  for (const extra of spec.extraSchemaCopies ?? []) {
    const copy = join(repoRoot, extra, spec.file);
    mkdirSync(dirname(copy), { recursive: true });
    writeFileSync(copy, schemaSource);
    written.push(copy);
  }

  const goModels = join(goDir, spec.goFile ?? 'models_gen.go');
  execFileSync(
    'go',
    [
      'tool',
      'go-jsonschema',
      '--package',
      spec.goPackage,
      '--tags',
      'json,yaml',
      '--struct-name-from-title',
      '--capitalization',
      'ID',
      '--output',
      goModels,
      schemaPath,
    ],
    { cwd: join(repoRoot, 'agent'), stdio: 'inherit' },
  );
  written.push(goModels);
};

/**
 * acorn's distributed ES module, read from the installed package and checked
 * to be the exact version the root package.json pins, so a stale install
 * fails here instead of committing another acorn.
 */
const acornCopy = () => {
  const pinned = JSON.parse(
    readFileSync(join(repoRoot, 'package.json'), 'utf8'),
  ).devDependencies.acorn;
  if (!/^\d+\.\d+\.\d+$/.test(pinned ?? '')) {
    throw new Error(
      `package.json must pin acorn at an exact version, not ${pinned}`,
    );
  }
  const source = readFileSync(
    join(repoRoot, 'node_modules', 'acorn', 'dist', 'acorn.mjs'),
    'utf8',
  );
  if (!source.includes(`\nvar version = "${pinned}";\n`)) {
    throw new Error(
      `node_modules holds another acorn than ${pinned}; run pnpm install`,
    );
  }
  return source;
};

const main = async () => {
  // Everything is read and checked before anything is written, so a schema
  // that fails a check leaves the committed output alone.
  const sources = schemas.map((spec) => {
    const source = readFileSync(join(repoRoot, 'schema', spec.file), 'utf8');
    return { spec, source, schema: JSON.parse(source) };
  });
  const byFile = Object.fromEntries(
    sources.map(({ spec, schema }) => [spec.file, schema]),
  );
  for (const { spec, schema } of sources) {
    assertNoDefaultOnRequired(schema, `schema/${spec.file}`);
  }
  assertThePipelineIDPatternMatches(byFile);
  assertTheRootReasonsMatch(byFile);
  assertTheConnectionNameRulesMatch(byFile);
  assertTheTopicRulesMatch(byFile);
  assertTheUncheckedReasonsMatch(byFile);
  assertTheSourceCopiesMatch(byFile);
  assertTheParserStageTypesMatch(byFile);
  assertTheWorkcopyCopiesMatch(byFile);
  assertTheGeneratedCopiesMatch(byFile);
  assertTheDeployCopiesMatch(byFile);
  assertTheStatusCopiesMatch(byFile);
  assertTheImportCopiesMatch(byFile);
  assertTheReplayCopiesMatch(byFile);
  assertTheConflictCopiesMatch(byFile);
  assertTheMessagesCopiesMatch(byFile);
  const acorn = acornCopy();

  for (const { spec, schema, source } of sources) {
    await generate(spec, schema, source);
  }

  const acornTarget = join(
    repoRoot,
    'agent',
    'internal',
    'tsparser',
    'acorn.mjs',
  );
  writeFileSync(acornTarget, acorn);
  written.push(acornTarget);

  for (const filePath of written) {
    process.stdout.write(`generated ${filePath.slice(repoRoot.length + 1)}\n`);
  }
};

await main();
