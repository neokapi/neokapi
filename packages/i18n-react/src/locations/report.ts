/**
 * The render-location reporter for an app with no DOM to walk, such as a
 * React Native app. It records each block the runtime looks up with the route
 * being rendered, and posts what it saw to a collector, in batches. A Metro
 * server set up with `withRenderLocations` (`./metro`) is one.
 *
 * It uses only `fetch` and timers, so it runs on a phone as in a browser.
 */

import { setLookupObserver } from "../runtime/index.ts";
import type { RenderLocationSighting } from "./browser.ts";

/** The path a collector takes sightings on. */
export const RENDER_LOCATIONS_PATH = "/__kapi/render-locations";

export interface RenderLocationReporterOptions {
  /** The collector's address, such as `http://localhost:8081/__kapi/render-locations`. */
  endpoint: string;
  /** The route being rendered now, as a pattern: `[ws]/[project]`. */
  route: () => string;
  /** How long sightings wait before they are posted, in milliseconds. */
  flushMs?: number;
  /** The `fetch` to post with; the global one by default. */
  fetch?: (
    url: string,
    init: { method: string; headers: Record<string, string>; body: string },
  ) => Promise<unknown>;
}

/**
 * Starts recording. Each block is reported once per route. Returns a function
 * that stops recording and posts what is still waiting.
 */
export function reportRenderLocations(options: RenderLocationReporterOptions): () => Promise<void> {
  const post = options.fetch ?? ((url, init) => fetch(url, init));
  const reported = new Set<string>();
  let waiting: RenderLocationSighting[] = [];
  let timer: ReturnType<typeof setTimeout> | null = null;

  const flush = async (): Promise<void> => {
    timer = null;
    if (waiting.length === 0) return;
    const sightings = waiting;
    waiting = [];
    try {
      await post(options.endpoint, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ sightings }),
      });
    } catch {
      // A collector that is not there loses this batch; the app goes on.
    }
  };

  setLookupObserver((hash) => {
    const location = options.route() || "index";
    const key = `${hash}\u0000${location}`;
    if (reported.has(key)) return;
    reported.add(key);
    waiting.push({ hash, location });
    timer ??= setTimeout(() => void flush(), options.flushMs ?? 1000);
  });

  return async () => {
    setLookupObserver(null);
    if (timer) clearTimeout(timer);
    await flush();
  };
}
