#!/usr/bin/env node
// assert-opened-file-stays.mjs — proves what the front page says about a file a
// visitor opens: it stays in the browser.
//
// Opens files that hold a marker and point at pictures, a style sheet and a
// link on another site. For each it asserts, over every request the page and
// its workers make:
//
//   - none leaves the page's own origin once the file is open;
//   - all are plain GETs with no body, and none carries the marker or the name
//     of the file in its address;
//   - the browser's storage holds nothing it did not hold before.
//
// The marker has to be on the page too: a file that failed to open would pass
// every other assertion.
//
// Build with an analytics key (POSTHOG_KEY=phc_test) to run it with analytics
// on, as the published site has it. The report says how many requests left the
// origin before the file was opened, so a run without analytics shows.
//
// Usage: node web/scripts/assert-opened-file-stays.mjs
// Needs a production build (web/build). Exits non-zero on any violation.

import { visitorContext, withBuiltSite } from "./lib/built-site.mjs";

const MARKER = "Zanzibarquokka";
const NAME = "quokkaledger";
const AWAY = "https://example.com";

const FILES = [
  {
    name: `${NAME}.md`,
    mimeType: "text/markdown",
    body: `# ${MARKER}\n\n![A chart](${AWAY}/chart.png) and [a link](${AWAY}/page).\n\n![Another](${AWAY}/other.svg "Title")\n`,
  },
  {
    name: `${NAME}.html`,
    mimeType: "text/html",
    body: `<!doctype html><html><head><title>${MARKER}</title><link rel="stylesheet" href="${AWAY}/a.css"></head><body><h1>${MARKER}</h1><p>Text <img src="${AWAY}/in.png" srcset="${AWAY}/in2.png 2x" alt="In a line"> after.</p><picture><source srcset="${AWAY}/wide.png"><img src="${AWAY}/block.png" alt="On its own"></picture></body></html>`,
  },
];

/** Every string the page keeps: storage, caches, databases and its own files. */
const readStorage = async () => {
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
  await walk(await navigator.storage.getDirectory(), "");
  return kept;
};

async function audit(browser, origin, file) {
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
  await page.goto(`${origin}/`, { waitUntil: "networkidle", timeout: 60_000 });
  // What the page itself has to send, such as a page view, is gone by now.
  await page.waitForTimeout(4_000);
  const before = requests.length;
  const away = requests.filter((r) => new URL(r.url).origin !== origin).length;
  const held = new Set(await page.evaluate(readStorage));

  await page.setInputFiles('main input[type="file"], header input[type="file"]', {
    name: file.name,
    mimeType: file.mimeType,
    buffer: Buffer.from(file.body),
  });
  const failures = [];
  await page
    .waitForFunction((marker) => document.body.innerText.includes(marker), MARKER, {
      timeout: 120_000,
    })
    .catch(() => failures.push(`the page never showed the file's text`));
  // A click on the words is what a script on the page could report.
  if (failures.length === 0) await page.getByText(MARKER).last().click();
  await page.waitForLoadState("networkidle");
  await page.waitForTimeout(5_000);

  for (const r of requests.slice(before)) {
    const local = r.url.startsWith("blob:") || r.url.startsWith("data:");
    if (!local && new URL(r.url).origin !== origin) failures.push(`left the origin: ${r.url}`);
    if (r.method !== "GET" || r.body) failures.push(`sent something: ${r.method} ${r.url}`);
    if (r.url.includes(MARKER) || r.url.includes(NAME)) failures.push(`named the file: ${r.url}`);
  }
  for (const value of await page.evaluate(readStorage)) {
    if (!held.has(value)) failures.push(`new in the browser's storage: ${value?.slice(0, 80)}`);
  }
  await context.close();
  return { requests: requests.length - before, away, failures };
}

const failed = await withBuiltSite(async (browser, origin) => {
  let count = 0;
  for (const file of FILES) {
    const result = await audit(browser, origin, file);
    console.log(
      `${result.failures.length ? "FAIL" : "PASS"} ${file.name}: ${result.requests} requests after opening; ${result.away} had left the origin before it`,
    );
    for (const failure of result.failures) console.log(`   ${failure}`);
    count += result.failures.length;
  }
  return count;
});
process.exit(failed ? 1 : 0);
