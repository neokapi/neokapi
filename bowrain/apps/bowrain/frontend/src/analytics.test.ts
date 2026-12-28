// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";

const posthog = {
  init: vi.fn(),
  capture: vi.fn(),
  register: vi.fn(),
  identify: vi.fn(),
  group: vi.fn(),
  set_config: vi.fn(),
};
vi.mock("posthog-js", () => ({ default: posthog }));

describe("Bowrain Desktop analytics", () => {
  beforeEach(() => {
    vi.resetModules();
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
    vi.clearAllMocks();
    localStorage.clear();
  });

  it("captures explicit events only, whatever the analytics project is set to", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    const { startUsageData } = await import("./analytics");
    startUsageData("u-1");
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
    expect(posthog.identify).toHaveBeenCalledWith("u-1");
  });

  it("does nothing in a build without a key", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "");
    const { startUsageData, captureEvent, usageDataAvailable } = await import("./analytics");
    startUsageData("u-1");
    captureEvent("app_opened");
    expect(usageDataAvailable()).toBe(false);
    expect(posthog.init).not.toHaveBeenCalled();
    expect(posthog.capture).not.toHaveBeenCalled();
  });

  it("does nothing on a machine with Do Not Track, also after a yes", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    vi.stubGlobal("doNotTrack", "1");
    localStorage.setItem("ph_phc_test_posthog", "{}");
    const { startUsageData, usageDataAvailable } = await import("./analytics");
    startUsageData("u-1");
    expect(usageDataAvailable()).toBe(false);
    expect(posthog.init).not.toHaveBeenCalled();
    expect(localStorage).toHaveLength(0);
  });
});
