// Links into Explore on the device. A page's link is the web page's URL on the
// server the app is signed in to: the explorer's for a node (exploreLink in
// @neokapi/context-explorer), and the link to a place for a document
// (passageLink in @neokapi/kapi-format). So a link shared from the phone opens
// the same page in a browser, and the app's associated domain hands it back to
// the app. An incoming link is rewritten to the app's own page
// (+native-intent.tsx); a link that arrives signed out is held until sign-in
// and then opened.
import {
  exploreLink,
  parseExploreLink,
  type ExploreLinkTarget,
} from "@neokapi/context-explorer/explore/link.ts";
import { refString } from "@neokapi/context-explorer/explore/model.ts";
import { parsePassageLink, passageLink, type PassageLink } from "@neokapi/kapi-format";

export { exploreLink };

/**
 * The link Open on web opens. The association file leaves out URLs carrying
 * `web=1`, so iOS opens this one in the browser rather than handing it back to
 * the app.
 */
export function webLinkOf(link: string): string {
  return `${link}${link.includes("?") ? "&" : "?"}web=1`;
}

/** The link that opens a document on the web, at the block it is open at here. */
export function documentLinkOf(at: Omit<PassageLink, "stream">): string {
  return webLinkOf(passageLink({ ...at, stream: "main" }));
}

/**
 * The app path that opens an Explore link: the node's page in the Context
 * tab, or the project's default place, whose page draws the project's map.
 */
export function appPathOf(target: ExploreLinkTarget): string {
  const ref = refString(target.node ?? { kind: "point", id: "" });
  const ws = encodeURIComponent(target.workspace);
  const project = encodeURIComponent(target.project);
  return `/explore/${ws}/${project}/node?ref=${encodeURIComponent(ref)}`;
}

/**
 * The app path that opens a place in a document: the document in the Content
 * tab, at its block, in the language the link names. Exact words are left out, so the page's path
 * holds no content. The app reads the main stream only, so a link to another
 * one is not for it.
 */
function documentPathOf(at: PassageLink): string | undefined {
  if (at.stream !== "main") return undefined;
  const place = new URLSearchParams({ item: at.doc });
  if (at.block) place.set("unit", at.block);
  if (at.edition) {
    place.set("locale", at.edition);
    place.set("locales", at.edition);
  }
  const ws = encodeURIComponent(at.workspace);
  const project = encodeURIComponent(at.project);
  return `/content/${ws}/${project}/document?${place.toString()}`;
}

/** The app path for an incoming URL, or undefined when the app has no page for it. */
export function appPathForLink(url: string): string | undefined {
  const target = parseExploreLink(url);
  if (target) return appPathOf(target);
  const at = parsePassageLink(url);
  return at && documentPathOf(at);
}

// A link held while the person signs in. It lapses, so a link tapped and then
// abandoned at the sign-in screen does not open hours later.
const PENDING_TTL_MS = 10 * 60 * 1000;
let pending: { path: string; at: number } | null = null;

/** Hold an app path to open once signed in. */
export function holdLink(path: string, now = Date.now()): void {
  pending = { path, at: now };
}

/**
 * The held path, while it has not lapsed. Reading it leaves it held: the page
 * it opens clears it, so a screen drawn twice still finds it.
 */
export function heldLink(now = Date.now()): string | undefined {
  return pending && now - pending.at <= PENDING_TTL_MS ? pending.path : undefined;
}

/** Forget the held path: the page it names has opened. */
export function clearHeldLink(): void {
  pending = null;
}
