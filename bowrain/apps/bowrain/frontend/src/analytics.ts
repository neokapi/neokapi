// Usage data of the desktop app. It runs only for a person who said yes to it,
// which is an answer of their account (usage-data.tsx in the shared app).
//
// posthog-js is keyed by VITE_POSTHOG_KEY at build time: dev and self-builds are
// keyless and silent (no analytics code runs), and so is an app on a machine
// with Do Not Track set. The desktop never reports concrete URLs, file paths,
// project names, or content: pageviews carry the matched route *pattern* only,
// and every URL-ish default property is scrubbed from every event before it
// leaves the app.
import posthog, { PostHog } from "posthog-js";
import { forgetPostHog, silencePostHog } from "@neokapi/ui/analytics/posthog-stop.ts";

const POSTHOG_KEY = import.meta.env.VITE_POSTHOG_KEY as string | undefined;
const POSTHOG_HOST = (import.meta.env.VITE_POSTHOG_HOST as string) || "https://eu.i.posthog.com";

// What versions before the question kept here: whether the statistics were on,
// and whether their notice was shown.
const FORMER_SETTING = "bowrain-telemetry";

// The OS-level DO_NOT_TRACK convention surfaces in the webview as
// navigator.doNotTrack (with legacy spellings); honor any of them.
function doNotTrack(): boolean {
  const nav = navigator as Navigator & { doNotTrack?: string; msDoNotTrack?: string };
  const win = window as Window & { doNotTrack?: string };
  const value = nav.doNotTrack ?? win.doNotTrack ?? nav.msDoNotTrack;
  return value === "1" || value === "yes";
}

// A property posthog-js fills in from the webview: its title, and the addresses
// of the page, the one before it, the first of the visit and the first ever.
// They are dropped from every event, because a title names a document and the
// address's hash route contains workspace slugs and project ids.
const TELLS_WHERE = /^title$|(url|pathname|host|referrer|referring_domain)$/;

/** The client that runs, and the account it runs for. */
let running: typeof posthog | undefined;
let account: string | undefined;
/** A client that was stopped never runs again, so a later yes gets a new one. */
let used = false;

/** True when a key is baked into this build and Do Not Track is not set. */
export function usageDataAvailable(): boolean {
  return Boolean(POSTHOG_KEY) && !doNotTrack();
}

/**
 * Starts usage data for the account `userId`, whose person said yes. Nothing
 * else starts it, so before a yes, and after a no, PostHog receives no request
 * and the app stores nothing for it. The account id is the only thing about the
 * person that is sent.
 */
export function startUsageData(userId: string): void {
  if (!usageDataAvailable()) {
    stopUsageData();
    return;
  }
  if (running && account === userId) return;
  if (running) stopUsageData();
  const client = used ? new PostHog() : posthog;
  used = true;
  init(client);
  running = client;
  account = userId;
  client.identify(userId);
}

/** Stops usage data at once and removes everything stored for it. */
export function stopUsageData(): void {
  const client = running;
  running = undefined;
  account = undefined;
  if (client) silencePostHog(client);
  else forgetPostHog();
  try {
    localStorage.removeItem(FORMER_SETTING);
  } catch {
    // A webview without storage holds nothing in it.
  }
}

function init(client: typeof posthog): void {
  client.init(POSTHOG_KEY!, {
    api_host: POSTHOG_HOST,
    // The identifier stays in the webview's own storage; no cross-site cookies.
    persistence: "localStorage",
    respect_dnt: true,
    autocapture: false,
    capture_pageview: false,
    capture_pageleave: false,
    disable_session_recording: true,
    disable_surveys: true,
    // Only this code decides what is captured, never a setting of the analytics
    // project. A setting could otherwise turn on the capture of clicks or
    // errors, with the text in them. The library keeps such a setting between
    // runs, so what it could start without asking is refused by name too.
    advanced_disable_flags: true,
    disable_external_dependency_loading: true,
    capture_heatmaps: false,
    capture_exceptions: false,
    sanitize_properties: (properties) => {
      for (const key of Object.keys(properties)) {
        if (TELLS_WHERE.test(key)) delete properties[key];
      }
      return properties;
    },
  });
  // Mandatory taxonomy property discriminating this surface on every event.
  client.register({ surface: "bowrain-desktop" });
}

/** Capture an explicit event. It is dropped unless usage data runs. */
export function captureEvent(event: string, properties?: Record<string, unknown>): void {
  running?.capture(event, properties);
}

/** Associate the session with a PostHog group (e.g. the server workspace). */
export function groupAnalytics(type: string, key: string): void {
  running?.group(type, key);
}
