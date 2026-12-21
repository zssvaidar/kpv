// Code generated from schema/messages.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/messages-zod.ts is stale.

import { z } from 'zod';

export const messageNameSchema = z
  .string()
  .regex(new RegExp('^[A-Za-z0-9]([A-Za-z0-9._-]{0,62}[A-Za-z0-9_-])?$'))
  .describe(
    "A saved set's name: 1 to 64 characters, the first a letter or digit and the last not a dot. A name is a label, not a path. It is compared exactly, letter case included, and is unique within a file. It is never sanitized, so a path-shaped or traversal name is refused as invalid rather than turned into another name.",
  );

export const messagesSha256Schema = z
  .string()
  .regex(new RegExp('^[0-9a-f]{64}$'))
  .describe(
    "The SHA-256 of the messages file's exact bytes, in lowercase hex. The same rule as source.schema.json's sourceSha256; generation fails when they differ.",
  );

export const storedEncodingSchema = z
  .literal('base64')
  .describe(
    "How a byte field of a stored message is spelled in JSON. The same one value, with the same meaning, as connection.schema.json's SampledEncoding: base64 marks standard-alphabet padded base64 that decodes to the field's exact bytes, and the marker is absent exactly when the field is plain text (valid UTF-8 with no NUL byte). A marker is never present without the base64 form, and never on a null; base64 that does not decode is refused as invalid. These pairings are held by the fixture tests, not by this schema.",
  );

export const storedValueTypeSchema = z
  .enum(['json', 'text'])
  .describe(
    "The payload's type, explicit and stored; never inferred when a set is read or saved. json: the value is the exact text of a JSON document, and the agent refuses a json-typed value that does not parse as invalid, except the empty value: an empty payload is permitted for either type and is stored and read back as the empty string. text: plain text however it looks, never reparsed; a payload that merely looks like JSON stays text.",
  );

export const storedHeaderSchema = z
  .object({
    name: z.string().min(1),
    value: z
      .union([
        z
          .string()
          .describe(
            "The header value's bytes, spelled per its encoding. Null when the header has no value; the empty string when it has a value of no bytes. The editor never writes null in this slice (a pasted sampled null becomes the empty string), and the agent preserves whatever is saved.",
          ),
        z
          .null()
          .describe(
            "The header value's bytes, spelled per its encoding. Null when the header has no value; the empty string when it has a value of no bytes. The editor never writes null in this slice (a pasted sampled null becomes the empty string), and the agent preserves whatever is saved.",
          ),
      ])
      .describe(
        "The header value's bytes, spelled per its encoding. Null when the header has no value; the empty string when it has a value of no bytes. The editor never writes null in this slice (a pasted sampled null becomes the empty string), and the agent preserves whatever is saved.",
      ),
    valueEncoding: storedEncodingSchema.optional(),
  })
  .strict()
  .describe(
    "One header of a stored message. The same shape as connection.schema.json's SampledHeader (#26), so a sampled header pastes as it stands. Headers are ordered, and repeated names are kept in order. A header present with a null value is not an absent header, and an empty value is a value, not a null one.",
  );

export const storedMessageSchema = z
  .object({
    key: z
      .union([
        z
          .string()
          .describe(
            "The record key's bytes, spelled per keyEncoding. Null when the message has no key; the empty string when it has a key of no bytes.",
          ),
        z
          .null()
          .describe(
            "The record key's bytes, spelled per keyEncoding. Null when the message has no key; the empty string when it has a key of no bytes.",
          ),
      ])
      .describe(
        "The record key's bytes, spelled per keyEncoding. Null when the message has no key; the empty string when it has a key of no bytes.",
      ),
    keyEncoding: storedEncodingSchema.optional(),
    value: z
      .string()
      .describe(
        "The payload's bytes, spelled per valueEncoding. Never null: the empty string is an empty payload, which is permitted. The editor marks an empty payload from value being the empty string with valueEncoding absent; the mark is derived, never stored.",
      ),
    valueEncoding: storedEncodingSchema.optional(),
    valueType: storedValueTypeSchema,
    headers: z
      .array(storedHeaderSchema)
      .max(64)
      .describe(
        "The message's headers in order, repeated names included; empty when it has none.",
      ),
  })
  .strict()
  .describe(
    "One composed message of a saved set: its key, payload, payload type and headers. The key, payload and headers are connection.schema.json's SampledMessage (#26) field for field, with the same encoding and null-versus-empty rules; valueType is the one field only a stored message has. Provenance (timestamp, partition, offset, truncated, valueBytes) is not stored: it describes a broker record, not a composed message, and a pasted sample drops it. valueEncoding base64 rides only with valueType text, because a json-typed value is JSON text and is never base64. A null key is not an empty key, and a payload is never null. These pairings are stated in words and held by the fixture tests.",
  );

export const storedMessageSetSchema = z
  .object({
    name: messageNameSchema,
    messages: z
      .array(storedMessageSchema)
      .max(100)
      .describe(
        "The set's messages, in order. The cap is replay's input cap, so a saved set is always replayable whole.",
      ),
  })
  .strict()
  .describe('One named set of messages, saved and replaced whole.');

export const messagesSetSummarySchema = z
  .object({ name: messageNameSchema, count: z.number().int().gte(0) })
  .strict()
  .describe(
    'One saved set as the list names it: its name and how many messages it holds.',
  );

export const messagesListSchema = z
  .object({
    present: z
      .boolean()
      .describe('True when the pipeline directory holds a messages file.'),
    sha256: messagesSha256Schema.optional(),
    sets: z
      .array(messagesSetSummarySchema)
      .max(50)
      .describe(
        'The sets in file order; empty when the file is absent or holds none.',
      ),
  })
  .strict()
  .describe(
    'The answer to GET /api/pipelines/messages: whether the pipeline has a messages file and the sets it holds. A pipeline with no file has present false and empty sets, and that is not an error. sha256 is present exactly when present is true.',
  );

export const messagesSetSchema = z
  .object({
    name: messageNameSchema,
    messages: z.array(storedMessageSchema).max(100),
    sha256: messagesSha256Schema,
  })
  .strict()
  .describe(
    'The answer to GET /api/pipelines/messages/set: one saved set, whole, and the hash of the whole file it was read from.',
  );

export const messagesSetWriteRequestSchema = z
  .object({
    root: z.string().min(1).describe('The root the pipeline is in, as listed.'),
    directory: z
      .string()
      .min(1)
      .describe(
        "The pipeline's directory inside the root. Absent when the root itself is the pipeline.",
      )
      .optional(),
    name: messageNameSchema,
    messages: z
      .array(storedMessageSchema)
      .max(100)
      .describe("The set's new messages, in order, replacing all it held."),
    expectedSha256: messagesSha256Schema.optional(),
    expectedAbsent: z
      .literal(true)
      .describe(
        'Sent instead of expectedSha256 to create the messages file, which does not exist yet. When it exists, nothing is written and the answer is exists.',
      )
      .optional(),
  })
  .strict()
  .describe(
    'The body of PUT /api/pipelines/messages/set: a whole-set replace-or-create. A set with the name is replaced; otherwise one is added. It is sent as Content-Type: application/json, carries each field at most once, spelled exactly so, and carries exactly one of expectedSha256 and expectedAbsent. The file stays within the file cap after the write (more is tooLarge, and nothing is written), and the body is at most six times the file cap, the most JSON escaping can make of it, plus 16384 bytes for the other fields.',
  );

export const messagesSetDeleteRequestSchema = z
  .object({
    root: z.string().min(1).describe('The root the pipeline is in, as listed.'),
    directory: z
      .string()
      .min(1)
      .describe(
        "The pipeline's directory inside the root. Absent when the root itself is the pipeline.",
      )
      .optional(),
    name: messageNameSchema,
    expectedSha256: messagesSha256Schema,
  })
  .strict()
  .describe(
    'The body of DELETE /api/pipelines/messages/set: remove the named set and rewrite the file. It is sent as the write request is, each field at most once and spelled exactly so. Deleting needs a file to exist, so expectedSha256 is required and there is no expectedAbsent.',
  );

export const messagesWrittenSchema = z
  .object({ sha256: messagesSha256Schema })
  .strict()
  .describe(
    'The answer to a successful PUT or DELETE /api/pipelines/messages/set: the SHA-256 of the whole file written, which the next write sends as expectedSha256. Deleting the last set leaves the file with empty sets, so the hash stays defined; no request deletes the file.',
  );

export const messagesRootReasonSchema = z
  .enum([
    'notFound',
    'notDirectory',
    'unreadable',
    'forbidden',
    'tooBroad',
    'changed',
    'overlaps',
    'io',
  ])
  .describe(
    "Why the root is unavailable, present exactly when error is rootUnavailable. The same values, with the same meaning, as source.schema.json's SourceRootReason, and so pipelines.schema.json's PipelineRootReason, which GET /api/pipelines/open answers; generation fails when they differ.",
  );

export const messagesErrorKindSchema = z
  .enum([
    'invalid',
    'notAuthorized',
    'rootUnavailable',
    'notFound',
    'unreadable',
    'changed',
    'exists',
    'tooLarge',
    'io',
  ])
  .describe(
    'Why a messages request failed; a client branches on this, not on the message. invalid: the request is not well formed (the body, the name, a broken cap, a json-typed value that does not parse as JSON, base64 that does not decode, a set name given twice in what would be saved, or both or neither of expectedSha256 and expectedAbsent); nothing is written. notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline at that root and directory, the set name is unknown, or a write or delete with expectedSha256 finds no file. unreadable: the saved messages file could not be read: it does not parse, has an unknown version, breaks this schema or holds a set name twice, or it is a link or not a regular file, which is never followed. Such a file is never overwritten, so every route refuses it, the list included, and the user can still inspect it. changed: the file no longer has expectedSha256 (sha256 then says what it has); nothing was written. exists: a write with expectedAbsent finds a messages file there; nothing was written. tooLarge: the file is over the file cap when read, or would be after the write; nothing was written. io: anything else.',
  );

export const messagesErrorSchema = z
  .object({
    error: messagesErrorKindSchema,
    message: z
      .string()
      .min(1)
      .describe(
        'A fixed sentence for a person, one per kind, except that an invalid sentence names the rule or cap broken. Never a payload, key, header value or path.',
      ),
    reason: messagesRootReasonSchema.optional(),
    sha256: messagesSha256Schema.optional(),
  })
  .strict()
  .describe(
    "The answer to a messages request that could not be served: a kind and a fixed message, and nothing from the underlying error. No path is carried, and never a payload, key or header value. reason is present exactly when error is rootUnavailable; sha256, the file's current hash, only when error is changed because the file on disk no longer has expectedSha256.",
  );

export const messagesFileSchema = z
  .object({
    version: z
      .literal(1)
      .describe(
        'The format version. Only 1 exists; a file with any other version is unreadable.',
      ),
    sets: z
      .array(storedMessageSetSchema)
      .max(50)
      .describe(
        'The saved sets, each name at most once. A save that replaces a set keeps its place; a save that creates one adds it at the end. Empty when every set was deleted.',
      ),
  })
  .strict()
  .describe(
    "The saved message sets of one pipeline (#28): the whole of the file kpv-messages.json in the pipeline directory, beside pipeline.yaml. The user owns it as they own src/; it is outside generated/ and never regenerated. The agent's messages routes read and rewrite it: GET /api/pipelines/messages?root=<root>&directory=<directory> answers a MessagesList, GET /api/pipelines/messages/set?root=<root>&directory=<directory>&name=<name> answers a MessagesSet, and PUT /api/pipelines/messages/set takes a MessagesSetWriteRequest and DELETE /api/pipelines/messages/set takes a MessagesSetDeleteRequest, both answering a MessagesWritten. A request that could not be served is answered with a MessagesError instead. The pipeline is addressed by its root and directory as GET /api/pipelines/open takes them. Every save and delete rewrites the whole file atomically, guarded by the hash of the file it read, so a concurrent change is refused and never silently overwritten. Set names are unique within the file: the agent enforces it on read (a file holding a duplicate name is unreadable) and on save (invalid). The rule is stated here in words, not as an x-kpv keyword, so it has one implementation, the agent's. The caps, which the agent enforces: the file is at most 1 MiB, on read and after every write (the file cap); a file holds at most 50 sets, a set at most 100 messages and a message at most 64 headers; a value is at most 64 KiB of decoded bytes, held equal to the replay payload cap and the sampler's by a Go test; a key is at most 4 KiB of decoded bytes; a header name is at most 256 bytes; a header value is at most 4 KiB of decoded bytes. The counts are also this schema's maxItems; the byte caps are the agent's alone. A cap broken at save is invalid, with a sentence naming the cap and never the content. The agent is also stricter than the shapes below on read and on save: a lone surrogate escape, a NUL byte in a field not marked base64, an encoding given for a null field and an object holding a key twice are refused; a file holding one is unreadable and a save holding one is invalid. Go tests hold these; no fixture can, because the schema passes them. This file is the single source of truth for that file's shape and for every request and response shape of those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.",
  );
