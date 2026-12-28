// @vitest-environment jsdom
import { afterAll, beforeAll, expect, it, vi } from "vite-plus/test";
import { bodyOf } from "./requests";

// A recording of a session contains the names and the texts on a page. This
// drives posthog-js itself against an analytics project that is set to record,
// and reads what the library loads and sends.

const requests: string[] = [];

beforeAll(() => {
  vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
  vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
  vi.stubGlobal("fetch", async (url: string | URL | Request, init?: RequestInit) => {
    const to = url instanceof Request ? url.url : String(url);
    requests.push(`${to} ${await bodyOf(init?.body)}`);
    const settings = { autocapture_opt_out: false, sessionRecording: { endpoint: "/s/" } };
    return new Response(JSON.stringify(settings), { status: 200 });
  });
  // The library starts the parts that need the page once it has a script.
  document.head.append(document.createElement("script"));
  document.body.innerHTML = `<button id="next">Next</button>`;
});
afterAll(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

it("records no session, whatever the analytics project is set to", async () => {
  const { startUsageData, captureEvent, runningPostHog } = await import("../posthog");
  startUsageData("user-1");
  captureEvent("$pageview", { path_pattern: "/$workspace" });
  // A click is sent only after the library has read the project's settings.
  await vi.waitFor(
    () => {
      document.querySelector<HTMLElement>("#next")!.click();
      expect(requests.join("\n")).toContain('"$autocapture"');
    },
    { timeout: 25_000, interval: 500 },
  );
  expect(requests.filter((request) => /\/config\b/.test(request))).not.toEqual([]);
  expect(runningPostHog()?.sessionRecordingStarted()).toBe(false);
  expect([...document.scripts].map((script) => script.src).join()).not.toContain("recorder");
  expect(requests.join("\n")).not.toMatch(/\$snapshot|ph\.test\/s\//);
}, 45_000);
