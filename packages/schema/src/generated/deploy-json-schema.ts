// Code generated from schema/deploy.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/deploy-json-schema.ts is stale.

/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */
export const deployJsonSchema: Readonly<Record<string, unknown>> = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://github.com/zssvaidar/kpv/schema/deploy.schema.json',
  title: 'DeployRequest',
  description:
    "Deploy, stop or recreate one pipeline (#32, #33): POST /api/pipelines/deploy takes a DeployRequest — the pipeline addressed by its root and directory as GET /api/pipelines/open takes them — and answers a DeployReport at 200 whenever the operation ran: the prerequisites check, the pre-deploy validation (#36), the connection environment write, generation, and one docker compose up -d --build, each named as a step, with a best-effort compose down cleanup after a failed up. POST /api/pipelines/down stops one pipeline. POST /api/pipelines/recreate stops it and starts it again from the files as they are now. Both take a DeployRequest and answer a DeployReport or a DeployError, as the deploy does. There is no new shape and no field naming the operation: the list of steps says it. A request that could not be served is answered with a DeployError instead, including busy when a deploy, stop or recreate is already running for that pipeline. Only one operation per pipeline at a time across deploy, stop and recreate; the same channel messages, status query and cancel serve all three. A stop does not check prerequisites, validate, write the environment or generate, so a pipeline that no longer validates can still be stopped; it removes only this pipeline's container and network, and keeps its generated files and .env. Slice 2 streams the run over the channel's deploy messages as it happens; the POST still answers the final report, whose up, down and cleanup output is now the bounded redacted tail of the run rather than a capture-until-end. GET /api/pipelines/deploy answers the DeployStatus of the pipeline's current or last operation (the channel has no replay, so this is how a late subscriber reconciles), now carrying the derived runtime state fields (#35, same pairing as schema/channel.schema.json's StatusPayload), and POST /api/pipelines/deploy/cancel cancels the running operation's context. A logs snapshot query (#34, slice 1) is GET /api/pipelines/logs (root and directory as the open route takes them), answering DeployLogs for the pipeline's current or last container log follower; its location failures are DeployError kinds from the same subset the status query uses (invalid, notAuthorized, rootUnavailable, notFound, unreadable, io). This file is the single source of truth for those routes; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.",
  type: 'object',
  additionalProperties: false,
  required: ['root'],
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
  },
  $defs: {
    deployReport: {
      title: 'DeployReport',
      description:
        "The answer whenever an operation ran (200): every step of that operation in running order, with its status, findings from the pre-deploy validation (#36; empty when clean, warnings ride along and deployment proceeds), and problem exactly when the operation did not complete cleanly (some step failed). A stop's findings are always empty. The steps, always all of them, in this order: deploy — prerequisites, validation, environment, generate, up, cleanup (unchanged, never with a down step); stop — down; recreate — prerequisites, validation, environment, generate, down, up, cleanup. A recreate that fails before its down leaves the old container running. One whose down failed skips up and cleanup, and the old container may still be running. One whose up failed leaves the pipeline stopped, after its cleanup. A report never carries a credential value: the up, down and cleanup steps' output is redacted before it is returned.",
      type: 'object',
      additionalProperties: false,
      required: ['steps', 'findings'],
      properties: {
        steps: {
          type: 'array',
          items: {
            $ref: '#/$defs/deployStep',
          },
          description:
            "All the operation's steps, in order: deploy — prerequisites, validation, environment, generate, up, cleanup (cleanup is skipped whenever the up step did not fail, and every step after a failed one is skipped); stop — down; recreate — prerequisites, validation, environment, generate, down, up, cleanup. A step that was not reached is skipped.",
        },
        findings: {
          type: 'array',
          items: {
            $ref: '#/$defs/deployFinding',
          },
          description:
            'Every finding the pre-deploy validation reported, in its own deterministic order; empty when the check found nothing. An error-level finding stops the deploy at the validation step; warnings only are returned and the deploy proceeds.',
        },
        problem: {
          $ref: '#/$defs/deployProblem',
        },
        networking: {
          $ref: '#/$defs/deployNetworking',
        },
      },
    },
    deployNetworking: {
      title: 'DeployNetworking',
      description:
        "The network mode a deploy or recreate ran in (#45), from the pipeline's runtimeConfiguration.networkMode as the run opened it, and every bootstrap address the connection environment wrote differently from how the connection holds it. The agent sends it on every deploy and recreate report, one that failed early included, and never on a stop's. translations is filled only when the .env was written, so a run that stopped before the environment step has none; it is empty when nothing was translated, always in host mode. An address is not a credential: a connection's summary shows it.",
      type: 'object',
      additionalProperties: false,
      required: ['mode', 'translations'],
      properties: {
        mode: {
          type: 'string',
          enum: ['docker', 'host'],
          description:
            "docker: the pipeline's own bridge network, where a loopback bootstrap address is written as host.docker.internal. host: the computer's own network (Linux only), where nothing is translated.",
        },
        translations: {
          type: 'array',
          items: {
            $ref: '#/$defs/deployTranslation',
          },
          description:
            "The source's translations then the destination's, each in the connection's order.",
        },
      },
    },
    deployTranslation: {
      title: 'DeployTranslation',
      description:
        "One bootstrap address written into the .env differently from how the connection holds it: from is the connection's address, to what the pipeline's container was given, on the Kafka block blockId.",
      type: 'object',
      additionalProperties: false,
      required: ['blockId', 'from', 'to'],
      properties: {
        blockId: {
          type: 'string',
          minLength: 1,
        },
        from: {
          type: 'string',
          minLength: 1,
        },
        to: {
          type: 'string',
          minLength: 1,
        },
      },
    },
    deployStatus: {
      title: 'DeployStatus',
      description:
        "Where a pipeline's operation stands and what its runtime is derived to be, answered by GET /api/pipelines/deploy and by a successful cancel. running is true while an operation (deploy, stop or recreate) runs for this pipeline, with deployId naming it, step naming the step it is on, and tail the bounded redacted lines written so far. When no operation runs, report is the last finished operation's report if one finished in this agent's lifetime, and tail is that operation's tail; before any operation, both are absent and tail is empty. report is never present while running, and step is present exactly while running. state, reason, exitCode and derivedAt are the runtime derivation (#35), on every answer: state is one of the six RuntimeStates copied from schema/channel.schema.json's runtimeState; reason is present exactly when state is unknown and Docker could not be reached, from the copied status reasons; exitCode is present exactly when a container exited (failed, and stopped by exit); derivedAt is the RFC3339 time of the derivation.",
      type: 'object',
      additionalProperties: false,
      required: ['running', 'tail', 'state', 'derivedAt'],
      properties: {
        running: {
          type: 'boolean',
          description:
            'Whether an operation is running for this pipeline right now.',
        },
        deployId: {
          type: 'string',
          minLength: 1,
          description:
            "The running operation's id, matching its channel deploy messages. Present while running, and with the last finished report.",
        },
        step: {
          $ref: '#/$defs/deployStepName',
          description:
            'The step the running operation is on. Present exactly when running is true.',
        },
        tail: {
          type: 'array',
          items: {
            type: 'string',
          },
          description:
            'The bounded redacted tail: the last lines the run wrote, in arrival order, each already redacted and length-capped by the service. Always present, empty when nothing was written.',
        },
        report: {
          $ref: '#/$defs/deployReport',
        },
        state: {
          $ref: '#/$defs/deployRuntimeState',
          description:
            'The derived runtime state of the pipeline, every answer.',
        },
        reason: {
          $ref: '#/$defs/deployStatusReason',
          description:
            'Why Docker could not be reached, present exactly when state is unknown because of that.',
        },
        exitCode: {
          type: 'integer',
          description:
            "The exited container's exit code, present exactly when a container exited (failed, and stopped by exit).",
        },
        derivedAt: {
          type: 'string',
          format: 'date-time',
          description:
            'When this runtime derivation ran, as an RFC3339 timestamp.',
        },
      },
    },
    deployStep: {
      title: 'DeployStep',
      description:
        "One step of an operation. output is present only on the up, down and cleanup steps, and only when that run wrote something: that run's bounded redacted tail (its last lines, stdout and stderr interleaved as they arrived; the same bound the status query's tail shares), with every resolved credential value replaced by [redacted]. No other step carries output, and a run that wrote nothing carries none.",
      type: 'object',
      additionalProperties: false,
      required: ['step', 'status'],
      properties: {
        step: {
          $ref: '#/$defs/deployStepName',
        },
        status: {
          $ref: '#/$defs/deployStepStatus',
        },
        output: {
          type: 'string',
          description:
            "The run's captured output, redacted. Present only on the up, down and cleanup steps, and only when the run wrote something.",
        },
      },
    },
    deployStepName: {
      title: 'DeployStepName',
      description:
        "The steps an operation can run, in the order each operation uses: prerequisites (Docker and Compose v2 are available), validation (the pre-deploy validation check, which writes nothing; an error finding stops the deploy or recreate here), environment (the connection variables written into the pipeline's .env), generate (the pipeline's files generated), down (docker compose down for this pipeline's project: the only step of a stop, and in a recreate the step before up; ok also when there was nothing to stop; not cleanup, which runs only after a failed up), up (docker compose up -d --build), cleanup (the best-effort compose down after a failed up).",
      type: 'string',
      enum: [
        'prerequisites',
        'validation',
        'environment',
        'generate',
        'down',
        'up',
        'cleanup',
      ],
    },
    deployStepStatus: {
      title: 'DeployStepStatus',
      description:
        'What happened to one step: ok it completed; failed it stopped the operation (every later step is skipped, cleanup included unless the up step is the one that failed, in which case cleanup ran); skipped it was not reached.',
      type: 'string',
      enum: ['ok', 'failed', 'skipped'],
    },
    deployProblem: {
      title: 'DeployProblem',
      description:
        "Why an operation that ran did not complete cleanly. The optional fields ride exactly with their kinds: paths with conflicts (always, non-empty) and with generateFailed (when the failure is about files); generator with generatorFailed, naming the failing generator; variable, blockId and connection with environmentRefused, each present when the refusal names it (a refusal naming a variable never names its value); processKind with upFailed and downFailed, the process outcome's kind word; validationFailed carries none of them, its reason being the error-level findings in the report. No other combination is sent.",
      type: 'object',
      additionalProperties: false,
      required: ['kind'],
      properties: {
        kind: {
          $ref: '#/$defs/deployProblemKind',
        },
        paths: {
          type: 'array',
          items: {
            $ref: '#/$defs/deployGeneratedPath',
          },
          description:
            'The generated paths the problem is about, relative to generated/. Present with conflicts (every conflicted path, including orphans Run reported beside them) and with generateFailed when files are reported.',
        },
        generator: {
          type: 'string',
          minLength: 1,
          description:
            "The failing generator's name. Present exactly when kind is generatorFailed.",
        },
        variable: {
          type: 'string',
          minLength: 1,
          description:
            'The environment variable the refusal is about. Present only with kind environmentRefused when the refusal names one; a variable name, never its value.',
        },
        blockId: {
          type: 'string',
          minLength: 1,
          description:
            'The id of the block the refusal is about. Present only with kind environmentRefused when the refusal names one.',
        },
        connection: {
          type: 'string',
          minLength: 1,
          description:
            'The connection the block names. Present only with kind environmentRefused when the refusal names one.',
        },
        processKind: {
          type: 'string',
          minLength: 1,
          description:
            "How the compose run ended, in process's kind words: exited, signaled, timedOut, canceled, outputTooLarge, notFound, unsupported or startFailed. Present exactly when kind is upFailed or downFailed.",
        },
      },
    },
    deployProblemKind: {
      title: 'DeployProblemKind',
      description:
        "Why an operation that ran did not complete: validationFailed is the pre-deploy validation reporting at least one error-level finding, listed in findings, which stops the deploy or recreate before the environment write and generation, touching no image, container or broker; conflicts is generated files that may not be overwritten (a hand-edited generated file among them), which stops the deploy or recreate before anything is built, with every conflicted path in paths; generatorFailed is a generator error inside generation, with its generator named; generateFailed is any other generation failure — refused generator paths, a manifest or generated/ problem, a guard refusal, a write that failed part-way — with the reported paths when there are any; environmentRefused is the connection environment write refusing on what validation cannot see without the .env (a missing bootstrap variable, a user line on a name its connections reserve), on a connection changed between validation and the write, or a run canceled after validation and before the write (with no other field); it stops the deploy or recreate before anything is generated and names the variable, block and connection it is about when it has them, never a value; a dangling connection, a value that cannot be written to one variable and a reserved name in the pipeline are found by validation instead, as connection findings; downFailed is the compose down of a stop or a recreate failing, so the container may still be running, and a recreate went no further (a failed cleanup is not downFailed); upFailed is the compose up run failing; in a recreate the old container is already gone, and after a failed up the cleanup step's down has already been attempted.",
      type: 'string',
      enum: [
        'validationFailed',
        'conflicts',
        'generatorFailed',
        'generateFailed',
        'environmentRefused',
        'downFailed',
        'upFailed',
      ],
    },
    deployFinding: {
      title: 'DeployFinding',
      description:
        "One finding of the pre-deploy validation (#36): structured data, never a formatted string, quoting no credential value, no file content and no absolute path. level is error (blocks the deploy) or warning (deployment proceeds). kind names the check that produced it: schema (pipeline schema validation, including duplicate step identifiers), requiredConfig (a required configuration beyond the schema's own rules missing, a custom-code path or entrypoint no generator takes, or an expression or field path that does not parse), connection (a connection reference that does not resolve to a usable connection, or a reserved environment variable name in the pipeline), syntax (custom-code syntax that does not parse), syntaxUnchecked (a syntax check that could not run: its program is absent, crashed or timed out, or it failed on the file itself; a warning only) or source (a custom-code file that cannot be read). blockId names the block the finding belongs to; it is absent for a schema finding about the pipeline and for a connection finding about a reserved environment variable name, and never points at an arbitrary block.",
      type: 'object',
      additionalProperties: false,
      required: ['level', 'kind', 'message'],
      properties: {
        level: {
          $ref: '#/$defs/deployFindingLevel',
        },
        kind: {
          $ref: '#/$defs/deployFindingKind',
        },
        blockId: {
          type: 'string',
          minLength: 1,
          description:
            'The id of the block the finding belongs to. Absent for a schema finding about the pipeline rather than a block, and for a connection finding about a reserved environment variable name, which the pipeline lists; present on every other finding.',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            "A fixed sentence for the finding's kind and cause. Its one variable part is a KPV_ variable name, in the two connection sentences about a value that cannot be used and a reserved name; it never quotes a connection name, a value, a path or file content.",
        },
      },
    },
    deployFindingLevel: {
      title: 'DeployFindingLevel',
      description:
        'What a finding does to deployment: error blocks the deploy at the validation step; warning is reported and deployment proceeds.',
      type: 'string',
      enum: ['error', 'warning'],
    },
    deployFindingKind: {
      title: 'DeployFindingKind',
      description:
        'Which pre-deploy check a finding came from: schema is pipeline schema validation (pipeline.Validate, duplicate step identifiers included); requiredConfig is a required configuration the schema does not state, a custom-code path or entrypoint no generator takes, or an expression or field path that does not parse; connection is a connection reference that does not resolve to a usable connection, or a reserved environment variable name in the pipeline; syntax is custom-code text that does not parse; syntaxUnchecked is a syntax check that could not run: its program is absent, crashed or timed out, or it failed on the file itself; source is a custom-code file the agent could not read.',
      type: 'string',
      enum: [
        'schema',
        'requiredConfig',
        'connection',
        'syntax',
        'syntaxUnchecked',
        'source',
      ],
    },
    deployError: {
      title: 'DeployError',
      description:
        "The answer to a deploy request that never ran: a kind and a fixed message for that kind, and nothing from the underlying error and no path beyond the root and directory the request named. reason is present exactly when error is rootUnavailable; sentences (each unavailable prerequisite's own fixed sentence, Docker before Compose) exactly when error is prerequisites. Requests that ran — including an environment refusal, a generation conflict, a generator failure and a failed build — are answered with a DeployReport at 200 instead, never with this shape.",
      type: 'object',
      additionalProperties: false,
      required: ['error', 'message'],
      properties: {
        error: {
          $ref: '#/$defs/deployErrorKind',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, the same for every request with this kind.',
        },
        reason: {
          $ref: '#/$defs/deployRootReason',
        },
        sentences: {
          type: 'array',
          minItems: 1,
          items: {
            type: 'string',
            minLength: 1,
          },
          description:
            "The failing prerequisites' own sentences. Present exactly when error is prerequisites.",
        },
      },
    },
    deployErrorKind: {
      title: 'DeployErrorKind',
      description:
        "Why an operation never ran; a client branches on this, not on the message. invalid: the body is not well formed (a body over its cap, a Content-Type that is not application/json, a missing or empty root, a directory that is given empty). notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline at that root and directory; a cancel with no operation running answers this too. unreadable: pipeline.yaml did not load. unavailable: no generator is wired for this pipeline's language, so nothing is generated or written. prerequisites: Docker or Compose v2 is unavailable, which sentences says, and nothing is generated or written, .env included. A stop never answers unavailable or prerequisites. busy: a deploy, stop or recreate is already running for this pipeline; one operation per pipeline at a time, and the running one is unaffected. unsupported: the pipeline asks for host networking and the agent does not run on Linux, so nothing is written or generated and no compose runs; it never falls back to docker networking, and a stop is never refused. io: a guard refusal resolving the opened directory, or anything else before the operation could run.",
      type: 'string',
      enum: [
        'invalid',
        'notAuthorized',
        'rootUnavailable',
        'notFound',
        'unreadable',
        'unavailable',
        'prerequisites',
        'busy',
        'unsupported',
        'io',
      ],
    },
    deployRootReason: {
      title: 'DeployRootReason',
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
    deployRuntimeState: {
      title: 'DeployRuntimeState',
      description:
        "The derived runtime state of a pipeline (#35), present on every DeployStatus. The same values, with the same meaning, as schema/channel.schema.json's RuntimeState; scripts/generate-schema.mjs holds the copy to the same enum.",
      type: 'string',
      enum: [
        'neverDeployed',
        'stopped',
        'running',
        'restarting',
        'failed',
        'unknown',
      ],
    },
    deployStatusReason: {
      title: 'DeployStatusReason',
      description:
        "Why a pipeline's runtime state is unknown because Docker could not be reached, present exactly when state is unknown for that reason. The same values, with the same meaning, as schema/channel.schema.json's StatusReason; scripts/generate-schema.mjs holds the copy to the same enum.",
      type: 'string',
      enum: [
        'notInstalled',
        'daemonUnreachable',
        'permissionDenied',
        'failed',
        'timedOut',
        'unsupported',
      ],
    },
    deployGeneratedPath: {
      title: 'DeployGeneratedPath',
      description:
        "A path relative to generated/, segments separated by /. Only its presence is shaped here: the generator framework's own path rules remain the authority.",
      type: 'string',
      minLength: 1,
    },
    logLine: {
      title: 'LogLine',
      description:
        "One retained container log line of a follower generation. text is redacted at source — every resolved credential value of the pipeline's source and destination connections replaced with [redacted] — and capped at 4096 bytes on a rune boundary after redaction, with …[truncated] appended when cut. No credential value and no line is written to disk or to the agent's own log.",
      type: 'object',
      additionalProperties: false,
      required: ['seq', 'stream', 'text'],
      properties: {
        seq: {
          type: 'integer',
          minimum: 1,
          description:
            "The line's sequence number within its generation, assigned in arrival order from 1 under the ring's lock. A gap in published lines is a line that stayed in the ring but was not published; the snapshot's retained lines are contiguous.",
        },
        stream: {
          $ref: '#/$defs/logStream',
        },
        text: {
          type: 'string',
          description:
            "The line's redacted text, without its trailing newline, at most 4096 bytes before the truncation marker.",
        },
      },
    },
    logStream: {
      title: 'LogStream',
      description:
        "Which output stream a log line came from: out for stdout, err for stderr. Compose merges the containers' stdout and stderr onto its own stdout (probed; see internal/deploy/CLAUDE.md), so a deployed follower in practice delivers out lines; both labels stay for the process's two streams.",
      type: 'string',
      enum: ['out', 'err'],
    },
    logEndedReason: {
      title: 'LogEndedReason',
      description:
        'Why a follower generation ended: stopped when its process exited cleanly, or a stop ended it before its down, or a cleanup-down or agent shutdown stopped it; replaced when the next deploy ended it before its up, or a recreate before its down; failed when its process exited with an error (a non-zero exit, signal, timeout or start failure).',
      type: 'string',
      enum: ['stopped', 'replaced', 'failed'],
    },
    deployLogs: {
      title: 'DeployLogs',
      description:
        "A pipeline's container log state, answered by GET /api/pipelines/logs?root=&directory= (#34, slice 1). A successful deploy starts one follower for the pipeline location; the next deploy ends it as replaced before its up, and a recreate before its down; a stop ends it as stopped before its down, and cleanup-down and agent shutdown stop it as stopped; its own process exit is stopped on exit 0 and failed otherwise. The ring holds at most 1000 lines and 1 MiB of redacted line text, whichever binds first; nothing is persisted. Before any follower has run, generation, firstSeq and ended are absent, following is false, lastSeq and droppedBefore are 0 and lines is empty. generation is present whenever a follower has run for the location (current or last); following is true exactly while that generation's follower is live; ended is present exactly when generation is present and following is false. firstSeq is present exactly when lines is non-empty and equals the first retained line's seq; lastSeq equals the last retained line's seq when lines is non-empty, and is 0 when lines is empty.",
      type: 'object',
      additionalProperties: false,
      required: ['following', 'lastSeq', 'droppedBefore', 'lines'],
      properties: {
        generation: {
          type: 'string',
          pattern: '^log-[0-9a-f]{16}$',
          description:
            "The current or last generation's id: log- plus 16 lowercase hex characters from crypto/rand, minted anew for each successful up. Absent before any follower has run for the location.",
        },
        following: {
          type: 'boolean',
          description:
            "Whether the current generation's follower is live right now. False before any follower and after one ended, including while a re-deploy's up has stopped the old one and not yet succeeded.",
        },
        ended: {
          $ref: '#/$defs/logEndedReason',
          description:
            'Why the current or last generation ended. Present exactly when generation is present and following is false; absent while following and before any follower.',
        },
        lastSeq: {
          type: 'integer',
          minimum: 0,
          description:
            "The highest seq assigned in the generation, 0 when no line has been written or before any follower. Matches the last retained line's seq when lines is non-empty.",
        },
        firstSeq: {
          type: 'integer',
          minimum: 1,
          description:
            "The seq of the first retained line, present exactly when lines is non-empty. Lines before it were evicted by the ring's bounds and counted by droppedBefore.",
        },
        droppedBefore: {
          type: 'integer',
          minimum: 0,
          description:
            'How many lines were evicted from the front of the ring under its line and byte caps; 0 when none and before any follower.',
        },
        lines: {
          type: 'array',
          items: {
            $ref: '#/$defs/logLine',
          },
          description:
            'The retained lines, oldest first. Always present, empty before any follower or when nothing has been written.',
        },
      },
    },
  },
};
