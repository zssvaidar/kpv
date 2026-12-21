// Code generated from schema/source.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/source-json-schema.ts is stale.

/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */
export const sourceJsonSchema: Readonly<Record<string, unknown>> = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://github.com/zssvaidar/kpv/schema/source.schema.json',
  title: 'SourceFile',
  description:
    "One source file of a pipeline, as the agent's source endpoints answer it (#87): GET /api/pipelines/source?root=<root>&directory=<directory>&path=<path> answers a SourceFile, and PUT /api/pipelines/source takes a SourceWriteRequest and answers a SourceWritten. A request that could not be served is answered with a SourceError instead. GET /api/pipelines/files?root=<root>&directory=<directory>&path=<path> lists one directory inside the pipeline directory and answers a SourceFiles (#91), or a SourceFilesError instead; its path is absent for the pipeline directory itself. The pipeline is addressed by its root and directory as GET /api/pipelines/open takes them, and the file by its path inside the pipeline directory, the one holding pipeline.yaml. This file is the single source of truth for every request and response shape of those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.",
  type: 'object',
  additionalProperties: false,
  required: ['root', 'path', 'text', 'sha256', 'generated'],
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
    path: {
      $ref: '#/$defs/sourcePath',
    },
    text: {
      type: 'string',
      description:
        "The file's text exactly as it is on disk: no line ending, byte order mark or trailing newline is added, removed or changed. The file is UTF-8 with no NUL and at most 1 MiB.",
    },
    sha256: {
      $ref: '#/$defs/sourceSha256',
    },
    generated: {
      type: 'boolean',
      description:
        "True when the path's first segment is generated (compared ignoring letter case): the file belongs to the tool, is rewritten by every generation, and a write to it is refused.",
    },
  },
  $defs: {
    sourcePath: {
      title: 'SourcePath',
      description:
        "The file's path relative to the pipeline directory, the one holding pipeline.yaml, segments separated by /. The same rule as pipeline.schema.json's customCodeReference path. The agent also refuses an empty, . or .. segment, a segment starting with ., and a trailing /, which this pattern lets through.",
      type: 'string',
      minLength: 1,
      maxLength: 512,
      pattern: '^[A-Za-z0-9][A-Za-z0-9._/-]*$',
    },
    sourceSha256: {
      title: 'SourceSha256',
      description: "The SHA-256 of the file's exact bytes, in lowercase hex.",
      type: 'string',
      pattern: '^[0-9a-f]{64}$',
    },
    sourceWriteRequest: {
      title: 'SourceWriteRequest',
      description:
        'The body of PUT /api/pipelines/source. It is sent as Content-Type: application/json, carries each field at most once, spelled exactly so, and carries exactly one of expectedSha256 and expectedAbsent. The text is at most 1 MiB as UTF-8 (more is tooLarge), and the body at most six times that, the most JSON escaping can make of it, plus 16384 bytes for the other fields.',
      type: 'object',
      additionalProperties: false,
      required: ['root', 'path', 'text'],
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
        path: {
          $ref: '#/$defs/sourcePath',
        },
        text: {
          type: 'string',
          description:
            "The file's new text; its UTF-8 bytes are written exactly. It may not hold a NUL.",
        },
        expectedSha256: {
          $ref: '#/$defs/sourceSha256',
          description:
            'The hash the read answered. When the file on disk has another, nothing is written and the answer is changed with the current hash.',
        },
        expectedAbsent: {
          type: 'boolean',
          const: true,
          description:
            'Sent instead of expectedSha256 to create a file that does not exist yet. When it exists, nothing is written and the answer is exists.',
        },
      },
    },
    sourceWritten: {
      title: 'SourceWritten',
      description:
        'The answer to a successful PUT /api/pipelines/source: the file it wrote and the SHA-256 of the bytes written, which the next write sends as expectedSha256.',
      type: 'object',
      additionalProperties: false,
      required: ['root', 'path', 'sha256'],
      properties: {
        root: {
          type: 'string',
          minLength: 1,
        },
        directory: {
          type: 'string',
          minLength: 1,
        },
        path: {
          $ref: '#/$defs/sourcePath',
        },
        sha256: {
          $ref: '#/$defs/sourceSha256',
        },
      },
    },
    sourceRootReason: {
      title: 'SourceRootReason',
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
    sourceError: {
      title: 'SourceError',
      description:
        "The answer to a source request that could not be served: a kind and a fixed message for that kind, and nothing from the underlying error. No path is carried and never the file's text. reason is present exactly when error is rootUnavailable; sha256, the file's current hash, only when error is changed because the file on disk no longer has expectedSha256.",
      type: 'object',
      additionalProperties: false,
      required: ['error', 'message'],
      properties: {
        error: {
          $ref: '#/$defs/sourceErrorKind',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, the same for every request with this kind.',
        },
        reason: {
          $ref: '#/$defs/sourceRootReason',
        },
        sha256: {
          $ref: '#/$defs/sourceSha256',
        },
      },
    },
    sourceErrorKind: {
      title: 'SourceErrorKind',
      description:
        "Why a source request failed; a client branches on this, not on the message. invalid: the request is not well formed, or the path is not a single relative path inside the pipeline directory (an empty, . or .. segment, a segment starting with ., a backslash, a NUL, a trailing /, or anything the path pattern refuses). notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline at that root and directory, the file is not there, or a write with expectedSha256 finds no file. reserved: the path is the pipeline's own pipeline.yaml, or kpv-messages.json, the saved message sets, which only the messages routes write. generated: a write to a path under generated/, which belongs to the tool. link: the pipeline directory, a directory on the path or the file is a symbolic link, which is never followed. changed: a directory on the path changed while it was being opened, or the file no longer has expectedSha256 (sha256 then says what it has); nothing was written. exists: a write with expectedAbsent finds the file there. notRegularFile: the path names a directory, FIFO, socket or device. tooLarge: the file or the text is over 1 MiB. notText: the bytes are not UTF-8 or hold a NUL. unreadable: the agent may not read or search the file or a directory on its path. io: anything else.",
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
        'exists',
        'notRegularFile',
        'tooLarge',
        'notText',
        'unreadable',
        'io',
      ],
    },
    sourceFiles: {
      title: 'SourceFiles',
      description:
        "The answer to GET /api/pipelines/files (#91): what one directory inside a listed pipeline's directory holds, one directory at a time, so a file tree can show only paths the agent listed. root and directory are as GET /api/pipelines/open takes them; path is the directory listed, absent for the pipeline directory itself. Nothing is read from any file in it. Entries whose name starts with . are not listed, so .env and .gitignore are never offered; hiddenCount says how many of the examined entries were left out that way. At most 1000 entries are examined: truncated is true when the directory holds more, and is never an error. A request that could not be served is answered with a SourceFilesError instead.",
      type: 'object',
      additionalProperties: false,
      required: ['root', 'entries', 'truncated', 'hiddenCount'],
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
        path: {
          $ref: '#/$defs/sourcePath',
          description:
            'The directory listed, relative to the pipeline directory. Absent when the pipeline directory itself was listed.',
        },
        entries: {
          type: 'array',
          maxItems: 1000,
          items: {
            $ref: '#/$defs/sourceFileEntry',
          },
          description:
            'What the directory holds, sorted by name in byte order. Never more than 1000 entries.',
        },
        truncated: {
          type: 'boolean',
          description:
            'True when the directory holds more than the 1000 entries examined, so what was left out is not listed at all.',
        },
        hiddenCount: {
          type: 'integer',
          minimum: 0,
          description:
            'How many of the examined entries were left out because their name starts with a dot.',
        },
      },
    },
    sourceFileEntry: {
      title: 'SourceFileEntry',
      description:
        "One entry of a listed pipeline directory, described without following it: a link is listed as a link, whatever it points at, and is never followed. An entry under generated/ (the path's first segment is generated, ignoring letter case), and generated itself, is marked generated; pipeline.yaml and kpv-messages.json at the top of the pipeline directory are marked reserved, as the source endpoints refuse them. size is present exactly when kind is file, and is a file's size in bytes.",
      type: 'object',
      additionalProperties: false,
      required: ['name', 'kind', 'generated', 'reserved'],
      properties: {
        name: {
          type: 'string',
          minLength: 1,
          description: "The entry's name in the listed directory.",
        },
        kind: {
          $ref: '#/$defs/sourceFileEntryKind',
        },
        size: {
          type: 'integer',
          minimum: 0,
          description:
            "The file's size in bytes. Present exactly when kind is file.",
        },
        generated: {
          type: 'boolean',
          description:
            'True when the entry is generated itself or under generated/, the first segment compared ignoring letter case: it belongs to the tool and a source write to it is refused.',
        },
        reserved: {
          type: 'boolean',
          description:
            'True when the entry is pipeline.yaml or kpv-messages.json at the top of the pipeline directory, compared ignoring letter case: it is the pipeline itself or the saved message sets, and a source read or write of it is refused.',
        },
      },
    },
    sourceFileEntryKind: {
      title: 'SourceFileEntryKind',
      description:
        'What an entry is, without following it. link is a symbolic link, whatever it points at. other is a named pipe, a socket or a device, which is never opened.',
      type: 'string',
      enum: ['file', 'directory', 'link', 'other'],
    },
    sourceFilesError: {
      title: 'SourceFilesError',
      description:
        "The answer to a files request that could not be served: a kind and a fixed message for that kind, and nothing from the underlying error. No path is carried. reason is present exactly when error is rootUnavailable, with the same values and meaning as SourceError's.",
      type: 'object',
      additionalProperties: false,
      required: ['error', 'message'],
      properties: {
        error: {
          $ref: '#/$defs/sourceFilesErrorKind',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, the same for every request with this kind.',
        },
        reason: {
          $ref: '#/$defs/sourceRootReason',
        },
      },
    },
    sourceFilesErrorKind: {
      title: 'SourceFilesErrorKind',
      description:
        'Why a files request failed; a client branches on this, not on the message. invalid: the request is not well formed, or path is not a single relative directory path inside the pipeline directory (an empty, . or .. segment, a segment starting with ., a backslash, a NUL, a trailing /, or anything the path pattern refuses), checked before the disk is touched. notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline at that root and directory, or no such directory in it. notDirectory: path names something that is not a directory. link: the pipeline directory, a directory on path or the listed directory is a symbolic link, which is never followed. changed: a directory on path changed while it was being opened. unreadable: the agent may not read or search the listed directory or a directory on its path. io: anything else.',
      type: 'string',
      enum: [
        'invalid',
        'notAuthorized',
        'rootUnavailable',
        'notFound',
        'notDirectory',
        'link',
        'changed',
        'unreadable',
        'io',
      ],
    },
  },
};
