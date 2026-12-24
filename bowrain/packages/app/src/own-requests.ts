// The changes a page sends and reads again itself. The server relays each one
// as events on the request's id, to the page that sent it too, and these ask
// for nothing the page does not read already.

import type { WorkspaceChangeEvent } from "@neokapi/bowrain-client";
import { newEntityId } from "@neokapi/ui";

const own = new Set<string>();
/** The events of a request follow it closely, so the last ones are enough. */
const KEPT = 100;

/**
 * Reports whether an event is about a change this page sent and reads again
 * itself. The sender of a request chooses its id, and every member's page is
 * told it, so the event names the page's own user (`me`) too.
 */
export const isOwnChange = (
  { requestId, actor }: Pick<WorkspaceChangeEvent, "requestId" | "actor">,
  me: string,
) => me !== "" && actor === me && requestId !== undefined && own.has(requestId);

/**
 * Sends a change under an id of its own, and has `readAgain` read what it
 * changed once the server has answered. A refusal counts too: it can mean that
 * the page shows an old text.
 */
export async function ownRequest<T>(
  send: (requestId: string) => Promise<T>,
  readAgain: () => void,
): Promise<T> {
  const id = newEntityId();
  own.add(id);
  if (own.size > KEPT) own.delete(own.values().next().value!);
  try {
    return await send(id);
  } finally {
    readAgain();
  }
}
