// The server the sign-in screen signs in to: the build's default, or one the
// person chose in the server sheet. The choice is kept in the keychain beside
// the session, so it outlives a sign-out. The rules of the choice (the
// options, the URL normalising) are shared with the desktop app in
// @neokapi/bowrain-client; this file holds the storage and the hook.
import { serverChoiceKey, serverChoiceToStore, storedServerChoice } from "@neokapi/bowrain-client";
import * as SecureStore from "expo-secure-store";
import { useSyncExternalStore } from "react";

import { defaultServerUrl } from "./config";

let chosen: string | null = null;
const listeners = new Set<() => void>();

function emit() {
  for (const l of listeners) l();
}

/** Read the stored choice once at start-up. */
export async function loadServerChoice(): Promise<void> {
  try {
    chosen = storedServerChoice(await SecureStore.getItemAsync(serverChoiceKey));
  } catch {
    chosen = null;
  }
  emit();
}

/** Keep a server, or forget the choice with null. The default is never stored. */
export async function setServerChoice(url: string | null): Promise<void> {
  chosen = serverChoiceToStore(url, defaultServerUrl);
  if (chosen) await SecureStore.setItemAsync(serverChoiceKey, chosen);
  else await SecureStore.deleteItemAsync(serverChoiceKey);
  emit();
}

export function currentServer(): string {
  return chosen ?? defaultServerUrl;
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

/** The server to sign in to, and whether it is the build's default. */
export function useServerChoice(): { server: string; isDefault: boolean } {
  const server = useSyncExternalStore(subscribe, currentServer);
  return { server, isDefault: server === defaultServerUrl };
}
