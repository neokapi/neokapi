// @vitest-environment jsdom
import { afterAll, beforeAll, describe, expect, it, vi } from "vite-plus/test";

// The words of a document and the secret of a link never reach an error report or
// a trace. This drives the Sentry SDK itself, against a stub in place of the
// network, and reads what it sends.

const WORDS = "The merger closes on Friday";
const QUOTED = encodeURIComponent(WORDS);
// The secret of an invitation, a claim and a sign-in.
const SECRET = "one-time-4f1c";

const reports: string[] = [];

// Usage data is on, as only then a trace is measured.
vi.mock("../posthog", () => ({ runningPostHog: () => ({ get_session_id: () => "" }) }));

describe("what an error report says", () => {
  beforeAll(async () => {
    vi.stubEnv("VITE_SENTRY_DSN", "https://key@o0.ingest.sentry.io/0");
    // Every trace is sampled.
    vi.spyOn(Math, "random").mockReturnValue(0);
    const fetched = vi.fn(async (url: string | URL | Request, init?: RequestInit) => {
      if (String(url).includes("ingest.sentry.io")) {
        const body = init?.body as string | Uint8Array;
        reports.push(typeof body === "string" ? body : new TextDecoder().decode(body));
      }
      return new Response("{}", { status: 200 });
    });
    window.fetch = fetched as typeof fetch;
    vi.stubGlobal("fetch", fetched);
    // The page before this one, after a full load from one of ours to another.
    Object.defineProperty(document, "referrer", {
      configurable: true,
      value: `${window.location.origin}/github/setup?code=${SECRET}&note=${QUOTED}`,
    });
    window.history.replaceState(null, "", `/claim/${SECRET}?code=${SECRET}`);
    document.body.innerHTML = `
      <button id="open" title="${WORDS}" aria-label="Open “${WORDS}”"><span>${WORDS}</span></button>
      <img id="picture" alt="${WORDS}" src="data:," />`;

    const { initSentry, Sentry } = await import("../sentry");
    const { apiErrorFromResponse } = await import("@neokapi/ui");
    initSentry();
    document.querySelector<HTMLElement>("#open")!.click();
    document.querySelector<HTMLElement>("#picture")!.click();
    console.error("could not save", { text: WORDS });
    await fetch(`/api/v1/acme/p1/blocks/main?q=${QUOTED}`);
    await fetch(`/api/v1/join/${SECRET}`, { method: "POST" });
    window.history.pushState(null, "", `/github/setup?code=${SECRET}`);
    Sentry.captureException(new Error("the page stopped"));
    // Browsers put the address of a request they cannot make in the error.
    Sentry.captureException(
      new TypeError(`Failed to parse URL from https://:80/api/find?q=${QUOTED}&limit=5`),
    );
    const sentence = JSON.stringify({ error: `term "${WORDS}" is taken`, code: "term_taken" });
    Sentry.captureException(apiErrorFromResponse(409, sentence));
    Sentry.captureException(apiErrorFromResponse(502, `<html>${WORDS}</html>`));
    await Sentry.flush(2000);
    Sentry.startInactiveSpan({
      name: `button[title="${WORDS}"] > span.icon`,
      attributes: { "lcp.element": `main > img[aria-label="Say \"${WORDS}\""][alt="${WORDS}"]` },
    }).end();
    // A trace is sent once the page has been quiet for a while.
    await vi.waitFor(
      () => {
        for (const op of ["pageload", "navigation", "http.client"]) {
          expect(reports.join("")).toContain(`"${op}"`);
        }
        expect(reports.join("")).toContain("span.icon");
      },
      { timeout: 15_000 },
    );
  }, 25_000);

  afterAll(() => {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
    vi.restoreAllMocks();
  });

  it("names the error, the clicks, the request and the page", () => {
    const report = reports.find((r) => r.includes("the page stopped"))!;
    expect(report).toContain("ui.click");
    expect(report).toContain("button");
    expect(report).toContain("/api/v1/acme/p1/blocks/main");
    expect(report).toContain('"/claim/*"');
    expect(report).toContain("/github/setup");
  });

  it("says what went wrong without the sentence of the server or an address's query", () => {
    const said = reports.join("");
    expect(said).toContain("Failed to parse URL from https://:80/api/find");
    expect(said).toContain('"The server refused a request 409 term_taken"');
    expect(said).toContain('"The server refused a request 502"');
  });

  it("says which element was clicked or was slow, without its labels", () => {
    const said = reports.join("");
    expect(said).toContain("button#open[aria-label][title]");
    expect(said).toContain("button[title] > span.icon");
    expect(said).toContain("main > img[aria-label][alt]");
  });

  it("never sends the words of a document, nor the secret of a link", () => {
    const said = reports.join("\n");
    for (const secret of ["merger", "Friday", SECRET]) expect(said).not.toContain(secret);
  });
});
