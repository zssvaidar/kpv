// The plain-language summaries of the processing steps (#13, #88): several
// configurations of each, the empty and not-yet-configured ones, a transform
// that drops every incoming field, and what a custom-code step says about
// its entrypoint, its code reference and its timeout.

import { describe, expect, it } from 'vitest';

import type {
  CustomCodeStep,
  FilterStep,
  TransformStep,
  ValidateStep,
} from '@kpv/schema';

import { newStep, newStepConfiguration } from '../graph/edit.ts';
import type { ConfigurableStep } from './step-form.ts';
import { summarizeStep } from './step-summary.ts';
import summarySource from './step-summary.ts?raw';

const filter = (configuration: object, customCode?: object): FilterStep =>
  ({
    id: 'f',
    type: 'filter',
    configuration,
    ...(customCode === undefined ? {} : { customCode }),
  }) as FilterStep;
const transform = (configuration: object, customCode?: object): TransformStep =>
  ({
    id: 't',
    type: 'transform',
    configuration,
    ...(customCode === undefined ? {} : { customCode }),
  }) as TransformStep;
const validate = (configuration: object, customCode?: object): ValidateStep =>
  ({
    id: 'v',
    type: 'validate',
    configuration,
    ...(customCode === undefined ? {} : { customCode }),
  }) as ValidateStep;
const code = (configuration: object, customCode?: object): CustomCodeStep =>
  ({
    id: 'c',
    type: 'customCode',
    configuration,
    ...(customCode === undefined ? {} : { customCode }),
  }) as CustomCodeStep;

const text = (step: ConfigurableStep) =>
  summarizeStep(step).sentences.join(' ');

describe('a filter', () => {
  it('keeps matching messages, by default and when said so', () => {
    for (const keepOnMatch of [undefined, true]) {
      const summary = summarizeStep(
        filter({ expression: "status == 'paid'", keepOnMatch }),
      );
      expect(summary.state).toBe('configured');
      expect(summary.sentences).toEqual([
        "Keeps a message only when “status == 'paid'” holds; every other message is dropped.",
      ]);
    }
  });

  it('drops matching messages', () => {
    expect(text(filter({ expression: 'total < 0', keepOnMatch: false }))).toBe(
      'Drops every message for which “total < 0” holds; every other message continues.',
    );
  });

  it('says it is not configured when no condition is set', () => {
    for (const expression of ['', '   ']) {
      const summary = summarizeStep(filter({ expression }));
      expect(summary.state).toBe('empty');
      expect(summary.sentences[0]).toMatch(/^Not configured: no condition/);
      expect(text(filter({ expression }))).not.toMatch(/Keeps|Drops/);
    }
  });

  it('says it is not configured yet while it holds the placeholder it was inserted with', () => {
    const summary = summarizeStep(newStep('filter', 'f'));
    expect(summary.state).toBe('placeholder');
    expect(summary.sentences[0]).toMatch(/^Not configured yet/);
    expect(summary.sentences[1]).toBe('As it stands, it keeps every message.');
    // Once someone changes it, it is described as configured.
    expect(
      summarizeStep(filter({ expression: 'true', keepOnMatch: false })).state,
    ).toBe('configured');
  });
});

describe('a transform', () => {
  it('merges its mappings into the message by default', () => {
    const summary = summarizeStep(
      transform({
        mappings: [{ targetField: 'amount', expression: 'order.total' }],
      }),
    );
    expect(summary.state).toBe('configured');
    expect(summary.dropsEveryField).toBe(false);
    expect(summary.sentences).toEqual([
      'Sets 1 field: “amount” from “order.total”.',
      'Every other field of the message passes through unchanged.',
    ]);
  });

  it('says plainly that it drops every incoming field when only mapped fields are emitted', () => {
    const summary = summarizeStep(
      transform({
        mappings: [
          { targetField: 'amount', expression: 'order.total' },
          { targetField: 'customer', expression: 'order.customer.id' },
        ],
        dropUnmappedFields: true,
      }),
    );
    expect(summary.dropsEveryField).toBe(true);
    expect(summary.sentences).toEqual([
      'Sets 2 fields: “amount” from “order.total”; “customer” from “order.customer.id”.',
      'Drops every incoming field: the output holds only the 2 mapped fields, “amount”, “customer”, and nothing else from the message.',
    ]);
    const one = summarizeStep(
      transform({
        mappings: [{ targetField: 'id', expression: 'order.id' }],
        dropUnmappedFields: true,
      }),
    );
    expect(one.sentences[1]).toBe(
      'Drops every incoming field: the output holds only the one mapped field, “id”, and nothing else from the message.',
    );
  });

  it('leaves unfinished mappings out and says so', () => {
    expect(
      text(
        transform({
          mappings: [
            { targetField: 'amount', expression: 'order.total' },
            { targetField: 'x', expression: '' },
          ],
          dropUnmappedFields: false,
        }),
      ),
    ).toBe(
      'Sets 1 field: “amount” from “order.total”. Every other field of the message passes through unchanged. 1 mapping is not finished and left out of this summary.',
    );
  });

  it('says it is not configured when no mapping is set', () => {
    const summary = summarizeStep(transform({ mappings: [] }));
    expect(summary.state).toBe('empty');
    expect(summary.sentences).toEqual([
      'Not configured: no field mapping is set.',
    ]);

    const dropping = summarizeStep(
      transform({
        mappings: [{ targetField: '', expression: '' }],
        dropUnmappedFields: true,
      }),
    );
    expect(dropping.state).toBe('empty');
    expect(dropping.dropsEveryField).toBe(true);
    expect(dropping.sentences.join(' ')).toContain(
      'the output would have no fields at all',
    );
  });

  it('says it is not configured yet while it holds the placeholder', () => {
    const summary = summarizeStep(newStep('transform', 't'));
    expect(summary.state).toBe('placeholder');
    expect(summary.sentences[0]).toMatch(/^Not configured yet/);
    expect(summary.sentences[0]).toContain('“value” from “value”');
  });
});

describe('a validate step', () => {
  it('describes each rule and the dead-letter topic', () => {
    const summary = summarizeStep(
      validate({
        rules: [{ field: 'amount', required: true, fieldType: 'number' }],
        onInvalid: 'deadLetter',
        deadLetterTopic: 'billing.invalid.v1',
      }),
    );
    expect(summary.state).toBe('configured');
    expect(summary.sentences).toEqual([
      'Checks 1 rule: “amount” must be present and be a number.',
      'A message that breaks a rule is sent to the dead-letter topic “billing.invalid.v1”.',
    ]);
  });

  it('describes every combination of presence and type', () => {
    expect(
      text(
        validate({
          rules: [
            { field: 'id' },
            { field: 'tags', required: false, fieldType: 'array' },
            { field: 'note', required: false },
            { field: 'meta', fieldType: 'object' },
          ],
          onInvalid: 'drop',
        }),
      ),
    ).toBe(
      'Checks 4 rules: “id” must be present; “tags”, when present, must be an array; “note” is optional with no type, so its rule checks nothing; “meta” must be present and be an object. A message that breaks a rule is dropped.',
    );
  });

  it('says what each action does, and when a dead-letter topic is missing or unused', () => {
    const rules = [{ field: 'id' }];
    expect(text(validate({ rules, onInvalid: 'fail' }))).toContain(
      'A message that breaks a rule fails the pipeline, which stops.',
    );
    expect(text(validate({ rules, onInvalid: 'deadLetter' }))).toContain(
      'meant for a dead-letter topic, but none is named.',
    );
    expect(
      text(validate({ rules, onInvalid: 'drop', deadLetterTopic: 'dlq' })),
    ).toContain(
      'The dead-letter topic “dlq” is set but not used with this action.',
    );
  });

  it('never calls an action the default', () => {
    const rules = [{ field: 'id' }];
    for (const onInvalid of ['drop', 'deadLetter', 'fail']) {
      for (const deadLetterTopic of [undefined, 'dlq']) {
        expect(
          text(validate({ rules, onInvalid, deadLetterTopic })),
        ).not.toMatch(/default/i);
      }
    }
    expect(text(newStep('validate', 'v') as ValidateStep)).not.toMatch(
      /default/i,
    );
  });

  it('says it is not configured when no rule is set', () => {
    const summary = summarizeStep(validate({ rules: [], onInvalid: 'drop' }));
    expect(summary.state).toBe('empty');
    expect(summary.sentences).toEqual([
      'Not configured: no rule is set, so nothing is checked.',
    ]);
    expect(
      summarizeStep(validate({ rules: [{ field: '' }], onInvalid: 'drop' }))
        .sentences[1],
    ).toBe('1 rule has no field yet and is left out of this summary.');
  });

  it('says it is not configured yet while it holds the placeholder', () => {
    const summary = summarizeStep(newStep('validate', 'v'));
    expect(summary.state).toBe('placeholder');
    expect(summary.sentences[0]).toMatch(/^Not configured yet/);
    expect(summary.sentences[1]).toBe(
      'As it stands, a message without “value” is dropped.',
    );
  });
});

describe('a custom-code step', () => {
  it('says what it calls, where the code is and how long a message has', () => {
    const summary = summarizeStep(
      code(
        { entrypoint: 'apply_discounts', timeoutMs: 2000 },
        { path: 'src/discounts.go', symbol: 'ApplyDiscounts' },
      ),
    );
    expect(summary.state).toBe('configured');
    expect(summary.sentences).toEqual([
      'Calls “apply_discounts” for each message.',
      'The code is “ApplyDiscounts” in “src/discounts.go”.',
      'A message has 2000 ms in this step.',
    ]);
  });

  it('calls a timeout that is not set no default, because the schema gives none', () => {
    const summary = summarizeStep(
      code({ entrypoint: 'handle' }, { path: 'src/handle.py' }),
    );
    expect(summary.sentences).toEqual([
      'Calls “handle” for each message.',
      'The code is in “src/handle.py”.',
      'No time limit is set for one message in this step.',
    ]);
    expect(text(code({ entrypoint: 'handle' }))).not.toMatch(/default/i);
  });

  it('says when no file is named, with or without a symbol', () => {
    expect(text(code({ entrypoint: 'handle' }))).toContain(
      'No file is named, so no code is pointed at yet.',
    );
    expect(
      text(code({ entrypoint: 'handle' }, { symbol: 'Handle' })),
    ).toContain('No file is named, so “Handle” is not pointed at yet.');
  });

  it('says a step with no entrypoint is not configured', () => {
    const summary = summarizeStep(code({ entrypoint: '' }));
    expect(summary.state).toBe('empty');
    expect(summary.sentences[0]).toContain('no entrypoint is named');
  });

  it('says a newly inserted step is not configured yet', () => {
    const summary = summarizeStep(newStep('customCode', 'c'));
    expect(summary.state).toBe('placeholder');
    expect(summary.sentences[0]).toBe(
      `Not configured yet: this is the entrypoint every new custom-code step starts with, “${newStepConfiguration.customCode.entrypoint}”.`,
    );
  });

  it('is configured once it names code, whatever the entrypoint is', () => {
    expect(
      summarizeStep(
        code({ ...newStepConfiguration.customCode }, { path: 'src/handle.py' }),
      ).state,
    ).toBe('configured');
  });
});

describe('a code reference on a filter, transform or validate step (#132)', () => {
  const pathOnly = { path: 'src/handle.py' };
  const pathAndSymbol = { path: 'src/handle.py', symbol: 'Handle' };
  const symbolOnly = { symbol: 'Handle' };

  it('names a path-only reference on each type, in the custom-code words', () => {
    expect(
      summarizeStep(filter({ expression: "status == 'paid'" }, pathOnly))
        .sentences,
    ).toEqual([
      "Keeps a message only when “status == 'paid'” holds; every other message is dropped.",
      'The code is in “src/handle.py”.',
    ]);
    expect(
      summarizeStep(
        transform(
          { mappings: [{ targetField: 'amount', expression: 'order.total' }] },
          pathOnly,
        ),
      ).sentences,
    ).toEqual([
      'Sets 1 field: “amount” from “order.total”.',
      'Every other field of the message passes through unchanged.',
      'The code is in “src/handle.py”.',
    ]);
    expect(
      summarizeStep(
        validate(
          {
            rules: [{ field: 'amount', required: true, fieldType: 'number' }],
            onInvalid: 'deadLetter',
            deadLetterTopic: 'billing.invalid.v1',
          },
          pathOnly,
        ),
      ).sentences,
    ).toEqual([
      'Checks 1 rule: “amount” must be present and be a number.',
      'A message that breaks a rule is sent to the dead-letter topic “billing.invalid.v1”.',
      'The code is in “src/handle.py”.',
    ]);
  });

  it('names a path-plus-symbol reference on each type, exactly as custom code does', () => {
    const sentence = 'The code is “Handle” in “src/handle.py”.';
    expect(
      summarizeStep(filter({ expression: 'true' }, pathAndSymbol)).sentences.at(
        -1,
      ),
    ).toBe(sentence);
    expect(
      summarizeStep(
        transform(
          { mappings: [{ targetField: 'amount', expression: 'order.total' }] },
          pathAndSymbol,
        ),
      ).sentences.at(-1),
    ).toBe(sentence);
    expect(
      summarizeStep(
        validate(
          { rules: [{ field: 'id' }], onInvalid: 'drop' },
          pathAndSymbol,
        ),
      ).sentences.at(-1),
    ).toBe(sentence);
    // The custom-code step's own sentence for the same reference.
    expect(
      summarizeStep(code({ entrypoint: 'handle' }, pathAndSymbol)).sentences,
    ).toContain(sentence);
  });

  it('names a symbol with no path on each type', () => {
    const sentence = 'No file is named, so “Handle” is not pointed at yet.';
    expect(
      summarizeStep(filter({ expression: 'true' }, symbolOnly)).sentences.at(
        -1,
      ),
    ).toBe(sentence);
    expect(
      summarizeStep(
        transform(
          { mappings: [{ targetField: 'a', expression: 'b' }] },
          symbolOnly,
        ),
      ).sentences.at(-1),
    ).toBe(sentence);
    expect(
      summarizeStep(
        validate({ rules: [{ field: 'id' }], onInvalid: 'drop' }, symbolOnly),
      ).sentences.at(-1),
    ).toBe(sentence);
  });

  it('names the reference in the empty and placeholder states too, last', () => {
    const sentence = 'The code is in “src/handle.py”.';
    const emptyFilter = summarizeStep(filter({ expression: '' }, pathOnly));
    expect(emptyFilter.state).toBe('empty');
    expect(emptyFilter.sentences.at(-1)).toBe(sentence);

    const placeholderFilter = summarizeStep({
      ...(newStep('filter', 'f') as FilterStep),
      customCode: pathOnly,
    });
    expect(placeholderFilter.state).toBe('placeholder');
    expect(placeholderFilter.sentences.at(-1)).toBe(sentence);

    const emptyTransform = summarizeStep(transform({ mappings: [] }, pathOnly));
    expect(emptyTransform.state).toBe('empty');
    expect(emptyTransform.sentences.at(-1)).toBe(sentence);

    const placeholderTransform = summarizeStep({
      ...(newStep('transform', 't') as TransformStep),
      customCode: pathOnly,
    });
    expect(placeholderTransform.state).toBe('placeholder');
    expect(placeholderTransform.sentences.at(-1)).toBe(sentence);

    const emptyValidate = summarizeStep(
      validate({ rules: [], onInvalid: 'drop' }, pathOnly),
    );
    expect(emptyValidate.state).toBe('empty');
    expect(emptyValidate.sentences.at(-1)).toBe(sentence);

    const placeholderValidate = summarizeStep({
      ...(newStep('validate', 'v') as ValidateStep),
      customCode: pathOnly,
    });
    expect(placeholderValidate.state).toBe('placeholder');
    expect(placeholderValidate.sentences.at(-1)).toBe(sentence);
  });

  it('adds no sentence when no reference names a path or a symbol', () => {
    for (const customCode of [undefined, {}, { path: '', symbol: '' }]) {
      expect(
        summarizeStep(filter({ expression: 'true' }, customCode)).sentences,
      ).toEqual(summarizeStep(filter({ expression: 'true' })).sentences);
      expect(
        summarizeStep(
          transform(
            { mappings: [{ targetField: 'a', expression: 'b' }] },
            customCode,
          ),
        ).sentences,
      ).toEqual(
        summarizeStep(
          transform({ mappings: [{ targetField: 'a', expression: 'b' }] }),
        ).sentences,
      );
      expect(
        summarizeStep(
          validate({ rules: [{ field: 'id' }], onInvalid: 'drop' }, customCode),
        ).sentences,
      ).toEqual(
        summarizeStep(validate({ rules: [{ field: 'id' }], onInvalid: 'drop' }))
          .sentences,
      );
      // And the empty state is byte-identical too.
      expect(
        summarizeStep(filter({ expression: '' }, customCode)).sentences,
      ).toEqual(summarizeStep(filter({ expression: '' })).sentences);
    }
  });
});

describe('summaries', () => {
  it('are derived from the configuration and never change it', () => {
    const step = transform({
      mappings: [{ targetField: 'a', expression: 'b' }],
      dropUnmappedFields: true,
    });
    const before = structuredClone(step);
    summarizeStep(step);
    expect(step).toEqual(before);
    expect(newStepConfiguration.transform.mappings).toHaveLength(1);
  });

  it('are not stored: no summary text is written into a step', () => {
    expect(summarySource).not.toMatch(/configuration\.\w+\s*=[^=]/);
  });
});
