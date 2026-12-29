// The link to a place in a document, opened in the app:
//
//   /<workspace>/p/<project>/s/<stream>/at/<document>?block=…&edition=…#words=…
//
// The words in it are the customer's own, so nothing the app reports to
// analytics or error reporting may hold them. A page opened by such a link is
// opened again without them, before either starts. Every address the app goes to
// afterwards has them taken out, and they are kept in the state of the page's
// history entry. The browser keeps that state over a reload and sends it nowhere.

import { useMemo } from "react";
import {
  createBrowserHistory,
  useParams,
  useRouteContext,
  useSearch,
  type ParsedLocation,
  type RouterHistory,
} from "@tanstack/react-router";
import { PASSAGE_STANDINGS, type PassageOnly, type PassageStanding } from "@neokapi/contract-types";
import type { UploadFilesResult } from "@neokapi/ui";
import { isPassagePath, parsePassageLink, type PassageLinkAddress } from "@neokapi/kapi-format";

/** What came of files put into a project: the server's answer, or why there is none. */
export interface UploadOutcome {
  result?: UploadFilesResult;
  failed?: string;
}

type ExactWords = Required<Pick<PassageLinkAddress, "words">> &
  Pick<PassageLinkAddress, "occurrence">;

declare module "@tanstack/react-router" {
  interface HistoryState {
    /** The words a passage link names in the block it opens. */
    exactWords?: ExactWords;
    /** The words the document on the page is searched for. */
    find?: string;
    /** What came of the files a project was created with, for its documents page. */
    upload?: UploadOutcome;
  }
}

/** An address with its fragment taken off when it is a passage link, and the words it held. */
function apart(address: string): [address: string, words?: ExactWords] {
  const hash = address.indexOf("#");
  if (hash < 0 || !isPassagePath(address.slice(0, hash).split("?")[0]!)) return [address];
  const { words, occurrence } = parsePassageLink(address) ?? {};
  return [address.slice(0, hash), words ? { words, ...(occurrence && { occurrence }) } : undefined];
}

/**
 * Takes the fragment out of the page's address. A library that follows the
 * address wraps the page's own history functions, and reads the address before
 * it calls through, so this calls the browser's.
 */
function dropFragment(): void {
  const { pathname, search } = window.location;
  History.prototype.replaceState.call(window.history, window.history.state, "", pathname + search);
}

/**
 * Opens the page again without the words, when a passage link with words opened
 * it, and says so. The page that asks must then start nothing: it is going away.
 *
 * Taking the words out of the address bar is not enough. The browser keeps the
 * address a page was opened with in its timing entries for as long as the page
 * lives, and error reporting and session replay both send those.
 */
export function reopenWithoutWords(): boolean {
  const { pathname, search, hash } = window.location;
  if (!hash || !isPassagePath(pathname)) return false;
  const here = pathname + search;
  keepWords(here, apart(here + hash)[1]);
  dropFragment();
  window.location.reload();
  return true;
}

/**
 * The app's history, which never puts the words of a passage link in an
 * address. A shell makes it before it starts analytics or error reporting.
 */
export function passageHistory(history: RouterHistory = createBrowserHistory()): RouterHistory {
  for (const go of ["push", "replace"] as const) {
    const plain = history[go];
    history[go] = (address, state, options) => {
      const [bare, words] = apart(address);
      plain(bare, words ? { ...state, exactWords: words } : state, options);
    };
  }

  const takeWords = () => {
    const { pathname, search, hash } = window.location;
    if (!isPassagePath(pathname)) return;
    const here = pathname + search;
    const words = hash ? apart(here + hash)[1] : wordsKeptFor(here);
    if (!hash && !words) return;
    if (hash) dropFragment();
    history.replace(here, { ...window.history.state, exactWords: words }, { ignoreBlocker: true });
    history.flush();
  };
  takeWords();
  // A link to the page already open, pasted over its address, loads nothing.
  // Capture runs this before the listeners that report where the page is.
  window.addEventListener("popstate", takeWords, { capture: true });
  return history;
}

// The words while the page is loaded again, by itself or by way of the sign-in
// service. They wait in the tab's own storage. A cookie would send them to the
// server.
const KEPT = "bowrain-exact-words";
const KEPT_MS = 10 * 60 * 1000;

interface KeptWords extends ExactWords {
  at: string;
  until: number;
}

function keepWords(at: string, words: ExactWords | undefined): void {
  try {
    if (!words) {
      sessionStorage.removeItem(KEPT);
      return;
    }
    const kept: KeptWords = { ...words, at, until: Date.now() + KEPT_MS };
    sessionStorage.setItem(KEPT, JSON.stringify(kept));
  } catch {
    // No storage in this browser: the link opens at its block.
  }
}

function wordsKeptFor(here: string): ExactWords | undefined {
  try {
    const kept = JSON.parse(sessionStorage.getItem(KEPT) ?? "null") as KeptWords | null;
    if (!kept) return undefined;
    const { at, until, ...words } = kept;
    const lapsed = until < Date.now();
    if (!lapsed && !samePlace(at, here)) return undefined;
    sessionStorage.removeItem(KEPT);
    return lapsed ? undefined : words;
  } catch {
    return undefined;
  }
}

// The way back spells an address in its own way, so the places are compared.
function samePlace(a: string, b: string): boolean {
  const place = parsePassageLink(a);
  return !!place && JSON.stringify(place) === JSON.stringify(parsePassageLink(b));
}

/**
 * Leaves for sign-in, which comes back to `to`, or to the page that is open now. The
 * server reads the way back from a cookie, for ten minutes.
 */
export function signIn(to?: string): void {
  const here = to ?? window.location.pathname + window.location.search;
  if (here !== "/") {
    if (!to) {
      keepWords(here, (window.history.state as { exactWords?: ExactWords } | null)?.exactWords);
    }
    // The server turns down a way back with an `@` in it, which a document's
    // name can have.
    const back = encodeURIComponent(here.replace(/@/gu, "%40"));
    document.cookie = `bowrain_return_path=${back}; path=/; max-age=600; SameSite=Lax`;
  }
  window.location.href = "/api/v1/auth/login";
}

/** What a passage link's query holds, as the router reads it: a name such as `404` is a number. */
export interface PassageSearch {
  block?: string | number | boolean;
  edition?: string;
  /** Which of the translations to show. It is about this page and in no link to a place. */
  show?: PassageStanding;
}

/** Reads the query of a passage link. It is left as written, so the address stays the link. */
export function passageSearch(search: Record<string, unknown>): PassageSearch {
  const { block, edition, show } = search;
  return {
    ...((typeof block === "string" || typeof block === "number" || typeof block === "boolean") &&
      block !== "" && { block }),
    ...(typeof edition === "string" && edition !== "" && { edition }),
    ...(PASSAGE_STANDINGS.includes(show as PassageStanding) && { show: show as PassageStanding }),
  };
}

/** The words an address leaves out, which the page's history entry holds. */
interface PassageWords {
  exactWords?: ExactWords;
  find?: string;
}

/**
 * What makes a route the page of a place. The words reach the page with the
 * rest of its address, so it never reads one place with the words of another.
 */
export const passageRouteOptions = {
  validateSearch: passageSearch,
  beforeLoad: ({ location: { state } }: { location: ParsedLocation }): PassageWords => ({
    ...(state.exactWords && { exactWords: state.exactWords }),
    ...(state.find && { find: state.find }),
  }),
};

/**
 * Where the app opens a place, for the router, with what the document is
 * narrowed to. The words of either go in no address.
 */
export function passagePage(
  { ws, projectId, stream }: { ws: string; projectId: string; stream: string },
  { doc, block, edition, words, occurrence }: PassageLinkAddress,
  { text, standing }: PassageOnly = {},
) {
  return {
    to: "/$workspace/p/$projectId/s/$stream/at/$",
    params: { workspace: ws, projectId, stream, _splat: doc },
    search: {
      ...(block && { block }),
      ...(edition && { edition }),
      ...(standing && { show: standing }),
    },
    state: {
      ...(words && { exactWords: { words, ...(occurrence && { occurrence }) } }),
      ...(text && { find: text }),
    },
  } as const;
}

/**
 * The place the page was opened at: the document, and the block, the edition
 * and the exact words where the link names them.
 */
export function usePassageAddress(): PassageLinkAddress {
  const { _splat: doc = "" } = useParams({ strict: false });
  const { block, edition } = useSearch({ strict: false }) as PassageSearch;
  const { exactWords: words } = useRouteContext({ strict: false }) as PassageWords;
  return useMemo(
    () => ({
      doc,
      ...(block !== undefined && { block: String(block) }),
      ...(edition && { edition }),
      ...words,
    }),
    [doc, block, edition, words],
  );
}

/** What the document on the page is narrowed to, and nothing for the whole of it. */
export function usePassageOnly(): PassageOnly | undefined {
  const { show: standing } = useSearch({ strict: false }) as PassageSearch;
  const { find: text } = useRouteContext({ strict: false }) as PassageWords;
  return useMemo(
    () => (text || standing ? { ...(text && { text }), ...(standing && { standing }) } : undefined),
    [text, standing],
  );
}
