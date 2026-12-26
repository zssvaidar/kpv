// Code generated from schema/import.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/import-zod.ts is stale.

import { z } from 'zod';

export const importRootReasonSchema = z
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
    "Why a root is unavailable, present exactly when its available is false. The same values, with the same meaning, as pipelines.schema.json's PipelineRootReason.",
  );

export const importableDirectorySchema = z
  .object({
    directory: z
      .string()
      .min(1)
      .describe(
        "The directory's name inside the root. Absent when the directory is the root itself.",
      )
      .optional(),
  })
  .strict()
  .describe(
    'One directory that may be imported: it holds no pipeline.yaml, so it is not a listed pipeline. directory is absent for the root itself.',
  );

export const importRootSchema = z
  .object({
    path: z.string().min(1).describe("The root's real path, as listed."),
    available: z
      .boolean()
      .describe('Whether the root could be looked in for this answer.'),
    reason: importRootReasonSchema.optional(),
    truncated: z
      .boolean()
      .describe(
        'Whether the root holds more entries than the listing cap, so some directories were not looked at.',
      ),
    skippedLinks: z
      .number()
      .int()
      .gte(0)
      .describe(
        'How many symbolic links directly inside the root were not followed.',
      ),
    directories: z
      .array(importableDirectorySchema)
      .describe(
        'The importable directories, sorted by directory name, the root itself (an entry with no directory) first when it holds no pipeline.yaml. Empty for an unavailable root and for a root that is itself a pipeline.',
      ),
  })
  .strict()
  .describe(
    "One stored root and its importable directories. available is true exactly when reason is absent; an unavailable root's directories is empty. truncated is true when the root holds more than the listing cap of entries, so not every directory in it was looked at. skippedLinks counts the symbolic links directly inside the root, which are never followed.",
  );

export const importableListSchema = z
  .object({
    roots: z
      .array(importRootSchema)
      .describe("Every stored root, in the roots store's order."),
  })
  .strict()
  .describe(
    'Every stored root with the directories in it that may be imported: the root itself when it holds no pipeline.yaml, and each directory directly inside it that holds no pipeline.yaml either. A directory holding one is a listed pipeline (#48), never imported, so it is not here; a root that is itself a pipeline lists none of its subdirectories. A root that is unavailable carries its reason and no directories.',
  );

export const importLanguageSchema = z
  .enum(['python', 'typescript', 'go'])
  .describe(
    'A supported language: python, typescript (which also covers the JavaScript files its parser reads), or go.',
  );

export const importLanguageFoundSchema = z
  .object({
    language: importLanguageSchema,
    manifests: z
      .array(z.string().min(1))
      .describe(
        'The manifest file names of this language in the directory itself.',
      ),
    sourceFiles: z
      .number()
      .int()
      .gte(0)
      .describe('How many source files of this language the walk saw.'),
  })
  .strict()
  .describe(
    'One supported language the directory holds: the manifests of that language found in the directory itself, and how many source files of it the walk saw, read or not.',
  );

export const importCandidateSchema = z
  .object({
    path: z
      .string()
      .min(1)
      .describe(
        "The file's path relative to the directory, with / separators. This is the value an import request names as its entryPoint.",
      ),
    language: importLanguageSchema,
    reasons: z
      .array(z.string().min(1))
      .min(1)
      .describe(
        'Every reason this file is on the list, as fixed sentences: its conventional entry-point name, being in the directory itself, the client it imports, and any manifest declaring one.',
      ),
  })
  .strict()
  .describe(
    "One source file worth parsing as the entry point: a file whose text imports its language's recognized Kafka client. A candidate is only a file worth parsing, found by a text match on its imports, not a parse.",
  );

export const importOutcomeSchema = z
  .enum(['found', 'noCandidate', 'noSupportedLanguage'])
  .describe(
    'What detection came to: found is one candidate or more; noCandidate is supported source files and none of them a candidate, with no guess made; noSupportedLanguage is no source file of a supported language, never mapped to the nearest supported one.',
  );

export const importWarningKindSchema = z
  .enum(['unreadable', 'changed', 'tooLarge', 'notText'])
  .describe(
    'Why an entry was skipped: unreadable is a file or directory this process cannot open or read; changed is an entry swapped for something else between the look and the open; tooLarge is a source file over 1 MiB, not read; notText is a source file that is not UTF-8 or holds a NUL byte, not a candidate.',
  );

export const importWarningSchema = z
  .object({
    path: z
      .string()
      .min(1)
      .describe(
        "The entry's path relative to the directory, with / separators.",
      ),
    kind: importWarningKindSchema,
  })
  .strict()
  .describe(
    'One entry the detection walk skipped; the rest of the tree was still walked.',
  );

export const importDetectionSchema = z
  .object({
    languages: z
      .array(importLanguageFoundSchema)
      .describe(
        'Every supported language the directory holds, by a manifest or a source file, in the order Python, TypeScript, Go.',
      ),
    candidates: z
      .array(importCandidateSchema)
      .describe(
        'The ranked entry-point candidates: a conventional entry-point name first, then fewer directories deep, then path order. Empty exactly when outcome is not found.',
      ),
    outcome: importOutcomeSchema,
    message: z
      .string()
      .min(1)
      .describe(
        'Why there is nothing to choose, in one sentence for that outcome — noCandidate and noSupportedLanguage each have their own. Present exactly when outcome is not found.',
      )
      .optional(),
    stopped: z
      .boolean()
      .describe(
        'Whether the walk stopped at its entry limit with entries left unseen.',
      ),
    warnings: z
      .array(importWarningSchema)
      .describe(
        'The entries the walk skipped, in walk order, each with its path relative to the directory and why it was skipped.',
      ),
  })
  .strict()
  .describe(
    'What detection found in one importable directory, before anything is parsed: the supported languages it holds and the ranked entry-point candidates, each with its language and the reasons it is on the list. Nothing is chosen: the ranking is not a choice, and an import request names the entry point it wants. message is present exactly when outcome is not found, saying in its own sentence why there is nothing to choose; candidates is non-empty exactly when outcome is found. stopped is true when the walk reached its entry limit with entries left, so what it had not reached is not in this answer.',
  );

export const importAnswerSchema = z
  .object({
    language: importLanguageSchema,
    entryPoint: z
      .string()
      .min(1)
      .describe('The entry point that was parsed, as the request named it.'),
    pipeline: z
      .record(z.string(), z.any())
      .describe(
        'The mapped pipeline: $defs/mappedPipeline of pipeline.schema.json.',
      ),
  })
  .strict()
  .describe(
    "The answer to an import request that ran: the entry point's language and the pipeline mapped from its source (pipeline.schema.json's $defs/mappedPipeline — a plain object here, because a $ref cannot reach that file; the page parses it with the generated pipeline schemas). The mapped pipeline may lack a source or a destination, may hold opaque blocks for code no parser recognized, and carries the parser's and the mapping's warnings; it is read-only and is never a pipeline.yaml. Nothing was written to the project to produce it, and it is kept nowhere: opening the import again re-detects, re-parses and re-maps.",
  );

export const importErrorKindSchema = z
  .enum([
    'invalid',
    'notAuthorized',
    'rootUnavailable',
    'notFound',
    'alreadyPipeline',
    'noCandidate',
    'noSupportedLanguage',
    'notCandidate',
    'tooLarge',
    'notText',
    'unavailable',
    'parseFailed',
    'io',
  ])
  .describe(
    "Why an import never ran; a client branches on this, not on the message. invalid: the request is not well formed (a body over its cap, a Content-Type that is not application/json, a missing or empty root or entryPoint, a directory given empty, an entryPoint holding a control character). notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no importable directory at that root and directory — it is gone, is a link, starts with a dot, or sits inside a root that is itself a pipeline. alreadyPipeline: the directory holds a pipeline.yaml, so it is opened as a pipeline (#48), never imported. noCandidate: a fresh detection found supported source files but no candidate. noSupportedLanguage: a fresh detection found no supported source file. notCandidate: the named entryPoint is not among the candidates that fresh detection offers, so nothing was parsed. tooLarge: the entry point is over 1 MiB. notText: the entry point is not UTF-8 text without a NUL. unavailable: the entry point's language has no parser available here — no parser is wired for it, or the program it runs is not installed, which the message says. parseFailed: the parser harness refused the parse (it crashed, timed out, wrote output breaking the parser contract, or the like); nothing was drawn from it. io: anything else before the import could run.",
  );

export const importErrorSchema = z
  .object({
    error: importErrorKindSchema,
    message: z
      .string()
      .min(1)
      .describe(
        "A sentence for a person, the same for every request with this kind — except unavailable, whose message is the unavailable parser program's own sentence (python3 is not installed., node is not installed.) when the request names why it is unavailable.",
      ),
    reason: importRootReasonSchema.optional(),
  })
  .strict()
  .describe(
    'The answer to an import request that never ran: a kind and a fixed message for that kind, and nothing from the underlying error and no path beyond the root, directory and entry point the request named. reason is present exactly when error is rootUnavailable. An import that ran — including one whose file no parser could read, which answers an ImportAnswer whose mapped pipeline carries the warnings and no blocks — is never answered with this shape.',
  );

export const importEditActionSchema = z
  .enum(['edit', 'insert', 'delete'])
  .describe(
    "What an edit does: edit changes a stage's settings (only the topic can change), insert adds a Kafka destination after the last one in the file, a copy of it with the new topic, and delete removes a stage.",
  );

export const importEditBlockIdSchema = z
  .string()
  .regex(new RegExp('^[A-Za-z][A-Za-z0-9_-]{0,62}$'))
  .describe(
    "A mapped block's id in the graph the edit was made on, the mapping's <type>-<n>. The same rule as pipeline.schema.json's identifier.",
  );

export const importEditRequestSchema = z
  .object({
    root: z
      .string()
      .min(1)
      .describe('The root the directory is in, as listed.'),
    directory: z
      .string()
      .min(1)
      .describe(
        'The directory inside the root. Absent when the root itself is the import.',
      )
      .optional(),
    entryPoint: z
      .string()
      .min(1)
      .describe(
        'The entry point the graph is of, one a fresh detection of this directory offers.',
      ),
    sha256: z
      .string()
      .regex(new RegExp('^[0-9a-f]{64}$'))
      .describe(
        "The SHA-256 of the text the graph was drawn from, the ImportGraph's sha256.",
      ),
    action: importEditActionSchema,
    blockId: importEditBlockIdSchema.optional(),
    type: z
      .string()
      .regex(new RegExp('^[A-Za-z][A-Za-z0-9]{0,62}$'))
      .describe(
        'The step type an insert adds; only kafkaDestination is written back.',
      )
      .optional(),
    settings: z
      .record(z.string(), z.any())
      .describe(
        "An edit's settings are all of the block's settings after the edit, without id and type; only the topic may differ from the graph's. An insert's are the topic alone. Every key starts with a letter and holds only letters and digits.",
      )
      .optional(),
  })
  .strict()
  .describe(
    "One graph edit of an imported entry point (#97): POST /api/imports/edit takes it and answers an ImportGraph. The edit is written back into the text the graph was drawn from (the staged text when one is staged, else the project's) and staged in the import's working copy; nothing is written into the project before the user applies the working copy. sha256 is the ImportGraph's sha256 the edit was made on; another text there answers changed. An edit names blockId and settings, an insert type and settings, a delete blockId, and nothing else; anything else is invalid. type and every settings key start with a letter and hold only letters and digits. An edit the file's conflict report stops (the file does not parse, or it has an unresolved conflict) answers conflicts.schema.json's ConflictError conflict with the report, as an apply does; any other edit that never ran answers an ImportEditError.",
  );

export const importStagedStateSchema = z
  .enum(['none', 'staged', 'outdated'])
  .describe(
    "none: nothing is staged for the entry point, so the graph is the project's. staged: the graph is drawn from the staged text. outdated: a staged text was derived from a project file that has changed since, so the graph is the project's and an edit answers changed until the staged change is discarded or a conflict resolve stages it again.",
  );

export const importGraphSchema = z
  .object({
    language: importLanguageSchema,
    entryPoint: z
      .string()
      .min(1)
      .describe('The entry point, as the request named it.'),
    pipeline: z
      .record(z.string(), z.any())
      .describe(
        'The mapped pipeline: $defs/mappedPipeline of pipeline.schema.json.',
      ),
    sha256: z
      .string()
      .regex(new RegExp('^[0-9a-f]{64}$'))
      .describe(
        'The SHA-256 of the text the pipeline was drawn from; the next edit names it.',
      ),
    staged: importStagedStateSchema,
    note: z
      .string()
      .min(1)
      .describe(
        'A sentence for a person about the edit just made; after an insert it says what the new destination copied.',
      )
      .optional(),
  })
  .strict()
  .describe(
    "An imported entry point's graph (#97), the answer of POST /api/imports/graph (which takes an ImportRequest) and of POST /api/imports/edit. The pipeline is drawn from the text the import's working copy stages for the entry point when one is staged and the project file is still what it was derived from (staged), else from the project's own text (none, or outdated when a staged text was derived from a project file that changed since). Nothing was written into the project to draw it.",
  );

export const importEditRefusalReasonSchema = z
  .enum([
    'unparseable',
    'unknownBlock',
    'opaqueBlock',
    'setting',
    'topic',
    'literal',
    'stepType',
    'nothingToCopy',
    'placement',
    'goSource',
    'unused',
    'mapsBack',
  ])
  .describe(
    "unparseable: the file does not parse as it is now. unknownBlock: the block id is not in the file's mapping. opaqueBlock: the block is one the tool cannot read, which is never rewritten. setting: the edit changes another setting than the topic. topic: the topic is not one Kafka accepts. literal: the topic is not a plain literal that can be replaced. stepType: the step type is not written back. nothingToCopy: an insert into a file with no Kafka destination to copy. placement: the statement is not alone on its lines, or is a body without braces. goSource: a Go Kafka source, whose statement also creates the client, is not deleted. unused: a Go delete would leave a variable or an import unused, so the rest of the file would no longer compile. mapsBack: the new text does not read back as the wanted change.",
  );

export const importEditRefusalSchema = z
  .object({
    reason: importEditRefusalReasonSchema,
    message: z
      .string()
      .min(1)
      .describe(
        'One sentence for a person. It may name a setting or a block id, never a line of the file.',
      ),
    pipeline: z
      .record(z.string(), z.any())
      .describe(
        'The new text mapped, present when it was parsed but did not read back as the wanted change: $defs/mappedPipeline of pipeline.schema.json.',
      )
      .optional(),
  })
  .strict()
  .describe(
    'Why the write-back did not write an edit back into the source text.',
  );

export const importEditErrorKindSchema = z
  .enum([
    'invalid',
    'notAuthorized',
    'rootUnavailable',
    'notFound',
    'alreadyPipeline',
    'noCandidate',
    'noSupportedLanguage',
    'notCandidate',
    'tooLarge',
    'notText',
    'unavailable',
    'parseFailed',
    'io',
    'changed',
    'refused',
    'link',
    'generated',
    'reserved',
    'notRegularFile',
    'unreadable',
    'tooMany',
  ])
  .describe(
    "Why a graph or an edit never ran; a client branches on this, not on the message. Every ImportErrorKind means here what it means for an import. changed: the text the edit names by sha256 is no longer the graph's, the staged text is outdated, or the project file or the staged text changed while the edit was being staged. refused: the write-back does not write this edit back; refusal says why. link: a symbolic link on the way to the file, or the file itself. generated: the entry point is under generated/, which belongs to the tool. reserved: the entry point is a path the tool reserves. notRegularFile: the path names something that is not a file. unreadable: the agent may not read the file or a directory on its path. tooMany: the working copy would stage more files than it holds.",
  );

export const importEditErrorSchema = z
  .object({
    error: importEditErrorKindSchema,
    message: z
      .string()
      .min(1)
      .describe(
        "A sentence for a person, the same for every request with this kind, except unavailable, whose message is the unavailable parser program's own sentence when the request names why it is unavailable. A refusal's own sentence is in refusal.message.",
      ),
    reason: importRootReasonSchema.optional(),
    refusal: importEditRefusalSchema.optional(),
  })
  .strict()
  .describe(
    'The answer to a graph or edit request that never ran: a kind and a fixed message for that kind, and nothing from the underlying error and no path beyond the root, directory and entry point the request named. reason is present exactly when error is rootUnavailable, and refusal exactly when error is refused. Nothing was staged.',
  );

export const importRequestSchema = z
  .object({
    root: z
      .string()
      .min(1)
      .describe('The root the directory is in, as listed.'),
    directory: z
      .string()
      .min(1)
      .describe(
        'The directory inside the root. Absent when the root itself is the directory to import.',
      )
      .optional(),
    entryPoint: z
      .string()
      .min(1)
      .describe(
        "The entry point to parse, the path detection offered for this directory, relative to it with / separators (a candidate's path from the detection answer). It must be one of the candidates a fresh detection of this same directory offers; anything else is refused and nothing is parsed.",
      ),
  })
  .strict()
  .describe(
    "Import one entry point from an existing project directory that holds no pipeline.yaml (#96, slice B): POST /api/imports takes an ImportRequest — the directory addressed by its root and directory as GET /api/pipelines/open takes them, plus the entryPoint detection offered for it — and answers an ImportAnswer: the chosen file's language and its mapped pipeline (pipeline.schema.json's $defs/mappedPipeline), drawn read-only. Nothing is written into the project, and nothing is kept between requests: every request re-detects, re-chooses against that fresh detection, re-parses and re-maps. GET /api/imports lists the importable directories and GET /api/imports/detect reports one directory's languages and ranked candidates. A request that could not be served is answered with an ImportError instead. This file is the single source of truth for those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.",
  );
