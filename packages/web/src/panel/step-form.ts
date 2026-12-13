// The processing-step configuration panels' model (#13, #88): what the form
// holds while someone types, how that becomes a processing step, and what
// the schema says about it. It follows the Kafka form's model
// (kafka-form.ts) and words what the schema reports the same way.
//
// Every step type has a form: filter, transform and validate their
// configuration, custom code its entrypoint and timeout, and all four the
// `customCode` reference a step may name (#88).
//
// The form never decides on its own what is valid. Every check is the
// generated Zod schema in @kpv/schema, run on the whole pipeline with the
// typed step in place, by the same function commit runs when it saves
// (graph/edit.ts). What is here is only the mapping between text fields and
// the step, and where each thing the schema reports belongs in the form.
//
// One rule is not the schema's: a path the agent refuses to read (#87) --
// an invalid segment, or the reserved top-level pipeline.yaml (#130) -- is
// shown with that read's own sentence, because the schema's pattern lets it
// through. The rule and the sentence are both blocks/source-buffer.ts's, not
// restated here. The form's check is a read check: a generated/ file is
// openable read-only, so only a write pre-check refuses it.
//
// Nothing here imports React, so all of it is tested without rendering.

import type {
  CustomCodeStep,
  FilterStep,
  Pipeline,
  ProcessingStep,
  TransformStep,
  ValidateStep,
} from '@kpv/schema';
import {
  customCodeReferenceSchema,
  customCodeStepSchema,
  expressionSchema,
  fieldPathSchema,
  filterStepSchema,
  transformStepSchema,
  validateStepSchema,
} from '@kpv/schema';

import {
  sourcePathRefusal,
  sourceRefusalWords,
} from '../blocks/source-buffer.ts';
import type { EditResult, SchemaIssue } from '../graph/edit.ts';
import {
  newStepConfiguration,
  schemaIssues,
  updateStep,
  withStep,
} from '../graph/edit.ts';
import { describeIssue } from './kafka-form.ts';

/**
 * The processing steps these panels configure: every type there is. The
 * embedded code editor is #14; this is the step's configuration and the code
 * it points at.
 */
export type ConfigurableStep =
  FilterStep | TransformStep | ValidateStep | CustomCodeStep;

/** Whether a step is one of them, which every processing step is. */
export const isConfigurable = (
  step: ProcessingStep,
): step is ConfigurableStep =>
  step.type === 'filter' ||
  step.type === 'transform' ||
  step.type === 'validate' ||
  step.type === 'customCode';

/**
 * What the code-reference fields hold, on a step of any type: the file the
 * step's code is in and the name inside it, each as typed. Both blank leave
 * the whole `customCode` key out, which every step type allows.
 */
export interface CodeDraft {
  /** '' leaves the whole reference out. */
  path: string;
  /** '' leaves it out of the reference. */
  symbol: string;
}

/**
 * What the filter form holds: each field as typed. A choice left at '' is
 * left out of the step, so the schema's default applies, the way the Kafka
 * form leaves out a blank optional field.
 */
export interface FilterDraft {
  type: 'filter';
  id: string;
  expression: string;
  /** '', 'true' or 'false'. */
  keepOnMatch: string;
  customCode: CodeDraft;
}

/** One row of the transform form. */
export interface MappingDraft {
  targetField: string;
  expression: string;
}

export interface TransformDraft {
  type: 'transform';
  id: string;
  mappings: MappingDraft[];
  /** '', 'true' or 'false'. */
  dropUnmappedFields: string;
  customCode: CodeDraft;
}

/** One row of the validate form. */
export interface RuleDraft {
  field: string;
  /** '', 'true' or 'false'. */
  required: string;
  /** '' for any type, or one the schema allows. */
  fieldType: string;
}

export interface ValidateDraft {
  type: 'validate';
  id: string;
  rules: RuleDraft[];
  onInvalid: string;
  /** '' leaves it out. */
  deadLetterTopic: string;
  customCode: CodeDraft;
}

/**
 * What the custom-code form holds. The timeout is text, like every other
 * field: a number the schema refuses comes back as that field's error rather
 * than being corrected here, and '' leaves it out of the step, because the
 * schema gives it no default.
 */
export interface CustomCodeDraft {
  type: 'customCode';
  id: string;
  entrypoint: string;
  /** '' leaves it out. */
  timeoutMs: string;
  customCode: CodeDraft;
}

export type StepDraft =
  FilterDraft | TransformDraft | ValidateDraft | CustomCodeDraft;

// The schema's own pieces, read from the generated Zod rather than restated.
const filterConfiguration = filterStepSchema.shape.configuration.shape;
const transformConfiguration = transformStepSchema.shape.configuration.shape;
const validateConfiguration = validateStepSchema.shape.configuration.shape;
const ruleShape = validateConfiguration.rules.element.shape;
const customCodeConfiguration = customCodeStepSchema.shape.configuration.shape;
const referenceShape = customCodeReferenceSchema.shape;

/**
 * The values the schema allows for each choice, and what applies when it is
 * left unset. onInvalid is different: it is required and has no default,
 * because each action trades data loss against availability and the
 * pipeline's author chooses one. The form never calls any action a default;
 * startsWith is only the value a newly inserted validate step holds
 * (newStepConfiguration in graph/edit.ts).
 */
export const stepChoices = {
  keepOnMatch: {
    defaultValue: filterConfiguration.keepOnMatch.def.defaultValue,
  },
  dropUnmappedFields: {
    defaultValue: transformConfiguration.dropUnmappedFields.def.defaultValue,
  },
  required: {
    defaultValue: ruleShape.required.def.defaultValue,
  },
  fieldType: {
    options: ruleShape.fieldType.unwrap().options as readonly string[],
  },
  onInvalid: {
    options: validateConfiguration.onInvalid.options as readonly string[],
    startsWith: newStepConfiguration.validate.onInvalid as string,
  },
} as const;

/** The schema's own description of each field, for the hint under it. */
export const stepFieldDescription = {
  expression: expressionSchema.description ?? '',
  keepOnMatch: filterConfiguration.keepOnMatch.unwrap().description ?? '',
  mappings: transformConfiguration.mappings.description ?? '',
  targetField: fieldPathSchema.description ?? '',
  dropUnmappedFields:
    transformConfiguration.dropUnmappedFields.unwrap().description ?? '',
  rules: validateConfiguration.rules.description ?? '',
  required: ruleShape.required.unwrap().description ?? '',
  fieldType: ruleShape.fieldType.unwrap().description ?? '',
  onInvalid: validateConfiguration.onInvalid.description ?? '',
  entrypoint: customCodeConfiguration.entrypoint.description ?? '',
  timeoutMs: customCodeConfiguration.timeoutMs.unwrap().description ?? '',
  codeReference: customCodeReferenceSchema.description ?? '',
  codePath: referenceShape.path.description ?? '',
  codeSymbol: referenceShape.symbol.unwrap().description ?? '',
} as const;

const steps = (pipeline: Pipeline): readonly ProcessingStep[] =>
  pipeline.processingSteps ?? [];

/** The configurable step with this id, or `null` when there is none. */
export function stepFor(
  pipeline: Pipeline,
  id: string,
): ConfigurableStep | null {
  const step = steps(pipeline).find((each) => each.id === id);
  return step !== undefined && isConfigurable(step) ? step : null;
}

const boolText = (value: boolean | undefined): string =>
  value === undefined ? '' : String(value);

const numberText = (value: number | undefined): string =>
  value === undefined ? '' : String(value);

/** The code-reference fields as they start: what the step points at now. */
const codeDraftFor = (step: ConfigurableStep): CodeDraft => ({
  path: step.customCode?.path ?? '',
  symbol: step.customCode?.symbol ?? '',
});

/** The form as it starts for this step: what the step holds now. */
export function draftFor(step: ConfigurableStep): StepDraft {
  const customCode = codeDraftFor(step);
  switch (step.type) {
    case 'filter':
      return {
        type: 'filter',
        id: step.id,
        expression: step.configuration.expression,
        keepOnMatch: boolText(step.configuration.keepOnMatch),
        customCode,
      };
    case 'transform':
      return {
        type: 'transform',
        id: step.id,
        mappings: step.configuration.mappings.map((mapping) => ({
          targetField: mapping.targetField,
          expression: mapping.expression,
        })),
        dropUnmappedFields: boolText(step.configuration.dropUnmappedFields),
        customCode,
      };
    case 'validate':
      return {
        type: 'validate',
        id: step.id,
        rules: step.configuration.rules.map((rule) => ({
          field: rule.field,
          required: boolText(rule.required),
          fieldType: rule.fieldType ?? '',
        })),
        onInvalid: step.configuration.onInvalid,
        deadLetterTopic: step.configuration.deadLetterTopic ?? '',
        customCode,
      };
    case 'customCode':
      return {
        type: 'customCode',
        id: step.id,
        entrypoint: step.configuration.entrypoint,
        timeoutMs: numberText(step.configuration.timeoutMs),
        customCode,
      };
  }
}

/** The same value, whatever order its keys came in. */
export const same = (a: unknown, b: unknown): boolean => {
  if (a === b) return true;
  if (typeof a !== 'object' || typeof b !== 'object') return false;
  if (a === null || b === null) return false;
  if (Array.isArray(a) !== Array.isArray(b)) return false;
  const left = a as Record<string, unknown>;
  const right = b as Record<string, unknown>;
  const keys = Object.keys(left);
  return (
    keys.length === Object.keys(right).length &&
    keys.every((key) => same(left[key], right[key]))
  );
};

/** Whether the form holds anything the pipeline does not. */
export function isDirty(pipeline: Pipeline, draft: StepDraft): boolean {
  const step = stepFor(pipeline, draft.id);
  return step === null || !same(draftFor(step), draft);
}

/**
 * Sets a property to the value a choice stands for, or leaves it out when it
 * is blank. 'true' and 'false' are the booleans; anything else is put in as
 * typed, for the schema to say what is wrong with it.
 */
const setChoice = (
  record: Record<string, unknown>,
  key: string,
  value: string,
) => {
  if (value === '') return;
  record[key] = value === 'true' ? true : value === 'false' ? false : value;
};

/**
 * The number a typed timeout stands for, or the text as typed when it is not
 * a number at all, for the schema to say what is wrong with it. '' is left
 * out of the step: the schema gives the timeout no default, so nothing is
 * written for a field left blank.
 */
const setNumber = (
  record: Record<string, unknown>,
  key: string,
  value: string,
) => {
  if (value === '') return;
  const parsed = Number(value);
  record[key] = Number.isFinite(parsed) ? parsed : value;
};

/**
 * The `customCode` reference the form describes, or `undefined` when both
 * fields are blank, which leaves the whole key out. A symbol with no path is
 * put in as it stands, without a path, so the schema refuses it: a reference
 * requires one.
 */
const referenceFromDraft = (
  draft: CodeDraft,
): Record<string, unknown> | undefined => {
  if (draft.path === '' && draft.symbol === '') return undefined;
  const reference: Record<string, unknown> = {};
  if (draft.path !== '') reference.path = draft.path;
  if (draft.symbol !== '') reference.symbol = draft.symbol;
  return reference;
};

/** The typed configuration of one draft, as the schema shapes it. */
function configurationFromDraft(draft: StepDraft): Record<string, unknown> {
  switch (draft.type) {
    case 'filter': {
      const configuration: Record<string, unknown> = {
        expression: draft.expression,
      };
      setChoice(configuration, 'keepOnMatch', draft.keepOnMatch);
      return configuration;
    }
    case 'transform': {
      const configuration: Record<string, unknown> = {
        mappings: draft.mappings.map((mapping) => ({
          targetField: mapping.targetField,
          expression: mapping.expression,
        })),
      };
      setChoice(configuration, 'dropUnmappedFields', draft.dropUnmappedFields);
      return configuration;
    }
    case 'validate': {
      const configuration: Record<string, unknown> = {
        rules: draft.rules.map((rule) => {
          const out: Record<string, unknown> = { field: rule.field };
          setChoice(out, 'required', rule.required);
          if (rule.fieldType !== '') out.fieldType = rule.fieldType;
          return out;
        }),
        onInvalid: draft.onInvalid,
      };
      if (draft.deadLetterTopic !== '') {
        configuration.deadLetterTopic = draft.deadLetterTopic;
      }
      return configuration;
    }
    case 'customCode': {
      const configuration: Record<string, unknown> = {
        entrypoint: draft.entrypoint,
      };
      setNumber(configuration, 'timeoutMs', draft.timeoutMs);
      return configuration;
    }
  }
}

/**
 * The step the form describes: the pipeline's current step with the typed
 * configuration and the typed code reference put in. Not checked:
 * checkStepDraft does that.
 */
export function stepFromDraft(
  pipeline: Pipeline,
  draft: StepDraft,
): ConfigurableStep {
  const step: Record<string, unknown> = {
    ...(stepFor(pipeline, draft.id) ?? { id: draft.id }),
    type: draft.type,
    configuration: configurationFromDraft(draft),
  };
  const reference = referenceFromDraft(draft.customCode);
  if (reference === undefined) delete step.customCode;
  else step.customCode = reference;
  return step as unknown as ConfigurableStep;
}

/**
 * What the schema says about the form. A field is named by its place in the
 * configuration, as the schema reports it: 'expression', 'mappings' (the
 * list itself), 'mappings.0.targetField', 'rules.1.fieldType' and so on.
 */
export interface StepDraftCheck {
  /** The first problem with each field that has one. */
  fields: Record<string, string>;
  /** Problems the schema found anywhere else, which no field can show. */
  form: string[];
  /** Whether the form can be saved as it is. */
  valid: boolean;
}

/** The field the code reference's path is reported on. */
export const codePathField = 'customCode.path';

/** What a list of rows is a list of, for "needs at least one ...". */
const rowNoun: Record<string, string> = { mappings: 'mapping', rules: 'rule' };

/** A schema issue in words, from what Zod reported. */
export function describeStepIssue(issue: SchemaIssue): string {
  const { detail } = issue;
  const last = issue.path[issue.path.length - 1];
  if (issue.code === 'too_small' && detail.origin === 'array') {
    const noun = typeof last === 'string' ? (rowNoun[last] ?? 'item') : 'item';
    const minimum = Number(detail.minimum);
    return `Needs at least ${String(minimum)} ${noun}${minimum === 1 ? '' : 's'}.`;
  }
  // A key the step does not hold at all, which is a required field the form
  // left out: the timeout and the symbol are left out on purpose, so this is
  // a path a symbol was typed without.
  if (issue.code === 'invalid_type' && detail.expected === 'string') {
    return 'Required.';
  }
  // A number, whose bounds are not a string's length: describeIssue words
  // too_small and too_big in characters.
  if (
    detail.origin === 'number' ||
    detail.expected === 'number' ||
    detail.expected === 'int'
  ) {
    switch (issue.code) {
      case 'invalid_type':
        return detail.expected === 'int'
          ? 'Must be a whole number.'
          : 'Must be a number.';
      case 'too_small':
        return `Must be at least ${String(detail.minimum)}.`;
      case 'too_big':
        return `Must be at most ${String(detail.maximum)}.`;
      default:
        return issue.message;
    }
  }
  return describeIssue(issue);
}

/**
 * Checks the form against the schema, on the whole pipeline with the typed
 * step in place, which is exactly what saving it would commit.
 */
export function checkStepDraft(
  pipeline: Pipeline,
  draft: StepDraft,
): StepDraftCheck {
  const next = withStep(pipeline, stepFromDraft(pipeline, draft));
  if (next === null) {
    return {
      fields: {},
      form: [`There is no step "${draft.id}" in this pipeline any more.`],
      valid: false,
    };
  }
  const index = steps(pipeline).findIndex((step) => step.id === draft.id);
  const fields: Record<string, string> = {};
  const form: string[] = [];
  for (const issue of schemaIssues(next)) {
    const [list, at, part, ...rest] = issue.path;
    if (
      list === 'processingSteps' &&
      at === index &&
      (part === 'configuration' || part === 'customCode') &&
      rest.length > 0
    ) {
      // A configuration field is named by its place in the configuration; a
      // reference field keeps its customCode. in front, so the two cannot
      // collide.
      const where = part === 'configuration' ? rest : [part, ...rest];
      const key = where.map(String).join('.');
      fields[key] ??= describeStepIssue(issue);
    } else {
      const where = issue.path.map(String).join('.');
      form.push(
        `${where === '' ? '' : `${where}: `}${describeStepIssue(issue)}`,
      );
    }
  }
  // The one check the schema does not make: the pattern allows a path the
  // agent will not read (#87), invalid or reserved (#130), and saving one
  // would leave a reference whose file can never be opened. Only when the
  // schema found nothing else wrong with the path, so its own message is
  // never replaced. This is a read check, so generated/ stays allowed here.
  const { path } = draft.customCode;
  const refusal =
    path !== '' && fields[codePathField] === undefined
      ? sourcePathRefusal(path, 'read')
      : null;
  if (refusal !== null) {
    fields[codePathField] = sourceRefusalWords[refusal];
  }
  return {
    fields,
    form,
    valid: Object.keys(fields).length + form.length === 0,
  };
}

/**
 * Saves the form: the step through updateStep, the same validated path
 * every graph edit takes. A form the schema refuses comes back as a
 * rejection carrying the pipeline unchanged, and so does the one thing the
 * schema does not check, a path the agent will not read (#87, #130): the
 * refusal's own sentence, invalid or reserved, with nothing saved.
 */
export function saveStepDraft(
  pipeline: Pipeline,
  draft: StepDraft,
): EditResult {
  const { path } = draft.customCode;
  const refusal = path === '' ? null : sourcePathRefusal(path, 'read');
  if (refusal !== null) {
    return { ok: false, pipeline, reason: sourceRefusalWords[refusal] };
  }
  return updateStep(pipeline, stepFromDraft(pipeline, draft));
}
