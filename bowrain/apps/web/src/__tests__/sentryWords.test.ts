// @vitest-environment jsdom
import { afterAll, beforeAll, describe, expect, it, vi } from "vite-plus/test";

// The words of a document and the token of a link never reach an error report or
// a trace. This drives the Sentry SDK itself, against a stub in place of the
// network, and reads what it sends.

const WORDS = "The merger closes on Friday";
const TOKEN = "one-time-4f1c";

const reports: string[] = [];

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
    window.history.replaceState(null, "", `/account/confirm-email?token=${TOKEN}`);
    document.body.innerHTML = `
      <button id="open" title="${WORDS}" aria-label="Open “${WORDS}”"><span>${WORDS}</span></button>
      <img id="picture" alt="${WORDS}" src="data:," />`;

    const { initSentry, Sentry } = await import("../sentry");
    initSentry();
    document.querySelector<HTMLElement>("#open")!.click();
    document.querySelector<HTMLElement>("#picture")!.click();
    await fetch(`/api/v1/acme/p1/blocks/main?q=${encodeURIComponent(WORDS)}`);
    window.history.pushState(null, "", `/github/setup?code=${TOKEN}`);
    Sentry.captureException(new Error("the page stopped"));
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
    expect(report).toContain("/account/confirm-email");
    expect(report).toContain("/github/setup");
  });

  it("says which element was clicked or was slow, without its labels", () => {
    const said = reports.join("");
    expect(said).toContain("button#open[aria-label][title]");
    expect(said).toContain("button[title] > span.icon");
    expect(said).toContain("main > img[aria-label][alt]");
  });

  it("never sends the words of a document, nor the token of a link", () => {
    const said = reports.join("\n");
    for (const secret of ["merger", "Friday", TOKEN]) expect(said).not.toContain(secret);
  });
});
