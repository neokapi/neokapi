import {
  createBrowserHistory,
  createHashHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
  type RouterHistory,
} from "@tanstack/react-router";
import { act, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import {
  passageHistory,
  passageSearch,
  reopenWithoutWords,
  signIn,
  usePassageAddress,
} from "./passage-link";

const PLACE = "/acme/p/p1/s/main/at/docs/prices.md?block=u-1&edition=nb";
const WORDS = "hemmelig pris";
const FRAGMENT = "#words=hemmelig%20pris&occurrence=2";

let histories: RouterHistory[] = [];

/** Runs fn with a stand-in for the page's location: jsdom neither leaves a page nor loads it again. */
function away(fn: () => void): { href: string; reload: ReturnType<typeof vi.fn> } {
  const real = window.location;
  const { pathname, search, hash, href } = real;
  const stand = { pathname, search, hash, href, reload: vi.fn() };
  Object.defineProperty(window, "location", { configurable: true, value: stand });
  fn();
  Object.defineProperty(window, "location", { configurable: true, value: real });
  return stand;
}

/** Loads the page at an address, as a browser and main.tsx do: with the state the entry has, or none. */
function open(address: string, state: unknown = null): RouterHistory {
  window.history.replaceState(state, "", address);
  let again = false;
  const { reload } = away(() => (again = reopenWithoutWords()));
  expect(reload).toHaveBeenCalledTimes(again ? 1 : 0);
  if (again) return open(window.location.pathname + window.location.search, window.history.state);
  const history = passageHistory();
  histories.push(history);
  return history;
}

/** The whole address the browser shows, which is what a script on the page can report. */
const shown = () => decodeURIComponent(window.location.href);

beforeEach(() => sessionStorage.clear());

afterEach(() => {
  for (const history of histories) history.destroy();
  histories = [];
  window.history.replaceState(null, "", "/");
  vi.useRealTimers();
});

describe("the words of a passage link", () => {
  it("leave the address when the link opens the app, and stay with the page", () => {
    const history = open(PLACE + FRAGMENT);
    expect(sessionStorage.length, "nothing is kept once the page has them").toBe(0);
    expect(window.location.pathname + window.location.search).toBe(PLACE);
    expect(window.location.hash).toBe("");
    expect(history.location.href).toBe(PLACE);
    expect(history.location.state.exactWords).toEqual({ words: WORDS, occurrence: 2 });
  });

  // The browser keeps the address a page was opened with, so the page is opened
  // again. Every other address is opened once.
  it.each([
    [PLACE + FRAGMENT, true],
    ["/acme/p/p1/s/main/at/a.md#words=hemmelig%zz", true],
    [PLACE, false],
    ["/acme/settings#members", false],
  ])("open %s again: %s", (address, again) => {
    window.history.replaceState(null, "", address);
    const { reload } = away(() => expect(reopenWithoutWords()).toBe(again));
    expect(reload).toHaveBeenCalledTimes(again ? 1 : 0);
    expect(shown().includes("#"), "the fragment").toBe(!again && address.includes("#"));
  });

  it("are still there after a reload", () => {
    open(PLACE + FRAGMENT);
    const history = open(PLACE, window.history.state);
    expect(history.location.state.exactWords).toEqual({ words: WORDS, occurrence: 2 });
  });

  it.each(["push", "replace"] as const)("reach no address when the app goes there by %s", (go) => {
    const history = open("/acme");
    const addresses: string[] = [];
    const write = vi.spyOn(window.History.prototype, "replaceState");
    history.subscribe(() => addresses.push(history.location.href));
    history[go](PLACE + FRAGMENT);
    history.flush();
    addresses.push(shown(), ...write.mock.calls.map((call) => String(call[2])));
    write.mockRestore();
    expect(history.location.state.exactWords).toEqual({ words: WORDS, occurrence: 2 });
    for (const address of addresses) expect(decodeURIComponent(address)).not.toContain("hemmelig");
    expect(window.location.pathname + window.location.search).toBe(PLACE);
  });

  // The same document, block and edition: the browser loads nothing and only
  // says that the address changed. Error reporting listens for that, and wraps
  // the history functions to read the address before it calls through.
  it("leave the address when a link to the open page is pasted over it", () => {
    const history = open(PLACE);
    const reported: string[] = [];
    const report = () => reported.push(shown());
    window.addEventListener("popstate", report);
    const plain = window.history.replaceState.bind(window.history);
    window.history.replaceState = (...args) => {
      report();
      plain(...args);
    };
    History.prototype.replaceState.call(window.history, null, "", PLACE + FRAGMENT);
    window.dispatchEvent(new PopStateEvent("popstate"));
    window.history.replaceState = plain;
    window.removeEventListener("popstate", report);
    expect(reported.length).toBeGreaterThan(1);
    expect(new Set(reported)).toEqual(new Set([`${window.location.origin}${PLACE}`]));
    expect(history.location.state.exactWords).toEqual({ words: WORDS, occurrence: 2 });
  });

  it("leave the address of a link that does not read as one", () => {
    const history = open("/acme/p/p1/s/main/at/a.md#words=hemmelig%zz");
    expect(window.location.hash).toBe("");
    expect(history.location.state.exactWords).toBeUndefined();
  });

  it("are not kept for the next place", () => {
    const history = open(PLACE + FRAGMENT);
    history.push("/acme/p/p1/s/main/at/docs/prices.md?block=u-2");
    expect(history.location.state.exactWords).toBeUndefined();
  });

  it("reach no address in a shell that keeps its route in the fragment", () => {
    window.history.replaceState(null, "", "/#/acme");
    const history = passageHistory(createHashHistory());
    histories.push(history);
    history.push(PLACE + FRAGMENT);
    history.flush();
    expect(shown()).toBe(`${window.location.origin}/#${PLACE}`);
    expect(history.location.state.exactWords).toEqual({ words: WORDS, occurrence: 2 });
  });

  it("leave every other fragment alone", () => {
    const history = open("/acme/settings#members");
    expect(window.location.hash).toBe("#members");
    history.push("/acme/content#files");
    history.flush();
    expect(window.location.hash).toBe("#files");
  });
});

describe("sign-in", () => {
  /** The cookies as the server reads them. */
  const cookies = () => decodeURIComponent(document.cookie);

  const leave = () => expect(away(signIn).href).toBe("/api/v1/auth/login");

  /** Leaves for sign-in and comes back to an address, in a new history entry. */
  function goAndComeBack(address: string): RouterHistory {
    leave();
    for (const history of histories) history.destroy();
    histories = [];
    return open(address);
  }

  afterEach(() => {
    document.cookie = "bowrain_return_path=; path=/; max-age=0";
  });

  it("comes back to the place and its words, which no cookie holds", () => {
    open(PLACE + FRAGMENT);
    const history = goAndComeBack(PLACE);
    expect(cookies()).toBe(`bowrain_return_path=${PLACE}`);
    expect(history.location.href).toBe(PLACE);
    expect(history.location.state.exactWords).toEqual({ words: WORDS, occurrence: 2 });
    expect(sessionStorage.length).toBe(0);
  });

  it("finds the words when the way back spells the address differently", () => {
    open("/acme/p/p1/s/main/at/docs/@scope/a%20b.md?block=u-1%2F2#words=hemmelig%20pris");
    const back = "/acme/p/p1/s/main/at/docs/%40scope/a%20b.md?block=u-1/2";
    expect(goAndComeBack(back).location.state.exactWords).toEqual({ words: WORDS });
    expect(cookies(), "the server decodes this once, and turns down an @").not.toContain("@");
  });

  it("does not give the words to another place", () => {
    open(PLACE + FRAGMENT);
    const history = goAndComeBack("/acme/p/p1/s/main/at/docs/prices.md?block=u-2");
    expect(history.location.state.exactWords).toBeUndefined();
  });

  it("forgets the words of a sign-in that took too long", () => {
    vi.useFakeTimers({ toFake: ["Date"] });
    open(PLACE + FRAGMENT);
    leave();
    vi.advanceTimersByTime(11 * 60 * 1000);
    expect(open(PLACE).location.state.exactWords).toBeUndefined();
    expect(sessionStorage.length).toBe(0);
  });

  it("still opens the block when the browser keeps nothing", () => {
    const refuse = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new DOMException("no storage", "QuotaExceededError");
    });
    open(PLACE + FRAGMENT);
    const history = goAndComeBack(PLACE);
    refuse.mockRestore();
    expect(history.location.href).toBe(PLACE);
    expect(history.location.state.exactWords).toBeUndefined();
  });
});

describe("usePassageAddress", () => {
  function Shown() {
    return <output>{JSON.stringify(usePassageAddress())}</output>;
  }

  /** Renders the place a history is at, and returns what the page reads from it. */
  async function read(history: RouterHistory) {
    const root = createRootRoute({ component: Outlet });
    const place = createRoute({
      getParentRoute: () => root,
      path: "$workspace/p/$projectId/s/$stream/at/$",
      component: Shown,
      validateSearch: passageSearch,
    });
    const router = createRouter({ routeTree: root.addChildren([place]), history });
    render(<RouterProvider router={router} />);
    await screen.findByRole("status");
    return () => JSON.parse(screen.getByRole("status").textContent) as unknown;
  }

  it("reads every part, and the next place in the same document", async () => {
    const history = open(PLACE + FRAGMENT);
    const address = await read(history);
    expect(address()).toEqual({
      doc: "docs/prices.md",
      block: "u-1",
      edition: "nb",
      words: WORDS,
      occurrence: 2,
    });
    await act(async () => history.push("/acme/p/p1/s/main/at/docs/prices.md?block=u-2"));
    expect(address()).toEqual({ doc: "docs/prices.md", block: "u-2" });
  });

  it("reads a document, and leaves the address as the link has it", async () => {
    const link = "/acme/p/p1/s/main/at/docs/a%20b.md";
    const address = await read(open(link));
    expect(address()).toEqual({ doc: "docs/a b.md" });
    expect(window.location.pathname + window.location.search).toBe(link);
  });
});

// createBrowserHistory is what the app would use without passageHistory: the
// tests above fail over it, and this says so.
it("a plain browser history does write the words", () => {
  window.history.replaceState(null, "", "/acme");
  const history = createBrowserHistory();
  histories.push(history);
  history.push(PLACE + FRAGMENT);
  history.flush();
  expect(shown()).toContain(WORDS);
});
