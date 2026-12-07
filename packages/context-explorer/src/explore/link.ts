// The link to an Explore page, shared by Bowrain web and the mobile app (no
// React, Apache-2.0). One address names a page on every surface: the web
// explorer's own URL, `/<workspace>/context/explorer?project=<id>&view=focus&node=<kind>:<id>`.
// The web opens it as it opens any explorer URL; the mobile app's associated
// domain hands the same URL to the app, which reads it back with
// `parseExploreLink` and opens its own page for the node.

import { parseRef, refString } from "./model";
import type { RelationSubject } from "../types";

/** The path of a workspace's explorer, under the web app's origin. */
export function explorerPath(workspace: string): string {
  return `/${encodeURIComponent(workspace)}/context/explorer`;
}

/** What an Explore link names: the project, and the node a page is about. */
export interface ExploreLinkTarget {
  workspace: string;
  /** The project's id. */
  project: string;
  /** The node; absent, the link opens the project's map. */
  node?: Pick<RelationSubject, "kind" | "id">;
}

/**
 * The URL of an Explore page under `origin` (`https://app.bowrain.cloud`).
 * The query keeps the order the web writes it in: project, view, node.
 */
export function exploreLink(origin: string, target: ExploreLinkTarget): string {
  const base = origin.replace(/\/+$/, "");
  const q = new URLSearchParams();
  q.set("project", target.project);
  if (target.node) {
    q.set("view", "focus");
    q.set("node", refString(target.node));
  }
  return `${base}${explorerPath(target.workspace)}?${q.toString()}`;
}

/**
 * Reads an Explore link, given as a full URL or as a path with its query. A
 * path that is not a workspace's explorer, or names no project, reads as
 * undefined; a node the reference grammar does not accept is left out, so the
 * link still opens the project.
 */
export function parseExploreLink(url: string): ExploreLinkTarget | undefined {
  let rest = url.replace(/^[a-z][a-z0-9+.-]*:\/\/[^/]*/i, "");
  const hash = rest.indexOf("#");
  if (hash >= 0) rest = rest.slice(0, hash);
  const at = rest.indexOf("?");
  const path = at >= 0 ? rest.slice(0, at) : rest;
  const query = new URLSearchParams(at >= 0 ? rest.slice(at + 1) : "");
  const m = /^\/([^/]+)\/context\/explorer\/?$/.exec(path);
  if (!m) return undefined;
  const project = query.get("project");
  if (!project) return undefined;
  let workspace: string;
  try {
    workspace = decodeURIComponent(m[1]);
  } catch {
    return undefined;
  }
  const ref = query.get("view") === "focus" ? parseRef(query.get("node") ?? undefined) : undefined;
  return { workspace, project, node: ref ? { kind: ref.kind, id: ref.id } : undefined };
}
