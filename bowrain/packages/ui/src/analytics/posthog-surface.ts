// Shared PostHog surface initializer for the Bowrain SPAs (web, ctrl).
//
// Every event in the shared PostHog project must carry two taxonomy
// super-properties — `surface` (which app) and `environment` — so metrics can
// be split by app and by prod/preview/dev. Registering them lived in each app's
// own init, and drifted: the ctrl copy dropped `environment`
// entirely. This helper owns the key-gating and the mandatory register() so no
// app re-remembers them.
//
// Typed against a structural PostHog subset rather than importing posthog-js, so
// @neokapi/ui takes on no analytics dependency; each app passes its own client
// and keeps its own init-once guard.

import { changeTexts, pagePatterns, pagesOnly } from "./address";

/** The subset of the posthog-js client this initializer drives. */
interface PostHogClient {
  init(key: string, config: Record<string, unknown>): void;
  register(properties: Record<string, unknown>): void;
}

export interface PostHogSurfaceOptions {
  /** Taxonomy: which app the event came from ("web-app", "ctrl", …). */
  surface: string;
  /** Taxonomy: deployment environment, typically `import.meta.env.MODE`. */
  environment: string;
  /** Public project key. Empty/undefined → no-op, so keyless builds stay silent. */
  key: string | undefined;
  /** Ingestion host; defaults to the PostHog EU endpoint. */
  host?: string;
  /**
   * The pattern of the page at a path (`/$workspace/content`). With it, events
   * hold the pattern in place of an address, so none holds the name of a
   * workspace, an id or a branch.
   */
  pagePattern?: (path: string) => string;
  /** Extra posthog.init config merged over `{ api_host }` (autocapture, capture_performance, …). */
  init?: Record<string, unknown>;
}

/**
 * Initialize a PostHog surface with `{ surface, environment }` registered as
 * super-properties. Key-gated: returns false without initializing when no key
 * is configured. The caller owns the init-once guard.
 *
 * The key is the only gate this helper applies, and it is not the only gate a
 * surface needs. This call is what writes the year-long `ph_*` identifier — on
 * the registrable domain, shared with the landing and documentation sites,
 * which publish it as cookieless. So a surface behind a login calls it only for
 * an account that said yes to usage data, and a public one passes
 * `persistence: "memory"` (#1940).
 */
export function initPostHogSurface(client: PostHogClient, opts: PostHogSurfaceOptions): boolean {
  if (!opts.key) return false;
  client.init(opts.key, {
    api_host: opts.host ?? "https://eu.i.posthog.com",
    ...opts.init,
    ...pagesOnlyConfig(opts.pagePattern),
    // No Bowrain app records a session, whatever the app or the analytics
    // project asks for: a recording contains the names and the texts on a page.
    disable_session_recording: true,
    // The library loads an extra script for each of these when it is on in the
    // settings of the analytics project. No Bowrain app shows a survey or a
    // support chat.
    disable_surveys: true,
    disable_conversations: true,
  });
  client.register({ surface: opts.surface, environment: opts.environment });
  return true;
}

/** The properties of an event that hold no address of a page, or its pattern already. */
const NO_ADDRESS = ["$lib_custom_api_host", "path_pattern", "route"];

/**
 * Cuts every address the library sends to its page (`pagesOnly`), and to the
 * pattern of the page where the surface has patterns: in an event and in the
 * properties of a person it sets. An event leaves out the title of the page,
 * which names a file or a project.
 */
function pagesOnlyConfig(pagePattern?: (path: string) => string): Record<string, unknown> {
  const page = (text: string) =>
    pagePattern
      ? pagePatterns(pagesOnly(text), window.location.origin, pagePattern)
      : pagesOnly(text);
  return {
    before_send: (event: unknown) =>
      changeTexts(event, (text, name) => (name === "title" ? undefined : page(text)), NO_ADDRESS),
    // The request for a person's feature flags holds the first address and the
    // referrer, and never passes before_send. No Bowrain app reads a flag.
    advanced_disable_feature_flags: true,
  };
}
