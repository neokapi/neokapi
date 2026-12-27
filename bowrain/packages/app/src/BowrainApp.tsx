import { useState, useEffect } from "react";
import { RouterProvider, type RouterHistory } from "@tanstack/react-router";
import { QueryClient } from "@tanstack/react-query";
import { useNeokapi } from "@neokapi/i18n-react/runtime";
import { AnalyticsProvider, type ApiAdapter } from "@neokapi/ui";
import { createBowrainRouter } from "./routes";
import { applyUILocale, getStoredUILocale } from "./i18n";
import { PlatformProvider, webPlatform, type PlatformAdapter } from "./platform";
import { watchInput } from "./reload";
import type { ProjectSearch } from "./routes/project-scope";
import { AnalyticsEvents, PAGEVIEW_EVENT, featureFromRoutePattern } from "./analytics-events";

export interface BowrainAppProps {
  /** Data seam — RestApiAdapter on the web, WailsApiAdapter on the desktop. */
  api: ApiAdapter;
  /** Host-capability seam. Defaults to a bare web platform. */
  platform?: PlatformAdapter;
  /** Optional shared QueryClient; one is created with app defaults otherwise. */
  queryClient?: QueryClient;
  /**
   * The router's history, made with `passageHistory` so no address holds the
   * words of a passage link. The web makes it before analytics start, and the
   * desktop makes it from a hash history, so the Wails webview never 404s on a
   * refresh or a deep page. Absent, the router makes a browser history.
   */
  history?: RouterHistory;
}

/** The longest time the first page is held back for the texts of its locale. */
const TEXTS_LIMIT_MS = 2_000;

function makeQueryClient() {
  return new QueryClient({
    defaultOptions: {
      queries: {
        staleTime: 30_000,
        retry: 1,
      },
    },
  });
}

/**
 * The shared Bowrain app: owns the QueryClient and router, threads the platform
 * seam through React context, and renders the route tree. The remaining
 * providers (Theme/Api/Auth/Workspace/Tooltip) live in the router's RootLayout,
 * which reads `api` and `queryClient` from the router context installed here.
 */
export function BowrainApp({ api, platform, queryClient, history }: BowrainAppProps) {
  const [qc] = useState(() => queryClient ?? makeQueryClient());
  const [plat] = useState(() => platform ?? webPlatform());
  const [router] = useState(() =>
    createBowrainRouter({ queryClient: qc, api, analytics: plat.analytics }, { history }),
  );

  // Subscribe the root to neokapi-i18n's translation store, so it renders again
  // when the user switches language in User Settings. Mirrors kapi-desktop.
  useNeokapi();

  // Activate the persisted UI locale on mount. English is the source locale, so
  // the first page is drawn at once. For another locale it is drawn when the
  // catalog has loaded or failed to load, or after a time limit. A route drawn
  // before the catalog has loaded stays in English, because the router does not
  // draw it again.
  const [textsReady, setTextsReady] = useState(() => getStoredUILocale() === "en");
  useEffect(() => {
    const ready = () => setTextsReady(true);
    const limit = setTimeout(ready, TEXTS_LIMIT_MS);
    void applyUILocale(getStoredUILocale()).finally(ready);
    return () => clearTimeout(limit);
  }, []);

  // A page reload for a new build is held while a changed field is on the page.
  useEffect(() => watchInput(), []);

  // Route-pattern pageviews through the platform seam: one $pageview per
  // navigation carrying the matched route pattern (e.g. "/$workspace/p/$pid"),
  // never the concrete URL — no project names, slugs stay in params. No-op for
  // shells whose analytics member has no capture.
  useEffect(() => {
    const capture = plat.analytics?.capture?.bind(plat.analytics);
    if (!capture) return;
    let lastPath: string | undefined;
    const fire = () => {
      const { matches, location } = router.state;
      const leaf = matches[matches.length - 1];
      if (!leaf || location.pathname === lastPath) return;
      lastPath = location.pathname;
      capture("$pageview", { route: leaf.routeId });
    };
    // The initial navigation may resolve before this effect subscribes.
    fire();
    return router.subscribe("onResolved", fire);
  }, [plat, router]);

  // SPA navigation analytics (epic 018, workstream B): posthog-js only fires
  // $pageview on full document loads, so router navigations are captured here
  // through the platform seam. Events carry the matched route PATTERN
  // ("/$workspace/p/$projectId/s/$stream/translate/$"), never resolved
  // params, so slugs/ids stay out of the properties. A feature_entered event
  // is derived from the same pattern, deduped against the previous feature.
  // No-op when the host wires no analytics (desktop).
  useEffect(() => {
    const analytics = plat.analytics;
    if (!analytics) return;
    let lastPage: string | undefined;
    let lastFeature: string | undefined;
    const fire = () => {
      const matches = router.state.matches;
      const leaf = matches[matches.length - 1];
      if (!leaf) return;
      const { pathname, search } = router.state.location;
      // A page shows one project or all of them, so a pick counts as a page.
      // Any other search change does not, nor does a duplicate resolve.
      const picked = !!(search as ProjectSearch).project;
      const page = `${pathname} ${picked}`;
      if (page === lastPage) return;
      lastPage = page;
      const pattern = leaf.fullPath;
      analytics.capture?.(PAGEVIEW_EVENT, { path_pattern: pattern });
      const feature = featureFromRoutePattern(pattern, picked);
      if (feature && feature !== lastFeature) {
        lastFeature = feature;
        analytics.capture?.(AnalyticsEvents.featureEntered, { feature });
      }
    };
    fire(); // the initial load may resolve before this effect subscribes
    return router.subscribe("onResolved", fire);
  }, [plat, router]);

  return (
    <PlatformProvider platform={plat}>
      {/* Bridge the platform seam into the shared components' capture seam:
          @neokapi/ui call sites use useAnalytics(), which no-ops when the
          host (desktop) wires no analytics. */}
      <AnalyticsProvider
        capture={
          plat.analytics ? (event, props) => plat.analytics?.capture?.(event, props) : undefined
        }
      >
        {textsReady && <RouterProvider router={router} context={{ queryClient: qc, api }} />}
      </AnalyticsProvider>
    </PlatformProvider>
  );
}
