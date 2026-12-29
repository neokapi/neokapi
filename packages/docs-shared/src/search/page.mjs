/**
 * The address of a route below the root of the site, or null for a route that is
 * no page to find: the 404 page, or one outside the site.
 *
 * @param {string} route
 * @param {string} baseUrl
 * @returns {string | null}
 */
export function searchPage(route, baseUrl) {
  if (!route.startsWith(baseUrl)) return null;
  const page = route.slice(baseUrl.length).replace(/\/$/, "");
  return page === "404.html" || page === "404" ? null : page;
}

/**
 * Whether a page lies below one of the paths.
 *
 * @param {string} page
 * @param {string[]} paths
 * @returns {boolean}
 */
export function liesBelow(page, paths) {
  return paths.some((path) => page === path || page.startsWith(`${path}/`));
}

/**
 * The page as the index takes it. Two things are added to the text:
 *
 * - The group of the menu the page stands in, which a result shows beside its
 *   title. It is the first entry of the breadcrumbs. A page in no group has only
 *   itself there. A page about the internals shows `internal` in its place.
 * - The keywords of the page, so that a search for a word the page avoids, such
 *   as "glossary", finds it. They stand last, where an excerpt shows them only
 *   when nothing else on the page matches.
 *
 * @param {string} html
 * @param {string} [internal] The label of the pages about the internals, when
 *   this is one of them.
 * @returns {string}
 */
export function indexedPage(html, internal) {
  const section = internal ?? menuGroup(html);
  const keywords = /<meta [^>]*name="keywords"[^>]*content="([^"]*)"/.exec(html)?.[1];
  let page = html;
  if (section) {
    const mark = internal ? "section, internal" : "section";
    page = page.replace(
      /<main[^>]*>/,
      (main) => `${main}<span data-pagefind-ignore data-pagefind-meta="${mark}">${section}</span>`,
    );
  }
  if (keywords) {
    page = page.replace(/<\/main>/, (end) => `<p>${keywords.replaceAll(",", ", ")}</p>${end}`);
  }
  return page;
}

/** What Pagefind writes before the JSON in each of its files. */
const SIGNATURE = "pagefind_dcd";

/**
 * A page as pages.json lists it.
 *
 * @param {string} id The name of the page in the results of Pagefind.
 * @param {string} file The unpacked file Pagefind keeps for the page.
 * @param {string} baseUrl
 * @returns {import("./results").Page}
 */
export function listedPage(id, file, baseUrl) {
  if (!file.startsWith(SIGNATURE)) throw new Error(`docs search: ${id} is no page of Pagefind`);
  const { url, meta, anchors } = JSON.parse(file.slice(SIGNATURE.length));
  return {
    id,
    title: meta.title ?? url,
    href: baseUrl + url.replace(/^\//, ""),
    section: meta.section,
    internal: meta.internal === undefined ? undefined : true,
    headings: anchors.length > 0 ? true : undefined,
  };
}

/** @param {string} html */
function menuGroup(html) {
  const nav = /<nav[^>]*class="[^"]*theme-doc-breadcrumbs[^"]*"[\s\S]*?<\/nav>/.exec(html);
  if (!nav) return undefined;
  const entries = [...nav[0].matchAll(/class="breadcrumbs__link"[^>]*>([\s\S]*?)<\/(?:span|a)>/g)]
    .map((entry) => entry[1].replace(/<[^>]*>/g, "").trim())
    .filter(Boolean);
  return entries.length > 1 ? entries[0] : undefined;
}
