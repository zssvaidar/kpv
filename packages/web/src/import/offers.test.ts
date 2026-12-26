// What editing an imported pipeline offers (#97), without a DOM: every
// reason a control is disabled, in the order offline, busy, outdated, then
// the block.

import { describe, expect, it } from 'vitest';

import type { MappedPipeline } from '@kpv/schema';

import type { DrawableBlock } from '../blocks/BlockNode.tsx';
import { controlWords } from '../review/controls.ts';
import {
  changeTopicOffer,
  insertOffer,
  notWrittenBack,
  removeOffer,
  selectedBlock,
  type OfferContext,
} from './offers.ts';
import { offerWords } from './words.ts';

const context = (fields: Partial<OfferContext> = {}): OfferContext => ({
  staged: 'none',
  language: 'go',
  offline: null,
  busy: false,
  ...fields,
});

const source: DrawableBlock = {
  type: 'kafkaSource',
  id: 'kafkaSource-1',
  topic: 'orders',
} as DrawableBlock;
const destination: DrawableBlock = {
  type: 'kafkaDestination',
  id: 'kafkaDestination-1',
  topic: 'paid',
} as DrawableBlock;
const filter: DrawableBlock = {
  type: 'filter',
  id: 'filter-1',
  configuration: { expression: 'paid' },
} as DrawableBlock;
const opaque: DrawableBlock = {
  type: 'unsupportedCode',
  id: 'unsupportedCode-1',
  sourceText: 'helper()',
} as DrawableBlock;

const pipelineOf = (...blocks: DrawableBlock[]): MappedPipeline => ({
  language: 'go',
  blocks: blocks.map((block, index) => ({
    block,
    range: { start: index * 10, end: index * 10 + 5 },
  })),
  warnings: [],
});

const ok = { enabled: true, reason: null };
const no = (reason: string) => ({ enabled: false, reason });
const offline = 'Agent not reachable';

describe('changing a topic', () => {
  it('is offered for a Kafka source or destination with a new topic typed', () => {
    expect(changeTopicOffer(context(), source, 'orders.v2')).toEqual(ok);
    expect(changeTopicOffer(context(), destination, 'paid.v2')).toEqual(ok);
  });

  it('says offline first, then busy, then outdated, then the block', () => {
    expect(
      changeTopicOffer(
        context({ offline, busy: true, staged: 'outdated' }),
        filter,
        null,
      ),
    ).toEqual(no(controlWords.unavailable(offline)));
    expect(
      changeTopicOffer(
        context({ busy: true, staged: 'outdated' }),
        filter,
        null,
      ),
    ).toEqual(no(controlWords.busy));
    expect(
      changeTopicOffer(context({ staged: 'outdated' }), filter, null),
    ).toEqual(no(offerWords.outdated));
    expect(changeTopicOffer(context(), filter, 'x')).toEqual(
      no(offerWords.notKafka),
    );
  });

  it('says why for no block, an opaque block, no topic, an empty one and the same one', () => {
    expect(changeTopicOffer(context(), null, 'x')).toEqual(
      no(offerWords.noBlock),
    );
    expect(changeTopicOffer(context(), opaque, 'x')).toEqual(
      no(offerWords.notKafka),
    );
    expect(changeTopicOffer(context(), destination, null)).toEqual(
      no(offerWords.noTopic),
    );
    expect(changeTopicOffer(context(), destination, '  ')).toEqual(
      no(offerWords.emptyTopic),
    );
    expect(changeTopicOffer(context(), destination, 'paid')).toEqual(
      no(offerWords.sameTopic),
    );
  });

  it('is not held back by a staged change that is not outdated', () => {
    expect(
      changeTopicOffer(context({ staged: 'staged' }), destination, 'p2'),
    ).toEqual(ok);
  });
});

describe('deleting a block', () => {
  it('is offered for any mapped stage but a Go Kafka source', () => {
    expect(removeOffer(context(), destination)).toEqual(ok);
    expect(removeOffer(context(), filter)).toEqual(ok);
    expect(removeOffer(context({ language: 'python' }), source)).toEqual(ok);
  });

  it('says why for no block, an opaque block and a Go Kafka source', () => {
    expect(removeOffer(context(), null)).toEqual(no(offerWords.noBlock));
    expect(removeOffer(context(), opaque)).toEqual(no(offerWords.opaque));
    expect(removeOffer(context(), source)).toEqual(no(offerWords.goSource));
  });

  it('says offline, busy and outdated before the block', () => {
    expect(removeOffer(context({ offline, busy: true }), source)).toEqual(
      no(controlWords.unavailable(offline)),
    );
    expect(removeOffer(context({ busy: true }), source)).toEqual(
      no(controlWords.busy),
    );
    expect(removeOffer(context({ staged: 'outdated' }), source)).toEqual(
      no(offerWords.outdated),
    );
  });
});

describe('adding a Kafka destination', () => {
  it('is offered when the file has one to copy and a topic is typed', () => {
    expect(
      insertOffer(context(), pipelineOf(source, destination), 'audit'),
    ).toEqual(ok);
  });

  it('says why for a file without a destination and for no topic', () => {
    expect(insertOffer(context(), pipelineOf(source), 'audit')).toEqual(
      no(offerWords.noDestination),
    );
    expect(
      insertOffer(context(), pipelineOf(source, destination), ' '),
    ).toEqual(no(offerWords.noInsertTopic));
  });

  it('says offline, busy and outdated before the file', () => {
    const none = pipelineOf(source);
    expect(insertOffer(context({ offline }), none, '')).toEqual(
      no(controlWords.unavailable(offline)),
    );
    expect(insertOffer(context({ busy: true }), none, '')).toEqual(
      no(controlWords.busy),
    );
    expect(insertOffer(context({ staged: 'outdated' }), none, '')).toEqual(
      no(offerWords.outdated),
    );
  });
});

describe('what is never written back', () => {
  it('is disabled with one reason', () => {
    expect(notWrittenBack).toEqual(no(offerWords.notWrittenBack));
  });
});

describe('the selected block', () => {
  it('is found by its id, and nothing for an id the pipeline lacks', () => {
    const pipeline = pipelineOf(source, destination);
    expect(selectedBlock(pipeline, 'kafkaDestination-1')).toBe(destination);
    expect(selectedBlock(pipeline, 'kafkaDestination-2')).toBeNull();
    expect(selectedBlock(pipeline, null)).toBeNull();
  });
});
