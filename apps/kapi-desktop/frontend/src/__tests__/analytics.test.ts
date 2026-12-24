// @vitest-environment jsdom
import { beforeEach, describe, expect, it, vi } from "vite-plus/test";

const posthog = {
  init: vi.fn(),
  capture: vi.fn(),
  register: vi.fn(),
  has_opted_out_capturing: vi.fn(() => false),
};
vi.mock("posthog-js", () => ({ default: posthog }));

const settings = { telemetry_disabled: false, telemetry_notice_shown: true, machine_id: "m1" };
const getSettings = vi.fn(async () => settings);
vi.mock("../hooks/useApi", () => ({ api: { getSettings } }));

describe("Kapi Desktop analytics", () => {
  beforeEach(() => {
    vi.resetModules();
    vi.unstubAllEnvs();
    vi.clearAllMocks();
  });

  it("captures explicit events only, whatever the analytics project is set to", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    const { initAnalytics } = await import("../analytics");
    await initAnalytics();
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
    expect(posthog.capture.mock.calls).toEqual([["app_opened", undefined]]);
  });

  it("does nothing once a person has turned it off", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test");
    getSettings.mockResolvedValueOnce({ ...settings, telemetry_disabled: true });
    const { initAnalytics, captureEvent } = await import("../analytics");
    await initAnalytics();
    captureEvent("app_opened");
    expect(posthog.init).not.toHaveBeenCalled();
    expect(posthog.capture).not.toHaveBeenCalled();
  });
});
