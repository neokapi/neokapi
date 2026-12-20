/**
 * The render-location collector in a Metro server. An app running against
 * that server posts the blocks it renders (`./report`), and the server writes
 * them to the map file after each post. The map starts empty when Metro
 * starts, so one run writes what that run saw.
 *
 *     const { withRenderLocations } = require("@neokapi/i18n-react/locations/metro");
 *     if (process.env.KAPI_RENDER_LOCATIONS) {
 *       config = withRenderLocations(config, { out: process.env.KAPI_RENDER_LOCATIONS });
 *     }
 */

import type { IncomingMessage, ServerResponse } from "node:http";
import { resolve } from "node:path";

import { RenderLocationMap } from "./index.ts";
import type { RenderLocationSighting } from "./browser.ts";
import { RENDER_LOCATIONS_PATH } from "./report.ts";

type Next = (err?: unknown) => void;
type Middleware = (req: IncomingMessage, res: ServerResponse, next: Next) => void;

/** The parts of a Metro config this reads and writes. */
export interface MetroServerConfigLike {
  resolver?: { blockList?: RegExp | RegExp[]; [key: string]: unknown };
  server?: {
    enhanceMiddleware?: ((middleware: Middleware, server: unknown) => Middleware) | null;
    [key: string]: unknown;
  };
  [key: string]: unknown;
}

/** The middleware that takes sightings and keeps the map at `out` current. */
export function renderLocationsMiddleware(out: string, map = new RenderLocationMap()): Middleware {
  return (req, res, next) => {
    if (req.method !== "POST" || !req.url?.startsWith(RENDER_LOCATIONS_PATH)) {
      next();
      return;
    }
    let body = "";
    req.setEncoding("utf8");
    req.on("data", (chunk: string) => (body += chunk));
    req.on("end", () => {
      try {
        const { sightings } = JSON.parse(body) as { sightings?: RenderLocationSighting[] };
        if (!Array.isArray(sightings)) throw new Error("no sightings");
        map.add(
          sightings.filter((s) => typeof s?.hash === "string" && typeof s?.location === "string"),
        );
        map.write(out);
        res.statusCode = 204;
      } catch {
        res.statusCode = 400;
      }
      res.end();
    });
  };
}

/**
 * Returns `config` with the collector in front of Metro's own middleware.
 *
 * The map is left out of what Metro watches. A map beside the app's source is
 * otherwise a changed file after every post, and the reload Metro sends for it
 * resets the screen the run is driving.
 */
export function withRenderLocations<T extends MetroServerConfigLike>(
  config: T,
  { out }: { out: string },
): T {
  const collect = renderLocationsMiddleware(out);
  const previous = config.server?.enhanceMiddleware ?? null;
  const ignored = new RegExp(`^${resolve(out).replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}$`);
  const blockList = config.resolver?.blockList;
  const kept = blockList === undefined ? [] : Array.isArray(blockList) ? blockList : [blockList];
  return {
    ...config,
    resolver: { ...config.resolver, blockList: [...kept, ignored] },
    server: {
      ...config.server,
      enhanceMiddleware: (middleware: Middleware, server: unknown): Middleware => {
        const inner = previous ? previous(middleware, server) : middleware;
        return (req, res, next) => collect(req, res, () => inner(req, res, next));
      },
    },
  };
}
