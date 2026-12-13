// Code generated from schema/import.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/import-types.ts is stale.
/**
 * Why a root is unavailable, present exactly when its available is false. The same values, with the same meaning, as pipelines.schema.json's PipelineRootReason.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importRootReason".
 */
export type ImportRootReason =
  | 'notFound'
  | 'notDirectory'
  | 'unreadable'
  | 'forbidden'
  | 'tooBroad'
  | 'changed'
  | 'overlaps'
  | 'io';
/**
 * A supported language: python, typescript (which also covers the JavaScript files its parser reads), or go.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importLanguage".
 */
export type ImportLanguage = 'python' | 'typescript' | 'go';
/**
 * What detection came to: found is one candidate or more; noCandidate is supported source files and none of them a candidate, with no guess made; noSupportedLanguage is no source file of a supported language, never mapped to the nearest supported one.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importOutcome".
 */
export type ImportOutcome = 'found' | 'noCandidate' | 'noSupportedLanguage';
/**
 * Why an entry was skipped: unreadable is a file or directory this process cannot open or read; changed is an entry swapped for something else between the look and the open; tooLarge is a source file over 1 MiB, not read; notText is a source file that is not UTF-8 or holds a NUL byte, not a candidate.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importWarningKind".
 */
export type ImportWarningKind =
  'unreadable' | 'changed' | 'tooLarge' | 'notText';
/**
 * Why an import never ran; a client branches on this, not on the message. invalid: the request is not well formed (a body over its cap, a Content-Type that is not application/json, a missing or empty root or entryPoint, a directory given empty, an entryPoint holding a control character). notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no importable directory at that root and directory — it is gone, is a link, starts with a dot, or sits inside a root that is itself a pipeline. alreadyPipeline: the directory holds a pipeline.yaml, so it is opened as a pipeline (#48), never imported. noCandidate: a fresh detection found supported source files but no candidate. noSupportedLanguage: a fresh detection found no supported source file. notCandidate: the named entryPoint is not among the candidates that fresh detection offers, so nothing was parsed. tooLarge: the entry point is over 1 MiB. notText: the entry point is not UTF-8 text without a NUL. unavailable: the entry point's language has no parser available here — no parser is wired for it, or the program it runs is not installed, which the message says. parseFailed: the parser harness refused the parse (it crashed, timed out, wrote output breaking the parser contract, or the like); nothing was drawn from it. io: anything else before the import could run.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importErrorKind".
 */
export type ImportErrorKind =
  | 'invalid'
  | 'notAuthorized'
  | 'rootUnavailable'
  | 'notFound'
  | 'alreadyPipeline'
  | 'noCandidate'
  | 'noSupportedLanguage'
  | 'notCandidate'
  | 'tooLarge'
  | 'notText'
  | 'unavailable'
  | 'parseFailed'
  | 'io';

/**
 * Import one entry point from an existing project directory that holds no pipeline.yaml (#96, slice B): POST /api/imports takes an ImportRequest — the directory addressed by its root and directory as GET /api/pipelines/open takes them, plus the entryPoint detection offered for it — and answers an ImportAnswer: the chosen file's language and its mapped pipeline (pipeline.schema.json's $defs/mappedPipeline), drawn read-only. Nothing is written into the project, and nothing is kept between requests: every request re-detects, re-chooses against that fresh detection, re-parses and re-maps. GET /api/imports lists the importable directories and GET /api/imports/detect reports one directory's languages and ranked candidates. A request that could not be served is answered with an ImportError instead. This file is the single source of truth for those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.
 */
export interface ImportRequest {
  /**
   * The root the directory is in, as listed.
   */
  root: string;
  /**
   * The directory inside the root. Absent when the root itself is the directory to import.
   */
  directory?: string;
  /**
   * The entry point to parse, the path detection offered for this directory, relative to it with / separators (a candidate's path from the detection answer). It must be one of the candidates a fresh detection of this same directory offers; anything else is refused and nothing is parsed.
   */
  entryPoint: string;
}
/**
 * Every stored root with the directories in it that may be imported: the root itself when it holds no pipeline.yaml, and each directory directly inside it that holds no pipeline.yaml either. A directory holding one is a listed pipeline (#48), never imported, so it is not here; a root that is itself a pipeline lists none of its subdirectories. A root that is unavailable carries its reason and no directories.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importableList".
 */
export interface ImportableList {
  /**
   * Every stored root, in the roots store's order.
   */
  roots: ImportRoot[];
}
/**
 * One stored root and its importable directories. available is true exactly when reason is absent; an unavailable root's directories is empty. truncated is true when the root holds more than the listing cap of entries, so not every directory in it was looked at. skippedLinks counts the symbolic links directly inside the root, which are never followed.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importRoot".
 */
export interface ImportRoot {
  /**
   * The root's real path, as listed.
   */
  path: string;
  /**
   * Whether the root could be looked in for this answer.
   */
  available: boolean;
  reason?: ImportRootReason;
  /**
   * Whether the root holds more entries than the listing cap, so some directories were not looked at.
   */
  truncated: boolean;
  /**
   * How many symbolic links directly inside the root were not followed.
   */
  skippedLinks: number;
  /**
   * The importable directories, sorted by directory name, the root itself (an entry with no directory) first when it holds no pipeline.yaml. Empty for an unavailable root and for a root that is itself a pipeline.
   */
  directories: ImportableDirectory[];
}
/**
 * One directory that may be imported: it holds no pipeline.yaml, so it is not a listed pipeline. directory is absent for the root itself.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importableDirectory".
 */
export interface ImportableDirectory {
  /**
   * The directory's name inside the root. Absent when the directory is the root itself.
   */
  directory?: string;
}
/**
 * What detection found in one importable directory, before anything is parsed: the supported languages it holds and the ranked entry-point candidates, each with its language and the reasons it is on the list. Nothing is chosen: the ranking is not a choice, and an import request names the entry point it wants. message is present exactly when outcome is not found, saying in its own sentence why there is nothing to choose; candidates is non-empty exactly when outcome is found. stopped is true when the walk reached its entry limit with entries left, so what it had not reached is not in this answer.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importDetection".
 */
export interface ImportDetection {
  /**
   * Every supported language the directory holds, by a manifest or a source file, in the order Python, TypeScript, Go.
   */
  languages: ImportLanguageFound[];
  /**
   * The ranked entry-point candidates: a conventional entry-point name first, then fewer directories deep, then path order. Empty exactly when outcome is not found.
   */
  candidates: ImportCandidate[];
  outcome: ImportOutcome;
  /**
   * Why there is nothing to choose, in one sentence for that outcome — noCandidate and noSupportedLanguage each have their own. Present exactly when outcome is not found.
   */
  message?: string;
  /**
   * Whether the walk stopped at its entry limit with entries left unseen.
   */
  stopped: boolean;
  /**
   * The entries the walk skipped, in walk order, each with its path relative to the directory and why it was skipped.
   */
  warnings: ImportWarning[];
}
/**
 * One supported language the directory holds: the manifests of that language found in the directory itself, and how many source files of it the walk saw, read or not.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importLanguageFound".
 */
export interface ImportLanguageFound {
  language: ImportLanguage;
  /**
   * The manifest file names of this language in the directory itself.
   */
  manifests: string[];
  /**
   * How many source files of this language the walk saw.
   */
  sourceFiles: number;
}
/**
 * One source file worth parsing as the entry point: a file whose text imports its language's recognized Kafka client. A candidate is only a file worth parsing, found by a text match on its imports, not a parse.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importCandidate".
 */
export interface ImportCandidate {
  /**
   * The file's path relative to the directory, with / separators. This is the value an import request names as its entryPoint.
   */
  path: string;
  language: ImportLanguage;
  /**
   * Every reason this file is on the list, as fixed sentences: its conventional entry-point name, being in the directory itself, the client it imports, and any manifest declaring one.
   *
   * @minItems 1
   */
  reasons: [string, ...string[]];
}
/**
 * One entry the detection walk skipped; the rest of the tree was still walked.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importWarning".
 */
export interface ImportWarning {
  /**
   * The entry's path relative to the directory, with / separators.
   */
  path: string;
  kind: ImportWarningKind;
}
/**
 * The answer to an import request that ran: the entry point's language and the pipeline mapped from its source (pipeline.schema.json's $defs/mappedPipeline — a plain object here, because a $ref cannot reach that file; the page parses it with the generated pipeline schemas). The mapped pipeline may lack a source or a destination, may hold opaque blocks for code no parser recognized, and carries the parser's and the mapping's warnings; it is read-only and is never a pipeline.yaml. Nothing was written to the project to produce it, and it is kept nowhere: opening the import again re-detects, re-parses and re-maps.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importAnswer".
 */
export interface ImportAnswer {
  language: ImportLanguage;
  /**
   * The entry point that was parsed, as the request named it.
   */
  entryPoint: string;
  /**
   * The mapped pipeline: $defs/mappedPipeline of pipeline.schema.json.
   */
  pipeline: {};
}
/**
 * The answer to an import request that never ran: a kind and a fixed message for that kind, and nothing from the underlying error and no path beyond the root, directory and entry point the request named. reason is present exactly when error is rootUnavailable. An import that ran — including one whose file no parser could read, which answers an ImportAnswer whose mapped pipeline carries the warnings and no blocks — is never answered with this shape.
 *
 * This interface was referenced by `ImportRequest`'s JSON-Schema
 * via the `definition` "importError".
 */
export interface ImportError {
  error: ImportErrorKind;
  /**
   * A sentence for a person, the same for every request with this kind — except unavailable, whose message is the unavailable parser program's own sentence (python3 is not installed., node is not installed.) when the request names why it is unavailable.
   */
  message: string;
  reason?: ImportRootReason;
}
