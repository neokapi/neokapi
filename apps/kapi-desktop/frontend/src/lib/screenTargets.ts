// The desktop's pages for the places the project screens lead to.

import type { PassageAddress } from "@neokapi/contract-types";
import type { ScreenTarget } from "@neokapi/project-screens";
import { addressOf } from "./places";

/**
 * The page of a document: "content:document:<doc>", then the text it opens at,
 * its edition, and the page the way back leads to, for as many of them as are
 * given. Each part is URI-encoded, so a path holding a colon stays one part.
 *
 * The words an address can name are left out: they are the text itself, and an
 * address is what a page is known by.
 */
export function documentView(at: PassageAddress, back?: string): string {
  const parts = [at.doc, at.block, at.edition, back].map((p) => encodeURIComponent(p ?? ""));
  while (parts[parts.length - 1] === "") parts.pop();
  return ["content:document", ...parts].join(":");
}

/** What a "content:document:" page opens: the place, and the page its way back leads to. */
export interface DocumentTarget {
  at: PassageAddress;
  back?: string;
}

/** The document a page names, or null for any other page. */
export function documentOf(view: string): DocumentTarget | null {
  const { place, page, detail } = addressOf(view);
  if (place !== "content" || page !== "document" || !detail) return null;
  try {
    const [doc, block, edition, back] = detail.split(":").map(decodeURIComponent);
    return {
      at: { doc: doc!, ...(block && { block }), ...(edition && { edition }) },
      ...(back && { back }),
    };
  } catch {
    return null;
  }
}

/** Opens a document at a place. `back` is the page its way back leads to. */
export type OpenDocument = (at: PassageAddress, back: string) => void;

/** The page a target opens in a project's tab. */
export function desktopView(target: ScreenTarget): string {
  switch (target.kind) {
    case "overview":
      return "home:overview";
    case "reader":
      return documentView(target.at ?? { doc: target.path, block: target.block });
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
