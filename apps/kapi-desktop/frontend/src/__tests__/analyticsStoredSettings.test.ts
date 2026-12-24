// @vitest-environment jsdom
import { gunzipSync } from "node:zlib";
import { afterAll, expect, it, vi } from "vite-plus/test";

// An installed app keeps the analytics library's state between runs, with any
// setting of the analytics project an earlier version read. This drives
// posthog-js itself from such a state, and reads what it sends.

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

it("sends no error text, whatever setting an earlier version stored", async () => {
  vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
  vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
  vi.stubGlobal("fetch", async (_url: unknown, init?: RequestInit) => {
    sent.push(await read(init?.body));
    return new Response("{}", { status: 200 });
  });
  localStorage.setItem(
    "ph_phc_test_posthog",
    JSON.stringify({ distinct_id: "m1", $exception_capture_enabled_server_side: true }),
  );

  const { initAnalytics, captureEvent } = await import("../analytics");
  await initAnalytics();
  const error = new Error("The merger closes on Friday");
  window.onerror?.(error.message, "app.js", 1, 1, error);
  captureEvent("flow_run_started");

  // Events leave in the order they were captured, so the error's is out by now.
  await vi.waitFor(() => expect(sent.join("")).toContain("flow_run_started"), { timeout: 10_000 });
  expect(sent.join("")).not.toContain("merger");
}, 20_000);
