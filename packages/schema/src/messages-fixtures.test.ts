// The TypeScript half of the shared saved-message-set fixtures (#28). The Go
// half is agent/internal/httpapi/messages_fixtures_test.go and reads the same
// file, so what the agent reads and writes and what the browser parses and
// sends are held to the same cases.

import { readFileSync } from 'node:fs';

import { Validator } from '@cfworker/json-schema';
import { describe, expect, it } from 'vitest';
import type { ZodType } from 'zod';

import type {
  MessagesError,
  MessagesFile,
  MessagesList,
  MessagesSet,
  MessagesSetWriteRequest,
  StoredMessage,
} from './index.js';
import {
  messagesErrorSchema,
  messagesFileSchema,
  messagesJsonSchema,
  messagesListSchema,
  messagesSetDeleteRequestSchema,
  messagesSetSchema,
  messagesSetWriteRequestSchema,
  messagesWrittenSchema,
  sourceJsonSchema,
} from './index.js';

interface Case {
  name: string;
  why: string;
  body: unknown;
}

interface CaseSet {
  valid: Case[];
  invalid: Case[];
}

interface Fixtures {
  files: CaseSet;
  sets: CaseSet;
  lists: CaseSet;
  requests: CaseSet;
  deletes: CaseSet;
  written: CaseSet;
  errors: CaseSet;
  pairingViolations: {
    files: Case[];
    sets: Case[];
    requests: Case[];
    lists: Case[];
    errors: Case[];
  };
}

const fixtures = JSON.parse(
  readFileSync(
    new URL(
      '../../../schema/fixtures/messages-responses.json',
      import.meta.url,
    ),
    'utf8',
  ),
) as Fixtures;

// A definition is validated as a reference into a clone of the schema's
// definitions, for the reason directory-fixtures.test.ts gives.
const validatorFor = (definition: string | null): Validator =>
  definition === null
    ? new Validator(structuredClone(messagesJsonSchema), '2020-12', false)
    : new Validator(
        {
          $schema: messagesJsonSchema['$schema'] as string,
          $defs: structuredClone(messagesJsonSchema['$defs']) as Record<
            string,
            unknown
          >,
          $ref: `#/$defs/${definition}`,
        },
        '2020-12',
        false,
      );

const groups: [string, CaseSet, Validator, ZodType][] = [
  ['file', fixtures.files, validatorFor(null), messagesFileSchema],
  ['set', fixtures.sets, validatorFor('messagesSet'), messagesSetSchema],
  ['list', fixtures.lists, validatorFor('messagesList'), messagesListSchema],
  [
    'request',
    fixtures.requests,
    validatorFor('messagesSetWriteRequest'),
    messagesSetWriteRequestSchema,
  ],
  [
    'delete',
    fixtures.deletes,
    validatorFor('messagesSetDeleteRequest'),
    messagesSetDeleteRequestSchema,
  ],
  [
    'written',
    fixtures.written,
    validatorFor('messagesWritten'),
    messagesWrittenSchema,
  ],
  [
    'error',
    fixtures.errors,
    validatorFor('messagesError'),
    messagesErrorSchema,
  ],
];

/** Whether a message keeps the valueEncoding pairing: base64 only with text. */
const storedMessagePaired = (message: StoredMessage): boolean =>
  message.valueEncoding === undefined || message.valueType === 'text';

/** Whether set names are unique within a file. */
const setNamesUnique = (file: MessagesFile): boolean => {
  const names = new Set(file.sets.map((set) => set.name));
  return names.size === file.sets.length;
};

/** Whether a write has exactly one of its two guards and keeps its messages. */
const requestPaired = (request: MessagesSetWriteRequest): boolean =>
  (request.expectedSha256 !== undefined) !==
    (request.expectedAbsent !== undefined) &&
  request.messages.every(storedMessagePaired);

/** Whether a list's sha256 is present exactly when the file is. */
const listPaired = (list: MessagesList): boolean =>
  list.present === (list.sha256 !== undefined);

/** Whether an error keeps the reason and sha256 pairings. */
const errorPaired = (failure: MessagesError): boolean =>
  (failure.error === 'rootUnavailable') === (failure.reason !== undefined) &&
  (failure.sha256 === undefined || failure.error === 'changed');

describe('the saved message set shapes in @kpv/schema', () => {
  it('has fixtures of every kind, or it is asserting nothing', () => {
    for (const [, set] of groups) {
      expect(set.valid.length).toBeGreaterThan(0);
      expect(set.invalid.length).toBeGreaterThan(0);
    }
    expect(fixtures.pairingViolations.files.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.sets.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.requests.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.lists.length).toBeGreaterThan(0);
    expect(fixtures.pairingViolations.errors.length).toBeGreaterThan(0);
  });

  for (const [name, set, validator, zod] of groups) {
    describe(`a valid ${name}`, () => {
      it.each(set.valid)('is accepted: $name', ({ body, why }) => {
        expect(validator.validate(body).valid, why).toBe(true);
        const parsed = zod.safeParse(body);
        expect(parsed.error?.issues ?? [], why).toEqual([]);
      });
    });

    describe(`an invalid ${name}`, () => {
      it.each(set.invalid)('is refused: $name', ({ body, why }) => {
        expect(validator.validate(body).valid, why).toBe(false);
        expect(zod.safeParse(body).success, why).toBe(false);
      });
    });
  }

  it('keeps a null key and an empty key apart in the parsed output', () => {
    const file = messagesFileSchema.parse(
      fixtures.files.valid.find((c) => c.name === 'null-and-empty-keys')?.body,
    ) as MessagesFile;
    const keys = file.sets[0]?.messages.map((m) => m.key);
    expect(keys).toEqual([null, '']);
  });

  it('keeps a null header value and an empty one apart in the parsed output', () => {
    const file = messagesFileSchema.parse(
      fixtures.files.valid.find(
        (c) => c.name === 'empty-and-null-header-values',
      )?.body,
    ) as MessagesFile;
    const values = file.sets[0]?.messages[0]?.headers.map((h) => h.value);
    expect(values).toEqual(['', null]);
  });

  it('holds the pairings the schema states in words', () => {
    for (const { body, why } of fixtures.files.valid) {
      const file = messagesFileSchema.parse(body) as MessagesFile;
      expect(setNamesUnique(file), why).toBe(true);
    }
    for (const { body, why } of fixtures.sets.valid) {
      const set = messagesSetSchema.parse(body) as MessagesSet;
      expect(set.messages.every(storedMessagePaired), why).toBe(true);
    }
    for (const { body, why } of fixtures.requests.valid) {
      const request = messagesSetWriteRequestSchema.parse(
        body,
      ) as MessagesSetWriteRequest;
      expect(requestPaired(request), why).toBe(true);
    }
    for (const { body, why } of fixtures.lists.valid) {
      const list = messagesListSchema.parse(body) as MessagesList;
      expect(listPaired(list), why).toBe(true);
    }
    for (const { body, why } of fixtures.errors.valid) {
      const failure = messagesErrorSchema.parse(body) as MessagesError;
      expect(errorPaired(failure), why).toBe(true);
    }
    for (const { body, why } of fixtures.pairingViolations.files) {
      const parsed = messagesFileSchema.safeParse(body);
      expect(parsed.success, why).toBe(true);
      const file = parsed.data as MessagesFile;
      expect(
        setNamesUnique(file) &&
          file.sets.every((set) => set.messages.every(storedMessagePaired)),
        why,
      ).toBe(false);
    }
    for (const { body, why } of fixtures.pairingViolations.sets) {
      const parsed = messagesSetSchema.safeParse(body);
      expect(parsed.success, why).toBe(true);
      const set = parsed.data as MessagesSet;
      expect(set.messages.every(storedMessagePaired), why).toBe(false);
    }
    for (const { body, why } of fixtures.pairingViolations.requests) {
      const parsed = messagesSetWriteRequestSchema.safeParse(body);
      expect(parsed.success, why).toBe(true);
      expect(requestPaired(parsed.data as MessagesSetWriteRequest), why).toBe(
        false,
      );
    }
    for (const { body, why } of fixtures.pairingViolations.lists) {
      const parsed = messagesListSchema.safeParse(body);
      expect(parsed.success, why).toBe(true);
      expect(listPaired(parsed.data as MessagesList), why).toBe(false);
    }
    for (const { body, why } of fixtures.pairingViolations.errors) {
      const parsed = messagesErrorSchema.safeParse(body);
      expect(parsed.success, why).toBe(true);
      expect(errorPaired(parsed.data as MessagesError), why).toBe(false);
    }
  });

  it('copies the source hash and root reason rules', () => {
    const defs = (schema: Readonly<Record<string, unknown>>) =>
      schema['$defs'] as Record<string, Record<string, unknown>>;
    const ownHash = defs(messagesJsonSchema)['messagesSha256'] ?? {};
    const sourceHash = defs(sourceJsonSchema)['sourceSha256'] ?? {};
    for (const keyword of ['type', 'pattern']) {
      expect(ownHash[keyword]).toEqual(sourceHash[keyword]);
    }
    expect(defs(messagesJsonSchema)['messagesRootReason']?.['enum']).toEqual(
      defs(sourceJsonSchema)['sourceRootReason']?.['enum'],
    );
  });
});
