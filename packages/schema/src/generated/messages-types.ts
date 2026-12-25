// Code generated from schema/messages.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/messages-types.ts is stale.
/**
 * A saved set's name: 1 to 64 characters, the first a letter or digit and the last not a dot. A name is a label, not a path. It is compared exactly, letter case included, and is unique within a file. It is never sanitized, so a path-shaped or traversal name is refused as invalid rather than turned into another name.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messageName".
 */
export type MessageName = string;
/**
 * How a byte field of a stored message is spelled in JSON. The same one value, with the same meaning, as connection.schema.json's SampledEncoding: base64 marks standard-alphabet padded base64 that decodes to the field's exact bytes, and the marker is absent exactly when the field is plain text (valid UTF-8 with no NUL byte). A marker is never present without the base64 form, and never on a null; base64 that does not decode is refused as invalid. These pairings are held by the fixture tests, not by this schema.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "storedEncoding".
 */
export type StoredEncoding = 'base64';
/**
 * The payload's type, explicit and stored; never inferred when a set is read or saved. json: the value is the exact text of a JSON document, and the agent refuses a json-typed value that does not parse as invalid, except the empty value: an empty payload is permitted for either type and is stored and read back as the empty string. text: plain text however it looks, never reparsed; a payload that merely looks like JSON stays text.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "storedValueType".
 */
export type StoredValueType = 'json' | 'text';
/**
 * The SHA-256 of the messages file's exact bytes, in lowercase hex. The same rule as source.schema.json's sourceSha256; generation fails when they differ.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesSha256".
 */
export type MessagesSha256 = string;
/**
 * The hash of the whole file, which the next write sends as expectedSha256. Present exactly when present is true.
 */
export type MessagesSha2561 = string;
/**
 * The hash of the whole file, not of this set, which the next write sends as expectedSha256.
 */
export type MessagesSha2562 = string;
/**
 * The file hash the list or set read answered. When the file on disk has another, nothing is written and the answer is changed with the current hash.
 */
export type MessagesSha2563 = string;
/**
 * The file hash the list or set read answered. When the file on disk has another, nothing is written and the answer is changed with the current hash.
 */
export type MessagesSha2564 = string;
/**
 * Why the root is unavailable, present exactly when error is rootUnavailable. The same values, with the same meaning, as source.schema.json's SourceRootReason, and so pipelines.schema.json's PipelineRootReason, which GET /api/pipelines/open answers; generation fails when they differ.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesRootReason".
 */
export type MessagesRootReason =
  | 'notFound'
  | 'notDirectory'
  | 'unreadable'
  | 'forbidden'
  | 'tooBroad'
  | 'changed'
  | 'overlaps'
  | 'io';
/**
 * Why a messages request failed; a client branches on this, not on the message. invalid: the request is not well formed (the body, the name, a broken cap, a json-typed value that does not parse as JSON, base64 that does not decode, a set name given twice in what would be saved, or both or neither of expectedSha256 and expectedAbsent); nothing is written. notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline at that root and directory, the set name is unknown, or a write or delete with expectedSha256 finds no file. unreadable: the saved messages file could not be read: it does not parse, has an unknown version, breaks this schema or holds a set name twice, or it is a link or not a regular file, which is never followed. Such a file is never overwritten, so every route refuses it, the list included, and the user can still inspect it. changed: the file no longer has expectedSha256 (sha256 then says what it has); nothing was written. exists: a write with expectedAbsent finds a messages file there; nothing was written. tooLarge: the file is over the file cap when read, or would be after the write; nothing was written. io: anything else.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesErrorKind".
 */
export type MessagesErrorKind =
  | 'invalid'
  | 'notAuthorized'
  | 'rootUnavailable'
  | 'notFound'
  | 'unreadable'
  | 'changed'
  | 'exists'
  | 'tooLarge'
  | 'io';

/**
 * The saved message sets of one pipeline (#28): the whole of the file kpv-messages.json in the pipeline directory, beside pipeline.yaml. The user owns it as they own src/; it is outside generated/ and never regenerated. The agent's messages routes read and rewrite it: GET /api/pipelines/messages?root=<root>&directory=<directory> answers a MessagesList, GET /api/pipelines/messages/set?root=<root>&directory=<directory>&name=<name> answers a MessagesSet, and PUT /api/pipelines/messages/set takes a MessagesSetWriteRequest and DELETE /api/pipelines/messages/set takes a MessagesSetDeleteRequest, both answering a MessagesWritten. A request that could not be served is answered with a MessagesError instead. The pipeline is addressed by its root and directory as GET /api/pipelines/open takes them. Every save and delete rewrites the whole file atomically, guarded by the hash of the file it read, so a concurrent change is refused and never silently overwritten. Set names are unique within the file: the agent enforces it on read (a file holding a duplicate name is unreadable) and on save (invalid). The rule is stated here in words, not as an x-kpv keyword, so it has one implementation, the agent's. The caps, which the agent enforces: the file is at most 1 MiB, on read and after every write (the file cap); a file holds at most 50 sets, a set at most 100 messages and a message at most 64 headers; a value is at most 64 KiB of decoded bytes, held equal to the replay payload cap and the sampler's by a Go test; a key is at most 4 KiB of decoded bytes; a header name is at most 256 bytes; a header value is at most 4 KiB of decoded bytes. The counts are also this schema's maxItems; the byte caps are the agent's alone. A cap broken at save is invalid, with a sentence naming the cap and never the content. The agent is also stricter than the shapes below on read and on save: a lone surrogate escape, a NUL byte in a field not marked base64, an encoding given for a null field and an object holding a key twice are refused; a file holding one is unreadable and a save holding one is invalid. Go tests hold these; no fixture can, because the schema passes them. This file is the single source of truth for that file's shape and for every request and response shape of those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.
 */
export interface MessagesFile {
  /**
   * The format version. Only 1 exists; a file with any other version is unreadable.
   */
  version: 1;
  /**
   * The saved sets, each name at most once. A save that replaces a set keeps its place; a save that creates one adds it at the end. Empty when every set was deleted.
   *
   * @maxItems 50
   */
  sets: StoredMessageSet[];
}
/**
 * One named set of messages, saved and replaced whole.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "storedMessageSet".
 */
export interface StoredMessageSet {
  name: MessageName;
  /**
   * The set's messages, in order. The cap is replay's input cap, so a saved set is always replayable whole.
   *
   * @maxItems 100
   */
  messages: StoredMessage[];
}
/**
 * One composed message of a saved set: its key, payload, payload type and headers. The key, payload and headers are connection.schema.json's SampledMessage (#26) field for field, with the same encoding and null-versus-empty rules; valueType is the one field only a stored message has. Provenance (timestamp, partition, offset, truncated, valueBytes) is not stored: it describes a broker record, not a composed message, and a pasted sample drops it. valueEncoding base64 rides only with valueType text, because a json-typed value is JSON text and is never base64. A null key is not an empty key, and a payload is never null. These pairings are stated in words and held by the fixture tests.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "storedMessage".
 */
export interface StoredMessage {
  /**
   * The record key's bytes, spelled per keyEncoding. Null when the message has no key; the empty string when it has a key of no bytes.
   */
  key: string | null;
  keyEncoding?: StoredEncoding;
  /**
   * The payload's bytes, spelled per valueEncoding. Never null: the empty string is an empty payload, which is permitted. The editor marks an empty payload from value being the empty string with valueEncoding absent; the mark is derived, never stored.
   */
  value: string;
  valueEncoding?: StoredEncoding;
  valueType: StoredValueType;
  /**
   * The message's headers in order, repeated names included; empty when it has none.
   *
   * @maxItems 64
   */
  headers: StoredHeader[];
}
/**
 * One header of a stored message. The same shape as connection.schema.json's SampledHeader (#26), so a sampled header pastes as it stands. Headers are ordered, and repeated names are kept in order. A header present with a null value is not an absent header, and an empty value is a value, not a null one.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "storedHeader".
 */
export interface StoredHeader {
  name: string;
  /**
   * The header value's bytes, spelled per its encoding. Null when the header has no value; the empty string when it has a value of no bytes. The editor never writes null in this slice (a pasted sampled null becomes the empty string), and the agent preserves whatever is saved.
   */
  value: string | null;
  valueEncoding?: StoredEncoding;
}
/**
 * One saved set as the list names it: its name and how many messages it holds.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesSetSummary".
 */
export interface MessagesSetSummary {
  name: MessageName;
  count: number;
}
/**
 * The answer to GET /api/pipelines/messages: whether the pipeline has a messages file and the sets it holds. A pipeline with no file has present false and empty sets, and that is not an error. sha256 is present exactly when present is true.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesList".
 */
export interface MessagesList {
  /**
   * True when the pipeline directory holds a messages file.
   */
  present: boolean;
  sha256?: MessagesSha2561;
  /**
   * The sets in file order; empty when the file is absent or holds none.
   *
   * @maxItems 50
   */
  sets: MessagesSetSummary[];
}
/**
 * The answer to GET /api/pipelines/messages/set: one saved set, whole, and the hash of the whole file it was read from.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesSet".
 */
export interface MessagesSet {
  name: MessageName;
  /**
   * @maxItems 100
   */
  messages: StoredMessage[];
  sha256: MessagesSha2562;
}
/**
 * The body of PUT /api/pipelines/messages/set: a whole-set replace-or-create. A set with the name is replaced; otherwise one is added. It is sent as Content-Type: application/json, carries each field at most once, spelled exactly so, and carries exactly one of expectedSha256 and expectedAbsent. The file stays within the file cap after the write (more is tooLarge, and nothing is written), and the body is at most six times the file cap, the most JSON escaping can make of it, plus 16384 bytes for the other fields.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesSetWriteRequest".
 */
export interface MessagesSetWriteRequest {
  /**
   * The root the pipeline is in, as listed.
   */
  root: string;
  /**
   * The pipeline's directory inside the root. Absent when the root itself is the pipeline.
   */
  directory?: string;
  name: MessageName;
  /**
   * The set's new messages, in order, replacing all it held.
   *
   * @maxItems 100
   */
  messages: StoredMessage[];
  expectedSha256?: MessagesSha2563;
  /**
   * Sent instead of expectedSha256 to create the messages file, which does not exist yet. When it exists, nothing is written and the answer is exists.
   */
  expectedAbsent?: true;
}
/**
 * The body of DELETE /api/pipelines/messages/set: remove the named set and rewrite the file. It is sent as the write request is, each field at most once and spelled exactly so. Deleting needs a file to exist, so expectedSha256 is required and there is no expectedAbsent.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesSetDeleteRequest".
 */
export interface MessagesSetDeleteRequest {
  /**
   * The root the pipeline is in, as listed.
   */
  root: string;
  /**
   * The pipeline's directory inside the root. Absent when the root itself is the pipeline.
   */
  directory?: string;
  name: MessageName;
  expectedSha256: MessagesSha2564;
}
/**
 * The answer to a successful PUT or DELETE /api/pipelines/messages/set: the SHA-256 of the whole file written, which the next write sends as expectedSha256. Deleting the last set leaves the file with empty sets, so the hash stays defined; no request deletes the file.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesWritten".
 */
export interface MessagesWritten {
  sha256: MessagesSha256;
}
/**
 * The answer to a messages request that could not be served: a kind and a fixed message, and nothing from the underlying error. No path is carried, and never a payload, key or header value. reason is present exactly when error is rootUnavailable; sha256, the file's current hash, only when error is changed because the file on disk no longer has expectedSha256.
 *
 * This interface was referenced by `MessagesFile`'s JSON-Schema
 * via the `definition` "messagesError".
 */
export interface MessagesError {
  error: MessagesErrorKind;
  /**
   * A fixed sentence for a person, one per kind, except that an invalid sentence names the rule or cap broken. Never a payload, key, header value or path.
   */
  message: string;
  reason?: MessagesRootReason;
  sha256?: MessagesSha256;
}
