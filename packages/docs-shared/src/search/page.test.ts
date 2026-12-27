import { describe, expect, it } from "vite-plus/test";
import { indexedPage, liesBelow, searchPage } from "./page.mjs";

const crumbs = (...names: string[]) =>
  `<nav class="theme-doc-breadcrumbs x" aria-label="Breadcrumbs"><ul>${names
    .map((name) => `<li><span class="breadcrumbs__link">${name}</span></li>`)
    .join("")}</ul></nav>`;
const page = (head: string, body: string) =>
  `<html><head>${head}</head><body><main class="m">${body}</main></body></html>`;

describe("searchPage", () => {
  it.each([
    ["/docs/", "/docs/", ""],
    ["/docs/server/review", "/docs/", "server/review"],
    ["/docs/server/", "/docs/", "server"],
    ["/docs/404.html", "/docs/", null],
    ["/elsewhere", "/docs/", null],
  ])("maps %s below %s to %s", (route, baseUrl, want) => {
    expect(searchPage(route, baseUrl)).toBe(want);
  });
});

describe("liesBelow", () => {
  it("matches whole parts of an address", () => {
    expect(liesBelow("developer", ["developer"])).toBe(true);
    expect(liesBelow("developer/sync", ["developer"])).toBe(true);
    expect(liesBelow("developers", ["developer"])).toBe(false);
  });
});

describe("indexedPage", () => {
  it("adds the group of the menu", () => {
    const html = page("", `${crumbs("Work in Bowrain", "Review")}<p>Text</p>`);
    expect(indexedPage(html)).toContain(
      '<main class="m"><span data-pagefind-ignore data-pagefind-meta="section">Work in Bowrain</span>',
    );
  });

  it("leaves a page in no group as it is", () => {
    const html = page("", `${crumbs("Overview")}<p>Text</p>`);
    expect(indexedPage(html)).toBe(html);
    expect(indexedPage(page("", "<p>Text</p>"))).toBe(page("", "<p>Text</p>"));
  });

  it("marks a page about the internals, whatever its group", () => {
    const html = page("", crumbs("Sync", "Push"));
    expect(indexedPage(html, "Developers")).toContain(
      'data-pagefind-meta="section, internal">Developers</span>',
    );
    expect(indexedPage(html, "Developers")).not.toContain('meta="section">Sync');
  });

  it("puts the keywords after the text", () => {
    const html = page(
      '<meta data-rh="true" name="keywords" content="terms,glossary">',
      "<p>Text</p>",
    );
    expect(indexedPage(html)).toContain("<p>Text</p><p>terms, glossary</p></main>");
  });
});
