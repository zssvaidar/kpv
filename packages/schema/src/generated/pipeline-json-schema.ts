// Code generated from schema/pipeline.schema.json by scripts/generate-schema.mjs.
// DO NOT EDIT. Run `pnpm run generate` instead; CI fails when packages/schema/src/generated/pipeline-json-schema.ts is stale.

/** The authoritative JSON Schema, verbatim, for JSON Schema validators. */
export const pipelineJsonSchema: Readonly<Record<string, unknown>> = {
  $schema: 'https://json-schema.org/draft/2020-12/schema',
  $id: 'https://github.com/zssvaidar/kpv/schema/pipeline.schema.json',
  title: 'Pipeline',
  description:
    'A linear Kafka message-processing pipeline: one Kafka source, zero or more ordered processing steps, and one Kafka destination. This file is the single source of truth for the pipeline model; the Go structs in the agent and the TypeScript types and Zod schema in @kpv/schema are generated from it and must never be hand-edited.',
  type: 'object',
  additionalProperties: false,
  required: ['id', 'language', 'source', 'destination', 'runtimeConfiguration'],
  properties: {
    id: {
      $ref: '#/$defs/identifier',
    },
    name: {
      description:
        'What the user calls the pipeline, shown in the pipeline list. Optional, so a pipeline written without one stays valid. Creating a pipeline derives its id from it (#48); the two are not kept in step afterwards.',
      type: 'string',
      minLength: 1,
      maxLength: 256,
      pattern: '\\S',
    },
    language: {
      $ref: '#/$defs/language',
    },
    source: {
      $ref: '#/$defs/kafkaSourceBlock',
      description: 'The single Kafka source block the pipeline consumes from.',
    },
    processingSteps: {
      description:
        'Ordered processing steps between source and destination. Absent and empty both mean a pipeline that only moves messages from its source to its destination.',
      type: 'array',
      items: {
        $ref: '#/$defs/processingStep',
      },
      'x-kpv-uniqueBy': 'id',
    },
    destination: {
      $ref: '#/$defs/kafkaDestinationBlock',
      description:
        'The single Kafka destination block the pipeline produces to.',
    },
    runtimeConfiguration: {
      $ref: '#/$defs/runtimeConfiguration',
      description: "How the pipeline's container is run locally.",
    },
  },
  $defs: {
    identifier: {
      title: 'Identifier',
      description:
        'A stable, human-readable identifier, unique among its siblings: starts with a letter, then letters, digits, hyphens or underscores.',
      type: 'string',
      pattern: '^[A-Za-z][A-Za-z0-9_-]{0,62}$',
    },
    language: {
      title: 'Language',
      description:
        "The language the pipeline's processing code is written in and generated for. The three languages the MVP supports.",
      type: 'string',
      enum: ['python', 'typescript', 'go'],
    },
    messageFormat: {
      title: 'MessageFormat',
      description:
        'Payload formats the MVP supports. A block that leaves it out is read as json.',
      type: 'string',
      enum: ['json', 'text'],
      default: 'json',
    },
    kafkaTopic: {
      title: 'KafkaTopic',
      description:
        'A Kafka topic name, using the characters Kafka itself accepts.',
      type: 'string',
      minLength: 1,
      maxLength: 249,
      pattern: '^[A-Za-z0-9._-]+$',
    },
    kafkaConnectionName: {
      title: 'KafkaConnectionName',
      description:
        "The name of a Kafka connection kept by the agent outside the pipeline file (#24): a letter or digit, then letters, digits, dots, underscores or hyphens, at most 64 characters. schema/connection.schema.json $defs/connectionName holds the same rule for the connection's own name, and generation fails when the two differ.",
      type: 'string',
      minLength: 1,
      maxLength: 64,
      pattern: '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$',
    },
    fieldPath: {
      title: 'FieldPath',
      description:
        'A dotted path into a JSON payload, for example order.total.',
      type: 'string',
      minLength: 1,
    },
    expression: {
      title: 'Expression',
      description:
        'A language-neutral expression over the message payload, evaluated by generated code.',
      type: 'string',
      minLength: 1,
    },
    customCodeReference: {
      title: 'CustomCodeReference',
      description:
        'Points at user-owned code that implements a step. Optional on every step: a step without it is fully described by its configuration.',
      type: 'object',
      additionalProperties: false,
      required: ['path'],
      properties: {
        path: {
          description:
            'Path of the file holding the code, relative to the pipeline directory (the one holding pipeline.yaml), segments separated by /. Relative by construction: it cannot start with a dot or a slash. The agent reads and writes it only when no segment is empty, . or .., or starts with a dot, and it does not end with /.',
          type: 'string',
          minLength: 1,
          maxLength: 512,
          pattern: '^[A-Za-z0-9][A-Za-z0-9._/-]*$',
        },
        symbol: {
          description:
            'Name of the function or class inside that file, when the file holds more than one.',
          type: 'string',
          minLength: 1,
        },
      },
    },
    kafkaSourceBlock: {
      title: 'KafkaSourceBlock',
      description:
        'Block table: Kafka Source. Configures the input topic and consumer behavior. Cluster connection settings live outside the pipeline file.',
      type: 'object',
      additionalProperties: false,
      required: ['id', 'type', 'topic'],
      properties: {
        id: {
          $ref: '#/$defs/identifier',
        },
        type: {
          type: 'string',
          enum: ['kafkaSource'],
          description:
            'Type discriminator. Exactly one value, so a step of another type matches no branch of the union.',
        },
        topic: {
          $ref: '#/$defs/kafkaTopic',
        },
        connection: {
          $ref: '#/$defs/kafkaConnectionName',
          description:
            'The name of the Kafka connection this block reads from. The connection itself, its bootstrap servers and its credentials, is kept by the agent outside the pipeline file (#24), so this file names it and holds nothing else of it. Absent means the block names no connection yet. A name no stored connection has is still valid here: the schema cannot see the store.',
        },
        consumerGroupId: {
          description:
            'Consumer group to join. Absent means the agent generates one per pipeline.',
          type: 'string',
          minLength: 1,
          maxLength: 255,
        },
        autoOffsetReset: {
          description:
            'Where to start when the consumer group has no committed offset.',
          type: 'string',
          enum: ['earliest', 'latest'],
          default: 'latest',
        },
        messageFormat: {
          $ref: '#/$defs/messageFormat',
        },
      },
    },
    kafkaDestinationBlock: {
      title: 'KafkaDestinationBlock',
      description:
        'Block table: Kafka Destination. Configures the output topic and producer behavior.',
      type: 'object',
      additionalProperties: false,
      required: ['id', 'type', 'topic'],
      properties: {
        id: {
          $ref: '#/$defs/identifier',
        },
        type: {
          type: 'string',
          enum: ['kafkaDestination'],
          description:
            'Type discriminator. Exactly one value, so a step of another type matches no branch of the union.',
        },
        topic: {
          $ref: '#/$defs/kafkaTopic',
        },
        connection: {
          $ref: '#/$defs/kafkaConnectionName',
          description:
            'The name of the Kafka connection this block writes to. The connection itself, its bootstrap servers and its credentials, is kept by the agent outside the pipeline file (#24), so this file names it and holds nothing else of it. Absent means the block names no connection yet. A name no stored connection has is still valid here: the schema cannot see the store.',
        },
        acks: {
          description:
            "Producer acknowledgement setting, using Kafka's own values.",
          type: 'string',
          enum: ['0', '1', 'all'],
          default: 'all',
        },
        preserveKey: {
          description:
            'Keep the original message key unless custom code replaced it.',
          type: 'boolean',
          default: true,
        },
        messageFormat: {
          $ref: '#/$defs/messageFormat',
          default: 'json',
        },
      },
    },
    processingStep: {
      title: 'ProcessingStep',
      description:
        'One processing block between source and destination. A closed discriminated union on type: an unknown type matches no branch and fails validation instead of parsing as a partial object.',
      oneOf: [
        {
          $ref: '#/$defs/filterStep',
        },
        {
          $ref: '#/$defs/transformStep',
        },
        {
          $ref: '#/$defs/validateStep',
        },
        {
          $ref: '#/$defs/customCodeStep',
        },
      ],
    },
    filterStep: {
      title: 'FilterStep',
      description:
        'Block table: Filter. Decides whether a message continues through the pipeline.',
      type: 'object',
      additionalProperties: false,
      required: ['id', 'type', 'configuration'],
      properties: {
        id: {
          $ref: '#/$defs/identifier',
        },
        type: {
          type: 'string',
          enum: ['filter'],
          description:
            'Type discriminator. Exactly one value, so a step of another type matches no branch of the union.',
        },
        configuration: {
          title: 'FilterConfiguration',
          type: 'object',
          additionalProperties: false,
          required: ['expression'],
          properties: {
            expression: {
              $ref: '#/$defs/expression',
            },
            keepOnMatch: {
              description: 'True keeps matching messages, false drops them.',
              type: 'boolean',
              default: true,
            },
          },
        },
        customCode: {
          $ref: '#/$defs/customCodeReference',
        },
      },
    },
    transformStep: {
      title: 'TransformStep',
      description: 'Block table: Transform / Map. Modifies a message payload.',
      type: 'object',
      additionalProperties: false,
      required: ['id', 'type', 'configuration'],
      properties: {
        id: {
          $ref: '#/$defs/identifier',
        },
        type: {
          type: 'string',
          enum: ['transform'],
          description:
            'Type discriminator. Exactly one value, so a step of another type matches no branch of the union.',
        },
        configuration: {
          title: 'TransformConfiguration',
          type: 'object',
          additionalProperties: false,
          required: ['mappings'],
          properties: {
            mappings: {
              description:
                'Target fields and the expressions that produce them.',
              type: 'array',
              minItems: 1,
              items: {
                title: 'FieldMapping',
                type: 'object',
                additionalProperties: false,
                required: ['targetField', 'expression'],
                properties: {
                  targetField: {
                    $ref: '#/$defs/fieldPath',
                  },
                  expression: {
                    $ref: '#/$defs/expression',
                  },
                },
              },
            },
            dropUnmappedFields: {
              description:
                'True emits only mapped fields, false merges them into the incoming payload.',
              type: 'boolean',
              default: false,
            },
          },
        },
        customCode: {
          $ref: '#/$defs/customCodeReference',
        },
      },
    },
    validateStep: {
      title: 'ValidateStep',
      description:
        'Block table: Validate. Checks message conditions and handles invalid messages according to configured behavior.',
      type: 'object',
      additionalProperties: false,
      required: ['id', 'type', 'configuration'],
      properties: {
        id: {
          $ref: '#/$defs/identifier',
        },
        type: {
          type: 'string',
          enum: ['validate'],
          description:
            'Type discriminator. Exactly one value, so a step of another type matches no branch of the union.',
        },
        configuration: {
          title: 'ValidateConfiguration',
          type: 'object',
          additionalProperties: false,
          required: ['rules', 'onInvalid'],
          properties: {
            rules: {
              description:
                'Conditions a message must satisfy. Inferred payload fields are suggestions, so a rule is only checked when it is stated here.',
              type: 'array',
              minItems: 1,
              items: {
                title: 'ValidationRule',
                type: 'object',
                additionalProperties: false,
                required: ['field'],
                properties: {
                  field: {
                    $ref: '#/$defs/fieldPath',
                  },
                  required: {
                    description: 'The field must be present.',
                    type: 'boolean',
                    default: true,
                  },
                  fieldType: {
                    description:
                      'The JSON type the field must have, when it matters.',
                    type: 'string',
                    enum: ['string', 'number', 'boolean', 'object', 'array'],
                  },
                },
              },
            },
            onInvalid: {
              description:
                'What happens to a message that fails a rule: drop it, route it to deadLetterTopic, or fail the pipeline.',
              type: 'string',
              enum: ['drop', 'deadLetter', 'fail'],
            },
            deadLetterTopic: {
              $ref: '#/$defs/kafkaTopic',
            },
          },
        },
        customCode: {
          $ref: '#/$defs/customCodeReference',
        },
      },
    },
    customCodeStep: {
      title: 'CustomCodeStep',
      description:
        'Block table: Custom Code. Executes user-defined Python, TypeScript or Go processing logic.',
      type: 'object',
      additionalProperties: false,
      required: ['id', 'type', 'configuration'],
      properties: {
        id: {
          $ref: '#/$defs/identifier',
        },
        type: {
          type: 'string',
          enum: ['customCode'],
          description:
            'Type discriminator. Exactly one value, so a step of another type matches no branch of the union.',
        },
        configuration: {
          title: 'CustomCodeConfiguration',
          type: 'object',
          additionalProperties: false,
          required: ['entrypoint'],
          properties: {
            entrypoint: {
              description:
                'Name of the function the generated runtime calls for each message.',
              type: 'string',
              minLength: 1,
              pattern: '^[A-Za-z_][A-Za-z0-9_]*$',
            },
            timeoutMs: {
              description: 'How long one message may spend in this step.',
              type: 'integer',
              minimum: 1,
              maximum: 600000,
            },
          },
        },
        customCode: {
          $ref: '#/$defs/customCodeReference',
        },
      },
    },
    unsupportedCodeBlock: {
      title: 'UnsupportedCodeBlock',
      description:
        "The opaque block (#42): a region of an imported source file that maps onto no block, kept as its exact text so nothing is lost. It is drawn as the dashed unsupported-code node (#10). It exists only in a mappedPipeline: processingStep does not include it, so a pipeline.yaml, code generation and deploy never meet one. It is not a stage a parser reports, so parser.schema.json's parserStageType leaves it out.",
      type: 'object',
      additionalProperties: false,
      required: ['id', 'type', 'sourceText'],
      properties: {
        id: {
          $ref: '#/$defs/identifier',
        },
        type: {
          type: 'string',
          enum: ['unsupportedCode'],
          description:
            'Type discriminator. Exactly one value, so a block of another type matches no branch of the union.',
        },
        sourceText: {
          description:
            "The source bytes of the block's range, byte for byte as UTF-8 text: never normalized, re-encoded or trimmed.",
          type: 'string',
          minLength: 1,
        },
        reason: {
          description:
            "Why the region was not mapped onto a block, for a person to read: the parser's reason for an unrecognized region, when it gave one.",
          type: 'string',
        },
      },
    },
    graphBlock: {
      title: 'GraphBlock',
      description:
        'Any block a mapped pipeline can hold: the six pipeline blocks and the opaque unsupported-code block. A closed discriminated union on type.',
      oneOf: [
        {
          $ref: '#/$defs/kafkaSourceBlock',
        },
        {
          $ref: '#/$defs/filterStep',
        },
        {
          $ref: '#/$defs/transformStep',
        },
        {
          $ref: '#/$defs/validateStep',
        },
        {
          $ref: '#/$defs/customCodeStep',
        },
        {
          $ref: '#/$defs/kafkaDestinationBlock',
        },
        {
          $ref: '#/$defs/unsupportedCodeBlock',
        },
      ],
    },
    blockRange: {
      title: 'BlockRange',
      description:
        "A region of the source a mapped pipeline was made from, as integer byte offsets into its exact UTF-8 bytes: start inclusive, end exclusive, the same counting as parser.schema.json's parserRange.",
      type: 'object',
      additionalProperties: false,
      required: ['start', 'end'],
      properties: {
        start: {
          description: "The byte offset of the region's first byte.",
          type: 'integer',
          minimum: 0,
        },
        end: {
          description: "The byte offset just past the region's last byte.",
          type: 'integer',
          minimum: 0,
        },
      },
    },
    mappedBlock: {
      title: 'MappedBlock',
      description:
        'One block of a mapped pipeline and the byte range of the source it came from, which is the only part of the source an edit to this block rewrites (#97).',
      type: 'object',
      additionalProperties: false,
      required: ['block', 'range'],
      properties: {
        block: {
          $ref: '#/$defs/graphBlock',
        },
        range: {
          $ref: '#/$defs/blockRange',
        },
      },
    },
    mappedWarning: {
      title: 'MappedWarning',
      description:
        "Something to tell a person about the mapping. The parser's warnings come first, unchanged and in their order; then the mapping's own, each naming the opaque block a stage became and why (blockId).",
      type: 'object',
      additionalProperties: false,
      required: ['message'],
      properties: {
        message: {
          description: 'The warning, for a person to read.',
          type: 'string',
          minLength: 1,
        },
        range: {
          $ref: '#/$defs/blockRange',
        },
        blockId: {
          $ref: '#/$defs/identifier',
          description:
            "The block the warning is about. Only the mapping's own warnings have one.",
        },
      },
    },
    mappedPipeline: {
      title: 'MappedPipeline',
      description:
        "A parsed source file mapped onto graph blocks (#42), which is what the graph draws for an imported pipeline. Unlike a Pipeline it may lack a source or a destination and may hold opaque unsupported-code blocks, so it is never written as a pipeline.yaml. The rules a schema cannot state are the mapping's (agent/internal/mapping): block ids are unique, blocks are in source order and their ranges do not overlap, and every opaque block's sourceText is exactly the source bytes of its range.",
      type: 'object',
      additionalProperties: false,
      required: ['language', 'blocks', 'warnings'],
      properties: {
        language: {
          $ref: '#/$defs/language',
        },
        blocks: {
          description:
            'Every block, in source order. Empty when the source could not be parsed at all.',
          type: 'array',
          items: {
            $ref: '#/$defs/mappedBlock',
          },
        },
        warnings: {
          description:
            "The parser's warnings, unchanged and in order, then the mapping's own.",
          type: 'array',
          items: {
            $ref: '#/$defs/mappedWarning',
          },
        },
      },
    },
    runtimeConfiguration: {
      title: 'RuntimeConfiguration',
      description:
        "How the pipeline's own container is run. Values of secrets are never stored here, only the names of the variables the agent injects.",
      type: 'object',
      additionalProperties: false,
      required: ['networkMode'],
      properties: {
        networkMode: {
          description:
            'docker is explicit Docker networking, which is what a pipeline should normally use; host is a local-development escape hatch. Required, because which one a pipeline needs is not something to guess.',
          type: 'string',
          enum: ['docker', 'host'],
        },
        envFile: {
          description:
            'Project-relative .env file the agent passes to the container.',
          type: 'string',
          minLength: 1,
          maxLength: 512,
          pattern: '^[A-Za-z0-9][A-Za-z0-9._/-]*$',
        },
        environmentVariableNames: {
          description:
            'Names of environment variables the agent injects at runtime. Names only, so secrets never land in the pipeline file.',
          type: 'array',
          items: {
            type: 'string',
            pattern: '^[A-Z][A-Z0-9_]*$',
          },
          uniqueItems: true,
        },
        logLevel: {
          description: 'Log level the generated runtime starts with.',
          type: 'string',
          enum: ['debug', 'info', 'warn', 'error'],
          default: 'info',
        },
      },
    },
  },
};
