// Code generated from schema/channel.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/channel-json-schema.ts is stale.

/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */
export const channelJsonSchema: Readonly<Record<string, unknown>> = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://github.com/zssvaidar/kpv/schema/channel.schema.json',
  title: 'ChannelMessage',
  description:
    'One message the agent pushes to a subscribed client over the WebSocket channel: what kind of message it is, which pipeline it is about, and the kind-specific payload. This file is the single source of truth for the channel envelope; the Go structs in the agent and the TypeScript types and Zod schema in @kpv/schema are generated from it and must never be hand-edited. It is a separate file from pipeline.schema.json because the envelope is transport and not part of the pipeline model: it carries a pipeline id, it is not a pipeline.',
  type: 'object',
  additionalProperties: false,
  required: ['kind', 'pipelineId', 'payload'],
  properties: {
    kind: {
      $ref: '#/$defs/channelMessageKind',
      description:
        'What this message is. A client branches on this before it reads the payload.',
    },
    pipelineId: {
      $ref: '#/$defs/pipelineId',
      description:
        'The pipeline the message is about, and the subscription it is delivered on. Every message belongs to exactly one pipeline, so there is no broadcast that reaches a client which asked for nothing.',
    },
    payload: {
      $ref: '#/$defs/channelPayload',
      description:
        'The kind-specific body. Required and an object even when it is empty, so a client never has to tell an absent payload from an empty one.',
    },
  },
  $defs: {
    pipelineId: {
      title: 'PipelineID',
      description:
        'The id of the pipeline a message is about. The pattern is the one pipeline.schema.json gives an identifier, and scripts/generate-schema.mjs fails when the two drift apart.',
      type: 'string',
      pattern: '^[A-Za-z][A-Za-z0-9_-]{0,62}$',
    },
    channelMessageKind: {
      title: 'ChannelMessageKind',
      description:
        "The kinds of message the channel carries. subscribed and unsubscribed acknowledge a client's own command, so a client knows when a subscription is in force rather than having to wait and hope. error reports that a command could not be honoured, and never quotes back what the client sent. log and status are the two streams the channel exists for. log carries container log events (#34, slice 1): a lines event with a generation and its redacted, coalesced lines, or an ended event saying why that generation stopped. status carries runtime status changes (#35, statusPayload below). deploy carries one deploy run's progress (#32, slice 2): started, step, output and finished events for a single deployId, sequenced monotonically per deploy.",
      type: 'string',
      enum: ['subscribed', 'unsubscribed', 'error', 'log', 'status', 'deploy'],
    },
    channelPayload: {
      title: 'ChannelPayload',
      description:
        'A message body, as an open object. It is deliberately unconstrained here: the channel\'s job is delivery, and what a log, a status or a deploy message contains is defined by #34, #35 and #32 respectively. Nothing that authorizes a client ever appears in it: the session token reaches the agent on the handshake and the code that builds a payload cannot see it. A status payload is statusPayload below: {state, reason?, exitCode?, derivedAt}. A deploy payload is {event, deployId, seq, step?, status?, stream?, lines?, report?}: event is started, step, output or finished; seq is monotonic per deploy from 1; a step event carries step and its status (running, ok, failed or skipped); an output event carries step, stream (stdout or stderr) and redacted coalesced lines; a finished event carries the final DeployReport. A log payload (#34, slice 1) is {event: "lines", generation, lines: [{seq, stream, text}]} or {event: "ended", generation, seq, reason}, where generation is log- plus 16 hex, stream is out or err, text is redacted and length-capped at source, reason is stopped, replaced or failed, and an ended event\'s seq is the generation\'s last seq (0 if none); lines carry no top-level seq and never a token. The channel has no replay: a late subscriber reconciles through GET /api/pipelines/deploy or GET /api/pipelines/logs instead.',
      type: 'object',
      additionalProperties: true,
    },
    channelCommand: {
      title: 'ChannelCommand',
      description:
        'The one thing a client may send the agent on the channel: which pipeline it wants messages for. There is no command that reads, writes or starts anything, so the channel stays a push channel.',
      type: 'object',
      additionalProperties: false,
      required: ['command', 'pipelineId'],
      properties: {
        command: {
          $ref: '#/$defs/channelCommandName',
          description: 'Whether the client is subscribing or unsubscribing.',
        },
        pipelineId: {
          $ref: '#/$defs/pipelineId',
          description: 'The pipeline to subscribe to or unsubscribe from.',
        },
      },
    },
    channelCommandName: {
      title: 'ChannelCommandName',
      description: 'The commands a client may send.',
      type: 'string',
      enum: ['subscribe', 'unsubscribe'],
    },
    runtimeState: {
      title: 'RuntimeState',
      description:
        "The derived runtime state of a pipeline (#35). running: a container for the project exists with State.Status running. restarting: a container exists with State.Status restarting (determinable, not unknown). failed: a container exists, exited with ExitCode != 0, or OOMKilled true regardless of the exit code. stopped: a container exited 0, or no container exists but the deploy service's record or the generated compose.yaml file shows it was deployed before (including after down). neverDeployed: no container, no deploy-service record and no generated compose.yaml on disk — distinct from stopped and never conflated with it. unknown: anything determinable only as not known — transitional container states (created, paused, removing, dead), Docker unreachable, or unparseable/absent derivation inputs. Never coerced to running or stopped.",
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
    statusReason: {
      title: 'StatusReason',
      description:
        "Why a pipeline's runtime state is unknown because Docker could not be reached. The values mirror the kinds internal/prereq reports for Docker (its available and missing kinds excluded), and schema/deploy.schema.json's DeployStatusReason copies this enum with generation equality held by scripts/generate-schema.mjs.",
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
    statusPayload: {
      title: 'StatusPayload',
      description:
        'The payload of a channel status message (#35), the shape that keeps the UI current without polling. state is the derived RuntimeState. reason is present exactly when state is unknown because Docker could not be reached, and never otherwise. exitCode is present exactly when a container exited: failed, and stopped by exit; a stopped pipeline with no container carries no exitCode. derivedAt is the RFC3339 time of this derivation, so freshness is stated and never implied.',
      type: 'object',
      additionalProperties: false,
      required: ['state', 'derivedAt'],
      properties: {
        state: {
          $ref: '#/$defs/runtimeState',
          description: 'The derived runtime state.',
        },
        reason: {
          $ref: '#/$defs/statusReason',
          description:
            'Why state is unknown because Docker could not be reached. Present exactly when state is unknown and Docker was unreachable.',
        },
        exitCode: {
          type: 'integer',
          description:
            "The exited container's exit code. Present exactly when a container exited (failed, and stopped by exit).",
        },
        derivedAt: {
          type: 'string',
          format: 'date-time',
          description:
            'When this derivation ran, as an RFC3339 timestamp. Freshness is stated, never implied.',
        },
      },
    },
  },
};
