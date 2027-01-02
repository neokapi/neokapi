import * as Sentry from "@sentry/react";
import { changeTexts, pathsOnly } from "@neokapi/ui/analytics/address.ts";
import { ApiError } from "@neokapi/ui/errors/ApiError.ts";
import { runningPostHog } from "./posthog";

const SENTRY_DSN = import.meta.env.VITE_SENTRY_DSN as string | undefined;

// posthogSessionTag adds the id of the PostHog session to a report, so that an
// operator can find the events around an error. There is none unless the person
// said yes to usage data, and the report is then sent without it.
function posthogSessionTag(event: Sentry.ErrorEvent): Sentry.ErrorEvent {
  try {
    const session = runningPostHog()?.get_session_id();
    if (session) event.tags = { ...event.tags, posthog_session_id: session };
  } catch {
    // Never let telemetry-linking break error reporting.
  }
  return event;
}

/**
 * What a report may say of an address or an element: the path of the address
 * (`pathsOnly`), and the element without its labels, as a label quotes what its
 * button acts on.
 */
function unquoted(text: string): string {
  return pathsOnly(text.replace(/\[(aria-label|title|alt|name)=".*?"\](?=$|\[| > )/gs, "[$1]"));
}

/** The attributes that hold an address's query or fragment alone. */
const AFTER_THE_PATH = /^(url|http)\.(query|fragment)$/;

/** A report with every text in it unquoted. */
function unquotedReport<T>(report: T): T {
  return changeTexts(
    report,
    (text, name) => (AFTER_THE_PATH.test(name) ? undefined : unquoted(text)),
    // The SDK's own objects, which it never sends.
    ["sdkProcessingMetadata"],
  );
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
    integrations: (defaults) => [
      // A line of the console can hold any object or sentence.
      ...defaults.filter(({ name }) => name !== "Console"),
      Sentry.browserTracingIntegration(),
    ],
    // How long a page and its requests take is a statistic, as usage data is, so
    // it is measured only for a person who said yes to that, and for one page in
    // ten. The server samples its own traces whatever the browser sends.
    tracesSampler: () => (runningPostHog() ? 0.1 : 0),
    // Never ship the user's IP, cookies, request or response headers or
    // bodies, which could carry tokens. The SDK collects all of them unless
    // told otherwise.
    dataCollection: {
      userInfo: false,
      cookies: false,
      httpHeaders: false,
      httpBodies: [],
    },
    // Link each error to the events of its PostHog session.
    beforeSend: (event, hint) =>
      posthogSessionTag(unquotedReport(unquotedRefusals(event, hint.originalException))),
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
