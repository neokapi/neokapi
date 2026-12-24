import { describe, it, expect } from "vite-plus/test";
import { featureFromRoutePattern } from "./analytics-events";

describe("featureFromRoutePattern", () => {
  const page = (path: string, projectPicked = false) =>
    featureFromRoutePattern(`/$workspace/${path}`, projectPicked);

  it("keeps the event value a page had at its former address", () => {
    expect(page("tasks")).toBe("tasks");
    expect(page("runs")).toBe("runs");
    expect(page("activity/$entry")).toBe("feed");
    expect(page("activity/context")).toBe("context_activity");
    expect(page("review/suggestions")).toBe("rules");
    expect(page("review/changes")).toBe("context_changes");
    expect(page("review/changes/$id")).toBe("context_changes");
    expect(page("review/voice-rules")).toBe("context_voice_review");
    expect(page("content")).toBe("project_source");
    expect(page("content/languages")).toBe("project_overview");
    expect(page("context/explorer")).toBe("context_explorer");
    expect(page("context/explorer/pinned")).toBe("pinned");
    expect(page("context/terms")).toBe("context_concepts");
    expect(page("context/terms/$cid")).toBe("context_concepts");
    expect(page("context/memory")).toBe("context_memory");
    expect(page("context/scan/$jobId")).toBe("context_scan");
    expect(page("context/voice/$profileId")).toBe("context_voice");
    expect(page("context/voice/applies/$slug")).toBe("context_profiles");
    expect(page("context/voice/compliance")).toBe("context_dashboard");
    expect(page("settings/archived")).toBe("bin");
    expect(page("settings/people/roles")).toBe("settings_roles");
    expect(page("settings/people/governance")).toBe("settings_governance");
    expect(page("settings/people/audit-log")).toBe("auditlog");
    expect(page("settings/connections/assistant")).toBe("context_voice_mcp_guide");
    expect(page("settings/automations")).toBe("automations");
    expect(page("settings/billing")).toBe("settings_billing");
    expect(page("user-settings")).toBe("user_settings");
  });

  it("tells one project's page from every project's", () => {
    expect(page("", true)).toBe("map");
    expect(page("")).toBe("dashboard");
    expect(page("activity", true)).toBe("feed");
    expect(page("activity")).toBe("activities");
    expect(page("review", true)).toBe("review");
    expect(page("review")).toBe("review_inbox");
    expect(page("settings/", true)).toBe("project_settings");
    expect(page("settings/")).toBe("settings");
    expect(page("settings/people", true)).toBe("project_members");
    expect(page("settings/people")).toBe("settings_members");
    expect(page("settings/connections", true)).toBe("connectors");
    expect(page("settings/connections")).toBe("settings_providers");
  });

  it("names a document's surface without its params", () => {
    const base = "p/$projectId/s/$stream";
    expect(page(`${base}/read/$`)).toBe("read");
    expect(page(`${base}/translate/$`)).toBe("translate");
    expect(page(`${base}/review/$`)).toBe("review");
    expect(page(`${base}/pre-process/$`)).toBe("pre_process");
    expect(page(`${base}/at/$`)).toBe("passage");
  });

  it("derives auth/entry features and drops the bare root", () => {
    expect(featureFromRoutePattern("/")).toBeNull();
    expect(featureFromRoutePattern("/welcome")).toBe("welcome");
    expect(featureFromRoutePattern("/pricing")).toBe("pricing");
    expect(featureFromRoutePattern("/join/$code")).toBe("join");
    expect(featureFromRoutePattern("/claim/$token")).toBe("claim");
    expect(featureFromRoutePattern("/device/verify")).toBe("device_verify");
    expect(featureFromRoutePattern("/account/confirm-email")).toBe("account_confirm_email");
  });

  it("never emits param placeholders or slashes", () => {
    for (const pattern of [
      "/$workspace/p/$projectId/s/$stream/translate/$",
      "/$workspace/context/voice/$profileId",
      "/join/$code",
    ]) {
      const feature = featureFromRoutePattern(pattern);
      expect(feature).not.toBeNull();
      expect(feature).not.toMatch(/[$/]/);
    }
  });
});
