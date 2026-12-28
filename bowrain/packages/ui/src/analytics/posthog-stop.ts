// How a Bowrain app stops posthog-js when a person says no to usage data, and
// what it removes from the browser. The library's own opt-out does neither: it
// sends what is still queued, keeps the identifier and adds an entry about the
// opt-out itself.

/** The subset of the posthog-js client that stops it. */
interface RunningPostHog {
  __loaded: boolean;
  set_config(config: Record<string, unknown>): void;
}

/**
 * Stops the client at once and removes what it stored. It sends nothing more,
 * and what it had not sent yet is dropped. The client cannot start again: a
 * later yes starts a new one.
 */
export function silencePostHog(client: RunningPostHog): void {
  // posthog-js drops every request of a client that is not loaded, and each of
  // its queues, timers and page listeners goes through that check.
  client.__loaded = false;
  client.set_config({
    disable_persistence: true,
    autocapture: false,
    capture_pageleave: false,
    capture_performance: false,
    disable_session_recording: true,
  });
  forgetPostHog();
}

/** What posthog-js stores under: its state, its windows, its opt-out. */
const POSTHOG_KEY = /^(__)?ph_/;

/** Removes everything posthog-js stored for this origin, in this version or an
 * earlier one, whether or not a client runs. */
export function forgetPostHog(): void {
  for (const store of ["localStorage", "sessionStorage"] as const) {
    try {
      const kept = window[store];
      for (const key of Object.keys(kept)) if (POSTHOG_KEY.test(key)) kept.removeItem(key);
    } catch {
      // A browser that refuses the storage holds nothing in it.
    }
  }
  for (const cookie of document.cookie.split("; ")) {
    const name = cookie.split("=")[0];
    if (!POSTHOG_KEY.test(name)) continue;
    // A cookie goes only with the domain it was set for: this host, or a
    // domain above it.
    const labels = window.location.hostname.split(".");
    const domains = labels.map((_, i) => `; domain=.${labels.slice(i).join(".")}`);
    for (const domain of ["", ...domains]) {
      document.cookie = `${name}=; path=/; max-age=0${domain}`;
    }
  }
}
