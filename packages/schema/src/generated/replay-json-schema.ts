// Code generated from schema/replay.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/replay-json-schema.ts is stale.

/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */
export const replayJsonSchema: Readonly<Record<string, unknown>> = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://github.com/zssvaidar/kpv/schema/replay.schema.json',
  title: 'ReplayRequest',
  description:
    "Replay messages through a pipeline's processing steps locally (#29): POST /api/pipelines/replay takes a ReplayRequest — the pipeline addressed by its root and directory as GET /api/pipelines/open takes them, plus what to run, exactly one of messages and setName — and answers a ReplayResult at 200 whenever the replay ran, even when every message failed. Nothing is ever produced to the destination topic, no consumer group is joined and no offset is touched: the agent interprets the built-in steps itself and the result's divergences say, in the response, where that local run differs from the deployed runtime. A request that could not be served is answered with a ReplayError instead. This file is the single source of truth for that route; the Go structs in the agent and the TypeScript types and Zod schemas in @kpv/schema are generated from it and must never be hand-edited.",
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
    messages: {
      type: 'array',
      items: {
        $ref: '#/$defs/replayMessage',
      },
      description:
        'The messages to replay, in the order they are to be replayed. An empty array is a valid request and answers an empty result. The agent caps how many may be sent and how large each payload may be; a request over either cap is invalid and nothing runs. Exactly one of messages and setName is given; both or neither is invalid.',
    },
    setName: {
      type: 'string',
      pattern: '^[A-Za-z0-9]([A-Za-z0-9._-]{0,62}[A-Za-z0-9_-])?$',
      description:
        "The name of one of the pipeline's saved message sets (#28) to replay whole, in its order, instead of messages. The same rule as messages.schema.json's MessageName, held equal by a Go test. The agent reads the set from the pipeline's saved messages file: an unknown name, or no such file, is notFound, and a file that cannot be read as message sets is unreadable. A saved message has no timestamp, partition or offset, and none is invented in the answer, so a replay of a set carries no timestamps divergence; a custom-code step is given 0 for each, which the recordMetadataMissing divergence states. Its payload is run as the exact bytes stored, whatever its valueType says: the pipeline's own message format decides how they are read, as in the deployed runtime.",
    },
  },
  $defs: {
    replayMessage: {
      title: 'ReplayMessage',
      description:
        "One message to replay: the same shape a sampled message has (connection.schema.json's SampledMessage, #26), so a message taken from a topic can be replayed unchanged. key, value, headers, timestamp, partition and offset are required and mean exactly what they mean there; a null key is not an empty key, and a payload is never null (an empty payload is the empty string). truncated and valueBytes are the sampler's honesty fields: they are accepted so a sampled message validates here as it stands, and the replay does not act on them — a truncated JSON payload simply fails to parse, which is reported as a stage failure like any other.",
      type: 'object',
      additionalProperties: false,
      required: ['key', 'value', 'headers', 'timestamp', 'partition', 'offset'],
      properties: {
        key: {
          type: ['string', 'null'],
          description:
            "The record key's bytes, spelled per keyEncoding. Null when the message has no key; the empty string when it has a key of no bytes.",
        },
        keyEncoding: {
          $ref: '#/$defs/replayEncoding',
        },
        value: {
          type: 'string',
          description:
            "The record payload's bytes, spelled per valueEncoding. Never null.",
        },
        valueEncoding: {
          $ref: '#/$defs/replayEncoding',
        },
        headers: {
          type: 'array',
          items: {
            $ref: '#/$defs/replayHeader',
          },
          description:
            "The message's headers in order, repeated names included; empty when it has none.",
        },
        timestamp: {
          type: 'string',
          format: 'date-time',
          minLength: 1,
          description:
            "The message's timestamp, RFC 3339 in UTC with millisecond precision. It is carried through the replay unchanged; no local timestamp is ever invented, which the timestamps divergence states.",
        },
        partition: {
          type: 'integer',
          minimum: 0,
        },
        offset: {
          type: 'integer',
          minimum: 0,
        },
        truncated: {
          type: 'boolean',
          description:
            "The sampler's marker for a payload that was cut at its cap. Accepted and not acted on.",
        },
        valueBytes: {
          type: 'integer',
          minimum: 0,
          description:
            "The sampler's original payload length. Accepted and not acted on.",
        },
      },
    },
    replayHeader: {
      title: 'ReplayHeader',
      description:
        "One header of a message to replay, in the order it is carried. The same shape as connection.schema.json's SampledHeader (#26). A header present with a null value is not an absent header, and an empty value is not a null one.",
      type: 'object',
      additionalProperties: false,
      required: ['name', 'value'],
      properties: {
        name: {
          type: 'string',
          minLength: 1,
        },
        value: {
          type: ['string', 'null'],
          description:
            "The header value's bytes, spelled per its encoding. Null when the header has no value; the empty string when it has a value of no bytes.",
        },
        valueEncoding: {
          $ref: '#/$defs/replayEncoding',
        },
      },
    },
    replayEncoding: {
      title: 'ReplayEncoding',
      description:
        "How a byte field of a message to replay is spelled in JSON. The same one value, with the same meaning, as connection.schema.json's SampledEncoding: base64 marks standard-alphabet padded base64 that decodes to the field's exact bytes, and the marker is absent exactly when the field is plain text (valid UTF-8 with no NUL byte).",
      type: 'string',
      enum: ['base64'],
    },
    replayResult: {
      title: 'ReplayResult',
      description:
        'The answer whenever a replay ran (200): one entry per input message, in input order, and the divergences this run has from the deployed runtime. Both are always present. An empty input list answers empty messages and empty divergences; any non-empty run carries at least destinationSuppressed, because nothing was produced anywhere.',
      type: 'object',
      additionalProperties: false,
      required: ['messages', 'divergences'],
      properties: {
        messages: {
          type: 'array',
          items: {
            $ref: '#/$defs/replayMessageResult',
          },
          description:
            "One entry per input message, in input order; an entry's index is its position in the request.",
        },
        divergences: {
          type: 'array',
          items: {
            $ref: '#/$defs/replayDivergence',
          },
          description:
            'Where this local run differs from the deployed runtime, built from the paths that actually applied. Empty only for an empty replay.',
        },
      },
    },
    replayMessageResult: {
      title: 'ReplayMessageResult',
      description:
        'What one input message did: its index in the request, every stage it reached in pipeline order, and the outcome. output is the payload as it stood after the last processing step, present exactly when the outcome is ok — it is what the deployed runtime would have produced to the destination topic, and it was produced nowhere. A message whose pipeline has no processing steps has no stages and an ok outcome carrying its own payload as the output.',
      type: 'object',
      additionalProperties: false,
      required: ['index', 'stages', 'outcome'],
      properties: {
        index: {
          type: 'integer',
          minimum: 0,
          description:
            "The message's position in the request's messages array.",
        },
        stages: {
          type: 'array',
          items: {
            $ref: '#/$defs/replayStage',
          },
          description:
            'The stages this message reached, in processing order. Stages after a filter that dropped it are absent: it never reached them. Stages after a failure, a timeout or a step that was not executed are present with status notRun and a reason.',
        },
        outcome: {
          $ref: '#/$defs/replayOutcome',
        },
        output: {
          $ref: '#/$defs/replayPayload',
        },
      },
    },
    replayOutcome: {
      title: 'ReplayOutcome',
      description:
        "How one message's replay ended: ok it reached the end of the pipeline and its output is present; filtered a filter step or a custom-code step dropped it, or a validate step's drop or deadLetter action did, at the stage named last; error a stage failed, which that stage names; timeout a stage exceeded its bound, or the whole replay's deadline expired before this message started; notRun the first stage that could decide anything was not executed locally, so nothing about this message was learned.",
      type: 'string',
      enum: ['ok', 'filtered', 'error', 'timeout', 'notRun'],
    },
    replayStage: {
      title: 'ReplayStage',
      description:
        'One processing step as this message met it. input is the payload as it entered the step and output the payload as it left, each present when the replay got that far: a filtered, failed, timed-out or not-run stage has no output. input and output are the payload only: a change custom code makes to the key, headers or timestamp is not captured. A custom-code step that dropped the message has status filtered. errorKind is present exactly when the status is error; notRunReason exactly when the status is notRun. validationAction is present only on a validate step, and only when that step found this message invalid: it records the configured action, including a deadLetter that was recorded and never published.',
      type: 'object',
      additionalProperties: false,
      required: ['stepId', 'stepType', 'status'],
      properties: {
        stepId: {
          type: 'string',
          minLength: 1,
          description: "The processing step's id, as pipeline.yaml spells it.",
        },
        stepType: {
          $ref: '#/$defs/replayStepType',
        },
        status: {
          $ref: '#/$defs/replayStageStatus',
        },
        input: {
          $ref: '#/$defs/replayPayload',
        },
        output: {
          $ref: '#/$defs/replayPayload',
        },
        errorKind: {
          $ref: '#/$defs/replayStageFailure',
        },
        notRunReason: {
          $ref: '#/$defs/replayNotRunReason',
        },
        validationAction: {
          $ref: '#/$defs/replayValidationAction',
        },
      },
    },
    replayStepType: {
      title: 'ReplayStepType',
      description:
        "The kind of processing step a stage is, the same discriminators pipeline.schema.json's processing steps carry: filter, transform, validate, customCode.",
      type: 'string',
      enum: ['filter', 'transform', 'validate', 'customCode'],
    },
    replayStageStatus: {
      title: 'ReplayStageStatus',
      description:
        "What happened at one stage: ok the step ran and the message continued (a validate step that dropped the message is still ok at its own stage, with its action recorded and the message's outcome filtered); filtered this filter step or custom-code step dropped the message, which is terminal and reaches no later stage; error the step failed, which errorKind says how; timeout the step was still running at its bound; notRun the step was not executed, which notRunReason says why.",
      type: 'string',
      enum: ['ok', 'filtered', 'error', 'timeout', 'notRun'],
    },
    replayStageFailure: {
      title: 'ReplayStageFailure',
      description:
        "How a stage failed, in the step-failure words of the generated runtime contract (#89): expression an expression could not be evaluated, or could not be parsed at all, against this payload; validationFailed a validate step with the fail action found the message invalid; invalidPayload the message's own bytes are not the format the source block declares, so no step could run; raised custom code raised, threw, rejected or returned an error; invalidResult custom code returned something that is not a message the next step could take; customCodeMissing the custom-code file is not there or did not load on this machine, a package it imports being absent included; entrypointMissing the custom-code file loaded and has no function of the step's entrypoint name. In the deployed runtime customCodeMissing and entrypointMissing both stop the pipeline at startup, before any message. Present exactly when the stage's status is error — a stage still running at its bound has status timeout instead.",
      type: 'string',
      enum: [
        'expression',
        'validationFailed',
        'invalidPayload',
        'raised',
        'invalidResult',
        'customCodeMissing',
        'entrypointMissing',
      ],
    },
    replayNotRunReason: {
      title: 'ReplayNotRunReason',
      description:
        "Why a stage was not executed: upstreamError an earlier stage failed; upstreamTimeout an earlier stage exceeded its bound; customCodeNotRun this is a custom-code step the local replay does not execute at all (every Go custom-code step, because Go custom code is compiled into the deployed program), so nothing about it was learned; toolchainMissing the interpreter this step's custom code needs is not on PATH; deadline the whole replay's deadline expired before this stage started. Present exactly when the stage's status is notRun.",
      type: 'string',
      enum: [
        'upstreamError',
        'upstreamTimeout',
        'customCodeNotRun',
        'toolchainMissing',
        'deadline',
      ],
    },
    replayValidationAction: {
      title: 'ReplayValidationAction',
      description:
        "The action a validate step's configuration names for an invalid message, recorded when that step found this message invalid: drop the message is dropped; deadLetter the message would have been produced to the step's dead-letter topic, which the replay records and never publishes (the deadLetterSuppressed divergence states it); fail the pipeline stops, which is this stage's error with errorKind validationFailed. The same values, with the same meaning, as pipeline.schema.json's validate step onInvalid.",
      type: 'string',
      enum: ['drop', 'deadLetter', 'fail'],
    },
    replayPayload: {
      title: 'ReplayPayload',
      description:
        "A message payload as a stage saw it. format is the format of the value as captured: the source block's message format, except that a transform step's output is always json; with json, the member json holds the parsed payload, and an absent json member means the payload is JSON's null; with text, the member text holds the payload as a string. A payload is a capture, never a published record.",
      type: 'object',
      additionalProperties: false,
      required: ['format'],
      properties: {
        format: {
          type: 'string',
          enum: ['json', 'text'],
          description:
            "How this payload is spelled: the source block's message format, except that a transform step's output is always json.",
        },
        json: {
          type: ['object', 'array', 'string', 'number', 'boolean', 'null'],
          description:
            'The parsed payload. Present only with format json, where an absent member means the payload is null.',
        },
        text: {
          type: 'string',
          description:
            'The payload as a string. Present exactly when format is text.',
        },
      },
    },
    replayDivergence: {
      title: 'ReplayDivergence',
      description:
        'One way this local run differs from the deployed runtime, carried in every successful response rather than only in prose. message is a fixed sentence for the kind. stepIds names the steps the entry is about, present exactly with customCodeNotRun and customCodeExecution.',
      type: 'object',
      additionalProperties: false,
      required: ['kind', 'message'],
      properties: {
        kind: {
          $ref: '#/$defs/replayDivergenceKind',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, the same for every response carrying this kind.',
        },
        stepIds: {
          type: 'array',
          minItems: 1,
          items: {
            type: 'string',
            minLength: 1,
          },
          description:
            'The processing step ids this entry is about, in pipeline order. Present exactly with customCodeNotRun and customCodeExecution.',
        },
      },
    },
    replayDivergenceKind: {
      title: 'ReplayDivergenceKind',
      description:
        "The ways a local replay differs from the deployed runtime; this list is exhaustive, and a new one needs a value here and a fixture. expressionEvaluation: the agent's own Go evaluator judged every expression, not the generated runtime's rendering of it (present whenever any expression-bearing step ran). customCodeExecution: a custom-code step ran in a short-lived subprocess, one per message, so module-level state did not survive between messages as it does in the deployed runtime; the code ran with this machine's interpreter and installed packages, not the pipeline's image, and a change it made to the key, headers or timestamp reaches later custom-code steps and is not shown in the capture (present per executed custom-code step). customCodeNotRun: custom-code steps that were not executed at all, named in stepIds: Go custom code, which is compiled into the deployed program, and custom code whose interpreter is missing. deadLetterSuppressed: a validate step's dead-letter action fired and was recorded, never published. destinationSuppressed: the final outputs are captures; nothing was produced to any topic (present in every non-empty result). timestamps: no broker or publish timestamp was added to any message, there being none locally (present when any input carried a timestamp). recordMetadataMissing: a custom-code step ran on a message that carries no timestamp, partition or offset, as a saved message does, so the code was given 0 for each (present exactly when that happened).",
      type: 'string',
      enum: [
        'expressionEvaluation',
        'customCodeExecution',
        'customCodeNotRun',
        'deadLetterSuppressed',
        'destinationSuppressed',
        'timestamps',
        'recordMetadataMissing',
      ],
    },
    replayError: {
      title: 'ReplayError',
      description:
        'The answer to a replay request that never ran: a kind and a fixed message for that kind, and nothing from the underlying error and no path beyond the root and directory the request named. reason is present exactly when error is rootUnavailable. A replay that ran is answered with a ReplayResult at 200 instead, whatever its messages say — a message that failed, was filtered, timed out or was not run is a result, never an error.',
      type: 'object',
      additionalProperties: false,
      required: ['error', 'message'],
      properties: {
        error: {
          $ref: '#/$defs/replayErrorKind',
        },
        message: {
          type: 'string',
          minLength: 1,
          description:
            'A sentence for a person, the same for every request with this kind.',
        },
        reason: {
          $ref: '#/$defs/replayRootReason',
        },
      },
    },
    replayErrorKind: {
      title: 'ReplayErrorKind',
      description:
        "Why a replay never ran; a client branches on this, not on the message. invalid: the body is not well formed — a body over its cap, a Content-Type that is not application/json, a missing or empty root, a directory given empty, both or neither of messages and setName, a messages value that is not an array of messages, a setName that is not a saved set's name, more messages than the cap, or a payload over the per-message cap. notAuthorized: the root is not an authorized project root, or was revoked. rootUnavailable: the root is stored but unavailable, which reason says why. notFound: there is no listed pipeline at that root and directory, or setName names no saved set of it. unreadable: pipeline.yaml did not load, or setName was given and the saved messages file could not be read as message sets. busy: as many replays as the agent runs at once are already running; replay has its own bound and shares none with deploy, so a long replay never makes a deploy busy and no deploy makes a replay busy. io: anything else before the replay could run.",
      type: 'string',
      enum: [
        'invalid',
        'notAuthorized',
        'rootUnavailable',
        'notFound',
        'unreadable',
        'busy',
        'io',
      ],
    },
    replayRootReason: {
      title: 'ReplayRootReason',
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
  },
};
