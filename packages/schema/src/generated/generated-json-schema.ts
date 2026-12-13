// Code generated from schema/generated.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/generated-json-schema.ts is stale.

/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */
export const generatedJsonSchema: Readonly<Record<string, unknown>> = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://github.com/zssvaidar/kpv/schema/generated.schema.json',
  title: 'GeneratedPreview',
  description:
    "What a regeneration will not overwrite or delete on its own, for one pipeline (#70): GET /api/pipelines/generated/preview?root=<root>&directory=<directory> answers a GeneratedPreview, and POST /api/pipelines/generated/resolve takes a GeneratedResolveRequest — the user's per-file choices against pipelineSha256 — and answers a GeneratedReport whenever the resolve ran. A request that could not be served is answered with a GeneratedError instead. The pipeline is addressed by its root and directory as GET /api/pipelines/open takes them. This file is the single source of truth for those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.",
  type: 'object',
  additionalProperties: false,
  required: ['root', 'pipelineSha256', 'files'],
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
    pipelineSha256: {
      $ref: '#/$defs/generatedSha256',
      description:
        'The SHA-256 of the pipeline.yaml the model was loaded from. A resolve sends it back; when the file has changed since, the resolve answers changed and writes nothing.',
    },
    files: {
      type: 'array',
      items: {
        $ref: '#/$defs/generatedPreviewFile',
      },
      description:
        'Only the files regeneration will not overwrite or delete on its own, sorted by path: no unchanged, written or regenerated file is listed, because no decision is needed there. Empty when nothing is conflicted.',
    },
  },
  $defs: {
    generatedPreviewFile: {
      title: 'GeneratedPreviewFile',
      description:
        'One conflicted file under generated/, as the locked examination that a regeneration runs found it. expectedSha256 is present exactly when a regular file is on disk at the path to hash — a modified, unowned or orphaned-regular file — and is the SHA-256 of the bytes on disk, computed in that examination. diskText and generatedText are present together exactly when both sides are text-eligible (at most 1 MiB, valid UTF-8, no NUL), which is the discard case: what will be lost beside what would be written, exactly as each side is. An orphaned file carries diskText only, when its disk side is eligible, and never generatedText, because nothing would be generated at its path. A notRegularFile, blocked or failed file carries no hash and no texts, and offers no choice but keeping it (by omission or explicitly). reason and kind are carried from the examination for blocked and failed files. The choices a status offers: discard for a modified or unowned file with expectedSha256 and both texts, delete for an orphaned file with expectedSha256, keep always by omission or explicitly.',
      type: 'object',
      additionalProperties: false,
      required: ['path', 'status'],
      properties: {
        path: {
          $ref: '#/$defs/generatedPath',
        },
        status: {
          $ref: '#/$defs/generatedPreviewStatus',
        },
        expectedSha256: {
          $ref: '#/$defs/generatedSha256',
        },
        diskText: {
          type: 'string',
          description:
            "The file's exact bytes on disk as text. Present only when the disk side is text-eligible and, for a modified or unowned file, the generated side is too; an orphaned file carries it alone.",
        },
        generatedText: {
          type: 'string',
          description:
            'What regeneration would write at this path, exactly. Present only beside diskText, on a modified or unowned file whose both sides are text-eligible; never on an orphaned file.',
        },
        reason: {
          $ref: '#/$defs/generatedReason',
        },
        kind: {
          type: 'string',
          minLength: 1,
          description: "The guard's error kind, for a failed file.",
        },
      },
    },
    generatedPreviewStatus: {
      title: 'GeneratedPreviewStatus',
      description:
        'Why regeneration will not act on this path on its own: modified is a generated file edited since the manifest recorded it; unowned is a file at a generated path the manifest does not list; orphaned is a manifest-listed file no generator emits any more; notRegularFile is a directory, symbolic link or other non-regular file where a generated file belongs; blocked is a directory on the way that is a link or not a directory; failed is a path the guard or filesystem refused.',
      type: 'string',
      enum: [
        'modified',
        'unowned',
        'orphaned',
        'notRegularFile',
        'blocked',
        'failed',
      ],
    },
    generatedResolveRequest: {
      title: 'GeneratedResolveRequest',
      description:
        "The body of POST /api/pipelines/generated/resolve. It is sent as Content-Type: application/json, carries each field at most once spelled exactly so, and is at most 262144 bytes. choices may be empty: with the current pipelineSha256 that is the plain regenerate trigger, and no third route exists. A pipelineSha256 that is not the current pipeline.yaml's hash answers changed (409) and writes nothing. A choice that is stale, names an unknown path, is duplicated, or asks for a verb that no longer applies is not a route error: the resolve still runs, sound choices apply, and the choice comes back in the GeneratedReport.",
      type: 'object',
      additionalProperties: false,
      required: ['root', 'pipelineSha256', 'choices'],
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
        pipelineSha256: {
          $ref: '#/$defs/generatedSha256',
        },
        choices: {
          type: 'array',
          items: {
            $ref: '#/$defs/generatedChoice',
          },
          description:
            "The user's decision per file. A conflicted file left out is kept; there is no choice that acts on every file at once.",
        },
      },
    },
    generatedChoice: {
      title: 'GeneratedChoice',
      description:
        "One file's decision. expectedSha256 is the hash the preview showed for that file — of the bytes then on disk — and is required for discard and delete and optional for keep; the route shape-checks it as a lowercase hex SHA-256. A file that changed since, or whose action no longer applies, is re-reported in the report with reason staleChoice and is not acted on.",
      type: 'object',
      additionalProperties: false,
      required: ['path', 'action'],
      properties: {
        path: {
          $ref: '#/$defs/generatedPath',
        },
        action: {
          $ref: '#/$defs/generatedAction',
        },
        expectedSha256: {
          $ref: '#/$defs/generatedSha256',
        },
      },
    },
    generatedAction: {
      title: 'GeneratedAction',
      description:
        'What the user chose for one file: discard replaces a modified or unowned file with what would be generated; delete removes an orphaned file; keep leaves the file exactly as it is, to be reported again by the next preview. Leaving a file out of choices keeps it too.',
      type: 'string',
      enum: ['discard', 'delete', 'keep'],
    },
    generatedReport: {
      title: 'GeneratedReport',
      description:
        'The answer whenever a resolve ran (200), including a partial one: every file the resolve reports — written, unchanged, regenerated, discarded, deleted, and every file left as it was — with statuses and reasons exactly as the generator framework reported them. manifestWritten says whether a new manifest was written. problem is present exactly when the operation did not complete cleanly.',
      type: 'object',
      additionalProperties: false,
      required: ['files', 'manifestWritten'],
      properties: {
        files: {
          type: 'array',
          items: {
            $ref: '#/$defs/generatedFileReport',
          },
          description: 'One entry per path, sorted by path.',
        },
        manifestWritten: {
          type: 'boolean',
          description:
            'True when the resolve wrote a new manifest describing what is on disk afterwards.',
        },
        problem: {
          $ref: '#/$defs/generatedProblem',
        },
      },
    },
    generatedFileReport: {
      title: 'GeneratedFileReport',
      description:
        "What a resolve did, or did not do, with one path under generated/. It never holds file contents. reason refines a refused, blocked or stale entry; kind is the guard's error kind for a failed entry; at is the directory under generated/ a blocked entry is about, present only when status is blocked.",
      type: 'object',
      additionalProperties: false,
      required: ['path', 'status'],
      properties: {
        path: {
          $ref: '#/$defs/generatedPath',
        },
        status: {
          $ref: '#/$defs/generatedStatus',
        },
        reason: {
          $ref: '#/$defs/generatedReason',
        },
        kind: {
          type: 'string',
          minLength: 1,
          description: "The guard's error kind, for a failed entry.",
        },
        at: {
          $ref: '#/$defs/generatedPath',
          description:
            'The directory, relative to generated/, that a blocked entry is about. Present only when status is blocked.',
        },
      },
    },
    generatedStatus: {
      title: 'GeneratedStatus',
      description:
        "What happened to one path: written is a file the resolve wrote (new, or replacing an unchanged generated file); unchanged already held exactly the bytes written; regenerated is a manifest-listed file that had been deleted, written again; modified and unowned are files reported again because they were kept, left out, or their choice went stale; notRegularFile was left in place; orphaned stays on disk and in the manifest; discarded replaced a modified or unowned file at the user's choice; deleted removed an orphan at the user's choice; refused names a path or choice that may not be acted on; blocked names a directory on the way that is a link or not a directory; failed is a guard or filesystem refusal; notWritten is a file that was not written because the resolve stopped or a choice kept it from being written.",
      type: 'string',
      enum: [
        'written',
        'unchanged',
        'regenerated',
        'modified',
        'unowned',
        'notRegularFile',
        'orphaned',
        'discarded',
        'deleted',
        'refused',
        'blocked',
        'failed',
        'notWritten',
      ],
    },
    generatedReason: {
      title: 'GeneratedReason',
      description:
        'Why a path was refused, blocked, or a choice or file was not acted on, in one word a client can branch on: the generator-output refusals empty, absolute, dotSegment, emptySegment, nul, backslash, trailingSeparator, manifest, temporaryName, duplicate, caseCollision and fileDirectoryCollision; directoryIsLink and directoryNotDirectory for a blocked directory; changedDuringRun for a file that changed between its check and its write; invalidChoice for a choice naming a path that is neither a generator output nor a manifest entry; staleChoice for a choice whose file changed since it was shown, or whose verb no longer applies.',
      type: 'string',
      enum: [
        'empty',
        'absolute',
        'dotSegment',
        'emptySegment',
        'nul',
        'backslash',
        'trailingSeparator',
        'manifest',
        'temporaryName',
        'duplicate',
        'caseCollision',
        'fileDirectoryCollision',
        'directoryIsLink',
        'directoryNotDirectory',
        'changedDuringRun',
        'invalidChoice',
        'staleChoice',
      ],
    },
    generatedProblem: {
      title: 'GeneratedProblem',
      description:
        "Why a resolve did not complete cleanly. generator is present exactly when kind is generatorFailed, naming the failing generator; guardKind is the guard's error kind when the guard or filesystem is what failed.",
      type: 'object',
      additionalProperties: false,
      required: ['kind'],
      properties: {
        kind: {
          $ref: '#/$defs/generatedProblemKind',
        },
        generator: {
          type: 'string',
          minLength: 1,
          description:
            "The failing generator's name. Present exactly when kind is generatorFailed.",
        },
        guardKind: {
          type: 'string',
          minLength: 1,
          description:
            "The guard's error kind, when the guard or filesystem failed.",
        },
      },
    },
    generatedProblemKind: {
      title: 'GeneratedProblemKind',
      description:
        'Why a resolve did not complete: invalidModel is a nil model (never sent by these routes); generatorFailed is a generator error; invalidOutput is one or more refused generator paths, each in files; conflicts is files left reported again because they were kept, omitted or their choices went stale; generatedIsLink and generatedNotDirectory name generated/ itself; manifestUnreadable, manifestInvalid and manifestUnknownVersion stop the resolve before anything is shown or written (the routes answer those as unreadable errors instead); guard is the pipeline directory or generated/ being refused; writeFailed is a failure part-way, with files saying which landed; interrupted is the request ending part-way; invalidChoice refuses the whole choice set (a malformed, duplicated or unknown-path choice) before anything is written, with the offending paths refused in files.',
      type: 'string',
      enum: [
        'invalidModel',
        'generatorFailed',
        'invalidOutput',
        'conflicts',
        'generatedIsLink',
        'generatedNotDirectory',
        'manifestUnreadable',
        'manifestInvalid',
        'manifestUnknownVersion',
        'guard',
        'writeFailed',
        'interrupted',
        'invalidChoice',
      ],
    },
    generatedError: {
      title: 'GeneratedError',
      description:
        'The answer to a preview or resolve request that never ran: a kind and a fixed message for that kind, and nothing from the underlying error and no path beyond the root and directory the request named. reason is present exactly when error is rootUnavailable. Requests that ran — including stale, unknown, duplicated or wrong-verb choices — are answered with a GeneratedReport at 200 instead, never with this shape.',
      type: 'object',
      additionalProperties: false,
      required: ['error', 'message'],
      properties: {
        error: {
          $ref: '#/$defs/generatedErrorKind',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, the same for every request with this kind.',
        },
        reason: {
          $ref: '#/$defs/generatedRootReason',
        },
      },
    },
    generatedErrorKind: {
      title: 'GeneratedErrorKind',
      description:
        "Why a request never ran; a client branches on this, not on the message. invalid: the query or body is not well formed (a malformed hash, an action outside the enum, a missing required hash, a body over 262144 bytes, or a Content-Type that is not application/json). notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline at that root and directory. unreadable: pipeline.yaml did not load, or generated/, its manifest or the tree under it could not be read (a manifest that does not parse or is another version, generated/ a link or not a directory). unavailable: no generator is wired for this pipeline's language, so nothing is shown or written. changed: the resolve's pipelineSha256 is not the current pipeline.yaml's hash, so the model changed since the preview the user decided on and nothing was written. generator: the generator failed or returned paths it may not write, before anything was shown or written. io: a guard or filesystem refusal before a report exists, or anything else.",
      type: 'string',
      enum: [
        'invalid',
        'notAuthorized',
        'rootUnavailable',
        'notFound',
        'unreadable',
        'unavailable',
        'changed',
        'generator',
        'io',
      ],
    },
    generatedRootReason: {
      title: 'GeneratedRootReason',
      description:
        "Why the root is unavailable, present exactly when error is rootUnavailable. The same values, with the same meaning, as pipelines.schema.json's PipelineRootReason, which GET /api/pipelines/open answers.",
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
    generatedPath: {
      title: 'GeneratedPath',
      description:
        "A path relative to generated/, segments separated by /. Only its presence is shaped here: the generator framework's own path rules remain the authority, and a path they refuse is reported per file in the report (refused, with its reason), not pattern-enforced on the request.",
      type: 'string',
      minLength: 1,
    },
    generatedSha256: {
      title: 'GeneratedSha256',
      description: 'A SHA-256 of exact bytes, in lowercase hex.',
      type: 'string',
      pattern: '^[0-9a-f]{64}$',
    },
  },
};
