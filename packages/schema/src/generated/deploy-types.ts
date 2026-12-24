// Code generated from schema/deploy.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/deploy-types.ts is stale.
/**
 * The steps of a deploy, in the order they run: prerequisites (Docker and Compose v2 are available), validation (the pre-deploy validation check, which writes nothing; an error finding stops the deploy here), environment (the connection variables written into the pipeline's .env), generate (the pipeline's files generated), up (docker compose up -d --build), cleanup (the best-effort compose down after a failed up).
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployStepName".
 */
export type DeployStepName =
  | 'prerequisites'
  | 'validation'
  | 'environment'
  | 'generate'
  | 'up'
  | 'cleanup';
/**
 * What happened to one step: ok it completed; failed it stopped the deploy (every later step is skipped, cleanup included unless the up step is the one that failed, in which case cleanup ran); skipped it was not reached.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployStepStatus".
 */
export type DeployStepStatus = 'ok' | 'failed' | 'skipped';
/**
 * What a finding does to deployment: error blocks the deploy at the validation step; warning is reported and deployment proceeds.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployFindingLevel".
 */
export type DeployFindingLevel = 'error' | 'warning';
/**
 * Which pre-deploy check a finding came from: schema is pipeline schema validation (pipeline.Validate, duplicate step identifiers included); requiredConfig is a required configuration the schema does not state; connection is a connection reference that does not resolve to a usable connection; syntax is custom-code text that does not parse; syntaxUnchecked is a syntax check that could not run because the language's toolchain is absent; source is a custom-code file the agent could not read. Slice 1 emits schema and requiredConfig only; the rest arrive with slice 2.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployFindingKind".
 */
export type DeployFindingKind =
  | 'schema'
  | 'requiredConfig'
  | 'connection'
  | 'syntax'
  | 'syntaxUnchecked'
  | 'source';
/**
 * Why a deploy that ran did not complete: validationFailed is the pre-deploy validation reporting at least one error-level finding, listed in findings, which stops the deploy before the environment write and generation, touching no image, container or broker; conflicts is generated files that may not be overwritten (a hand-edited generated file among them), which stops the deploy before anything is built, with every conflicted path in paths; generatorFailed is a generator error inside generation, with its generator named; generateFailed is any other generation failure — refused generator paths, a manifest or generated/ problem, a guard refusal, a write that failed part-way — with the reported paths when there are any; environmentRefused is the connection environment mapping refusing (a dangling connection, a missing bootstrap variable, a reserved name, a value that cannot be written to one variable), which stops the deploy before anything is generated and names the variable, block and connection it is about, never a value; upFailed is the compose up run failing, after which the cleanup step's down has already been attempted.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployProblemKind".
 */
export type DeployProblemKind =
  | 'validationFailed'
  | 'conflicts'
  | 'generatorFailed'
  | 'generateFailed'
  | 'environmentRefused'
  | 'upFailed';
/**
 * A path relative to generated/, segments separated by /. Only its presence is shaped here: the generator framework's own path rules remain the authority.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployGeneratedPath".
 */
export type DeployGeneratedPath = string;
/**
 * The steps of a deploy, in the order they run: prerequisites (Docker and Compose v2 are available), validation (the pre-deploy validation check, which writes nothing; an error finding stops the deploy here), environment (the connection variables written into the pipeline's .env), generate (the pipeline's files generated), up (docker compose up -d --build), cleanup (the best-effort compose down after a failed up).
 */
export type DeployStepName1 =
  | 'prerequisites'
  | 'validation'
  | 'environment'
  | 'generate'
  | 'up'
  | 'cleanup';
/**
 * The derived runtime state of the pipeline, every answer.
 */
export type DeployRuntimeState =
  'neverDeployed' | 'stopped' | 'running' | 'restarting' | 'failed' | 'unknown';
/**
 * Why Docker could not be reached, present exactly when state is unknown because of that.
 */
export type DeployStatusReason =
  | 'notInstalled'
  | 'daemonUnreachable'
  | 'permissionDenied'
  | 'failed'
  | 'timedOut'
  | 'unsupported';
/**
 * Why a deploy never ran; a client branches on this, not on the message. invalid: the body is not well formed (a body over its cap, a Content-Type that is not application/json, a missing or empty root, a directory that is given empty). notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline at that root and directory; a cancel with no deploy running answers this too. unreadable: pipeline.yaml did not load. unavailable: no generator is wired for this pipeline's language, so nothing is generated or written. prerequisites: Docker or Compose v2 is unavailable, which sentences says, and nothing is generated or written, .env included. busy: a deploy is already running for this pipeline; one deploy per pipeline at a time, and the running one is unaffected. io: a guard refusal resolving the opened directory, or anything else before the deploy could run.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployErrorKind".
 */
export type DeployErrorKind =
  | 'invalid'
  | 'notAuthorized'
  | 'rootUnavailable'
  | 'notFound'
  | 'unreadable'
  | 'unavailable'
  | 'prerequisites'
  | 'busy'
  | 'io';
/**
 * Why the root is unavailable, present exactly when error is rootUnavailable. The same values, with the same meaning, as pipelines.schema.json's PipelineRootReason, which GET /api/pipelines/open answers.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployRootReason".
 */
export type DeployRootReason =
  | 'notFound'
  | 'notDirectory'
  | 'unreadable'
  | 'forbidden'
  | 'tooBroad'
  | 'changed'
  | 'overlaps'
  | 'io';
/**
 * The derived runtime state of a pipeline (#35), present on every DeployStatus. The same values, with the same meaning, as schema/channel.schema.json's RuntimeState; scripts/generate-schema.mjs holds the copy to the same enum.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployRuntimeState".
 */
export type DeployRuntimeState1 =
  'neverDeployed' | 'stopped' | 'running' | 'restarting' | 'failed' | 'unknown';
/**
 * Why a pipeline's runtime state is unknown because Docker could not be reached, present exactly when state is unknown for that reason. The same values, with the same meaning, as schema/channel.schema.json's StatusReason; scripts/generate-schema.mjs holds the copy to the same enum.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployStatusReason".
 */
export type DeployStatusReason1 =
  | 'notInstalled'
  | 'daemonUnreachable'
  | 'permissionDenied'
  | 'failed'
  | 'timedOut'
  | 'unsupported';
/**
 * Which output stream a log line came from: out for stdout, err for stderr. Compose merges the containers' stdout and stderr onto its own stdout (probed; see internal/deploy/CLAUDE.md), so a deployed follower in practice delivers out lines; both labels stay for the process's two streams.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "logStream".
 */
export type LogStream = 'out' | 'err';
/**
 * Why a follower generation ended: stopped when its process exited cleanly, a cleanup-down or agent shutdown stopped it; replaced when the next deploy stopped it before its own up; failed when its process exited with an error (a non-zero exit, signal, timeout or start failure).
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "logEndedReason".
 */
export type LogEndedReason = 'stopped' | 'replaced' | 'failed';
/**
 * Why the current or last generation ended. Present exactly when generation is present and following is false; absent while following and before any follower.
 */
export type LogEndedReason1 = 'stopped' | 'replaced' | 'failed';

/**
 * Deploy one pipeline (#32): POST /api/pipelines/deploy takes a DeployRequest — the pipeline addressed by its root and directory as GET /api/pipelines/open takes them — and answers a DeployReport at 200 whenever the operation ran: the prerequisites check, the pre-deploy validation (#36), the connection environment write, generation, and one docker compose up -d --build, each named as a step, with a best-effort compose down cleanup after a failed up. A request that could not be served is answered with a DeployError instead, including busy when a deploy is already running for that pipeline. Slice 2 streams the run over the channel's deploy messages as it happens; the POST still answers the final report, whose up and cleanup output is now the bounded redacted tail of the run rather than a capture-until-end. GET /api/pipelines/deploy answers the DeployStatus of the pipeline's current or last deploy (the channel has no replay, so this is how a late subscriber reconciles), now carrying the derived runtime state fields (#35, same pairing as schema/channel.schema.json's StatusPayload), and POST /api/pipelines/deploy/cancel cancels the running deploy's context. A logs snapshot query (#34, slice 1) is GET /api/pipelines/logs (root and directory as the open route takes them), answering DeployLogs for the pipeline's current or last container log follower; its location failures are DeployError kinds from the same subset the status query uses (invalid, notAuthorized, rootUnavailable, notFound, unreadable, io). This file is the single source of truth for those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.
 */
export interface DeployRequest {
  /**
   * The root the pipeline is in, as listed.
   */
  root: string;
  /**
   * The pipeline's directory inside the root. Absent when the root itself is the pipeline.
   */
  directory?: string;
}
/**
 * The answer whenever a deploy ran (200): every step in running order — prerequisites, validation, environment, generate, up, cleanup — with its status, findings from the pre-deploy validation (#36; empty when clean, warnings ride along and deployment proceeds), and problem exactly when the deploy did not complete cleanly (some step failed). A report never carries a credential value: the up and cleanup steps' output is redacted before it is returned.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployReport".
 */
export interface DeployReport {
  /**
   * All six steps, in order: prerequisites, validation, environment, generate, up, cleanup. A step that was not reached is skipped: cleanup is skipped whenever the up step did not fail, and every step after a failed one is skipped.
   */
  steps: DeployStep[];
  /**
   * Every finding the pre-deploy validation reported, in its own deterministic order; empty when the check found nothing. An error-level finding stops the deploy at the validation step; warnings only are returned and the deploy proceeds.
   */
  findings: DeployFinding[];
  problem?: DeployProblem;
}
/**
 * One step of a deploy. output is present only on the up step, and on the cleanup step when its down run wrote anything: that run's bounded redacted tail (its last lines, stdout and stderr interleaved as they arrived; the same bound the status query's tail shares), with every resolved credential value replaced by [redacted]. No other step carries output, and a run that wrote nothing carries none.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployStep".
 */
export interface DeployStep {
  step: DeployStepName;
  status: DeployStepStatus;
  /**
   * The run's captured output, redacted. Present only on the up and cleanup steps, and only when the run wrote something.
   */
  output?: string;
}
/**
 * One finding of the pre-deploy validation (#36): structured data, never a formatted string, quoting no credential value, no file content and no absolute path. level is error (blocks the deploy) or warning (deployment proceeds). kind names the check that produced it: schema (pipeline schema validation, including duplicate step identifiers), requiredConfig (a required configuration beyond the schema's own rules missing), connection (a connection reference that does not resolve; slice 2), syntax (custom-code syntax that does not parse; slice 2), syntaxUnchecked (a syntax check that cannot run because its language toolchain is absent, a warning only; slice 2) or source (a custom-code file that cannot be read; slice 2). Slice 1 emits schema and requiredConfig findings only. blockId names the block the finding belongs to; it is absent for a pipeline-level finding, never pointed at an arbitrary block.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployFinding".
 */
export interface DeployFinding {
  level: DeployFindingLevel;
  kind: DeployFindingKind;
  /**
   * The id of the block the finding belongs to. Absent when the finding belongs to the pipeline rather than a block.
   */
  blockId?: string;
  /**
   * A fixed sentence for the finding's kind and cause, the same for every finding of that kind and cause.
   */
  message: string;
}
/**
 * Why a deploy that ran did not complete cleanly. The optional fields ride exactly with their kinds: paths with conflicts (always, non-empty) and with generateFailed (when the failure is about files); generator with generatorFailed, naming the failing generator; variable, blockId and connection with environmentRefused, each present when the refusal names it (a refusal naming a variable never names its value); processKind with upFailed, the process outcome's kind word; validationFailed carries none of them, its reason being the error-level findings in the report. No other combination is sent.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployProblem".
 */
export interface DeployProblem {
  kind: DeployProblemKind;
  /**
   * The generated paths the problem is about, relative to generated/. Present with conflicts (every conflicted path, including orphans Run reported beside them) and with generateFailed when files are reported.
   */
  paths?: DeployGeneratedPath[];
  /**
   * The failing generator's name. Present exactly when kind is generatorFailed.
   */
  generator?: string;
  /**
   * The environment variable the refusal is about. Present only with kind environmentRefused when the refusal names one; a variable name, never its value.
   */
  variable?: string;
  /**
   * The id of the block the refusal is about. Present only with kind environmentRefused when the refusal names one.
   */
  blockId?: string;
  /**
   * The connection the block names. Present only with kind environmentRefused when the refusal names one.
   */
  connection?: string;
  /**
   * How the compose up run ended, in process's kind words: exited, signaled, timedOut, canceled, outputTooLarge, notFound, unsupported or startFailed. Present exactly when kind is upFailed.
   */
  processKind?: string;
}
/**
 * Where a pipeline's deploy stands and what its runtime is derived to be, answered by GET /api/pipelines/deploy and by a successful cancel: running is true while a deploy runs for this pipeline, with deployId naming it, step naming the step it is on, and tail the bounded redacted lines written so far. When no deploy runs, report is the last finished deploy's report if one finished in this agent's lifetime, and tail is that deploy's tail; before any deploy, both are absent and tail is empty. report is never present while running, and step is present exactly while running. state, reason, exitCode and derivedAt are the runtime derivation (#35), on every answer: state is one of the six RuntimeStates copied from schema/channel.schema.json's runtimeState; reason is present exactly when state is unknown and Docker could not be reached, from the copied status reasons; exitCode is present exactly when a container exited (failed, and stopped by exit); derivedAt is the RFC3339 time of the derivation.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployStatus".
 */
export interface DeployStatus {
  /**
   * Whether a deploy is running for this pipeline right now.
   */
  running: boolean;
  /**
   * The running deploy's id, matching its channel deploy messages. Present while running, and with the last finished report.
   */
  deployId?: string;
  step?: DeployStepName1;
  /**
   * The bounded redacted tail: the last lines the run wrote, in arrival order, each already redacted and length-capped by the service. Always present, empty when nothing was written.
   */
  tail: string[];
  report?: DeployReport;
  state: DeployRuntimeState;
  reason?: DeployStatusReason;
  /**
   * The exited container's exit code, present exactly when a container exited (failed, and stopped by exit).
   */
  exitCode?: number;
  /**
   * When this runtime derivation ran, as an RFC3339 timestamp.
   */
  derivedAt: string;
}
/**
 * The answer to a deploy request that never ran: a kind and a fixed message for that kind, and nothing from the underlying error and no path beyond the root and directory the request named. reason is present exactly when error is rootUnavailable; sentences (each unavailable prerequisite's own fixed sentence, Docker before Compose) exactly when error is prerequisites. Requests that ran — including an environment refusal, a generation conflict, a generator failure and a failed build — are answered with a DeployReport at 200 instead, never with this shape.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployError".
 */
export interface DeployError {
  error: DeployErrorKind;
  /**
   * A sentence for a person, the same for every request with this kind.
   */
  message: string;
  reason?: DeployRootReason;
  /**
   * The failing prerequisites' own sentences. Present exactly when error is prerequisites.
   *
   * @minItems 1
   */
  sentences?: [string, ...string[]];
}
/**
 * One retained container log line of a follower generation. text is redacted at source — every resolved credential value of the pipeline's source and destination connections replaced with [redacted] — and capped at 4096 bytes on a rune boundary after redaction, with …[truncated] appended when cut. No credential value and no line is written to disk or to the agent's own log.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "logLine".
 */
export interface LogLine {
  /**
   * The line's sequence number within its generation, assigned in arrival order from 1 under the ring's lock. A gap in published lines is a line that stayed in the ring but was not published; the snapshot's retained lines are contiguous.
   */
  seq: number;
  stream: LogStream;
  /**
   * The line's redacted text, without its trailing newline, at most 4096 bytes before the truncation marker.
   */
  text: string;
}
/**
 * A pipeline's container log state, answered by GET /api/pipelines/logs?root=&directory= (#34, slice 1). A successful deploy starts one follower for the pipeline location; the next deploy stops it as replaced before its own up; cleanup-down and agent shutdown stop it as stopped; its own process exit is stopped on exit 0 and failed otherwise. The ring holds at most 1000 lines and 1 MiB of redacted line text, whichever binds first; nothing is persisted. Before any follower has run, generation, firstSeq and ended are absent, following is false, lastSeq and droppedBefore are 0 and lines is empty. generation is present whenever a follower has run for the location (current or last); following is true exactly while that generation's follower is live; ended is present exactly when generation is present and following is false. firstSeq is present exactly when lines is non-empty and equals the first retained line's seq; lastSeq equals the last retained line's seq when lines is non-empty, and is 0 when lines is empty.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployLogs".
 */
export interface DeployLogs {
  /**
   * The current or last generation's id: log- plus 16 lowercase hex characters from crypto/rand, minted anew for each successful up. Absent before any follower has run for the location.
   */
  generation?: string;
  /**
   * Whether the current generation's follower is live right now. False before any follower and after one ended, including while a re-deploy's up has stopped the old one and not yet succeeded.
   */
  following: boolean;
  ended?: LogEndedReason1;
  /**
   * The highest seq assigned in the generation, 0 when no line has been written or before any follower. Matches the last retained line's seq when lines is non-empty.
   */
  lastSeq: number;
  /**
   * The seq of the first retained line, present exactly when lines is non-empty. Lines before it were evicted by the ring's bounds and counted by droppedBefore.
   */
  firstSeq?: number;
  /**
   * How many lines were evicted from the front of the ring under its line and byte caps; 0 when none and before any follower.
   */
  droppedBefore: number;
  /**
   * The retained lines, oldest first. Always present, empty before any follower or when nothing has been written.
   */
  lines: LogLine[];
}
