// @vitest-environment jsdom
import { gunzipSync } from "node:zlib";
import { afterAll, expect, it, vi } from "vite-plus/test";

// A page view holds the id of a view, and never an address. This drives
// posthog-js itself through two pages, and reads what it sends.

const settings = { telemetry_disabled: false, telemetry_notice_shown: true };
vi.mock("../hooks/useApi", () => ({ api: { getSettings: async () => settings } }));

const sent: string[] = [];

async function read(body: unknown): Promise<string> {
  if (body == null) return "";
  if (typeof body === "string") return body;
  const bytes = Buffer.from(await new Response(body as BodyInit).arrayBuffer());
  return (bytes[0] === 0x1f ? gunzipSync(bytes) : bytes).toString("utf8");
}

afterAll(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

it("sends no title and no address, of this page or of one before it", async () => {
  vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
  vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
  vi.stubGlobal("fetch", async (_url: unknown, init?: RequestInit) => {
    sent.push(await read(init?.body));
    return new Response("{}", { status: 200 });
  });
  Object.defineProperty(document, "referrer", {
    configurable: true,
    value: "https://app.test/merger/start",
  });
  window.history.replaceState(null, "", "/merger/one#/merger/p/one");
  document.title = "merger.md · Bowrain";

  const { initAnalytics, captureEvent } = await import("../analytics");
  await initAnalytics();
  captureEvent("$pageview", { route: "review" });
  window.history.pushState(null, "", "/merger/two#/merger/p/two");
  captureEvent("$pageview", { route: "home" });
  captureEvent("flow_run_started");

  // Events leave in the order they were captured.
  await vi.waitFor(() => expect(sent.join("")).toContain("flow_run_started"), { timeout: 10_000 });
  expect(sent.join("")).toContain('"route":"review"');
  expect(sent.join("")).not.toContain("merger");
}, 20_000);
