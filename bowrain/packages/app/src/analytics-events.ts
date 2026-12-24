/**
 * App-level analytics helpers (epic 018, workstream B).
 *
 * Event names are defined once in `@neokapi/ui`'s `analytics-events.ts` (the
 * lowest shared package, so the instrumented components there use the same
 * constants) and re-exported here for app call sites. This module adds the
 * route-pattern → feature derivation used by the router-driven `$pageview` /
 * `feature_entered` events in BowrainApp.
 */
export { AnalyticsEvents, type AnalyticsEventName } from "@neokapi/ui";

/** PostHog's reserved pageview event name (not part of our taxonomy). */
export const PAGEVIEW_EVENT = "$pageview";

/** Collapse a route path into snake_case, dropping `$param` segments. */
function segmentsToFeature(path: string): string {
  return path
    .split("/")
    .filter((s) => s && !s.startsWith("$"))
    .join("_")
    .replace(/-/g, "_");
}

/**
 * Pages whose event value is not their address. Event values outlive page
 * names: renaming one splits its metric. A pair is a page that shows one
 * project or all of them: the value with a project picked, then without.
 */
const PAGE_FEATURES: Record<string, string | readonly [picked: string, all: string]> = {
  "": ["map", "dashboard"],
  activity: ["feed", "activities"],
  "activity/$entry": "feed",
  "activity/context": "context_activity",
  review: ["review", "review_inbox"],
  "review/suggestions": "rules",
  "review/changes": "context_changes",
  "review/changes/$id": "context_changes",
  "review/voice-rules": "context_voice_review",
  content: "project_source",
  "content/languages": "project_overview",
  "context/explorer/pinned": "pinned",
  "context/terms": "context_concepts",
  "context/terms/$cid": "context_concepts",
  "context/voice/applies": "context_profiles",
  "context/voice/applies/$slug": "context_profiles",
  "context/voice/compliance": "context_dashboard",
  settings: ["project_settings", "settings"],
  "settings/archived": "bin",
  "settings/people": ["project_members", "settings_members"],
  "settings/people/roles": "settings_roles",
  "settings/people/governance": "settings_governance",
  "settings/people/audit-log": "auditlog",
  "settings/connections": ["connectors", "settings_providers"],
  "settings/connections/assistant": "context_voice_mcp_guide",
  "settings/automations": "automations",
  "p/$projectId/s/$stream/at/$": "passage",
};

/**
 * Derive a stable feature name from a TanStack Router route PATTERN (e.g.
 * "/$workspace/p/$projectId/s/$stream/translate/$" → "translate") and whether
 * a project is picked. Patterns, not resolved paths, go in, so no workspace
 * slugs, project ids or file names ever reach analytics. Returns null when the
 * pattern carries no feature (the bare root redirect).
 */
export function featureFromRoutePattern(pattern: string, projectPicked = false): string | null {
  const path = pattern.replace(/\/+$/, "") || "/";
  if (path === "/") return null;
  if (path !== "/$workspace" && !path.startsWith("/$workspace/")) {
    // Auth/entry surfaces: /welcome, /join/$code, /pricing, /device/verify, …
    return segmentsToFeature(path) || null;
  }

  const page = path.slice("/$workspace/".length);
  const feature = PAGE_FEATURES[page];
  if (feature) {
    if (typeof feature === "string") return feature;
    return projectPicked ? feature[0] : feature[1];
  }
  // The surfaces of a document: {read,translate,review,pre-process}/$, whose
  // trailing splat is dropped with every other param segment.
  return segmentsToFeature(page.replace(/^p\/\$projectId\/s\/\$stream\//, "")) || null;
}
