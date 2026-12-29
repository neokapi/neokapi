import { spawn } from "node:child_process";
import { readFile } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

/**
 * @typedef {object} Internals
 * @property {string[]} paths Where the pages about how the product is built lie,
 *   as "developer" or "contribute".
 * @property {string} label What the results show beside the title of such a page.
 */

/**
 * A Docusaurus plugin that writes a search index into the build of each locale.
 * DocsSearch reads the index in the browser, so a search sends nothing to a
 * service. The index is split into small files, and a search loads the few it
 * needs. `docusaurus start` builds no pages, so it has no index.
 *
 * The files lie under the version of Pagefind. Some of them keep their name
 * when their content changes, and the web servers let a browser cache them for
 * a year.
 *
 * @param {{ i18n: { currentLocale: string } }} context
 * @param {{ internals?: Internals }} options The pages of `internals` come after
 *   the others in the results.
 */
export default async function docsSearchPlugin(context, { internals }) {
  const directory = `pagefind/${await pagefindVersion()}`;
  // Pagefind has no "nb". The pseudo-locales are English with marks.
  const language = context.i18n.currentLocale === "nb" ? "no" : "en";
  return {
    name: "docs-search",

    contentLoaded({ actions }) {
      actions.setGlobalData({ directory, language });
    },

    async postBuild({ outDir, routesPaths, baseUrl }) {
      await indexPages({
        outDir,
        output: path.join(outDir, directory),
        baseUrl,
        routes: routesPaths,
        internals,
        language,
      });
    },
  };
}

/**
 * Runs indexPages.mjs in a process of its own. Docusaurus loads this plugin
 * through a transpiler that turns `import()` into `require()`, and Pagefind is
 * an ES module only.
 */
function indexPages(job) {
  const script = fileURLToPath(new URL("./indexPages.mjs", import.meta.url));
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [script], { stdio: ["pipe", "inherit", "inherit"] });
    child.on("error", reject);
    child.on("exit", (code) =>
      code === 0 ? resolve() : reject(new Error(`docs search: the index failed (exit ${code})`)),
    );
    child.stdin.end(JSON.stringify(job));
  });
}

async function pagefindVersion() {
  // The package exports its entry point only, so its package.json is looked for
  // in the directories above this file.
  let above = path.dirname(fileURLToPath(import.meta.url));
  for (;;) {
    const file = path.join(above, "node_modules", "pagefind", "package.json");
    try {
      return JSON.parse(await readFile(file, "utf8")).version;
    } catch (error) {
      if (error.code !== "ENOENT") throw error;
    }
    if (path.dirname(above) === above) throw new Error("docs search: pagefind is not installed");
    above = path.dirname(above);
  }
}
