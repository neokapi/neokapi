import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { defineConfig } from "@playwright/test";

import e2e from "./playwright.e2e.config";

/**
 * Records where each string of the app renders (render locations). It runs
 * the functional suite against a review build served by the dev server, which
 * stamps each string with its block, and writes the map the extractor's
 * `renderLocations` setting names. Whether that map is committed or produced
 * on each CI run is the setting's `kept`; this run is the same either way.
 *
 *   make bowrain-web-render-locations
 *
 * Seeding still goes to the server (BOWRAIN_SERVER_URL); the pages load from
 * the dev server, which proxies /api to it.
 */
const here = dirname(fileURLToPath(import.meta.url));
const extractConfig = resolve(here, "../../packages/app/neokapi-i18n.config.json");
const setting = (
  JSON.parse(readFileSync(extractConfig, "utf-8")) as { renderLocations?: { map?: string } }
).renderLocations;
if (!setting?.map) {
  throw new Error(`${extractConfig} has no renderLocations.map: nothing to write the locations to`);
}
process.env.KAPI_RENDER_LOCATIONS ??= resolve(dirname(extractConfig), setting.map);
process.env.BOWRAIN_SERVER_URL ??= "http://localhost:8080";

const port = Number(process.env.KAPI_RENDER_LOCATIONS_PORT ?? 5174);
const devURL = `http://localhost:${port}`;
process.env.BOWRAIN_URL ??= devURL;

export default defineConfig({
  ...e2e,
  globalSetup: "./e2e/helpers/render-locations-setup.ts",
  reporter: [["list"]],
  use: { ...e2e.use, baseURL: process.env.BOWRAIN_URL },
  webServer: {
    command: `vp dev --port ${port} --strictPort --open false`,
    url: devURL,
    env: { KAPI_REVIEW: "1" },
    reuseExistingServer: false,
    timeout: 120_000,
  },
});
