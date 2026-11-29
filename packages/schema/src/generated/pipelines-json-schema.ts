// Code generated from schema/pipelines.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/pipelines-json-schema.ts is stale.

/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */
export const pipelinesJsonSchema: Readonly<Record<string, unknown>> = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://github.com/zssvaidar/kpv/schema/pipelines.schema.json',
  title: 'PipelineList',
  description:
    "Every pipeline under the authorized project roots, as the agent's pipeline endpoints answer it (#48): GET /api/pipelines lists them, GET /api/pipelines/open answers a PipelineDocument, and POST /api/pipelines takes a CreatePipelineRequest and answers the PipelineDocument it created. A request that could not be served is answered with a PipelinesError instead. A pipeline is a directory holding pipeline.yaml: an authorized root itself, or a directory directly inside one. It is addressed by its root and directory name, never by its id, because two directories can hold the same id. This file is the single source of truth for every request and response shape of those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.",
  type: 'object',
  additionalProperties: false,
  required: ['roots'],
  properties: {
    roots: {
      type: 'array',
      items: {
        $ref: '#/$defs/pipelineRoot',
      },
      description:
        'Every stored project root, in the order the roots store holds them, available or not. The list is read from disk again for every request.',
    },
  },
  $defs: {
    pipelineRoot: {
      title: 'PipelineRoot',
      description:
        'One stored project root and the pipelines in it. An unavailable root has a reason and no pipelines: it is never left out, and never shown with the pipelines it had before.',
      type: 'object',
      additionalProperties: false,
      required: ['path', 'available', 'truncated', 'skippedLinks', 'pipelines'],
      properties: {
        path: {
          type: 'string',
          minLength: 1,
          description:
            'The real, absolute path of the root, as GET /api/roots lists it.',
        },
        available: {
          type: 'boolean',
          description:
            'Whether the root was authorized and could be scanned for the whole of this list.',
        },
        reason: {
          $ref: '#/$defs/pipelineRootReason',
        },
        truncated: {
          type: 'boolean',
          description:
            'True when the root has more directory entries than the agent examines (1000), so not every directory in it was looked at. A pipeline may exist that is not listed.',
        },
        skippedLinks: {
          type: 'integer',
          minimum: 0,
          description:
            'How many symbolic links directly inside the root were not followed. A link is never listed as a pipeline, whatever it points to.',
        },
        pipelines: {
          type: 'array',
          items: {
            $ref: '#/$defs/pipelineEntry',
          },
          description:
            'The pipelines in the root, sorted by directory name in byte order. A root that holds pipeline.yaml itself is the one pipeline listed, with no directory, and its subdirectories are not looked at. Empty for an unavailable root.',
        },
      },
    },
    pipelineRootReason: {
      title: 'PipelineRootReason',
      description:
        "Why a root is not available, present exactly when available is false. The same values, with the same meaning, as the roots endpoints' RootUnavailableReason; a root found gone or unreadable while it was being scanned is reported with the reason the scan met.",
      type: 'string',
      enum: [
        'notFound',
        'notDirectory',
        'unreadable',
        'forbidden',
        'tooBroad',
        'changed',
        'overlaps',
        'io',
      ],
    },
    pipelineEntry: {
      title: 'PipelineEntry',
      description:
        'One pipeline directory. A readable entry has its id, language and the time pipeline.yaml was last modified, and its name if the file gives one. An unreadable one has unreadable instead, and no id, name or language, because a file that did not load is not trusted for them; it is still identified by its root and directory.',
      type: 'object',
      additionalProperties: false,
      required: ['root', 'readable'],
      properties: {
        root: {
          type: 'string',
          minLength: 1,
          description: 'The root the pipeline is in, as listed.',
        },
        directory: {
          type: 'string',
          minLength: 1,
          description:
            "The name of the pipeline's directory inside the root. Absent when the root itself is the pipeline.",
        },
        readable: {
          type: 'boolean',
          description:
            'Whether pipeline.yaml loaded: it is a regular file of at most 1 MiB that parses and passes the pipeline schema.',
        },
        id: {
          type: 'string',
          minLength: 1,
          description:
            "The pipeline's id, present exactly when readable is true.",
        },
        name: {
          type: 'string',
          minLength: 1,
          description: "The pipeline's name, when it is readable and has one.",
        },
        language: {
          type: 'string',
          minLength: 1,
          description:
            "The pipeline's language, present exactly when readable is true.",
        },
        modified: {
          type: 'string',
          minLength: 1,
          description:
            'When pipeline.yaml was last modified, as an RFC 3339 UTC time. Absent when the file could not be described.',
        },
        unreadable: {
          $ref: '#/$defs/unreadablePipeline',
        },
        duplicateId: {
          type: 'array',
          minItems: 1,
          items: {
            $ref: '#/$defs/pipelineLocation',
          },
          description:
            'The other listed pipelines with the same id, compared ignoring letter case. Present only when there are any. Every one of them can still be opened.',
        },
      },
    },
    pipelineLocation: {
      title: 'PipelineLocation',
      description:
        'Where a pipeline is: its root, and its directory inside the root, absent when the root itself is the pipeline.',
      type: 'object',
      additionalProperties: false,
      required: ['root'],
      properties: {
        root: {
          type: 'string',
          minLength: 1,
        },
        directory: {
          type: 'string',
          minLength: 1,
        },
      },
    },
    unreadablePipeline: {
      title: 'UnreadablePipeline',
      description:
        'Why a pipeline did not load, and every problem found in it.',
      type: 'object',
      additionalProperties: false,
      required: ['kind', 'problems'],
      properties: {
        kind: {
          $ref: '#/$defs/unreadableKind',
        },
        problems: {
          type: 'array',
          items: {
            $ref: '#/$defs/pipelineProblem',
          },
          description:
            'The problems in the document, each with where it is. Empty for tooLarge, link, notRegularFile and unreadable, which are about the file rather than what is in it.',
        },
      },
    },
    unreadableKind: {
      title: 'UnreadableKind',
      description:
        'Why pipeline.yaml did not load. parse: it is not one well-formed YAML document the JSON data model can hold. schema: it is, but it is not a valid pipeline. tooLarge: it is over 1 MiB and was not read. link: it is a symbolic link, which is never read, whatever it points to. notRegularFile: it is a directory, FIFO, socket or device. unreadable: the directory or the file could not be read or searched by the agent.',
      type: 'string',
      enum: [
        'parse',
        'schema',
        'tooLarge',
        'link',
        'notRegularFile',
        'unreadable',
      ],
    },
    pipelineProblem: {
      title: 'PipelineProblem',
      description:
        'One problem in a pipeline document. The message describes the document, never the disk.',
      type: 'object',
      additionalProperties: false,
      required: ['pointer', 'message'],
      properties: {
        pointer: {
          type: 'string',
          description:
            'A JSON Pointer to the offending value in the document; empty for the document as a whole.',
        },
        line: {
          type: 'integer',
          minimum: 1,
          description: 'The 1-based line in pipeline.yaml, when it is known.',
        },
        column: {
          type: 'integer',
          minimum: 1,
          description: 'The 1-based column in pipeline.yaml, when it is known.',
        },
        message: {
          type: 'string',
          minLength: 1,
        },
      },
    },
    pipelineDocument: {
      title: 'PipelineDocument',
      description:
        "The answer to GET /api/pipelines/open?root=<root>&directory=<directory> (directory left out for a root that is itself the pipeline), and to a successful POST /api/pipelines: one pipeline as a JSON document, and the SHA-256 of the exact bytes of pipeline.yaml it was read from, which a later save compares (#78), and whether git tracks the pipeline's root .env (#73).",
      type: 'object',
      additionalProperties: false,
      required: ['root', 'pipeline', 'sha256', 'envTracking'],
      properties: {
        root: {
          type: 'string',
          minLength: 1,
        },
        directory: {
          type: 'string',
          minLength: 1,
        },
        pipeline: {
          type: 'object',
          description:
            'The pipeline, which passed the pipeline schema in the agent. It is a schema/pipeline.schema.json document, which a $ref cannot reach from here, so the page parses it with the generated pipeline Zod before drawing it.',
        },
        sha256: {
          type: 'string',
          pattern: '^[0-9a-f]{64}$',
          description:
            'The SHA-256 of the bytes of pipeline.yaml, in lowercase hex.',
        },
        envTracking: {
          $ref: '#/$defs/envTracking',
        },
      },
    },
    envTracking: {
      title: 'EnvTracking',
      description:
        "Whether git already tracks the pipeline's root .env, where a deploy writes connection credentials (#73). The agent reads the repository's index file itself, never running git, and looks for a .git directory in the pipeline directory, then in the authorized root holding it (the nearest wins), never above the root. reason is present exactly when state is cannotTell.",
      type: 'object',
      additionalProperties: false,
      required: ['state'],
      properties: {
        state: {
          $ref: '#/$defs/envTrackingState',
        },
        reason: {
          $ref: '#/$defs/envTrackingReason',
        },
      },
    },
    envTrackingState: {
      title: 'EnvTrackingState',
      description:
        'tracked: the index holds <pipeline path in the repository>/.env, compared ignoring ASCII case, at any stage, intent-to-add included, even when the file is gone from the disk; .gitignore does not untrack it. notTracked: a repository was found and its index does not hold it, or it has no index yet. noRepository: no .git in the pipeline directory or its root (a repository above the authorized root is not looked for). cannotTell: something was found that could not be read, which reason says.',
      type: 'string',
      enum: ['tracked', 'notTracked', 'noRepository', 'cannotTell'],
    },
    envTrackingReason: {
      title: 'EnvTrackingReason',
      description:
        "Why the agent could not tell. gitFile: .git is a file (a worktree's or submodule's gitdir: line), not followed. gitLink: .git is a symbolic link, not followed. gitUnreadable: .git could not be looked into. indexLink: the index is a symbolic link. indexNotRegular: the index is a directory or another non-regular file. indexUnreadable: the index could not be read. tooLarge: the index is over the size cap (64 MiB) and was not read. unsupportedVersion: an index version other than 2, 3 or 4. splitIndex: a split index, whose entries are in another file. sparseIndex: a sparse index, whose directories stand for files it does not list. unknownExtension: an extension git requires a reader to understand. checksumMismatch: the trailing checksum does not match, as for a truncated index. corrupt: the index does not have git's index format.",
      type: 'string',
      enum: [
        'gitFile',
        'gitLink',
        'gitUnreadable',
        'indexLink',
        'indexNotRegular',
        'indexUnreadable',
        'tooLarge',
        'unsupportedVersion',
        'splitIndex',
        'sparseIndex',
        'unknownExtension',
        'checksumMismatch',
        'corrupt',
      ],
    },
    createPipelineRequest: {
      title: 'CreatePipelineRequest',
      description:
        'The body of POST /api/pipelines. It is sent as Content-Type: application/json, is at most 8192 bytes, and carries each field exactly once, spelled exactly so. The values are checked against the pipeline schema by the agent, which derives the id from the name and writes a pipeline with a source block named source, a destination block named destination and no processing steps.',
      type: 'object',
      additionalProperties: false,
      required: [
        'root',
        'name',
        'language',
        'sourceTopic',
        'destinationTopic',
        'networkMode',
      ],
      properties: {
        root: {
          type: 'string',
          minLength: 1,
          description: 'The root to create the pipeline in, as listed.',
        },
        name: {
          type: 'string',
          description: "The pipeline's name, the pipeline schema's name.",
        },
        language: {
          type: 'string',
          description: "The pipeline schema's language.",
        },
        sourceTopic: {
          type: 'string',
          description: "The source block's topic.",
        },
        destinationTopic: {
          type: 'string',
          description: "The destination block's topic.",
        },
        networkMode: {
          type: 'string',
          description:
            "The pipeline schema's runtimeConfiguration.networkMode.",
        },
      },
    },
    pipelinesError: {
      title: 'PipelinesError',
      description:
        "The answer to a pipeline request that could not be served: a kind and a fixed message for that kind, and nothing from the underlying error. No path is carried but the root and directory the request named. reason is present exactly when error is rootUnavailable, unreadable exactly when error is unreadable, problems only when error is invalid because a field fails the pipeline schema, and directoryLeftBehind only on a create that failed after it made the pipeline's directory.",
      type: 'object',
      additionalProperties: false,
      required: ['error', 'message'],
      properties: {
        error: {
          $ref: '#/$defs/pipelinesErrorKind',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, the same for every request with this kind.',
        },
        reason: {
          $ref: '#/$defs/pipelineRootReason',
        },
        unreadable: {
          $ref: '#/$defs/unreadablePipeline',
        },
        problems: {
          type: 'array',
          minItems: 1,
          items: {
            $ref: '#/$defs/pipelineProblem',
          },
          description:
            'Where the pipeline a create would write fails the pipeline schema, by JSON Pointer into that pipeline.',
        },
        directoryLeftBehind: {
          type: 'boolean',
          description:
            'Whether the directory the create made is still there. True when it could not be shown to be the empty directory the create made, which is then never removed.',
        },
      },
    },
    pipelinesErrorKind: {
      title: 'PipelinesErrorKind',
      description:
        'Why a pipeline request failed; a client branches on this, not on the message. invalid: the request is not well formed, the directory name is empty, ., .. or holds /, \\ or NUL, or a create field fails the pipeline schema. notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no pipeline at that root and directory, or it is not one the list would show. unreadable: pipeline.yaml is there and did not load. rootIsPipeline: a create into a root that is itself a pipeline. changed: the directory a create made was replaced before it was written into, so nothing was. noFreeId: every id derived from the name is taken. io: anything else.',
      type: 'string',
      enum: [
        'invalid',
        'notAuthorized',
        'rootUnavailable',
        'notFound',
        'unreadable',
        'rootIsPipeline',
        'changed',
        'noFreeId',
        'io',
      ],
    },
  },
};
