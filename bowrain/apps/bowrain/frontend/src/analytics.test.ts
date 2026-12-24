// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";

const posthog = {
  init: vi.fn(),
  capture: vi.fn(),
  register: vi.fn(),
  has_opted_out_capturing: vi.fn(() => false),
};
vi.mock("posthog-js", () => ({ default: posthog }));

describe("Bowrain Desktop analytics", () => {
  beforeEach(() => {
    vi.resetModules();
    vi.unstubAllEnvs();
    vi.clearAllMocks();
    localStorage.clear();
  });

  it("captures explicit events only, whatever the analytics project is set to", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    const { initAnalytics } = await import("./analytics");
    initAnalytics();
    expect(posthog.init).toHaveBeenCalledWith(
      "phc_test",
      expect.objectContaining({
        autocapture: false,
        disable_session_recording: true,
        advanced_disable_flags: true,
        disable_external_dependency_loading: true,
        capture_heatmaps: false,
        capture_exceptions: false,
      }),
    );
  });

  it("does nothing in a build without a key", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "");
    const { initAnalytics, captureEvent } = await import("./analytics");
    initAnalytics();
    captureEvent("app_opened");
    expect(posthog.init).not.toHaveBeenCalled();
    expect(posthog.capture).not.toHaveBeenCalled();
  });
});
