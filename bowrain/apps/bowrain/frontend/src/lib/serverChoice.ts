// Where the desktop app keeps the server choice. The rules of the choice
// (the options, the URL normalising, the deep-link verdict) are shared with
// the mobile app in @neokapi/bowrain-client; this file holds only the storage.
//
// The default comes from the backend (GetDefaultServerURL), which answers
// with BOWRAIN_SERVER_URL when the environment sets it, so an organisation
// that runs its own server can preset it, and with Bowrain Cloud otherwise.
// The choice is the server the next sign-in uses; a signed-in session stays on
// its own server. The last choice is kept in the webview's storage, so it
// outlives a sign-out and a restart. The default is never stored.
import { serverChoiceKey, serverChoiceToStore, storedServerChoice } from "@neokapi/bowrain-client";

/** Whether this is a development build, where the local stack is offered. */
export const devBuild: boolean = import.meta.env.DEV;

/** The stored choice, or null when the person has not chosen one. */
export function loadServerChoice(storage: Pick<Storage, "getItem"> = localStorage): string | null {
  try {
    return storedServerChoice(storage.getItem(serverChoiceKey));
  } catch {
    return null;
  }
}

/**
 * Keep a server as the choice, or forget it with null. A server equal to the
 * default is forgotten too, so a changed default reaches everyone who never
 * chose another server.
 */
export function saveServerChoice(
  url: string | null,
  defaultUrl: string,
  storage: Pick<Storage, "setItem" | "removeItem"> = localStorage,
): void {
  const next = serverChoiceToStore(url, defaultUrl);
  try {
    if (next) storage.setItem(serverChoiceKey, next);
    else storage.removeItem(serverChoiceKey);
  } catch {
    /* storage unavailable: the choice lasts for this window only */
  }
}
