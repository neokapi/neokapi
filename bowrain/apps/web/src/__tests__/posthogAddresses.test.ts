// @vitest-environment jsdom
import { afterAll, beforeAll, describe, expect, it, vi } from "vite-plus/test";
import { bodyOf, decoded } from "./requests";

// An event holds the pattern of the page a person is on. It never holds the
// address of a workspace, which is the person's handle for their own one, nor an
// id, a branch, the secret of a link, the words of a search or the file of a
// document. This drives posthog-js itself, against a stub in place of the
// network, and reads what the library sends.

const SECRET = "one-time-4f1c";
const SEARCH = "merger";
const FILE = "price-list.md";
/** A person's own workspace, with a project and a branch in it. */
const HANDLE = "ada-lovelace";
const PROJECT = "k3r5vDFS";
const BRANCH = "northwind-merger";
/** What an earlier version of the app stored of the person in this browser. */
const PERSON = { email: "ada@lovelace.example", name: "Ada Lovelace" };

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
      value: `${window.location.origin}/${HANDLE}/content?q=${SEARCH}`,
    });
    window.history.replaceState(null, "", `/${HANDLE}?q=${SEARCH}`);
    document.body.innerHTML = `<main><a id="join" href="/join/${SECRET}?q=${SEARCH}">Join</a></main>`;
    document.querySelector("#join")!.addEventListener("click", (e) => e.preventDefault());

    document.title = `${FILE} · Bowrain`;
    localStorage.setItem(
      "ph_phc_test_posthog",
      JSON.stringify({ $stored_person_properties: PERSON }),
    );
    const { startUsageData, captureEvent, runningPostHog } = await import("../posthog");
    startUsageData("user-1");
    expect(runningPostHog()?.get_property("$stored_person_properties"), "is read").toMatchObject(
      PERSON,
    );
    captureEvent("$pageview", { path_pattern: "/$workspace" });
    window.history.pushState(null, "", `/claim/${SECRET}?q=${SEARCH}`);
    captureEvent("$pageview", { path_pattern: "/claim/$token" });
    window.history.pushState(null, "", `/join/${SECRET}?q=${SEARCH}`);
    captureEvent("$pageview", { path_pattern: "/join/$code" });
    window.history.pushState(
      null,
      "",
      `/${HANDLE}/p/${PROJECT}/s/${BRANCH}/at/docs/${FILE}?q=${SEARCH}`,
    );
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
      new Set([
        "/$workspace",
        "/claim/$token",
        "/join/$code",
        "/$workspace/p/$projectId/s/$stream/at/$",
      ]),
    );
    expect(new Set(valuesOf("$pathname"))).toEqual(
      new Set(["/$workspace", "/claim/*", "/join/*", "/$workspace/p/*/s/*/at/*"]),
    );
  });

  it.each([
    ["$current_url", "http://localhost:3000/$workspace"],
    ["$referrer", "http://localhost:3000/$workspace/content"],
    ["$initial_current_url", "http://localhost:3000/$workspace"],
    ["$initial_pathname", "/$workspace"],
    ["$initial_referrer", "http://localhost:3000/$workspace/content"],
    ["$session_entry_url", "http://localhost:3000/$workspace"],
    ["$session_entry_pathname", "/$workspace"],
    ["$session_entry_referrer", "http://localhost:3000/$workspace/content"],
    ["$prev_pageview_pathname", "/$workspace"],
  ])("are the pattern of a page in %s", (property, value) => {
    expect(valuesOf(property)).toContain(value);
  });

  it("never hold a workspace, a person, an id, a branch, a secret, a search or a file", () => {
    const everything = decoded(sent.join("\n"));
    const told = [HANDLE, PERSON.email, PERSON.name, PROJECT, BRANCH, SECRET, SEARCH, FILE];
    for (const words of told) {
      expect(everything).not.toContain(words);
    }
  });
});
