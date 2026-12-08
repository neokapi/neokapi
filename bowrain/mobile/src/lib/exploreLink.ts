// Explore links on the device. A page's link is the web explorer's URL on the
// server the app is signed in to (exploreLink in @neokapi/context-explorer),
// so a link shared from the phone opens the same page in a browser, and the
// app's associated domain hands it back to the app. An incoming link is
// rewritten to the app's own page for the node (+native-intent.tsx); a link
// that arrives signed out is held until sign-in and then opened.
import {
  exploreLink,
  parseExploreLink,
  type ExploreLinkTarget,
} from "@neokapi/context-explorer/explore/link.ts";
import { refString } from "@neokapi/context-explorer/explore/model.ts";

export { exploreLink };

/**
 * The link Open on web opens. The association file leaves out explorer URLs
 * carrying `web=1`, so iOS opens this one in the browser rather than handing
 * it back to the app.
 */
export function webLinkOf(link: string): string {
  return `${link}${link.includes("?") ? "&" : "?"}web=1`;
}

/**
 * The link View in document opens: a block's page on the web, which opens the
 * block's document at the block (`doc=1`). The app has no document preview of
 * its own yet.
 */
export function documentLinkOf(link: string): string {
  return `${webLinkOf(link)}&doc=1`;
}

/**
 * The app path that opens an Explore link: the node's page in the Explore
 * tab, or the project's default place, whose page draws the project's map.
 */
export function appPathOf(target: ExploreLinkTarget): string {
  const ref = refString(target.node ?? { kind: "point", id: "" });
  const ws = encodeURIComponent(target.workspace);
  const project = encodeURIComponent(target.project);
  return `/explore/${ws}/${project}/node?ref=${encodeURIComponent(ref)}`;
}

/** The app path for an incoming URL, or undefined when it is not an Explore link. */
export function appPathForLink(url: string): string | undefined {
  const target = parseExploreLink(url);
  return target ? appPathOf(target) : undefined;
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
