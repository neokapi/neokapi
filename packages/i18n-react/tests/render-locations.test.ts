// @vitest-environment jsdom
/**
 * Render locations: the collector records each block a review build stamped
 * on a visible element, at its route and nearest landmark; the map it writes
 * is stable; and the extractor writes the places onto the blocks it names.
 */

import { readFileSync } from "node:fs";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vite-plus/test";

import type { Document } from "@neokapi/kapi-format";

import { applyRenderLocations } from "../src/commands/extract.ts";
import {
  RENDER_LOCATIONS_BINDING,
  RenderLocationMap,
  collectRenderLocations,
  locateRenderedBlocks,
  watchRenderLocations,
} from "../src/locations/index.ts";
import { tempDir } from "./temp-dir.ts";

// jsdom lays nothing out, so an element counts as visible unless it or an
// ancestor is `hidden`, as a browser's checkVisibility would answer.
const proto = Element.prototype as Element & { checkVisibility?: () => boolean };
beforeEach(() => {
  proto.checkVisibility = function (this: Element) {
    return !this.closest("[hidden]");
  };
});
afterEach(() => {
  Reflect.deleteProperty(proto, "checkVisibility");
  document.body.innerHTML = "";
  document.documentElement.removeAttribute("data-kapi-route");
});

describe("locateRenderedBlocks", () => {
  it("records each stamped block at the route and its nearest landmark", () => {
    document.documentElement.setAttribute("data-kapi-route", "/projects/$projectId/settings");
    document.body.innerHTML = `
      <nav aria-label="Project"><a data-kapi-id="tab">Settings</a></nav>
      <main>
        <h1 data-kapi-id="title">Settings</h1>
        <section aria-labelledby="acct"><h2 id="acct">Account / profile</h2>
          <button data-kapi-id="save">Save</button>
          <input data-kapi-attr="placeholder:ph aria-label:al" />
        </section>
        <div hidden><p data-kapi-id="closed">Not shown</p></div>
      </main>
      <div role="dialog" aria-label="Invite member"><button data-kapi-id="save">Save</button></div>`;

    const got = locateRenderedBlocks()
      .map((s) => `${s.hash} ${s.location}`)
      .sort();
    expect(got).toEqual([
      "al projects/$projectId/settings/region:Account - profile",
      "ph projects/$projectId/settings/region:Account - profile",
      "save projects/$projectId/settings/dialog:Invite member",
      "save projects/$projectId/settings/region:Account - profile",
      "tab projects/$projectId/settings/navigation:Project",
      "title projects/$projectId/settings/main",
    ]);
  });

  it("falls back to the URL path when the app names no route", () => {
    document.body.innerHTML = `<p data-kapi-id="x">Hello</p>`;
    expect(locateRenderedBlocks()).toEqual([{ hash: "x", location: "page" }]);
  });

  it("runs through a page driver as it is", async () => {
    document.body.innerHTML = `<main><p data-kapi-id="x">Hello</p></main>`;
    const page = { evaluate: async <R>(fn: () => R) => fn() };
    expect(await collectRenderLocations(page)).toEqual([{ hash: "x", location: "main" }]);
  });
});

describe("watchRenderLocations", () => {
  it("reports what each page shows as it changes, once per place", async () => {
    const map = new RenderLocationMap();
    const scripts: string[] = [];
    const context = {
      addInitScript: async (s: string) => scripts.push(s),
      exposeBinding: async (name: string, cb: (src: unknown, s: never[]) => unknown) => {
        (globalThis as Record<string, unknown>)[name] = (s: never[]) => cb(null, s);
      },
    };
    await watchRenderLocations(context, map);
    document.body.innerHTML = `<main><p data-kapi-id="x">Hello</p></main>`;
    // The script runs as a page's init script would: from its source text.
    new Function(scripts[0])();
    await new Promise((r) => setTimeout(r, 400));
    document.body.insertAdjacentHTML("beforeend", `<nav><a data-kapi-id="x">Hello</a></nav>`);
    await new Promise((r) => setTimeout(r, 400));
    delete (globalThis as Record<string, unknown>)[RENDER_LOCATIONS_BINDING];
    expect(map.toFile().locations).toEqual({ x: ["main", "navigation"] });
  });
});

describe("RenderLocationMap", () => {
  it("writes sorted keys and places, once each", () => {
    const map = new RenderLocationMap();
    map.add([
      { hash: "b", location: "settings/main" },
      { hash: "a", location: "home/main" },
      { hash: "b", location: "home/main" },
      { hash: "b", location: "settings/main" },
      { hash: "c", location: "bad\nline" },
    ]);
    const path = join(tempDir("kapi-locations"), "render-locations.json");
    map.write(path);
    expect(JSON.parse(readFileSync(path, "utf-8"))).toEqual({
      generator: "@neokapi/i18n-react",
      locations: { a: ["home/main"], b: ["home/main", "settings/main"] },
    });
  });
});

describe("applyRenderLocations", () => {
  const docs = (): Document[] =>
    [
      {
        id: "src/Page.tsx",
        documentType: "jsx",
        path: "src/Page.tsx",
        blocks: [
          { id: "1", hash: "save", properties: { file: "src/Page.tsx", line: 1 } },
          { id: "2", hash: "unseen", properties: { file: "src/Page.tsx", line: 2 } },
        ],
      },
    ] as unknown as Document[];
  const quiet = () => {
    const lines: string[] = [];
    return {
      lines,
      log: {
        warn: (m: string) => lines.push(`warn ${m}`),
        log: (m: string) => lines.push(`log ${m}`),
      },
    };
  };
  const mapAt = (locations: Record<string, string[]>) => {
    const dir = tempDir("kapi-locations");
    const map = new RenderLocationMap();
    for (const [hash, places] of Object.entries(locations))
      map.add(places.map((location) => ({ hash, location })));
    map.write(join(dir, "render-locations.json"));
    return join(dir, "neokapi-i18n.config.json");
  };

  it("writes the places onto the blocks the map names, and only those", () => {
    const config = mapAt({ save: ["settings/main", "home/main"] });
    const d = docs();
    const { lines, log } = quiet();
    expect(applyRenderLocations(d, { map: "render-locations.json" }, config, log)).toEqual({
      located: 1,
      unknown: 0,
    });
    expect(d[0].blocks[0].properties.renderLocations).toEqual(["home/main", "settings/main"]);
    expect(d[0].blocks[1].properties.renderLocations).toBeUndefined();
    expect(lines).toEqual([]);
  });

  it("warns about a committed map that is missing or names strings gone from the source", () => {
    const { lines, log } = quiet();
    applyRenderLocations(
      docs(),
      { map: "none.json", kept: "committed" },
      join(tempDir("kapi-locations"), "c.json"),
      log,
    );
    expect(lines).toHaveLength(1);
    expect(lines[0]).toMatch(/^warn .*is missing\. Run the collector and commit the map\.$/);

    const stale = quiet();
    const config = mapAt({ save: ["home/main"], gone: ["home/main"] });
    expect(
      applyRenderLocations(docs(), { map: "render-locations.json" }, config, stale.log).unknown,
    ).toBe(1);
    expect(stale.lines).toEqual([
      "warn Render locations: 1 entry names a string no longer in the source. Run the collector again and commit the map.",
    ]);
  });

  it("reports a generated map that is not there yet as information, and never as stale", () => {
    const missing = quiet();
    applyRenderLocations(
      docs(),
      { map: "none.json", kept: "generated" },
      join(tempDir("kapi-locations"), "c.json"),
      missing.log,
    );
    expect(missing.lines).toHaveLength(1);
    expect(missing.lines[0]).toMatch(/^log /);

    const present = quiet();
    const config = mapAt({ save: ["home/main"], gone: ["home/main"] });
    applyRenderLocations(
      docs(),
      { map: "render-locations.json", kept: "generated" },
      config,
      present.log,
    );
    expect(present.lines).toEqual([]);
  });

  it("refuses a kept value it does not know", () => {
    expect(() =>
      applyRenderLocations(docs(), { map: "m.json", kept: "ci" as never }, null),
    ).toThrow(/renderLocations\.kept/);
  });
});
