// The desktop's pages for the places the project screens lead to.

import type { ScreenTarget } from "@neokapi/project-screens";
import { addressOf } from "./places";

/**
 * The page that opens the Reader on a file, at one block when one is named:
 * "content:document:<path>" or "content:document:<path>:<block>", each part
 * URI-encoded so a path holding a colon stays one part.
 */
export function readerView(path: string, blockID?: string): string {
  const view = `content:document:${encodeURIComponent(path)}`;
  return blockID ? `${view}:${encodeURIComponent(blockID)}` : view;
}

/** The file and block a "content:document:" page names, or null for any other page. */
export function readerTargetOf(view: string): { path: string; blockID?: string } | null {
  const { place, page, detail } = addressOf(view);
  if (place !== "content" || page !== "document" || !detail) return null;
  const [path, block] = detail.split(":");
  try {
    return {
      path: decodeURIComponent(path),
      ...(block ? { blockID: decodeURIComponent(block) } : {}),
    };
  } catch {
    return null;
  }
}

/**
 * Opens the Reader on a file, at a block when one is named. `back` is the page
 * its way back leads to.
 */
export type OpenReader = (path: string, blockID?: string, back?: string) => void;

/** The page a target opens in a project's tab. */
export function desktopView(target: ScreenTarget): string {
  switch (target.kind) {
    case "overview":
      return "home:overview";
    case "reader":
      return readerView(target.path, target.block);
    case "rules":
      return target.row ? `review:suggestions:${target.row}` : "review:suggestions";
    case "kept":
      return "context:rules";
    case "checks":
      return "content:checks";
    case "blocks":
      return "context:explore";
    case "setup":
      return "home:setup";
    case "connect-assistant":
      return "settings:assistants";
    case "share":
      return "settings:sharing";
  }
}
