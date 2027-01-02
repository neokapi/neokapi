#!/usr/bin/env node
// assert-opened-file-stays.mjs — proves what the front page says about a file a
// visitor opens: it stays in the browser.
//
// Opens files that hold a marker and point at pictures, a style sheet and a
// link on another site, adds a word, takes the fix it offers and downloads the
// result. For each file it asserts, over every request the page and its workers
// make:
//
//   - none leaves the page's own origin, before or after the file is open;
//   - all are plain GETs with no body, and none carries the marker or the name
//     of the file in its address;
//   - the browser's storage holds nothing it did not hold before.
//
// The marker has to be on the page too: a file that failed to open would pass
// every other assertion. The download has to be the file with the one word
// changed.
//
// The site counts no visits with a script, so that it needs no consent banner.
// A page that contacts another service before the file is opened fails too. The
// CDN with our own files is the exception (DOCS_CDN_URL, as in the build).
//
// Usage: node web/scripts/assert-opened-file-stays.mjs
// Needs a production build (web/build) with the engine beside it. Set
// DOCS_BASE_URL to what it was built with. Exits non-zero on any violation.

import { readFile } from "node:fs/promises";
import { visitorContext, withBuiltSite } from "./lib/built-site.mjs";

const MARKER = "Zanzibarquokka";
const NAME = "quokkaledger";
const AWAY = "https://example.com";
/** Where the built site loads its own large files from, when that is not its origin. */
const CDN = process.env.DOCS_CDN_URL ? new URL(process.env.DOCS_CDN_URL).origin : null;
/** The word the audit replaces, and the one it puts there. */
const [OLD, NEW] = ["wombatseller", "wombatpartner"];

const FILES = [
  {
    name: `${NAME}.md`,
    mimeType: "text/markdown",
    body: `# ${MARKER}\n\n![A chart](${AWAY}/chart.png) and [a link](${AWAY}/page).\n\nOne  ${OLD}.\n\n![Another](${AWAY}/other.svg "Title")\n`,
  },
  {
    name: `${NAME}.html`,
    mimeType: "text/html",
    body: `<!doctype html><html><head><title>${MARKER}</title><link rel="stylesheet" href="${AWAY}/a.css"></head><body><h1>${MARKER}</h1><p>Text <img src="${AWAY}/in.png" srcset="${AWAY}/in2.png 2x" alt="In a line"> after.</p>\n<p>One  ${OLD}.</p><picture><source srcset="${AWAY}/wide.png"><img src="${AWAY}/block.png" alt="On its own"></picture></body></html>`,
  },
];

/** What stands for the page's own files when the browser does not give them. */
const UNREAD = "own files: not checked";

/** Every string the page keeps: storage, caches, databases and its own files. */
const readStorage = async (unread) => {
  const kept = [];
  for (const store of [localStorage, sessionStorage]) {
    for (let i = 0; i < store.length; i++) kept.push(store.key(i), store.getItem(store.key(i)));
  }
  kept.push(document.cookie);
  for (const db of await indexedDB.databases()) kept.push(`indexedDB ${db.name}`);
  for (const name of await caches.keys()) {
    for (const req of await (await caches.open(name)).keys()) kept.push(req.url);
  }
  const walk = async (dir, at) => {
    for await (const [name, handle] of dir.entries()) {
      kept.push(`${at}/${name}`);
      if (handle.kind === "directory") await walk(handle, `${at}/${name}`);
      else {
        // A file the engine holds open refuses a reader; say so and go on.
        const file = await handle.getFile().catch(() => null);
        kept.push(file ? new TextDecoder("latin1").decode(await file.arrayBuffer()) : "unreadable");
      }
    }
  };
  // Some browsers refuse a page its own files, as in a private window.
  const files = await navigator.storage.getDirectory().catch(() => null);
  if (files) await walk(files, "");
  else kept.push(unread);
  return kept;
};

/** Forbids OLD, takes the fix the page offers, and returns the file it downloads. */
async function fixAndDownload(page, file) {
  const [say, not] = [0, 1].map((i) => page.locator("aside form input").nth(i));
  await say.fill(NEW);
  await not.fill(OLD);
  await not.press("Enter");
  // The finding itself says the same until its fix is ready.
  await page.getByRole("button", { name: `Use “${NEW}”`, exact: true }).click();
  const [download] = await Promise.all([
    page.waitForEvent("download"),
    page.getByRole("button", { name: "Download" }).click(),
  ]);
  if (download.suggestedFilename() !== file.name) throw new Error(download.suggestedFilename());
  return readFile(await download.path(), "utf8");
}

async function audit(browser, site, file) {
  const { origin } = new URL(site);
  const context = await visitorContext(browser);
  const requests = [];
  context.on("request", (r) =>
    requests.push({ url: r.url(), method: r.method(), body: r.postData() }),
  );
  context.on("websocket", (w) => requests.push({ url: w.url(), method: "WebSocket", body: null }));
  // Nothing is really fetched from another site, whatever the page asks for.
  await context.route(
    (url) => url.origin !== origin,
    (route) =>
      route.fulfill({ status: 200, headers: { "access-control-allow-origin": "*" }, body: "{}" }),
  );
  const page = await context.newPage();
  await page.goto(`${site}/`, { waitUntil: "networkidle", timeout: 60_000 });
  // A script that counts visits sends its events in a batch, a few seconds after
  // the page has loaded.
  await page.waitForTimeout(6_000);
  const before = requests.length;
  const away = requests.filter((r) => ![origin, CDN].includes(new URL(r.url).origin));
  const held = new Set(await page.evaluate(readStorage, UNREAD));

  await page.setInputFiles('main input[type="file"], header input[type="file"]', {
    name: file.name,
    mimeType: file.mimeType,
    buffer: Buffer.from(file.body),
  });
  const failures = away.map((r) => `contacted another service: ${r.method} ${r.url}`);
  const opened = failures.length;
  await page
    .waitForFunction((marker) => document.body.innerText.includes(marker), MARKER, {
      timeout: 120_000,
    })
    .catch(() => failures.push(`the page never showed the file's text`));
  // A click on the words is what a script on the page could report.
  if (failures.length === opened) await page.getByText(MARKER).last().click();
  if (failures.length === opened) {
    await fixAndDownload(page, file).then(
      (got) => got !== file.body.replace(OLD, NEW) && failures.push(`downloaded: ${got}`),
      (e) => failures.push(`no fixed file: ${e.message.split("\n")[0]}`),
    );
  }
  await page.waitForLoadState("networkidle");
  await page.waitForTimeout(5_000);

  for (const r of requests.slice(before)) {
    const local = r.url.startsWith("blob:") || r.url.startsWith("data:");
    if (!local && new URL(r.url).origin !== origin) failures.push(`left the origin: ${r.url}`);
    if (r.method !== "GET" || r.body) failures.push(`sent something: ${r.method} ${r.url}`);
    if ([MARKER, NAME, OLD, NEW].some((word) => r.url.includes(word))) {
      failures.push(`named the file: ${r.url}`);
    }
  }
  for (const value of await page.evaluate(readStorage, UNREAD)) {
    if (!held.has(value)) failures.push(`new in the browser's storage: ${value?.slice(0, 80)}`);
  }
  await context.close();
  return { requests: requests.length - before, failures, unread: held.has(UNREAD) };
}

const failed = await withBuiltSite(async (browser, site) => {
  let count = 0;
  for (const file of FILES) {
    const result = await audit(browser, site, file);
    console.log(
      `${result.failures.length ? "FAIL" : "PASS"} ${file.name}: ${result.requests} requests after opening${result.unread ? `; ${UNREAD}` : ""}`,
    );
    for (const failure of result.failures) console.log(`   ${failure}`);
    count += result.failures.length;
  }
  return count;
});
process.exit(failed ? 1 : 0);
