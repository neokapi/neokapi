// @vitest-environment jsdom
import { afterAll, beforeAll, describe, expect, it, vi } from "vite-plus/test";
import { bodyOf } from "./requests";

// The words of a document never reach analytics. This drives posthog-js itself,
// against a stub in place of the network, and reads what the library sends.

const WORDS = "The merger closes on Friday";

const PROJECT_SETTINGS = { autocapture_opt_out: false, supportedCompression: ["gzip-js"] };

const requested: string[] = [];
const sent: string[] = [];

const eventsNamed = (name: string) => sent.filter((body) => body.includes(`"event":"${name}"`));

describe("what a click tells analytics", () => {
  beforeAll(async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
    vi.stubGlobal("fetch", async (url: string | URL | Request, init?: RequestInit) => {
      const address = url instanceof Request ? url.url : String(url);
      requested.push(address);
      sent.push(await bodyOf(init?.body));
      return new Response(JSON.stringify(PROJECT_SETTINGS), { status: 200 });
    });
    document.title = "Bowrain";
    document.body.innerHTML = `
      <main>
        <p id="sentence">${WORDS}</p>
        <a id="link" href="/acme/find?q=${encodeURIComponent(WORDS)}#words=${encodeURIComponent(WORDS)}">${WORDS}</a>
        <button id="button" title="${WORDS}" aria-label="Approve “${WORDS}”" data-testid="open-file-${WORDS}">
          <span>${WORDS}</span>
        </button>
        <input id="field" value="${WORDS}" placeholder="${WORDS}" />
        <img id="picture" alt="${WORDS}" src="data:," />
      </main>`;
    document.querySelector("#link")!.addEventListener("click", (e) => e.preventDefault());

    const { startUsageData, captureEvent } = await import("../posthog");
    startUsageData("user-1");
    captureEvent("$pageview", { path_pattern: "/$workspace" });
    captureEvent("review_opened", { blocks: 3 });
    // The library ignores clicks until it has read the project's settings, and
    // sends what it has gathered every few seconds.
    await vi.waitFor(
      () => {
        for (const el of document.querySelectorAll<HTMLElement>("main [id], main span")) el.click();
        expect(eventsNamed("$autocapture").length).toBeGreaterThan(0);
      },
      { timeout: 25_000, interval: 500 },
    );
  }, 40_000);

  afterAll(() => {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
  });

  it("sends the page view, the named event and the clicks", () => {
    expect(eventsNamed("$pageview").length).toBeGreaterThan(0);
    expect(eventsNamed("review_opened").length).toBeGreaterThan(0);
    expect(sent.join("")).toContain("button:nth-child");
  });

  it("never sends the words that were clicked", () => {
    const everything = [...requested, ...sent].map((s) => decodeURIComponent(s)).join("\n");
    for (const word of ["merger", "Friday"]) expect(everything).not.toContain(word);
  });
});
