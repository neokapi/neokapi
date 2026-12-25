// The production build in a browser, for the audits beside this directory: a
// static server over web/build and Playwright, which drives the installed
// Google Chrome, so no browser is downloaded.
//
// DOCS_BASE_URL is the path the site was built for, as docusaurus.config.ts
// reads it. A preview of a pull request is built for a path of its own.

import { chromium } from "playwright";
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { existsSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
export const repoRoot = path.resolve(here, "..", "..", "..");
export const buildDir = path.join(repoRoot, "web", "build");
const base = process.env.DOCS_BASE_URL || "/";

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

/** How a build without an analytics key says so, and with one that no project has. */
const [NO_KEY, TEST_KEY] = ['posthogKey:""', 'posthogKey:"phc_test"'];

function serve(dir) {
  return createServer(async (req, res) => {
    try {
      const { pathname } = new URL(req.url ?? "/", "http://localhost");
      const asked = pathname.startsWith(base)
        ? decodeURIComponent(pathname.slice(base.length))
        : "";
      let p = path.join(dir, asked);
      if (existsSync(p) && !path.extname(p)) p = path.join(p, "index.html");
      if (!existsSync(p)) p = `${path.join(dir, asked)}.html`;
      if (!pathname.startsWith(base) || !existsSync(p)) {
        res.writeHead(404).end("not found");
        return;
      }
      res.writeHead(200, { "content-type": MIME[path.extname(p)] ?? "application/octet-stream" });
      const body = await readFile(p);
      // The published site has analytics and a preview has none. The audits are
      // about the published site, so the served copy gets a key.
      res.end(path.extname(p) === ".js" ? body.toString().replace(NO_KEY, TEST_KEY) : body);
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

/**
 * Runs an audit against the served build, and closes both after it. The audit
 * gets the browser and the address of the site, without a slash at its end.
 */
export async function withBuiltSite(audit) {
  if (!existsSync(path.join(buildDir, "index.html"))) {
    throw new Error(`no build at ${buildDir}; run \`vp run build\` in web/ first`);
  }
  const server = serve(buildDir);
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const browser = await chromium.launch({ channel: "chrome", headless: true });
  try {
    const { port } = server.address();
    return await audit(browser, `http://127.0.0.1:${port}${base.replace(/\/$/, "")}`);
  } finally {
    await browser.close();
    server.close();
  }
}
