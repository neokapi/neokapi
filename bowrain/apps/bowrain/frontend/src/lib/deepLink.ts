// The link that opened the app, from when the system hands it over until the
// person has gone to its page or let it go. It waits through a start and a
// sign-in, so a link opens its page whatever the app was doing.
import { useSyncExternalStore } from "react";
import { Events } from "@wailsio/runtime";
import { Backend } from "../api/backend";

/** A page of a Bowrain server: the server's origin, and the address there. */
export interface DeepLink {
  server_url: string;
  path: string;
}

let waiting: DeepLink | null = null;
const listeners = new Set<() => void>();

function keep(link: DeepLink | null): void {
  waiting = link;
  for (const listener of listeners) listener();
}

/** The link that waits, or null. */
export function useDeepLink(): DeepLink | null {
  return useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => waiting,
  );
}

/** Lets the link go: its page is open, or the person does not want it. */
export function dropDeepLink(): void {
  keep(null);
}

/** Takes each link from the backend, the one that started the app included. */
export function followDeepLinks(): () => void {
  const take = () =>
    void Backend.TakeDeepLink()
      .then((link: DeepLink | null) => {
        if (link) keep(link);
      })
      // A link that cannot be read opens nothing.
      .catch(() => {});
  const cancel = Events.On("deep-link", take);
  take();
  return () => cancel?.();
}
