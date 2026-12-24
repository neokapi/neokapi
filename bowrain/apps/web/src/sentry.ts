import * as Sentry from "@sentry/react";
import { ApiError } from "@neokapi/ui";
import posthog from "posthog-js";

const SENTRY_DSN = import.meta.env.VITE_SENTRY_DSN as string | undefined;

// posthogSessionTags attaches the active PostHog session id + replay URL to a
// Sentry event, so an operator triaging an error can jump straight to the
// recording of what the user did. Guarded so it is safe when replay is off or
// the posthog-js API differs across versions.
function posthogSessionTags(event: Sentry.ErrorEvent): Sentry.ErrorEvent {
  try {
    const ph = posthog as unknown as {
      get_session_id?: () => string | undefined;
      get_session_replay_url?: (opts?: { withTimestamp?: boolean }) => string | undefined;
    };
    const sessionId = ph.get_session_id?.();
    const replayUrl = ph.get_session_replay_url?.({ withTimestamp: true });
    if (sessionId || replayUrl) {
      event.tags = {
        ...event.tags,
        ...(sessionId ? { posthog_session_id: sessionId } : {}),
        ...(replayUrl ? { posthog_replay_url: replayUrl } : {}),
      };
    }
  } catch {
    // Never let telemetry-linking break error reporting.
  }
  return event;
}

/**
 * What a report may say of an address or an element: the path of the address,
 * and the element without its labels. A request for the blocks that hold some
 * words has them in its query, a sign-in comes back with a code there, a claim
 * or an invitation has its secret in the path, and a label quotes what its
 * button acts on.
 */
function unquoted(text: string): string {
  return text
    .replace(/\[(aria-label|title|alt|name)=".*?"\](?=$|\[| > )/gs, "[$1]")
    .replace(/^((?:https?:\/)?\/[^\s?#]*)[?#].*$/s, "$1")
    .replace(/(\/[^\s?#]*)[?#]\S*/g, "$1")
    .replace(/(\/(?:claim|join)\/)[^\s/]+/g, "$1*");
}

/** The attributes that hold an address's query or fragment alone. */
const AFTER_THE_PATH = /^(url|http)\.(query|fragment)$/;

/** A report with every text in it unquoted, wherever the SDK put the text. */
function unquotedReport<T>(value: T): T {
  if (typeof value === "string") return unquoted(value) as T;
  if (Array.isArray(value)) return value.map(unquotedReport) as T;
  if (!value || Object.getPrototypeOf(value) !== Object.prototype) return value;
  return Object.fromEntries(
    Object.entries(value)
      .filter(([name]) => !AFTER_THE_PATH.test(name))
      // The SDK's own objects, which it never sends.
      .map(([name, held]) => [
        name,
        name === "sdkProcessingMetadata" ? held : unquotedReport(held),
      ]),
  ) as T;
}

/**
 * A request the server refused is reported by its status and its code. The
 * server's sentence is for the person: it can quote a term or name a file.
 */
function unquotedRefusals(event: Sentry.ErrorEvent, error: unknown): Sentry.ErrorEvent {
  for (const said of event.exception?.values ?? []) {
    if (said.type !== "ApiError") continue;
    const refused = error instanceof ApiError ? error : undefined;
    const code = [refused?.details?.code, refused?.code].find(
      (name) => typeof name === "string" && /^[\w.-]+$/.test(name),
    );
    said.value = ["The server refused a request", refused?.status, code].filter(Boolean).join(" ");
  }
  return event;
}

let initialized = false;

/**
 * initSentry wires browser error + performance monitoring for the web app.
 *
 * Gated on VITE_SENTRY_DSN: keyless builds (local dev, forks) are silent
 * no-ops, mirroring the PostHog seam. The DSN is publish-safe — it ships in the
 * bundle by design.
 *
 * Correlation: server responses carry X-Request-ID, surfaced to the user as an
 * error "reference"; backend exceptions are tagged with that same id in Sentry.
 * Frontend events are tagged surface: "web-app" so they are separable from the
 * server project in the same Sentry org.
 */
export function initSentry() {
  if (initialized || !SENTRY_DSN) return;
  Sentry.init({
    dsn: SENTRY_DSN,
    environment: import.meta.env.MODE,
    // Modest tracing by default; tune via the Sentry project if needed.
    integrations: (defaults) => [
      // A line of the console can hold any object or sentence.
      ...defaults.filter(({ name }) => name !== "Console"),
      Sentry.browserTracingIntegration(),
    ],
    tracesSampleRate: 0.1,
    // Never ship the user's IP, cookies, request or response headers or
    // bodies, which could carry tokens. The SDK collects all of them unless
    // told otherwise.
    dataCollection: {
      userInfo: false,
      cookies: false,
      httpHeaders: false,
      httpBodies: [],
    },
    // Link each error to the PostHog session replay (error → watch the session).
    beforeSend: (event, hint) =>
      posthogSessionTags(unquotedReport(unquotedRefusals(event, hint.originalException))),
    // The spans of a trace: a page, a request, or an element that was slow.
    beforeSendSpan: unquotedReport,
  });
  Sentry.setTag("surface", "web-app");
  initialized = true;
}

/** True when Sentry is configured (used to choose the ErrorBoundary variant). */
export function sentryEnabled(): boolean {
  return initialized;
}

export { Sentry };
