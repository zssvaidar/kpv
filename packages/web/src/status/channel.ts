// The status channel payload (#35), narrowed: the channel envelope's
// payload is an open object by design (schema/channel.schema.json), and
// this is the one place its status shape is checked before any of it
// reaches a view.

import type { ChannelMessage, StatusPayload } from '@kpv/schema';
import { statusPayloadSchema } from '@kpv/schema';

/** A pipeline's derived runtime state, as the agent reports it. */
export type RuntimeStatus = StatusPayload;

/**
 * Reads one channel message as a runtime status: null when it is another
 * kind, 'unreadable' when it is a status the schema refuses.
 */
export function parseStatus(
  message: ChannelMessage,
): RuntimeStatus | 'unreadable' | null {
  if (message.kind !== 'status') return null;
  const parsed = statusPayloadSchema.safeParse(message.payload);
  if (!parsed.success) return 'unreadable';
  return parsed.data as RuntimeStatus;
}
