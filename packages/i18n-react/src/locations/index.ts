/**
 * Render locations: where each string of an app was seen in the running
 * product. A test driver walks a review build (`review: true`) and records
 * each stamped block with its route and nearest landmark; the extractor
 * writes the places onto the blocks (`renderLocations`), and kapi reads them
 * as the `render.location` signal a recipe selector places blocks by.
 *
 * The map file is the same whether a project commits it beside its catalogs
 * or produces it on each CI run: the extractor's `renderLocations.kept`
 * setting says which, and only changes what the extractor reports when the
 * map is missing or out of date.
 */

import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";

import { locateRenderedBlocks } from "./browser.ts";
import type { RenderLocationSighting } from "./browser.ts";

export { locateRenderedBlocks };
export type { RenderLocationSighting };

/** The generator a map file names. */
export const RENDER_LOCATIONS_GENERATOR = "@neokapi/i18n-react";

/** The on-disk form of a render-location map. */
export interface RenderLocationFile {
  generator: string;
  /** Block hash → the places it was seen, sorted, without repeats. */
  locations: Record<string, string[]>;
}

/**
 * The extractor setting that names a project's map, in the extract config
 * (`--config`):
 *
 * - `map`: the map file, relative to the config file.
 * - `kept`: `committed` when the map is reviewed in pull requests beside the
 *   catalogs, `generated` when CI produces it on each run before extracting.
 *   A committed map that is missing or names strings no longer in the source
 *   is reported as a warning; a generated one that is missing is reported
 *   once, as information.
 */
export interface RenderLocationsSetting {
  map: string;
  kept?: "committed" | "generated";
}

/** Anything that runs a function in a page, as Playwright's `Page` does. */
export interface PageLike {
  evaluate<R>(fn: () => R): Promise<R>;
}

/** Records the blocks the page shows now, with where it shows them. */
export function collectRenderLocations(page: PageLike): Promise<RenderLocationSighting[]> {
  return page.evaluate(locateRenderedBlocks);
}

/** The name of the binding a watched page reports its sightings through. */
export const RENDER_LOCATIONS_BINDING = "__kapiRenderLocations";

/** A browser context that can run a script in each page and hear from it, as Playwright's `BrowserContext` can. */
export interface ContextLike {
  addInitScript(script: string): Promise<unknown>;
  exposeBinding(
    name: string,
    callback: (source: unknown, sightings: RenderLocationSighting[]) => unknown,
  ): Promise<unknown>;
}

/**
 * The script that watches a page for the blocks it shows: on load and after
 * each change to the page (debounced), it reports each block at each place
 * not reported before, through the RENDER_LOCATIONS_BINDING binding.
 */
export function renderLocationWatcher(): string {
  return `(() => {
  const report = globalThis[${JSON.stringify(RENDER_LOCATIONS_BINDING)}];
  if (typeof report !== "function") return;
  const locate = ${locateRenderedBlocks.toString()};
  const reported = new Set();
  let timer = 0;
  const run = () => {
    timer = 0;
    const fresh = [];
    for (const s of locate()) {
      const key = s.hash + "\u0000" + s.location;
      if (reported.has(key)) continue;
      reported.add(key);
      fresh.push(s);
    }
    if (fresh.length > 0) report(fresh);
  };
  const schedule = () => { if (!timer) timer = setTimeout(run, 250); };
  const start = () => {
    new MutationObserver(schedule).observe(document.documentElement, {
      subtree: true, childList: true, attributes: true, characterData: true,
    });
    schedule();
  };
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", start);
  else start();
})();`;
}

/**
 * Watches every page of the context, adding each block it shows, at the
 * place it shows it, to the map. A test suite run with it records the screens
 * it visits; a page the suite never opens records nothing.
 */
export async function watchRenderLocations(
  context: ContextLike,
  map: RenderLocationMap,
): Promise<void> {
  await context.exposeBinding(RENDER_LOCATIONS_BINDING, (_source, sightings) => {
    if (Array.isArray(sightings)) map.add(sightings);
  });
  await context.addInitScript(renderLocationWatcher());
}

/**
 * The places a run of the collector saw each block. A run writes the map it
 * saw, whole: a place no longer seen drops out, so the map stays current.
 */
export class RenderLocationMap {
  private readonly byHash = new Map<string, Set<string>>();

  /** Adds the places a map file records, as from an earlier worker of the same run. */
  addFile(file: RenderLocationFile): void {
    for (const [hash, places] of Object.entries(file.locations)) {
      this.add(places.map((location) => ({ hash, location })));
    }
  }

  add(sightings: readonly RenderLocationSighting[]): void {
    for (const { hash, location } of sightings) {
      if (!hash || !location || location.includes("\n")) continue;
      let places = this.byHash.get(hash);
      if (!places) this.byHash.set(hash, (places = new Set()));
      places.add(location);
    }
  }

  get size(): number {
    return this.byHash.size;
  }

  toFile(): RenderLocationFile {
    const locations: Record<string, string[]> = {};
    for (const hash of [...this.byHash.keys()].sort()) {
      locations[hash] = [...this.byHash.get(hash)!].sort();
    }
    return { generator: RENDER_LOCATIONS_GENERATOR, locations };
  }

  /** Writes the map, keys and places sorted, so one run writes one set of bytes. */
  write(path: string): void {
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, JSON.stringify(this.toFile(), null, 2) + "\n");
  }
}

/** Reads a map file, or returns null when there is none. */
export function readRenderLocations(path: string): RenderLocationFile | null {
  if (!existsSync(path)) return null;
  const parsed = JSON.parse(readFileSync(path, "utf-8")) as Partial<RenderLocationFile>;
  if (!parsed || typeof parsed.locations !== "object" || parsed.locations === null) {
    throw new Error(`${path}: not a render-location map (no "locations" object)`);
  }
  return { generator: parsed.generator ?? "", locations: parsed.locations };
}
