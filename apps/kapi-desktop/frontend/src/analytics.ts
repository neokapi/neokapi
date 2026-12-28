// Usage data of Kapi Desktop, after a person has said yes (TelemetryDialog).
//
// The app reports what happened to its Go backend, which sends it with the code
// that the kapi command line uses (backend/telemetry.go, host/telemetry). The
// backend stores and sends nothing before a yes, and it sends only events and
// values from its own lists: the name of a project's own flow becomes "own",
// and a value that no list has is dropped. No analytics library runs in this
// window, so nothing else is read from it.
import { api } from "./hooks/useApi";
import type { ScreenClick } from "./lib/heatmap";

/** The events of this window. host/telemetry/events.go lists them with their fields. */
type UsageEvent = "$pageview" | "flow_run_started" | "flow_run_completed" | "app_action_used";

/**
 * The actions that only this window can count. The backend counts every other
 * action when the window calls it (backend/telemetry.go). host/telemetry/actions.json
 * lists them all.
 */
type WindowAction = "approve_all_passing";

/**
 * Report the start of the app to the backend, and return whether the app shows
 * the question about usage data now. Outside Wails (Storybook, vitest) the
 * result is false.
 */
export async function startUsageData(): Promise<boolean> {
  return (await api.startTelemetry()) === true;
}

/** Report an event. The backend drops it when there is no yes. */
export function captureEvent(event: UsageEvent, fields: Record<string, string> = {}): void {
  send(async () => api.reportUsage(event, fields));
}

/** Report a click on one of the screens that have a heatmap (lib/heatmap.ts). */
export function reportClick(click: ScreenClick): void {
  send(async () => api.reportClick(click));
}

/**
 * A report that fails is lost, and what the person does goes on: the async
 * function turns every error into a rejection, which is dropped here.
 */
function send(report: () => Promise<unknown>): void {
  report().catch(() => undefined);
}

/** Report a page view. `route` is one of analyticsRoutes() (lib/places.ts). */
export function capturePageview(route: string): void {
  captureEvent("$pageview", { route });
}

/** Count one use of an action. The backend sends the counts when the app closes. */
export function captureAction(action: WindowAction): void {
  captureEvent("app_action_used", { action });
}

/** Coarsen the duration of a run into buckets, never the exact time. */
export function durationBucket(ms: number | undefined): string {
  if (ms === undefined || ms < 0) return "unknown";
  if (ms < 1_000) return "<1s";
  if (ms < 10_000) return "<10s";
  if (ms < 60_000) return "<60s";
  return ">=60s";
}
