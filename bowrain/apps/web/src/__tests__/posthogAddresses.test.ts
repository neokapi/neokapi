// @vitest-environment jsdom
import { afterAll, beforeAll, describe, expect, it, vi } from "vite-plus/test";
import { bodyOf, decoded } from "./requests";

// Analytics hears which page a person is on, and never the secret of a link, the
// words of a search or the file of a document. This drives posthog-js itself, against a stub in place
// of the network, and reads what the library sends.

const SECRET = "one-time-4f1c";
const SEARCH = "merger";
const FILE = "price-list.md";

const sent: string[] = [];

/** Every value the library sent for a property, in an event or for a person. */
function valuesOf(property: string): string[] {
  const name = property.replace(/\$/g, "\\$");
  return [...sent.join("\n").matchAll(new RegExp(`"${name}":"([^"]*)"`, "g"))].map((m) => m[1]);
}

describe("the addresses in analytics", () => {
  beforeAll(async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
    vi.stubGlobal("fetch", async (url: string | URL | Request, init?: RequestInit) => {
      sent.push(url instanceof Request ? url.url : String(url), await bodyOf(init?.body));
      return new Response(JSON.stringify({ autocapture_opt_out: false }), { status: 200 });
    });
    // The page before this one, after a full load from one of ours to another.
    Object.defineProperty(document, "referrer", {
      configurable: true,
      value: `https://app.test/github/setup?code=${SECRET}`,
    });
    window.history.replaceState(null, "", `/claim/${SECRET}?q=${SEARCH}`);
    document.body.innerHTML = `<main><a id="join" href="/join/${SECRET}?q=${SEARCH}">Join</a></main>`;
    document.querySelector("#join")!.addEventListener("click", (e) => e.preventDefault());

    document.title = `${FILE} · Bowrain`;
    const { identifyUser, captureEvent } = await import("../posthog");
    identifyUser("user-1", { email: "a@example.test" });
    captureEvent("$pageview", { path_pattern: "/claim/$token" });
    window.history.pushState(null, "", `/join/${SECRET}?q=${SEARCH}`);
    captureEvent("$pageview", { path_pattern: "/join/$code" });
    window.history.pushState(null, "", `/acme/p/p1/s/main/at/docs/${FILE}?q=${SEARCH}`);
    captureEvent("$pageview", { path_pattern: "/$workspace/p/$projectId/s/$stream/at/$" });
    // The library ignores clicks until it has read the project's settings, and
    // sends what it has gathered every few seconds.
    await vi.waitFor(
      () => {
        document.querySelector<HTMLElement>("#join")!.click();
        expect(sent.join("")).toContain('"$autocapture"');
      },
      { timeout: 25_000, interval: 500 },
    );
    window.dispatchEvent(new Event("pagehide"));
    await vi.waitFor(() => expect(sent.join("")).toContain('"$pageleave"'), {
      timeout: 10_000,
      interval: 250,
    });
  }, 45_000);

  afterAll(() => {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
  });

  it("say which page a person is on", () => {
    expect(new Set(valuesOf("path_pattern"))).toEqual(
      new Set(["/claim/$token", "/join/$code", "/$workspace/p/$projectId/s/$stream/at/$"]),
    );
    expect(new Set(valuesOf("$pathname"))).toEqual(
      new Set(["/claim/*", "/join/*", "/acme/p/p1/s/main/at/*"]),
    );
  });

  it.each([
    ["$current_url", "http://localhost:3000/claim/*"],
    ["$referrer", "https://app.test/github/setup"],
    ["$initial_current_url", "http://localhost:3000/claim/*"],
    ["$initial_pathname", "/claim/*"],
    ["$initial_referrer", "https://app.test/github/setup"],
    ["$session_entry_url", "http://localhost:3000/claim/*"],
    ["$session_entry_pathname", "/claim/*"],
    ["$session_entry_referrer", "https://app.test/github/setup"],
    ["$prev_pageview_pathname", "/claim/*"],
  ])("end at their path in %s", (property, value) => {
    expect(valuesOf(property)).toContain(value);
  });

  it("never hold the secret of a link, the words of a search or a document's file", () => {
    const everything = decoded(sent.join("\n"));
    for (const secret of [SECRET, SEARCH, FILE]) expect(everything).not.toContain(secret);
  });
});
