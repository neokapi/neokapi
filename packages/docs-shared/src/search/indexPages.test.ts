import { execFileSync } from "node:child_process";
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { afterAll, beforeAll, describe, expect, it } from "vite-plus/test";
import type { Page } from "./results";

/** Runs the script on a small site, as the build of a docs site does. */
describe("indexPages", () => {
  let site = "";
  let output = "";

  beforeAll(() => {
    site = mkdtempSync(path.join(tmpdir(), "docs-search-"));
    output = path.join(site, "pagefind");
    const write = (file: string, title: string, body: string) => {
      mkdirSync(path.dirname(path.join(site, file)), { recursive: true });
      writeFileSync(
        path.join(site, file),
        `<html lang="en"><body><main><h1>${title}</h1>${body}</main></body></html>`,
      );
    };
    write("index.html", "Overview", "<p>Where to start.</p>");
    write("review.html", "Review", '<h2 id="phone">On your phone</h2><p>Review a change.</p>');
    write("developer/sync.html", "Sync", "<p>How a push is stored.</p>");
    execFileSync(process.execPath, [fileURLToPath(new URL("./indexPages.mjs", import.meta.url))], {
      input: JSON.stringify({
        outDir: site,
        output,
        baseUrl: "/docs/",
        routes: ["/docs/", "/docs/review", "/docs/developer/sync", "/docs/404.html"],
        internals: { paths: ["developer"], label: "Developers" },
        language: "en",
      }),
    });
  });
  afterAll(() => rmSync(site, { recursive: true, force: true }));

  it("lists every page under the name Pagefind gives it", () => {
    const pages = JSON.parse(readFileSync(path.join(output, "pages.json"), "utf8")) as Page[];
    const names = readdirSync(path.join(output, "fragment")).map((file) => path.parse(file).name);
    expect(pages.map((page) => page.id)).toEqual(names.sort());
    expect(
      pages.map(({ id: _, ...page }) => page).sort((a, b) => a.href.localeCompare(b.href)),
    ).toEqual([
      { title: "Overview", href: "/docs/" },
      { title: "Sync", href: "/docs/developer/sync", section: "Developers", internal: true },
      { title: "Review", href: "/docs/review", headings: true },
    ]);
  });
});
