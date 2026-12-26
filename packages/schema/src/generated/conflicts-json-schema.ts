// Code generated from schema/conflicts.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/conflicts-json-schema.ts is stale.

/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */
export const conflictsJsonSchema: Readonly<Record<string, unknown>> = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://github.com/zssvaidar/kpv/schema/conflicts.schema.json',
  title: 'ConflictResolveRequest',
  description:
    "Conflicts between a pipeline's graph state and its source (#44, slice 1): GET /api/pipelines/conflicts answers a ConflictReport for one pipeline — the source files whose graph blocks are tracked, what the last reparse made of each stage, and which findings still block the #43 apply — and POST /api/pipelines/conflicts/resolve takes a ConflictResolveRequest, one choice per stage, and answers a ConflictResolved with the report as it now stands. A request that could not be served is answered with a ConflictError instead, which is also what POST /api/workcopies/apply answers with error conflict when an unresolved conflict blocks it. Detection is never live: it runs at the triggers the agent has — a (re)open derivation through the query route, a staged graph edit, and the apply pre-check — never from a file watcher, so an external edit is observed at the next trigger and not before. This file is the single source of truth for those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.",
  type: 'object',
  additionalProperties: false,
  required: ['root', 'resolutions'],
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
        "The pipeline's directory inside the root. Absent when the root itself is the pipeline.",
    },
    resolutions: {
      type: 'array',
      minItems: 1,
      items: {
        $ref: '#/$defs/conflictResolution',
      },
      description:
        'One choice per stage to resolve, each naming the file and the block id the report gave it. A resolution naming a stage the standing report holds no conflict for is refused as notFound, and nothing is resolved.',
    },
  },
  $defs: {
    conflictResolution: {
      title: 'ConflictResolution',
      description:
        "One stage's resolution. There are two choices and no field-level merge: two edits to the same stage are never merged by the tool. keepGraph needs a graph version of the stage to keep, so keepGraph on a stage only the source has is invalid. In an imported file keepGraph also needs a version that can be written back into the source (no opaque block, no stage gone from the source), and a file whose staged edit is not known any more (the agent started again) takes no resolution: discarding the staged change is the way out.",
      type: 'object',
      additionalProperties: false,
      required: ['path', 'blockId', 'choice'],
      properties: {
        path: {
          $ref: '#/$defs/conflictPath',
        },
        blockId: {
          $ref: '#/$defs/conflictBlockId',
        },
        choice: {
          $ref: '#/$defs/conflictChoice',
        },
      },
    },
    conflictChoice: {
      title: 'ConflictChoice',
      description:
        "keepGraph: the graph version stands. The stage's snapshot advances to the source as it now reads, with the graph version recorded as the standing version, so the same divergence does not report again; a later change to that stage in the source is a fresh conflict. keepGraph needs a graph version: on a stage only the source has (an added stage) it is invalid, because there is nothing to keep. keepSource: the graph block takes the source configuration and any staged change for that stage is dropped. In an imported file (#97) the graph side is what the import's staged text maps to, so a choice is a text to stage: keepGraph writes the graph version back into the source as it now reads and records no standing version, and keepSource drops the user's edit of that stage (a delete included). keepGraph there needs a typed version on both sides, or a deleted stage whose source is typed; on an opaque block, or a stage gone from the source, it is invalid. The new text is staged once no conflict is left in the file; before that each choice is only checked, so one that cannot be written is refused at once.",
      type: 'string',
      enum: ['keepGraph', 'keepSource'],
    },
    conflictPath: {
      title: 'ConflictPath',
      description:
        "A source file of the pipeline, relative to the pipeline directory with / separators. The same rule as source.schema.json's sourcePath.",
      type: 'string',
      minLength: 1,
      maxLength: 512,
      pattern: '^[A-Za-z0-9][A-Za-z0-9._/-]*$',
    },
    conflictBlockId: {
      title: 'ConflictBlockId',
      description:
        "A mapped block's id, the mapping's <type>-<n>: the n-th block of that type in source order (kafkaSource-1, filter-2, unsupportedCode-1). The same rule as pipeline.schema.json's identifier.",
      type: 'string',
      pattern: '^[A-Za-z][A-Za-z0-9_-]{0,62}$',
    },
    conflictResolved: {
      title: 'ConflictResolved',
      description:
        'What a resolve did: how many stages it resolved, and the report as it stands after it. resolved equals the number of resolutions the request sent, because a resolve either applies every one of them or is refused and applies none.',
      type: 'object',
      additionalProperties: false,
      required: ['resolved', 'report'],
      properties: {
        resolved: {
          type: 'integer',
          minimum: 1,
          description: 'How many stages were resolved.',
        },
        report: {
          $ref: '#/$defs/conflictReport',
        },
      },
    },
    conflictReport: {
      title: 'ConflictReport',
      description:
        'What the last detection made of one pipeline: every source file whose blocks are tracked in this agent session, and the findings per stage. blocked is true exactly when at least one file carries a finding whose outcome is conflict or parseFailed, or whose state is not parsed — that is what stops the #43 apply, pipeline-wide, because an apply is atomic per working copy. A report with no files is a pipeline nothing has been derived for in this session: snapshots are session state and are rebuilt by the next derivation, never persisted.',
      type: 'object',
      additionalProperties: false,
      required: ['root', 'files', 'blocked'],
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
            "The pipeline's directory inside the root. Absent when the root itself is the pipeline.",
        },
        files: {
          type: 'array',
          items: {
            $ref: '#/$defs/conflictFile',
          },
          description:
            'Every tracked source file, sorted by path in byte order.',
        },
        blocked: {
          type: 'boolean',
          description:
            "Whether an unresolved finding blocks this pipeline's apply.",
        },
      },
    },
    conflictFile: {
      title: 'ConflictFile',
      description:
        "One tracked source file. sha256 is the hash of the exact bytes the last trigger read and is present exactly when state is parsed or parseFailed — a file that is gone was not read. messages carries the parser's own warnings for a parseFailed file and is empty otherwise; it can name a token or a character the parser stopped at, and never carries a line of the file.",
      type: 'object',
      additionalProperties: false,
      required: ['path', 'state', 'findings', 'messages'],
      properties: {
        path: {
          $ref: '#/$defs/conflictPath',
        },
        state: {
          $ref: '#/$defs/conflictFileState',
        },
        sha256: {
          type: 'string',
          pattern: '^[0-9a-f]{64}$',
          description: 'The SHA-256 of the exact bytes the last trigger read.',
        },
        findings: {
          type: 'array',
          items: {
            $ref: '#/$defs/conflictFinding',
          },
          description:
            'What the last compare found, in source order with the pipeline-level findings first. A stage both sides agree on produces no finding.',
        },
        messages: {
          type: 'array',
          items: {
            type: 'string',
            minLength: 1,
          },
          description:
            "The parser's warnings for a file that no longer parses, so the reason is shown rather than the graph emptied.",
        },
      },
    },
    conflictFileState: {
      title: 'ConflictFileState',
      description:
        'parsed: the file was read and parsed at the last trigger, and the stage compare ran. parseFailed: the file was read and the parser could not read it, so no stage compare was attempted; the graph keeps its last good state, which is still drawn, and stage, save and apply are blocked for this pipeline until a clean reparse. missing: the file is no longer there, so nothing could be compared and the last good state stands. A pipeline whose language has no parser available here is refused with the unavailable error before anything is tracked, so it is no state here.',
      type: 'string',
      enum: ['parsed', 'parseFailed', 'missing'],
    },
    conflictFinding: {
      title: 'ConflictFinding',
      description:
        "One thing the compare found. blockId is present exactly when the finding is about one stage, so a pipeline-level finding (a parse failure, a file that is gone) carries none. graph is present exactly when the graph side holds a version of that stage and source exactly when the current source does, so an inserted or deleted stage carries exactly one of them and a pipeline-level finding or an adjacency warning carries neither. Both versions are plain stage-configuration objects — the block's own properties as the mapping made them, without type and id, which the blockId already says. For an unreliable (opaque) stage the version is the two-field object {sha256, reason?}: the SHA-256 of the block's source text and the reason the mapping or the parser gave, never the text itself, so no file bytes ride this report. opaqueBlockId is present exactly when reason is opaqueAdjacent.",
      type: 'object',
      additionalProperties: false,
      required: ['outcome', 'reliability', 'reason', 'message'],
      properties: {
        outcome: {
          $ref: '#/$defs/conflictOutcome',
        },
        reliability: {
          $ref: '#/$defs/conflictReliability',
        },
        reason: {
          $ref: '#/$defs/conflictReason',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, fixed per reason, naming no path and no file bytes.',
        },
        blockId: {
          $ref: '#/$defs/conflictBlockId',
        },
        opaqueBlockId: {
          $ref: '#/$defs/conflictBlockId',
        },
        graph: {
          type: 'object',
          description: 'The stage configuration the graph holds.',
        },
        source: {
          type: 'object',
          description: 'The stage configuration the source now holds.',
        },
      },
    },
    conflictOutcome: {
      title: 'ConflictOutcome',
      description:
        'autoUpdated: both sides were reliable and matched and the source had changed, so the graph block took the source configuration and the snapshot advanced. This is an update, not a conflict, and it does not block the apply. conflict: the stage is not safely synchronizable and both versions are kept for the user to choose between; it blocks the apply until it is resolved. warning: something the user should know that blocks nothing, today only an edit next to an opaque block. parseFailed: the file no longer parses, which is pipeline-level and blocks the apply.',
      type: 'string',
      enum: ['autoUpdated', 'conflict', 'warning', 'parseFailed'],
    },
    conflictReliability: {
      title: 'ConflictReliability',
      description:
        "Whether the mapping (#42) made the stage its typed block with a valid configuration (reliable) or an opaque block — an invalid configuration, a region no parser recognized, or a gap between ranges that holds code (unreliable). It is read from the mapping's outcome and never judged again here. Synchronization is limited to the reliable: anything else surfaces as a conflict.",
      type: 'string',
      enum: ['reliable', 'unreliable'],
    },
    conflictReason: {
      title: 'ConflictReason',
      description:
        "Why the finding is what it is, one reason per outcome kind. updated: both sides reliable, matched and differing, so the graph took the source (outcome autoUpdated). unreliableSource: the stage is opaque in the source as it now reads. unreliableGraph: the version the graph holds for it is opaque. unmatched: no stage of that block id is on the other side, because an insertion or a deletion shifted the ordinals or the stage was added or removed, which fails closed rather than guessing a match. keptGraph: the graph version is one the user chose to keep and the source has changed again since, so it is not overwritten silently. stagedChange: the stage would auto-update, but its file also has a staged change in the working copy (#43), so the source's version is not taken and both sides are kept. opaqueAdjacent: the changed stage's range abuts an opaque block's, with only whitespace between, so the change may affect code the tool cannot read (outcome warning). parseFailed: the file no longer parses (outcome parseFailed). missing: the file is no longer there (outcome parseFailed, pipeline-level). The five conflict reasons are unreliableSource, unreliableGraph, unmatched, keptGraph and stagedChange.",
      type: 'string',
      enum: [
        'updated',
        'unreliableSource',
        'unreliableGraph',
        'unmatched',
        'keptGraph',
        'stagedChange',
        'opaqueAdjacent',
        'parseFailed',
        'missing',
      ],
    },
    conflictError: {
      title: 'ConflictError',
      description:
        "The answer to a conflicts request that never ran, and to an apply the conflict gate stopped. A kind and a fixed sentence for that kind, nothing from the underlying error and no path beyond the root, directory and file path the request named. reason is present exactly when error is rootUnavailable; report is present exactly when error is conflict, which is the apply gate's answer and carries the report the apply was refused on.",
      type: 'object',
      additionalProperties: false,
      required: ['error', 'message'],
      properties: {
        error: {
          $ref: '#/$defs/conflictErrorKind',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, the same for every request with this kind.',
        },
        reason: {
          $ref: '#/$defs/conflictRootReason',
        },
        report: {
          $ref: '#/$defs/conflictReport',
        },
      },
    },
    conflictErrorKind: {
      title: 'ConflictErrorKind',
      description:
        "Why a conflicts request never ran; a client branches on this, not on the message. invalid: the request is not well formed, or a resolve chose keepGraph for a stage the graph holds no version of; in an imported file also keepGraph on a version that cannot be written back into the source, or any resolve in a file whose staged edit is not known any more. notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline there, or no such source file, or a resolve names a stage the report holds no conflict for. reserved: pipeline.yaml is the pipeline itself and is not a graph source. generated: files under generated/ belong to the tool and are never a graph source. link: a symbolic link on the way to the file, or the file itself, is never followed. changed: a directory on the way was swapped while it was pinned; for a resolve in an imported file also a file that changed since the check, or a staged text that changed while the resolve was being staged. notRegularFile: the path names a directory, FIFO, socket or device. tooLarge: the source file is over 1 MiB. notText: the source file is not UTF-8 text without a NUL. unreadable: the pipeline's pipeline.yaml does not load, or the agent may not read the source file or a directory on its path. unavailable: the pipeline's language has no parser available here, so nothing could be parsed. conflict: an unresolved conflict blocks this pipeline's apply; the report rides with it. io: anything else.",
      type: 'string',
      enum: [
        'invalid',
        'notAuthorized',
        'rootUnavailable',
        'notFound',
        'reserved',
        'generated',
        'link',
        'changed',
        'notRegularFile',
        'tooLarge',
        'notText',
        'unreadable',
        'unavailable',
        'conflict',
        'io',
      ],
    },
    conflictRootReason: {
      title: 'ConflictRootReason',
      description:
        "Why a root is unavailable, present exactly when error is rootUnavailable. The same values, with the same meaning, as pipelines.schema.json's PipelineRootReason.",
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
  },
};
