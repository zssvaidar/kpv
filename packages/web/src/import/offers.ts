// What editing an imported pipeline offers (#97): for the drawn graph, the
// selected block, the connection words and the edit still running, whether
// each control can be used and, when not, why. Pure, so it is tested without
// a DOM, and the editing object asks the same functions before it sends.
//
// Reasons come in one order: offline, busy, a staged change that is
// outdated, then the block. Only what the write-back can do is offered: a
// Kafka block's topic, a new Kafka destination copied from the last one,
// and deleting a mapped stage. The agent has the last word on a delete: it
// refuses one that would leave the rest of the file broken, and says why.

import type {
  ImportGraph,
  ImportLanguage,
  MappedPipeline,
} from '@kpv/schema';

import type { DrawableBlock } from '../blocks/BlockNode.tsx';
import { controlWords, type Control } from '../review/controls.ts';
import { offerWords } from './words.ts';

/** What every offer depends on, apart from the block. */
export interface OfferContext {
  staged: ImportGraph['staged'];
  language: ImportLanguage;
  /** The connection state's words while disconnected, else null. */
  offline: string | null;
  /** Whether an edit is still unanswered. */
  busy: boolean;
}

const enabled: Control = { enabled: true, reason: null };
const disabled = (reason: string): Control => ({ enabled: false, reason });

/** The reasons that come before the block: offline, busy, outdated. */
function blockedBy(context: OfferContext): Control | null {
  if (context.offline !== null) {
    return disabled(controlWords.unavailable(context.offline));
  }
  if (context.busy) return disabled(controlWords.busy);
  if (context.staged === 'outdated') return disabled(offerWords.outdated);
  return null;
}

/** Whether a block has a topic the write-back can change. */
export const isKafkaBlock = (
  block: DrawableBlock,
): block is Extract<
  DrawableBlock,
  { type: 'kafkaSource' | 'kafkaDestination' }
> => block.type === 'kafkaSource' || block.type === 'kafkaDestination';

/** The block with this id in the drawn pipeline, or null. */
export function selectedBlock(
  pipeline: MappedPipeline,
  selected: string | null,
): DrawableBlock | null {
  if (selected === null) return null;
  return (
    pipeline.blocks.find((entry) => entry.block.id === selected)?.block ?? null
  );
}

/**
 * Changing the selected block's topic: a Kafka source or destination, with
 * a topic typed that is not empty and not the one it has.
 */
export function changeTopicOffer(
  context: OfferContext,
  block: DrawableBlock | null,
  topic: string | null,
): Control {
  const before = blockedBy(context);
  if (before !== null) return before;
  if (block === null) return disabled(offerWords.noBlock);
  if (!isKafkaBlock(block)) return disabled(offerWords.notKafka);
  if (topic === null) return disabled(offerWords.noTopic);
  if (topic.trim() === '') return disabled(offerWords.emptyTopic);
  if (topic === block.topic) return disabled(offerWords.sameTopic);
  return enabled;
}

/**
 * Deleting the selected block: any mapped stage, but never code the tool
 * cannot read, and never a Go Kafka source, whose statement also creates
 * the client.
 */
export function removeOffer(
  context: OfferContext,
  block: DrawableBlock | null,
): Control {
  const before = blockedBy(context);
  if (before !== null) return before;
  if (block === null) return disabled(offerWords.noBlock);
  if (block.type === 'unsupportedCode') return disabled(offerWords.opaque);
  if (block.type === 'kafkaSource' && context.language === 'go') {
    return disabled(offerWords.goSource);
  }
  return enabled;
}

/**
 * Adding a Kafka destination after the last one, as a copy of it with a
 * new topic: the file must have one to copy, and a topic must be typed.
 */
export function insertOffer(
  context: OfferContext,
  pipeline: MappedPipeline,
  topic: string,
): Control {
  const before = blockedBy(context);
  if (before !== null) return before;
  const copyable = pipeline.blocks.some(
    (entry) => entry.block.type === 'kafkaDestination',
  );
  if (!copyable) return disabled(offerWords.noDestination);
  if (topic.trim() === '') return disabled(offerWords.noInsertTopic);
  return enabled;
}

/**
 * The other step types and Move: shown so the person sees what an opened
 * pipeline offers, and never usable here, for one reason.
 */
export const notWrittenBack: Control = disabled(offerWords.notWrittenBack);
