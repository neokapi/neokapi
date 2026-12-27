/* eslint-disable @typescript-eslint/unbound-method */
import { describe, it, expect, vi, beforeEach, beforeAll } from "vite-plus/test";

// Mock posthog-js before importing our module.
vi.mock("posthog-js", () => ({
  default: {
    init: vi.fn(),
    identify: vi.fn(),
    set_config: vi.fn(),
    capture: vi.fn(),
    group: vi.fn(),
    register: vi.fn(),
  },
}));

/** The init config the web app is expected to start with. */
const WEB_APP_INIT = {
  api_host: "https://eu.i.posthog.com",
  // SPA pageviews come from the router subscription, not full loads.
  capture_pageview: false,
  capture_pageleave: true,
  // Clicks without the words on them (posthogClicks.test.ts).
  autocapture: true,
  mask_all_text: true,
  mask_all_element_attributes: true,
  capture_dead_clicks: false,
  capture_heatmaps: false,
  capture_exceptions: false,
  logs: { beforeSend: expect.any(Function) as unknown },
  // No event holds the part of an address after `#` (passageLinkPrivacy.test.ts).
  disable_capture_url_hashes: true,
  // Session replay, privacy-first (all inputs masked).
  disable_session_recording: true,
  session_recording: {
    maskAllInputs: true,
    maskTextSelector: "[data-sensitive]",
    // No request's headers or body, whatever the analytics project says.
    recordHeaders: false,
    recordBody: false,
    maskCapturedNetworkRequestFn: expect.any(Function) as unknown,
    maskAttributeFn: expect.any(Function) as unknown,
  },
  // Every address is cut to its path (posthogAddresses.test.ts).
  before_send: expect.any(Function) as unknown,
  advanced_disable_feature_flags: true,
  // Core Web Vitals ($web_vitals).
  capture_performance: { web_vitals: true },
  // Real PostHog UI host (api_host may be the first-party proxy).
  ui_host: "https://eu.posthog.com",
  // The identifier stays on this host rather than the registrable domain the
  // cookieless landing and documentation sites share.
  cross_subdomain_cookie: false,
};

describe("posthog integration", () => {
  // The first dynamic import in the file pays a one-time cold cost — the vite
  // transform of the module graph plus test-environment setup — that the log
  // attributes ~5s to on a cold cache. Charged against a single test's default
  // 5s budget it flakes the first case on slower CI runners, so we absorb it
  // here in a hook with generous headroom; every test then imports warm.
  beforeAll(async () => {
    await import("../posthog");
  }, 30000);

  beforeEach(() => {
    vi.resetModules();
    vi.unstubAllEnvs();
    vi.clearAllMocks();
  });

  // Loading the module, which is what the app entry does, starts nothing.
  // `posthog.init` is the call that stores an identifier, arms autocapture and
  // starts session replay (usageAnswer.test.ts reads the requests and the
  // storage).
  it("initializes nothing on import, even with a key configured", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    await import("../posthog");
    expect(vi.mocked(posthog.init)).not.toHaveBeenCalled();
    expect(vi.mocked(posthog.register)).not.toHaveBeenCalled();
  });

  it("exposes no way to start analytics without an account", async () => {
    const module = await import("../posthog");
    expect(Object.keys(module).sort()).toEqual([
      "captureEvent",
      "groupIdentify",
      "runningPostHog",
      "startUsageData",
      "stopUsageData",
      "usageDataAvailable",
    ]);
  });

  it("captures nothing before a yes", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { captureEvent, groupIdentify, runningPostHog } = await import("../posthog");

    captureEvent("$pageview", { path_pattern: "/" });
    captureEvent("signup_redirect_started", { has_plan: true }, { transport: "beacon" });
    groupIdentify("workspace", "ws-1");

    expect(runningPostHog()).toBeUndefined();

    expect(vi.mocked(posthog.init)).not.toHaveBeenCalled();
    expect(vi.mocked(posthog.capture)).not.toHaveBeenCalled();
    expect(vi.mocked(posthog.group)).not.toHaveBeenCalled();
  });

  it("starts for the account, with router-driven pageviews", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { startUsageData } = await import("../posthog");
    startUsageData("user-1");
    expect(vi.mocked(posthog.init)).toHaveBeenCalledWith("phc_test_key", WEB_APP_INIT);
  });

  it("keeps the identifier on this host, off the domain the cookieless sites share", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { startUsageData } = await import("../posthog");
    startUsageData("user-1");
    const [, config] = vi.mocked(posthog.init).mock.calls[0] as [string, Record<string, unknown>];
    // PostHog defaults this to true, which puts the cookie on `.bowrain.cloud` —
    // the domain the landing and documentation sites publish as cookieless.
    expect(config.cross_subdomain_cookie).toBe(false);
  });

  it("registers the surface + environment super-properties on init", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { startUsageData } = await import("../posthog");
    startUsageData("user-1");
    expect(vi.mocked(posthog.register)).toHaveBeenCalledWith({
      surface: "web-app",
      environment: expect.any(String) as string,
    });
  });

  it("starts nothing without a key", async () => {
    const posthog = (await import("posthog-js")).default;
    const { startUsageData } = await import("../posthog");
    startUsageData("user-1");
    expect(vi.mocked(posthog.init)).not.toHaveBeenCalled();
    expect(vi.mocked(posthog.identify)).not.toHaveBeenCalled();
  });

  it("sends the account id alone about the person", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { startUsageData } = await import("../posthog");
    startUsageData("user-1");
    expect(vi.mocked(posthog.identify)).toHaveBeenCalledWith("user-1");
  });

  // Route loads re-run, and both the index and the workspace entry follow the
  // answer; PostHog only needs telling once.
  it("starts once for an account", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { startUsageData, runningPostHog } = await import("../posthog");
    startUsageData("user-1");
    startUsageData("user-1");
    expect(vi.mocked(posthog.init)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(posthog.identify)).toHaveBeenCalledTimes(1);
    expect(runningPostHog()).toBe(posthog);
  });

  it("captureEvent is a no-op without key", async () => {
    const posthog = (await import("posthog-js")).default;
    const { captureEvent } = await import("../posthog");
    captureEvent("feature_entered", { feature: "translate" });
    expect(vi.mocked(posthog.capture)).not.toHaveBeenCalled();
  });

  it("captureEvent forwards to posthog.capture after a yes", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { startUsageData, captureEvent } = await import("../posthog");
    startUsageData("user-1");
    captureEvent("$pageview", { path_pattern: "/$workspace/context/terms" });
    expect(vi.mocked(posthog.capture)).toHaveBeenCalledWith("$pageview", {
      path_pattern: "/$workspace/context/terms",
    });
  });

  it("captureEvent honours the beacon transport for events fired on the way out", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { startUsageData, captureEvent } = await import("../posthog");
    startUsageData("user-1");
    captureEvent("checkout_started", { plan: "pro" }, { transport: "beacon" });
    expect(vi.mocked(posthog.capture)).toHaveBeenCalledWith(
      "checkout_started",
      { plan: "pro" },
      { transport: "sendBeacon" },
    );
  });

  it("groupIdentify is a no-op without key", async () => {
    const posthog = (await import("posthog-js")).default;
    const { groupIdentify } = await import("../posthog");
    groupIdentify("workspace", "ws-1");
    expect(vi.mocked(posthog.group)).not.toHaveBeenCalled();
  });

  it("groupIdentify forwards to posthog.group after a yes", async () => {
    vi.stubEnv("VITE_POSTHOG_KEY", "phc_test_key");
    const posthog = (await import("posthog-js")).default;
    const { startUsageData, groupIdentify } = await import("../posthog");
    startUsageData("user-1");
    groupIdentify("workspace", "ws-1");
    expect(vi.mocked(posthog.group)).toHaveBeenCalledWith("workspace", "ws-1");
  });
});
