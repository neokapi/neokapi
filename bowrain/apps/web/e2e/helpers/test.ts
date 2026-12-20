/**
 * The Playwright `test` every spec uses. With KAPI_RENDER_LOCATIONS naming a
 * file (playwright.locations.config.ts sets it), each page the suite opens is
 * watched for the strings it shows, and the places they show are written to
 * that file when the worker ends. Otherwise it is Playwright's own `test`.
 */
import { test as base } from "@playwright/test";
import {
  RenderLocationMap,
  readRenderLocations,
  watchRenderLocations,
} from "@neokapi/i18n-react/locations";

const out = process.env.KAPI_RENDER_LOCATIONS;

export const test = base.extend<
  { renderLocations: void },
  { renderLocationMap: RenderLocationMap | null }
>({
  renderLocationMap: [
    // oxlint-disable-next-line no-empty-pattern -- Playwright reads the fixture's dependencies from this pattern.
    async ({}, use) => {
      const map = out ? new RenderLocationMap() : null;
      await use(map);
      if (!map || !out) return;
      // A worker that restarts after a failure joins the map an earlier
      // worker of this run wrote; the run's setup removed any older map.
      const earlier = readRenderLocations(out);
      if (earlier) map.addFile(earlier);
      map.write(out);
    },
    { scope: "worker" },
  ],
  renderLocations: [
    async ({ context, renderLocationMap }, use) => {
      if (renderLocationMap) await watchRenderLocations(context, renderLocationMap);
      await use();
    },
    { auto: true },
  ],
});

export { expect } from "@playwright/test";
export type { Page } from "@playwright/test";
