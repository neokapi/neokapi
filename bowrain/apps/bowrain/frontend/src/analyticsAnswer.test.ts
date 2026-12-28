// @vitest-environment jsdom
import { gunzipSync } from "node:zlib";
import { afterAll, expect, it, vi } from "vite-plus/test";

// Usage data runs only after a yes. This drives posthog-js itself, and reads
// what it sends and what stays in the webview.

const sent: string[] = [];

async function read(body: unknown): Promise<string> {
  if (body == null) return "";
  if (typeof body === "string") return body;
  const bytes = Buffer.from(await new Response(body as BodyInit).arrayBuffer());
  return (bytes[0] === 0x1f ? gunzipSync(bytes) : bytes).toString("utf8");
}

const flushed = () => new Promise((resolve) => setTimeout(resolve, 3500));

afterAll(() => {
  vi.unstubAllGlobals();
  vi.unstubAllEnvs();
});

it("sends and stores nothing without a yes, and stops at a no", async () => {
  vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
  vi.stubEnv("VITE_POSTHOG_HOST", "https://ph.test");
  vi.stubGlobal("fetch", async (url: unknown, init?: RequestInit) => {
    sent.push(`${String(url)} ${await read(init?.body)}`);
    return new Response("{}", { status: 200 });
  });
  // What a version before the question left: the statistics were on.
  localStorage.setItem("bowrain-ui", "{}");
  localStorage.setItem("bowrain-telemetry", `{"enabled":true,"noticeShown":true}`);
  localStorage.setItem("ph_phc_test_posthog", `{"distinct_id":"m1"}`);
  const { captureEvent, startUsageData, stopUsageData } = await import("./analytics");

  stopUsageData();
  captureEvent("before_an_answer");
  await flushed();
  expect(sent).toEqual([]);
  expect(Object.keys(localStorage)).toEqual(["bowrain-ui"]);

  startUsageData("u-1");
  captureEvent("after_a_yes");
  await vi.waitFor(() => expect(sent.join("")).toContain("after_a_yes"), { timeout: 10_000 });
  expect(sent.join("")).toContain('"distinct_id":"u-1"');
  expect(sent.join("")).not.toContain("before_an_answer");
  expect(Object.keys(localStorage)).toContain("ph_phc_test_posthog");

  sent.length = 0;
  captureEvent("queued_before_the_no");
  stopUsageData();
  captureEvent("after_the_no");
  window.dispatchEvent(new Event("pagehide"));
  await flushed();
  expect(sent).toEqual([]);
  expect(Object.keys(localStorage)).toEqual(["bowrain-ui"]);
}, 40_000);
