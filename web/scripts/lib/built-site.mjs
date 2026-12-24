// The production build in a browser, for the audits beside this directory: a
// static server over web/build and the repository's one Playwright install,
// which the harness holds (override with HARNESS_NODE_MODULES). It drives the
// installed Google Chrome, so no browser is downloaded.

import { createRequire } from "node:module";
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { existsSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
export const repoRoot = path.resolve(here, "..", "..", "..");
export const buildDir = path.join(repoRoot, "web", "build");

const harnessModules =
  process.env.HARNESS_NODE_MODULES ?? path.join(repoRoot, "harness", "node_modules");
const { chromium } = createRequire(path.join(harnessModules, "x.js"))("playwright");

const MIME = {
  ".html": "text/html",
  ".js": "text/javascript",
  ".css": "text/css",
  ".json": "application/json",
  ".svg": "image/svg+xml",
  ".png": "image/png",
  ".ico": "image/x-icon",
  ".woff2": "font/woff2",
};

function serve(dir) {
  return createServer(async (req, res) => {
    try {
      const url = new URL(req.url ?? "/", "http://localhost");
      let p = path.join(dir, decodeURIComponent(url.pathname));
      if (existsSync(p) && !path.extname(p)) p = path.join(p, "index.html");
      if (!existsSync(p)) p = `${path.join(dir, decodeURIComponent(url.pathname))}.html`;
      if (!existsSync(p)) {
        res.writeHead(404).end("not found");
        return;
      }
      res.writeHead(200, { "content-type": MIME[path.extname(p)] ?? "application/octet-stream" });
      res.end(await readFile(p));
    } catch {
      res.writeHead(500).end();
    }
  });
}

/**
 * A context the analytics library takes for a visitor's. It sends nothing from
 * a browser that says it is driven by a script or has no window, and an audit
 * of what leaves the page has to run with it awake.
 */
export async function visitorContext(browser) {
  const page = await browser.newPage();
  const agent = await page.evaluate(() => navigator.userAgent);
  await page.close();
  const context = await browser.newContext({ userAgent: agent.replace("Headless", "") });
  await context.addInitScript(() =>
    Object.defineProperty(Navigator.prototype, "webdriver", { get: () => false }),
  );
  return context;
}

/** Runs an audit against the served build, and closes both after it. */
export async function withBuiltSite(audit) {
  if (!existsSync(path.join(buildDir, "index.html"))) {
    throw new Error(`no build at ${buildDir}; run \`vp run build\` in web/ first`);
  }
  const server = serve(buildDir);
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  try {
    return await audit(browser, `http://127.0.0.1:${server.address().port}`);
  } finally {
    await browser.close();
    server.close();
  }
}
