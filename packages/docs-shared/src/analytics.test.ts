// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";

const posthog = { init: vi.fn(), capture: vi.fn(), register: vi.fn() };
vi.mock("posthog-js", () => ({ default: posthog }));

const site = { surface: "kapi-docs", environment: "prod" };

describe("the documentation sites' analytics", () => {
  beforeEach(() => {
    vi.resetModules();
    vi.clearAllMocks();
  });

  it("captures explicit events only, whatever the analytics project is set to", async () => {
    const { initDocsAnalytics, captureDocsPageview } = await import("./analytics");
    initDocsAnalytics({ key: "phc_test", ...site });
    captureDocsPageview();
    await vi.waitFor(() => expect(posthog.capture).toHaveBeenCalled());
    expect(posthog.init).toHaveBeenCalledWith(
      "phc_test",
      expect.objectContaining({
        persistence: "memory",
        autocapture: false,
        disable_session_recording: true,
        advanced_disable_flags: true,
        disable_external_dependency_loading: true,
        capture_heatmaps: false,
        capture_exceptions: false,
      }),
    );
    expect(posthog.capture.mock.calls).toEqual([["$pageview", undefined]]);
  });

  it("does nothing without a key", async () => {
    const { initDocsAnalytics, captureDocsPageview } = await import("./analytics");
    initDocsAnalytics({ key: undefined, ...site });
    captureDocsPageview();
    await Promise.resolve();
    expect(posthog.init).not.toHaveBeenCalled();
    expect(posthog.capture).not.toHaveBeenCalled();
  });
});
