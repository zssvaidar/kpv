// The step forms rendered (#13, #88): their fields, the summary above them,
// an error next to the field it is about, the invalid-message action offering
// only what the schema allows, and on every step type the code reference it
// may name.

import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';

import type { Pipeline } from '@kpv/schema';

import { insertStep } from '../graph/edit.ts';
import { graphFixtures } from '../graph/fixtures.ts';
import { sourceRefusalWords } from '../blocks/source-buffer.ts';
import type { StepDraft } from './step-form.ts';
import { draftFor, stepChoices, stepFor } from './step-form.ts';
import { StepBlockForm } from './StepBlockForm.tsx';

const everyType = (): Pipeline => graphFixtures['every-block-type'];

const render = (
  stepId: string,
  draft: StepDraft | null = null,
  pipeline: Pipeline = everyType(),
) =>
  renderToStaticMarkup(
    <StepBlockForm
      pipeline={pipeline}
      stepId={stepId}
      draft={draft}
      onDraft={() => undefined}
      onSave={() => undefined}
    />,
  );

const typed = (stepId: string, change: object): StepDraft => {
  const step = stepFor(everyType(), stepId);
  if (step === null) throw new Error(`no step ${stepId}`);
  return { ...draftFor(step), ...change };
};

/** The summary section's markup. */
const summaryOf = (html: string): string => {
  const match = /<section class="step-summary"[\s\S]*?<\/section>/.exec(html);
  expect(match).not.toBeNull();
  return match?.[0] ?? '';
};

/** The markup of one field, from its wrapper to the next one. */
const field = (html: string, name: string): string => {
  const start = html.indexOf(`data-field="${name}"`);
  expect(start).toBeGreaterThan(-1);
  const end = html.indexOf('data-field=', start + 1);
  return html.slice(start, end === -1 ? undefined : end);
};

// What a person reads: React escapes quotes in text.
const text = (html: string) =>
  html
    .replace(/<[^>]*>/g, ' ')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'")
    .replace(/\s+/g, ' ');

describe('the filter form', () => {
  it('shows the condition, what happens to a match, and the summary', () => {
    const html = render('only-paid');
    expect(html).toContain('id="step-only-paid-expression"');
    expect(html).toContain('value="status == &#x27;paid&#x27;"');
    expect(html).toMatch(/<select id="step-only-paid-keepOnMatch"/);
    expect(html).toContain('Default: keep them');
    expect(html).toContain('data-summary-state="configured"');
    expect(text(summaryOf(html))).toContain(
      "What this step does Keeps a message only when “status == 'paid'” holds",
    );
  });

  it('summarizes what was typed, before it is saved', () => {
    const html = render(
      'only-paid',
      typed('only-paid', { keepOnMatch: 'false' }),
    );
    expect(text(summaryOf(html))).toContain(
      "What this step will do once saved Drops every message for which “status == 'paid'” holds",
    );
    expect(html).toMatch(/<button type="submit">Save/);
  });

  it('shows an inline error and does not save a condition the schema rejects', () => {
    const html = render('only-paid', typed('only-paid', { expression: '' }));
    const expression = field(html, 'expression');
    expect(expression).toContain('aria-invalid="true"');
    expect(expression).toContain(
      'aria-describedby="step-only-paid-expression-hint step-only-paid-expression-error"',
    );
    expect(expression).toMatch(/class="field-error"[^>]*>Required\.</);
    expect(html).toMatch(/<button type="submit" disabled="">Save/);
    expect(html).toContain('what you typed is kept');
    expect(html).toContain('data-summary-state="empty"');
    expect(text(summaryOf(html))).toContain(
      'Not configured: no condition is set',
    );
  });
});

describe('the transform form', () => {
  it('shows one row per mapping and the unmapped-field choice', () => {
    const html = render('to-billing-shape');
    expect(html).toContain('id="step-to-billing-shape-mappings-0-targetField"');
    expect(html).toContain('value="order.customer.id"');
    expect(html).toContain('data-action="add-mapping"');
    expect(html.match(/data-action="remove-mapping"/g)).toHaveLength(2);
    expect(html).toMatch(/<option value="true" selected="">Drop them/);
  });

  it('allows a mapping that drops every incoming field, and says so plainly', () => {
    const html = render('to-billing-shape');
    expect(html).toContain('data-drops-every-field="true"');
    expect(text(summaryOf(html))).toContain(
      'Drops every incoming field: the output holds only the 2 mapped fields, “amount”, “customer”, and nothing else from the message.',
    );
    // Allowed: nothing marks it as an error, and once typed it saves.
    expect(html).not.toContain('field-error');
    const typedDrop = render(
      'to-billing-shape',
      typed('to-billing-shape', {
        mappings: [{ targetField: 'id', expression: 'order.id' }],
      }),
    );
    expect(typedDrop).not.toContain('field-error');
    expect(typedDrop).toMatch(/<button type="submit">Save/);
  });

  it('puts the error on the row it is about, and on the list when it is empty', () => {
    const blankRow = render(
      'to-billing-shape',
      typed('to-billing-shape', {
        mappings: [
          { targetField: 'amount', expression: 'order.total' },
          { targetField: '', expression: 'x' },
        ],
      }),
    );
    expect(field(blankRow, 'mappings.1.targetField')).toContain('field-error');
    expect(field(blankRow, 'mappings.0.targetField')).not.toContain(
      'field-error',
    );
    expect(field(blankRow, 'mappings.1.expression')).not.toContain(
      'field-error',
    );

    const none = render(
      'to-billing-shape',
      typed('to-billing-shape', { mappings: [] }),
    );
    expect(none).toMatch(
      /data-error-for="mappings"[^>]*>Needs at least 1 mapping\./,
    );
    expect(none).toMatch(/<button type="submit" disabled="">Save/);
    expect(none).toContain('data-summary-state="empty"');
  });
});

describe('the validate form', () => {
  it('shows one row per rule, the action and the dead-letter topic', () => {
    const html = render('require-amount');
    expect(html).toContain('id="step-require-amount-rules-0-field"');
    expect(html).toMatch(/<option value="number" selected="">number/);
    expect(html).toContain('value="billing.invalid.v1"');
    expect(text(summaryOf(html))).toContain(
      'sent to the dead-letter topic “billing.invalid.v1”',
    );
  });

  it('offers only the actions the schema allows, with no blank option', () => {
    const html = render('require-amount');
    const select = field(html, 'onInvalid');
    const values = [...select.matchAll(/<option value="([^"]*)"/g)].map(
      (match) => match[1],
    );
    expect(values).toEqual([...stepChoices.onInvalid.options]);
    expect(values).toEqual(['drop', 'deadLetter', 'fail']);
    // No blank choice: the action is required.
    expect(values).not.toContain('');
    expect(select).toContain(
      '<option value="drop">drop (drop the message)</option>',
    );
    expect(select).toContain('A new validate step starts with drop.');
    expect(select).toMatch(/<option value="deadLetter" selected="">/);
  });

  it('calls no action the default, for a step set to deadLetter or any other action', () => {
    for (const onInvalid of ['deadLetter', 'drop', 'fail']) {
      const html = render(
        'require-amount',
        onInvalid === 'deadLetter'
          ? null
          : typed('require-amount', { onInvalid }),
      );
      expect(field(html, 'onInvalid')).toMatch(
        new RegExp(`<option value="${onInvalid}" selected="">`),
      );
      expect(field(html, 'onInvalid')).not.toMatch(/default/i);
      expect(summaryOf(html)).not.toMatch(/default/i);
    }
  });

  it('a newly inserted validate step starts with drop selected, not called the default, and says it is not configured yet', () => {
    const inserted = insertStep(
      graphFixtures['zero-processing-steps'],
      { before: { role: 'source' }, after: { role: 'destination' } },
      'validate',
    );
    const id = inserted.pipeline.processingSteps?.[0]?.id ?? '';
    const html = render(id, null, inserted.pipeline);
    expect(field(html, 'onInvalid')).toMatch(
      /<option value="drop" selected="">/,
    );
    expect(field(html, 'onInvalid')).not.toMatch(/default/i);
    expect(html).toContain('data-summary-state="placeholder"');
    expect(text(summaryOf(html))).toContain('Not configured yet');
    expect(summaryOf(html)).not.toMatch(/default/i);
  });

  it('shows an inline error and does not save a topic the schema rejects', () => {
    const html = render(
      'require-amount',
      typed('require-amount', { deadLetterTopic: 'not a topic' }),
    );
    expect(field(html, 'deadLetterTopic')).toMatch(
      /class="field-error"[^>]*>[^<]*does not allow/,
    );
    expect(html).toMatch(/<button type="submit" disabled="">Save/);
  });
});

describe('the custom-code form (#88)', () => {
  it('shows the entrypoint, the timeout and the summary', () => {
    const html = render('apply-discounts');
    expect(html).toContain('id="step-apply-discounts-entrypoint"');
    expect(html).toContain('value="apply_discounts"');
    expect(html).toContain('id="step-apply-discounts-timeoutMs"');
    expect(field(html, 'timeoutMs')).toContain('value="2000"');
    expect(html).toContain('data-summary-state="configured"');
    expect(text(summaryOf(html))).toContain(
      'Calls “apply_discounts” for each message. The code is “ApplyDiscounts” in “src/discounts.go”. A message has 2000 ms in this step.',
    );
  });

  it('calls no timeout a default, and says a blank one is left out', () => {
    const html = render(
      'apply-discounts',
      typed('apply-discounts', { timeoutMs: '' }),
    );
    expect(field(html, 'timeoutMs')).not.toMatch(/default/i);
    expect(text(field(html, 'timeoutMs'))).toContain(
      'Left blank, nothing is saved for this field.',
    );
    expect(text(summaryOf(html))).toContain(
      'No time limit is set for one message in this step.',
    );
    expect(summaryOf(html)).not.toMatch(/default/i);
  });

  it('shows an inline error and does not save a timeout the schema rejects', () => {
    const html = render(
      'apply-discounts',
      typed('apply-discounts', { timeoutMs: '0' }),
    );
    expect(field(html, 'timeoutMs')).toMatch(
      /class="field-error"[^>]*>Must be at least 1\./,
    );
    expect(html).toMatch(/<button type="submit" disabled="">Save/);
  });

  it('says a newly inserted step is not configured yet', () => {
    const inserted = insertStep(
      graphFixtures['zero-processing-steps'],
      { before: { role: 'source' }, after: { role: 'destination' } },
      'customCode',
    );
    const id = inserted.pipeline.processingSteps?.[0]?.id ?? '';
    const html = render(id, null, inserted.pipeline);
    expect(html).toContain('data-summary-state="placeholder"');
    expect(text(summaryOf(html))).toContain('Not configured yet');
    expect(text(summaryOf(html))).toContain('No file is named');
    expect(summaryOf(html)).not.toMatch(/default/i);
  });
});

describe('the code reference on every step form (#88)', () => {
  it('is shown for each step type, with what the step points at', () => {
    for (const id of [
      'only-paid',
      'to-billing-shape',
      'require-amount',
      'apply-discounts',
    ]) {
      const html = render(id);
      expect(html).toContain('<legend>Code reference</legend>');
      expect(html).toContain(`id="step-${id}-customCode-path"`);
      expect(html).toContain(`id="step-${id}-customCode-symbol"`);
    }
    expect(field(render('apply-discounts'), 'customCode.path')).toContain(
      'value="src/discounts.go"',
    );
    expect(field(render('only-paid'), 'customCode.path')).toContain('value=""');
  });

  it('refuses a symbol with no path next to the path field', () => {
    const html = render(
      'only-paid',
      typed('only-paid', { customCode: { path: '', symbol: 'Paid' } }),
    );
    expect(field(html, 'customCode.path')).toMatch(
      /class="field-error"[^>]*>Required\./,
    );
    expect(html).toMatch(/<button type="submit" disabled="">Save/);
  });

  it("refuses a path the agent will not read with that read's sentence", () => {
    const html = render(
      'apply-discounts',
      typed('apply-discounts', {
        customCode: { path: 'src/../discounts.go', symbol: '' },
      }),
    );
    expect(text(field(html, 'customCode.path'))).toContain(
      sourceRefusalWords.invalid,
    );
    expect(html).toMatch(/<button type="submit" disabled="">Save/);
  });

  it('refuses pipeline.yaml with the reserved sentence at the path field (#130)', () => {
    const html = render(
      'only-paid',
      typed('only-paid', {
        customCode: { path: 'pipeline.yaml', symbol: '' },
      }),
    );
    expect(text(field(html, 'customCode.path'))).toContain(
      sourceRefusalWords.reserved,
    );
    expect(html).toMatch(/<button type="submit" disabled="">Save/);
  });

  it('names a typed code reference in a filter summary before it is saved (#132)', () => {
    const html = render(
      'only-paid',
      typed('only-paid', {
        customCode: { path: 'src/handle.py', symbol: 'Handle' },
      }),
    );
    expect(text(summaryOf(html))).toContain(
      'The code is “Handle” in “src/handle.py”.',
    );
  });
});

describe('every step form', () => {
  it('is not shown for a step that is not there', () => {
    expect(render('nope')).toBe('');
  });

  it('shows what was typed again, so selecting another block loses nothing', () => {
    // The shell keeps one draft per block (shell/App.tsx) and hands it back
    // when the block is selected again; the form draws it as it stands.
    const draft = typed('apply-discounts', {
      entrypoint: 'handle',
      timeoutMs: '',
      customCode: { path: 'src/handle.go', symbol: '' },
    });
    const html = render('apply-discounts', draft);
    expect(html).toContain('data-dirty="true"');
    expect(field(html, 'entrypoint')).toContain('value="handle"');
    expect(field(html, 'timeoutMs')).toContain('value=""');
    expect(field(html, 'customCode.path')).toContain('value="src/handle.go"');
    expect(text(html)).toContain('Unsaved changes.');
    expect(html).toMatch(/<button type="submit">Save/);
  });
});
