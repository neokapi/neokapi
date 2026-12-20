/**
 * The render-location reporter for apps with no DOM, and the Metro collector
 * it posts to.
 */

import { EventEmitter } from "node:events";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vite-plus/test";

import { renderLocationsMiddleware, withRenderLocations } from "../src/locations/metro.ts";
import type { MetroServerConfigLike } from "../src/locations/metro.ts";
import { RENDER_LOCATIONS_PATH, reportRenderLocations } from "../src/locations/report.ts";
import { __t, __tx } from "../src/runtime/index.ts";
import { tempDir } from "./temp-dir.ts";

describe("reportRenderLocations", () => {
  it("posts each looked-up block once per route, and stops", async () => {
    const posts: unknown[] = [];
    let route = "[ws]/[project]";
    const stop = reportRenderLocations({
      endpoint: "http://metro/__kapi/render-locations",
      route: () => route,
      flushMs: 5,
      fetch: async (_url, init) => posts.push(JSON.parse(init.body)),
    });
    __t("h1", "Save");
    __t("h1", "Save");
    __tx("h2", "Read <b>more</b>", {});
    route = "";
    __t("h1", "Save");
    await new Promise((r) => setTimeout(r, 30));
    await stop();
    __t("h3", "After");
    await new Promise((r) => setTimeout(r, 30));
    expect(posts).toEqual([
      {
        sightings: [
          { hash: "h1", location: "[ws]/[project]" },
          { hash: "h2", location: "[ws]/[project]" },
          { hash: "h1", location: "index" },
        ],
      },
    ]);
  });

  it("keeps the app running when the collector is not there", async () => {
    const stop = reportRenderLocations({
      endpoint: "http://metro/x",
      route: () => "a",
      flushMs: 1,
      fetch: async () => {
        throw new Error("connection refused");
      },
    });
    __t("h1", "Save");
    await new Promise((r) => setTimeout(r, 10));
    await expect(stop()).resolves.toBeUndefined();
  });
});

/** A request as Metro's middleware sees one. */
function request(method: string, url: string, body: string) {
  const req = Object.assign(new EventEmitter(), { method, url, setEncoding: () => {} });
  const res = {
    statusCode: 0,
    ended: false,
    end() {
      this.ended = true;
    },
  };
  return {
    req,
    res,
    send() {
      req.emit("data", body);
      req.emit("end");
    },
  };
}

describe("renderLocationsMiddleware", () => {
  it("writes the map after each post, and passes other requests on", () => {
    const out = join(tempDir("kapi-metro-locations"), "render-locations.json");
    const mw = renderLocationsMiddleware(out);

    const a = request(
      "POST",
      RENDER_LOCATIONS_PATH,
      JSON.stringify({ sightings: [{ hash: "h1", location: "a" }] }),
    );
    mw(a.req as never, a.res as never, () => {
      throw new Error("a post is not passed on");
    });
    a.send();
    expect(a.res.statusCode).toBe(204);
    const b = request(
      "POST",
      RENDER_LOCATIONS_PATH,
      JSON.stringify({ sightings: [{ hash: "h1", location: "b" }] }),
    );
    mw(b.req as never, b.res as never, () => {});
    b.send();
    expect(JSON.parse(readFileSync(out, "utf-8")).locations).toEqual({ h1: ["a", "b"] });

    const bad = request("POST", RENDER_LOCATIONS_PATH, "{");
    mw(bad.req as never, bad.res as never, () => {});
    bad.send();
    expect(bad.res.statusCode).toBe(400);

    let passed = false;
    const other = request("GET", "/index.bundle", "");
    mw(other.req as never, other.res as never, () => (passed = true));
    expect(passed).toBe(true);
  });

  it("keeps Metro from watching the map it writes", () => {
    const out = join(tempDir("kapi-metro-locations"), "render-locations.json");
    const base: MetroServerConfigLike = { resolver: { blockList: /__tests__/ } };
    const list = withRenderLocations(base, { out }).resolver?.blockList as RegExp[];
    expect(list).toHaveLength(2);
    expect(list[0].test("/app/__tests__")).toBe(true);
    expect(list[1].test(out)).toBe(true);
    expect(list[1].test(out + ".bak")).toBe(false);
    expect(list[1].test(join(out, "..", "renderXlocations.json"))).toBe(false);
  });

  it("goes in front of the middleware the config already had", () => {
    const seen: string[] = [];
    const base: MetroServerConfigLike = {
      server: {
        enhanceMiddleware: (m) => {
          seen.push("previous");
          return m;
        },
      },
    };
    const config = withRenderLocations(base, {
      out: join(tempDir("kapi-metro-locations"), "m.json"),
    });
    let reachedMetro = false;
    const mw = config.server!.enhanceMiddleware!((() => (reachedMetro = true)) as never, null);
    expect(seen).toEqual(["previous"]);
    const other = request("GET", "/status", "");
    mw(other.req as never, other.res as never, () => {});
    expect(reachedMetro).toBe(true);
  });
});
