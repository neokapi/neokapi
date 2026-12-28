// @vitest-environment jsdom
import { afterAll, afterEach, beforeEach, describe, expect, it, vi } from "vite-plus/test";
import { bodyOf } from "./requests";

// Usage data runs only after a yes. This drives posthog-js itself, against a
// stub in place of the network, and reads what the library sends and what it
// leaves in the browser.

const requests: { to: string; body: string }[] = [];

/** Every request that left. jsdom has no beacon, so the library sends all of them
 * with fetch. */
const requested = () => requests.map(({ to, body }) => `${to}\n${body}`).join("\n");

/** The names of everything the browser holds for this origin. */
const stored = () => [
  ...Object.keys(localStorage),
  ...Object.keys(sessionStorage),
  ...document.cookie.split("; ").flatMap((cookie) => cookie.split("=")[0] || []),
];

const flushed = () => new Promise((resolve) => setTimeout(resolve, 3500));

describe("usage data follows the answer", () => {
  beforeEach(() => {
    vi.resetModules();
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
    vi.stubGlobal("fetch", async (url: string | URL | Request, init?: RequestInit) => {
      const to = url instanceof Request ? url.url : String(url);
      const request = { to, body: "" };
      requests.push(request);
      request.body = await bodyOf(init?.body);
      return new Response(JSON.stringify({ autocapture_opt_out: false }), { status: 200 });
    });
    document.body.innerHTML = `<button id="next">Next</button>`;
    localStorage.setItem("bowrain-ui", "{}");
  });
  afterEach(() => {
    requests.length = 0;
    localStorage.clear();
    sessionStorage.clear();
  });
  afterAll(() => {
    vi.unstubAllGlobals();
    vi.unstubAllEnvs();
  });

  /** What a person does on a page: they click, open another page and leave. */
  function use(app: typeof import("../posthog")) {
    app.captureEvent("$pageview", { path_pattern: "/$workspace" });
    app.groupIdentify("workspace", "ws-1");
    app.captureEvent("feature_entered", { feature: "content" });
    app.captureEvent("signed_out", undefined, { transport: "beacon" });
    document.querySelector<HTMLElement>("#next")!.click();
    window.dispatchEvent(new Event("pagehide"));
    window.dispatchEvent(new Event("beforeunload"));
  }

  it("sends and stores nothing before an answer", async () => {
    const app = await import("../posthog");
    app.stopUsageData();
    use(app);
    await flushed();
    expect(requests).toEqual([]);
    expect(stored()).toEqual(["bowrain-ui"]);
  }, 20_000);

  it("removes what an earlier version stored without a question", async () => {
    localStorage.setItem("ph_phc_test_posthog", `{"distinct_id":"user-1"}`);
    localStorage.setItem("__ph_opt_in_out_phc_test", "1");
    sessionStorage.setItem("ph_phc_test_window_id", "w");
    document.cookie = "ph_phc_test_posthog=user-1; path=/";
    document.cookie = "bowrain_session=s; path=/";
    const app = await import("../posthog");
    app.stopUsageData();
    expect(stored()).toEqual(["bowrain-ui", "bowrain_session"]);
    expect(requests).toEqual([]);
    document.cookie = "bowrain_session=; path=/; max-age=0";
  });

  it("sends after a yes, stops at a no, and starts again at a later yes", async () => {
    const app = await import("../posthog");
    app.startUsageData("user-1");
    use(app);
    await vi.waitFor(() => expect(requested()).toContain('"feature_entered"'), { timeout: 15_000 });
    expect(requested()).toContain('"distinct_id":"user-1"');
    expect(stored()).toContain("ph_phc_test_posthog");

    // What is still queued at the no is dropped with the rest.
    app.captureEvent("queued_before_the_no");
    requests.length = 0;
    app.stopUsageData();
    expect(stored()).toEqual(["bowrain-ui"]);
    use(app);
    await flushed();
    expect(requests).toEqual([]);
    expect(stored()).toEqual(["bowrain-ui"]);
    expect(app.runningPostHog()).toBeUndefined();

    app.startUsageData("user-1");
    use(app);
    await vi.waitFor(() => expect(requested()).toContain('"feature_entered"'), { timeout: 15_000 });
    expect(requested().match(/"event":"feature_entered"/g)).toHaveLength(1);
    expect(requested()).not.toContain("queued_before_the_no");
    app.stopUsageData();
  }, 60_000);
});
