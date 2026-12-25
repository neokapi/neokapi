/**
 * Test utilities: a drop-in replacement for `@testing-library/react` whose
 * `render` / `renderHook` wrap the tree in a fresh QueryClientProvider.
 *
 * Desktop pages read server state through react-query, so every rendered tree
 * needs a client. Importing `render` from here (instead of directly from
 * `@testing-library/react`) provides one automatically, with retries off and a
 * throwaway cache per render for isolation.
 */

import {
  act,
  fireEvent,
  render as rtlRender,
  renderHook as rtlRenderHook,
  type RenderOptions,
  type RenderHookOptions,
} from "@testing-library/react";
import type { ReactElement, ReactNode } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

// Re-export everything else (screen, waitFor, fireEvent, within, act, …). The
// explicit `render`/`renderHook` below shadow the star-exported originals.
export * from "@testing-library/react";

function makeWrapper() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: 0, gcTime: 0 } },
  });
  return function Wrapper({ children }: { children: ReactNode }) {
    return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  };
}

export function render(ui: ReactElement, options?: RenderOptions) {
  return rtlRender(ui, { wrapper: makeWrapper(), ...options });
}

export function renderHook<Result, Props>(
  render: (props: Props) => Result,
  options?: RenderHookOptions<Props>,
) {
  return rtlRenderHook(render, { wrapper: makeWrapper(), ...options });
}

export function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((accept) => {
    resolve = accept;
  });
  return { promise, resolve };
}

/**
 * Starts a press of a key now, and returns what brings it to the window. A
 * browser can draw a page between the two, when the key that opens the page is
 * one of the page's own. jsdom stamps an event with another clock than a
 * browser.
 */
export function startPress(key: string): () => Promise<void> {
  const press = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true });
  Object.defineProperty(press, "timeStamp", { value: performance.now() });
  return () => act(async () => void document.body.dispatchEvent(press));
}

/** The browser's repeats of a key that is held, once per call. */
export function holdKey(key: string): Promise<void> {
  return act(async () => void fireEvent.keyDown(document.body, { key, repeat: true }));
}
