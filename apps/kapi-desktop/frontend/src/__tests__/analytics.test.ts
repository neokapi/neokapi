// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";

const startTelemetry = vi.fn(async (): Promise<boolean | null> => true);
const reportUsage = vi.fn(async (_event: string, _fields: Record<string, string>) => undefined);
const reportClickToBackend = vi.fn(async (_click: object) => undefined);
vi.mock("../hooks/useApi", () => ({
  api: { startTelemetry, reportUsage, reportClick: reportClickToBackend },
}));

const {
  startUsageData,
  captureAction,
  captureEvent,
  capturePageview,
  durationBucket,
  reportClick,
} = await import("../analytics");

describe("usage data", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("shows the question only when the backend returns true", async () => {
    expect(await startUsageData()).toBe(true);
    startTelemetry.mockResolvedValueOnce(false);
    expect(await startUsageData()).toBe(false);
    startTelemetry.mockResolvedValueOnce(null);
    expect(await startUsageData()).toBe(false);
  });

  it("gives the backend the event and its fields, and nothing from the window", () => {
    document.title = "merger.md";
    capturePageview("projects/checks");
    captureEvent("flow_run_started", { flow: "translate" });
    captureAction("approve_all_passing");
    expect(reportUsage.mock.calls).toEqual([
      ["$pageview", { route: "projects/checks" }],
      ["flow_run_started", { flow: "translate" }],
      ["app_action_used", { action: "approve_all_passing" }],
    ]);
  });

  it("drops a report that fails", async () => {
    reportUsage.mockRejectedValueOnce(new Error("no backend"));
    expect(() => captureEvent("flow_run_started")).not.toThrow();
    reportUsage.mockImplementationOnce(() => {
      throw new Error("no such method");
    });
    expect(() => captureEvent("flow_run_started")).not.toThrow();
    await Promise.resolve();
  });

  it("gives the backend a click, and drops one that fails", async () => {
    const click = { screen: "home", x: 1, y: 2, width: 3, height: 4 } as const;
    reportClickToBackend.mockRejectedValueOnce(new Error("no backend"));
    expect(() => reportClick(click)).not.toThrow();
    await Promise.resolve();
    expect(reportClickToBackend.mock.calls).toEqual([[click]]);
  });

  it("reports a coarse duration", () => {
    expect([undefined, 500, 5_000, 50_000, 500_000].map(durationBucket)).toEqual([
      "unknown",
      "<1s",
      "<10s",
      "<60s",
      ">=60s",
    ]);
  });
});
