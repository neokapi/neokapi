// Writes the search index of one built site. plugin.mjs starts it, with the job
// as JSON on standard input: { outDir, output, baseUrl, routes, internals,
// language }.
import { readFile } from "node:fs/promises";
import path from "node:path";
import { text } from "node:stream/consumers";
import { close, createIndex } from "pagefind";
import { indexedPage, liesBelow, searchPage } from "./page.mjs";

/** What stands around the text of a page, and the controls inside it. */
const EXCLUDED = [
  ".theme-doc-breadcrumbs",
  ".theme-doc-toc-desktop",
  ".theme-doc-toc-mobile",
  ".theme-doc-sidebar-container",
  ".theme-doc-footer",
  ".pagination-nav",
  ".hash-link",
  "button",
  "svg",
];

const job = JSON.parse(await text(process.stdin));

const { index } = check(
  await createIndex({
    rootSelector: "main",
    excludeSelectors: EXCLUDED,
    forceLanguage: job.language,
  }),
);
let pages = 0;
for (const route of job.routes) {
  const page = searchPage(route, job.baseUrl);
  const html = page === null ? null : await readPage(page);
  if (html === null) continue;
  const { internals } = job;
  const internal = internals && liesBelow(page, internals.paths) ? internals.label : undefined;
  check(await index.addHTMLFile({ url: `/${page}`, content: indexedPage(html, internal) }), page);
  pages++;
}
if (pages === 0) throw new Error(`docs search: no page of ${job.outDir} was found`);
check(await index.writeFiles({ outputPath: job.output }));
await close();
console.log(`[docs-search] ${pages} pages in the index`);

function check(answer, page = "") {
  if (answer.errors.length > 0) {
    throw new Error(`docs search: ${page} ${answer.errors.join("; ")}`);
  }
  return answer;
}

async function readPage(page) {
  const files = page === "" ? ["index.html"] : [`${page}.html`, path.join(page, "index.html")];
  for (const file of files) {
    try {
      return await readFile(path.join(job.outDir, file), "utf8");
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
  }
  return null;
}
