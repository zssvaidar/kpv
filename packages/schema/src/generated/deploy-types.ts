// Code generated from schema/deploy.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/deploy-types.ts is stale.
/**
 * The steps of a deploy, in the order they run: prerequisites (Docker and Compose v2 are available), environment (the connection variables written into the pipeline's .env), generate (the pipeline's files generated), up (docker compose up -d --build), cleanup (the best-effort compose down after a failed up).
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployStepName".
 */
export type DeployStepName =
  'prerequisites' | 'environment' | 'generate' | 'up' | 'cleanup';
/**
 * What happened to one step: ok it completed; failed it stopped the deploy (every later step is skipped, cleanup included unless the up step is the one that failed, in which case cleanup ran); skipped it was not reached.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployStepStatus".
 */
export type DeployStepStatus = 'ok' | 'failed' | 'skipped';
/**
 * Why a deploy that ran did not complete: conflicts is generated files that may not be overwritten (a hand-edited generated file among them), which stops the deploy before anything is built, with every conflicted path in paths; generatorFailed is a generator error inside generation, with its generator named; generateFailed is any other generation failure — refused generator paths, a manifest or generated/ problem, a guard refusal, a write that failed part-way — with the reported paths when there are any; environmentRefused is the connection environment mapping refusing (a dangling connection, a missing bootstrap variable, a reserved name, a value that cannot be written to one variable), which stops the deploy before anything is generated and names the variable, block and connection it is about, never a value; upFailed is the compose up run failing, after which the cleanup step's down has already been attempted.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployProblemKind".
 */
export type DeployProblemKind =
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
 * The steps of a deploy, in the order they run: prerequisites (Docker and Compose v2 are available), environment (the connection variables written into the pipeline's .env), generate (the pipeline's files generated), up (docker compose up -d --build), cleanup (the best-effort compose down after a failed up).
 */
export type DeployStepName1 =
  'prerequisites' | 'environment' | 'generate' | 'up' | 'cleanup';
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
 * Deploy one pipeline (#32): POST /api/pipelines/deploy takes a DeployRequest — the pipeline addressed by its root and directory as GET /api/pipelines/open takes them — and answers a DeployReport at 200 whenever the operation ran: the prerequisites check, the connection environment write, generation, and one docker compose up -d --build, each named as a step, with a best-effort compose down cleanup after a failed up. A request that could not be served is answered with a DeployError instead, including busy when a deploy is already running for that pipeline. Slice 2 streams the run over the channel's deploy messages as it happens; the POST still answers the final report, whose up and cleanup output is now the bounded redacted tail of the run rather than a capture-until-end. GET /api/pipelines/deploy answers the DeployStatus of the pipeline's current or last deploy (the channel has no replay, so this is how a late subscriber reconciles), now carrying the derived runtime state fields (#35, same pairing as schema/channel.schema.json's StatusPayload), and POST /api/pipelines/deploy/cancel cancels the running deploy's context. This file is the single source of truth for those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.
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
 * The answer whenever a deploy ran (200): every step in running order — prerequisites, environment, generate, up, cleanup — with its status, and problem exactly when the deploy did not complete cleanly (some step failed). A report never carries a credential value: the up and cleanup steps' output is redacted before it is returned.
 *
 * This interface was referenced by `DeployRequest`'s JSON-Schema
 * via the `definition` "deployReport".
 */
export interface DeployReport {
  /**
   * All five steps, in order: prerequisites, environment, generate, up, cleanup. A step that was not reached is skipped: cleanup is skipped whenever the up step did not fail, and every step after a failed one is skipped.
   */
  steps: DeployStep[];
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
 * Why a deploy that ran did not complete cleanly. The optional fields ride exactly with their kinds: paths with conflicts (always, non-empty) and with generateFailed (when the failure is about files); generator with generatorFailed, naming the failing generator; variable, blockId and connection with environmentRefused, each present when the refusal names it (a refusal naming a variable never names its value); processKind with upFailed, the process outcome's kind word. No other combination is sent.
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
