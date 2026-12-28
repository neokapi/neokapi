// @vitest-environment jsdom
import { afterAll, beforeAll, expect, it, vi } from "vite-plus/test";
import { bodyOf } from "./requests";

// posthog-js loads some of its parts as extra scripts, when they are on in the
// settings of the analytics project. This drives the library itself against a
// project where surveys, a support chat and recordings are on.

const requests: string[] = [];

beforeAll(() => {
  vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
  vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
  vi.stubGlobal("fetch", async (_url: unknown, init?: RequestInit) => {
    requests.push(await bodyOf(init?.body));
    const settings = {
      autocapture_opt_out: false,
      surveys: true,
      conversations: { enabled: true, token: "test", widgetEnabled: true },
      sessionRecording: { endpoint: "/s/" },
    };
    return new Response(JSON.stringify(settings), { status: 200 });
  });
  // The library puts its scripts beside the first script of the page.
  document.head.append(document.createElement("script"));
  document.body.innerHTML = `<button id="next">Next</button>`;
});
afterAll(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

it("loads only the script for web vitals, whatever is on in the analytics project", async () => {
  const { startUsageData } = await import("../posthog");
  startUsageData("user-1");
  // A click is sent only after the library has read the project's settings.
  await vi.waitFor(
    () => {
      document.querySelector<HTMLElement>("#next")!.click();
      expect(requests.join("\n")).toContain('"$autocapture"');
    },
    { timeout: 25_000, interval: 500 },
  );
  const files = [...document.scripts].map((script) => script.src.split("/").pop()).filter(Boolean);
  expect(files).toEqual(["web-vitals-with-attribution.js"]);
}, 45_000);
