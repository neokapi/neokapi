import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import type { Page } from "@playwright/test";

/**
 * Mock @wailsio/runtime module served as an ES module.
 * Delegates Call.ByID to window.__wailsMock handlers and provides
 * Create helpers used by the generated model classes.
 */
const MOCK_RUNTIME_MODULE = `
export const Call = {
  ByID(id, ...args) {
    const handler = window.__wailsMock?.[id];
    if (handler) {
      try {
        const result = handler(...args);
        if (result && typeof result.then === 'function') {
          return result;
        }
        return Promise.resolve(result);
      } catch (e) {
        return Promise.reject(e);
      }
    }
    console.warn('[mock] Unmocked Wails call ID:', id, args);
    return Promise.resolve(null);
  }
};

export const Create = {
  Any(val) { return val; },
  Nullable(fn) {
    return function(val) {
      if (val === null || val === undefined) return null;
      return typeof fn === 'function' ? fn(val) : val;
    };
  },
  Array(fn) {
    return function(arr) {
      if (!Array.isArray(arr)) return [];
      return typeof fn === 'function' ? arr.map(fn) : arr;
    };
  },
  Map(keyFn, valueFn) {
    return function(map) {
      if (!map || typeof map !== 'object') return {};
      const result = {};
      for (const [k, v] of Object.entries(map)) {
        result[typeof keyFn === 'function' ? keyFn(k) : k] = typeof valueFn === 'function' ? valueFn(v) : v;
      }
      return result;
    };
  }
};

export class CancellablePromise extends Promise {
  cancel() {}
}

export const Browser = {
  OpenURL(url) {
    console.log('[mock] Browser.OpenURL:', url);
  }
};

export const Events = {
  On(eventName, callback) {
    // Store listeners so tests can emit events if needed
    if (!window.__wailsEventListeners) window.__wailsEventListeners = {};
    if (!window.__wailsEventListeners[eventName]) window.__wailsEventListeners[eventName] = [];
    window.__wailsEventListeners[eventName].push(callback);
    // Return cancel function
    return function() {
      const arr = window.__wailsEventListeners?.[eventName];
      if (arr) {
        const idx = arr.indexOf(callback);
        if (idx >= 0) arr.splice(idx, 1);
      }
    };
  },
  Once(eventName, callback) {
    const cancel = Events.On(eventName, function(...args) {
      cancel();
      callback(...args);
    });
    return cancel;
  },
  Emit(event) {
    // no-op in mock
  },
  Off(eventName) {
    if (window.__wailsEventListeners) {
      delete window.__wailsEventListeners[eventName];
    }
  },
  OffAll() {
    window.__wailsEventListeners = {};
  }
};
`;

/**
 * The generated Wails bindings, as `name -> Call.ByID` number.
 *
 * These used to be a hand-copied table with a comment telling you which grep to
 * re-run. Nobody re-ran it. By the time this was written eight of the ninety-odd
 * ids had drifted — every content-memory binding among them — and six named
 * bindings no longer existed at all. A stale id is silent: `Call.ByID` finds no
 * handler, warns into a log nobody reads, and resolves `null`, so the mock goes
 * on answering "nothing" to calls it believes it is serving.
 *
 * The bindings file is committed, so it can simply be read. It is the same file
 * the app imports, which makes it the only copy.
 */
function wailsCallIds(): Record<string, number> {
  const bindings = fileURLToPath(
    new URL(
      "../bindings/github.com/neokapi/neokapi/bowrain/apps/bowrain/backend/app.js",
      import.meta.url,
    ),
  );
  const source = readFileSync(bindings, "utf8");
  const ids: Record<string, number> = {};
  for (const [, name, id] of source.matchAll(
    /export function (\w+)\([^)]*\)\s*\{\s*return \$Call\.ByID\((\d+)/g,
  )) {
    ids[name] = Number(id);
  }
  if (Object.keys(ids).length === 0) {
    throw new Error(`[mock] no Call.ByID bindings found in ${bindings} — did their shape change?`);
  }
  return ids;
}

/** The project screens' server responses, as the mock serves them. */
interface ScreenFixtures {
  overviewSummary: unknown;
  readerFile: unknown;
  rulesDecideView: unknown;
  keptRules: unknown;
}

/**
 * The JSON host/screens marshals for the Overview, the Reader, Decide and the kept
 * rules, pinned by its fixtures test and shared with the project screens'
 * package. The mock answers the server's routes with these, so a change to a
 * screen's shape reaches this suite through the same files.
 */
function projectScreensFixtures(): ScreenFixtures {
  const read = (name: string) =>
    JSON.parse(
      readFileSync(
        fileURLToPath(
          new URL(`../../../../../packages/project-screens/fixtures/${name}.json`, import.meta.url),
        ),
        "utf8",
      ),
    );
  return {
    overviewSummary: read("overview-summary"),
    readerFile: read("reader-file"),
    rulesDecideView: read("rules-decide-view"),
    keptRules: read("kept-rules"),
  };
}

/**
 * Injects a mock Wails backend into the page.
 * Intercepts @wailsio/runtime with a mock module that delegates
 * Call.ByID to window.__wailsMock, then populates mock handlers
 * via addInitScript.
 */
export async function injectMockBackend(page: Page) {
  // Intercept the Wails runtime module and serve our mock
  await page.route("**/node_modules/.vite/deps/@wailsio*", (route) => {
    void route.fulfill({
      status: 200,
      contentType: "application/javascript",
      body: MOCK_RUNTIME_MODULE,
    });
  });

  // Also intercept any direct @wailsio/runtime imports (in case Vite resolves differently)
  await page.route("**/@wailsio/runtime*", (route) => {
    void route.fulfill({
      status: 200,
      contentType: "application/javascript",
      body: MOCK_RUNTIME_MODULE,
    });
  });

  // Register mock backend handlers keyed by Wails v3 binding call IDs
  await page.addInitScript(
    ({ callIds, screens }: { callIds: Record<string, number>; screens: ScreenFixtures }) => {
      // The workspace's projects as the REST routes serve them. A spec that
      // needs one adds it through window.__mockProjects before acting.
      const projects: Record<string, any> = {};
      const projectFiles: Record<string, Record<string, any>> = {};

      // Every id comes from the committed bindings (see wailsCallIds). The proxy
      // is what stops a rename from going quiet: reading a name the bindings no
      // longer export throws here, at setup, naming it — rather than registering a
      // handler under `undefined` that no call will ever reach.
      const IDS: Record<string, number> = new Proxy(callIds, {
        get(target, name: string) {
          const id = target[name];
          if (id === undefined) {
            throw new Error(
              `[mock] the Wails bindings export no "${String(name)}" — it was renamed or removed. ` +
                `Update the handler in e2e/mock-backend.ts.`,
            );
          }
          return id;
        },
      });

      const mock: Record<number, (...args: any[]) => any> = {};

      mock[IDS.SetApplication] = () => {};
      mock[IDS.GetVersion] = () => ({
        version: "0.0.0-e2e",
        commit: "e2e",
        build_date: "",
      });

      let connectionState = "disconnected";
      let serverURL = "";
      let userName = "";
      let workspace = "";

      mock[IDS.GetConnectionState] = () => {
        // Lazy check: if __skipConnection was set (possibly by a later addInitScript),
        // upgrade the connection state on first call.
        const skipMode = (window as any).__skipConnection;
        if (skipMode && connectionState === "disconnected") {
          if (skipMode === "server") {
            connectionState = "connected";
            serverURL = "http://mock-server";
            userName = "Test User";
            workspace = "personal";
          } else {
            // Default: offline mode with cached workspace.
            // App.tsx treats "offline" + workspace as isServerMode=false if
            // no server URL, but actually "offline" + workspace → isServerMode=true.
            // The only way to get isServerMode=false is "disconnected" which
            // shows ServerConnect. So we use "connected" but the App.tsx logic
            // for workspace-less connected will set isServerMode=true.
            // For test compatibility, we use "connected" with workspace.
            connectionState = "connected";
            serverURL = "http://mock-server";
            userName = "Test User";
            workspace = "personal";
          }
        }
        return {
          state: connectionState,
          server_url: serverURL,
          user_name: userName,
          workspace: workspace,
        };
      };

      mock[IDS.GetDefaultServerURL] = () => "http://localhost:8080";

      mock[IDS.TryAutoConnect] = () => {
        // No stored auth in mock — stays disconnected.
      };

      mock[IDS.ConnectToServer] = (url: string) => {
        if (connectionState === "connected") {
          // Already authenticated (e.g. after PollLogin) — return success.
          serverURL = url;
          return { state: "connected", server_url: url, user_name: userName, workspace };
        }
        throw new Error("not authenticated: please log in first");
      };

      mock[IDS.StartLogin] = (url: string) => {
        // PKCE flow: opens browser, no return value needed.
        serverURL = url;
      };

      mock[IDS.WaitForLogin] = () => {
        // Simulate immediate PKCE auth success.
        connectionState = "connected";
        userName = "Test User";
        return true;
      };

      mock[IDS.CancelLogin] = () => {};

      mock[IDS.GetServerWorkspaces] = () => [
        {
          id: "ws-1",
          slug: "acme-corp",
          name: "Acme Corp",
          description: "Main workspace",
          role: "editor",
        },
        {
          id: "ws-2",
          slug: "personal",
          name: "Personal",
          description: "Personal workspace",
          role: "owner",
        },
      ];

      mock[IDS.SelectWorkspace] = (slug: string) => {
        workspace = slug;
      };

      mock[IDS.Disconnect] = () => {
        connectionState = "disconnected";
        serverURL = "";
        userName = "";
        workspace = "";
      };

      mock[IDS.Logout] = () => {
        connectionState = "disconnected";
        serverURL = "";
        userName = "";
        workspace = "";
      };

      // The chrome's Retry button and the webview's online event both land here.
      // The real backend attempts asynchronously and reports through the
      // connection-state-changed event, so the mock just answers with the state.
      mock[IDS.RetryConnection] = () => ({
        state: connectionState,
        server_url: serverURL,
        user_name: userName,
        workspace,
      });

      // The close guard reports whether an editor holds unsaved work.
      mock[IDS.SetPendingSaves] = () => null;

      // ── REST transport ──────────────────────────────────────────────────
      //
      // The desktop app is a REST client: desktopAdapter sends every API call
      // through Backend.ProxyRequest to the server, including the launch probe
      // (getConfig and getCurrentUser). Mocking the bindings alone would mock
      // only the shell, so the routes below answer the API.
      //
      // An unmocked route must be impossible to merge past: this job is
      // path-gated onto the surfaces it covers (see .github/workflows/e2e.yml),
      // and an unknown route below is a 501 naming itself rather than a quiet
      // 404 that reads as "no data".
      //
      // Routes read and write the SAME state the binding handlers use. There is
      // no second copy of a project here: a project created through the Wails
      // CreateProject is visible to GET /api/v1/{ws}/projects because both are
      // looking at `projects`. A mock whose two transports disagree is worse than
      // no mock at all.
      const restJSON = (value: unknown) => ({ status: 200, body: JSON.stringify(value ?? null) });

      /** Locale rollups for a project, in the shape the dashboard reads. */
      const localeStatsFor = (project: any) =>
        (project?.target_languages ?? []).map((locale: string) => ({
          locale,
          translated_blocks: 0,
          total_blocks: 0,
          translated_words: 0,
          total_words: 0,
          percentage: 0,
        }));

      /**
       * `[method, path pattern, handler]`. The pattern's capture groups arrive as
       * `params`; `{ws}` is the workspace slug, which standalone mode reports as
       * "local". Add a route here when the adapter learns a new call — the 501
       * below will tell you the exact path and method to add.
       */
      const REST_ROUTES: Array<
        [string, RegExp, (params: string[], body: any, query: URLSearchParams) => unknown]
      > = [
        // Launch probe: reachability, then whether the stored session is valid.
        [
          "GET",
          /^\/api\/v1\/info$/,
          () => ({
            mode: "standalone",
            version: "e2e",
            commit: "e2e",
            build_date: "",
            features: { context_scan: false },
            provider_types: [],
          }),
        ],
        [
          "GET",
          /^\/api\/v1\/auth\/me$/,
          () => ({
            id: "user-1",
            email: "dev@example.com",
            name: "Dev User",
            avatar_url: "",
          }),
        ],
        [
          "GET",
          /^\/api\/v1\/workspaces$/,
          () => [{ id: "ws-local", slug: "local", name: "Local", description: "", role: "owner" }],
        ],

        // Projects — the same `projects` map the bindings mutate.
        ["GET", /^\/api\/v1\/[^/]+\/projects$/, () => Object.values(projects)],
        [
          "POST",
          /^\/api\/v1\/[^/]+\/projects$/,
          (_p, body) =>
            mock[IDS.CreateProject](
              body?.name,
              body?.source_language ?? body?.default_source_language ?? "en",
              body?.target_languages ?? [],
            ),
        ],
        ["GET", /^\/api\/v1\/[^/]+\/([^/]+)$/, ([id]) => projects[id] ?? null],
        [
          "DELETE",
          /^\/api\/v1\/[^/]+\/([^/]+)$/,
          ([id]) => {
            mock[IDS.CloseProject](id);
            return null;
          },
        ],

        // The translation dashboard the project overview opens on.
        [
          "GET",
          /^\/api\/v1\/[^/]+\/([^/]+)\/dashboard\/[^/]+$/,
          ([id]) => {
            const project = projects[id];
            const files = projectFiles[id] ?? {};
            const item_stats = Object.entries(files).map(([item_name, blocks]: [string, any]) => ({
              item_id: item_name,
              item_name,
              format: "json",
              collection_id: "",
              block_count: blocks.length,
              word_count: 0,
              locales: localeStatsFor(project),
            }));
            return {
              locale_stats: localeStatsFor(project),
              item_stats,
              item_total: item_stats.length,
              collection_stats: [],
              total_blocks: item_stats.reduce((n, i) => n + i.block_count, 0),
              translatable_blocks: 0,
              total_source_words: 0,
            };
          },
        ],

        // Workspace chrome the shell polls on every page.
        ["GET", /^\/api\/v1\/[^/]+\/activities$/, () => ({ activities: [], new_count: 0 })],
        ["POST", /^\/api\/v1\/[^/]+\/activities\/seen$/, () => null],
        ["GET", /^\/api\/v1\/[^/]+\/tasks\/counts$/, () => ({ total: 0, by_status: {} })],
        ["GET", /^\/api\/v1\/[^/]+\/tasks$/, () => ({ tasks: [], total: 0 })],
        ["GET", /^\/api\/v1\/[^/]+\/loop-rollup$/, () => ({})],
        ["GET", /^\/api\/v1\/[^/]+\/voice\/rollup$/, () => ({ projects: [] })],
        ["GET", /^\/api\/v1\/[^/]+\/changesets\/counts$/, () => ({ total: 0, by_status: {} })],
        ["GET", /^\/api\/v1\/[^/]+\/changesets$/, () => []],
        ["GET", /^\/api\/v1\/[^/]+\/connectors$/, () => []],
        // The project's Automations tab opens on its run history.
        ["GET", /^\/api\/v1\/[^/]+\/[^/]+\/automations\/runs$/, () => ({ runs: [] })],

        // What the signed-in user may do on a project: an owner holds every
        // permission, spelled as the server's Permission.Strings() spells them.
        [
          "GET",
          /^\/api\/v1\/[^/]+\/[^/]+\/permissions$/,
          () => ({
            permissions: [
              "view_content",
              "edit_source",
              "translate",
              "review",
              "manage_terms",
              "manage_memory",
              "run_flows",
              "manage_files",
              "manage_streams",
              "manage_connectors",
              "manage_automation",
              "manage_members",
              "manage_project",
              "manage_voice",
              "manage_assets",
            ],
            languages: [],
          }),
        ],

        // The project screens: the Overview a project opens on, the Reader, Decide,
        // the kept rules, the project-wide check and the workspace's queue.
        ["GET", /^\/api\/v1\/[^/]+\/[^/]+\/map\/[^/]+$/, () => screens.overviewSummary],
        // The review plan the Overview opens with (GET /:ws/:id/review/plan).
        [
          "GET",
          /^\/api\/v1\/[^/]+\/[^/]+\/review\/plan$/,
          () => ({
            stream: "main",
            involvement: "context",
            next: "coordinates",
            coordinates: {
              source_language: "en",
              target_languages: ["fr"],
              points: [],
              confirmed: false,
            },
            context: { waiting: 0, by_kind: {}, concepts: 0, untranslated: {} },
            exceptions: { by_rule: { source: [], targets: {} } },
            languages: [],
            policy: { settle: "first_pass", context_open: 0 },
          }),
        ],
        [
          "POST",
          /^\/api\/v1\/[^/]+\/[^/]+\/review\/plan\/settle$/,
          () => ({ approved: 0, first_pass: true }),
        ],
        [
          "POST",
          /^\/api\/v1\/[^/]+\/[^/]+\/review\/plan\/scan$/,
          () => ({ scan: { id: "scan-e2e-1", status: "queued", progress: 0 } }),
        ],
        ["POST", /^\/api\/v1\/[^/]+\/[^/]+\/review\/plan\/coordinates$/, () => ({})],
        ["PUT", /^\/api\/v1\/[^/]+\/[^/]+\/review\/plan\/involvement$/, () => ({})],
        ["POST", /^\/api\/v1\/[^/]+\/[^/]+\/map\/[^/]+\/check$/, () => ({ job_id: "job-check-1" })],
        [
          "GET",
          /^\/api\/v1\/[^/]+\/jobs\/([^/]+)$/,
          ([id]) => ({ id, status: "completed", progress: 100 }),
        ],
        ["GET", /^\/api\/v1\/[^/]+\/[^/]+\/reader\/[^/]+$/, () => screens.readerFile],
        [
          "POST",
          /^\/api\/v1\/[^/]+\/[^/]+\/reader\/[^/]+\/fix(?:-file)?$/,
          () => ({ proposals: ["sp-e2e-1"], refused: [] }),
        ],
        ["GET", /^\/api\/v1\/[^/]+\/[^/]+\/rules\/[^/]+\/decide$/, () => screens.rulesDecideView],
        [
          "GET",
          /^\/api\/v1\/[^/]+\/[^/]+\/rules\/[^/]+\/decide\/consequence$/,
          (_p, _b, query) => ({ consequence: `${query.get("form")} becomes the name.` }),
        ],
        [
          "POST",
          /^\/api\/v1\/[^/]+\/[^/]+\/rules\/[^/]+\/decide$/,
          (_p, body) => ({
            answer: body?.answer,
            kept: body?.answer === "keep" ? 1 : 0,
            dropped: body?.answer === "drop" ? 1 : 0,
            later: body?.answer === "later" ? 1 : 0,
          }),
        ],
        [
          "POST",
          /^\/api\/v1\/[^/]+\/[^/]+\/rules\/[^/]+\/assign$/,
          (_p, body) => ({ id: body?.id, assignee: null }),
        ],
        ["GET", /^\/api\/v1\/[^/]+\/[^/]+\/rules\/[^/]+\/kept$/, () => screens.keptRules],
        // The members who decide in the project, the signed-in user marked.
        [
          "GET",
          /^\/api\/v1\/[^/]+\/[^/]+\/rules\/[^/]+\/assignees$/,
          () => [
            { id: "user-jon", name: "Jon Berg" },
            { id: "user-1", name: "Dev User", me: true },
            { id: "user-mira", name: "Mira Holt" },
          ],
        ],
        ["GET", /^\/api\/v1\/[^/]+\/context\/queue$/, () => ({ projects: [] })],
        // A project's pinned collections, which its Pinned section counts.
        ["GET", /^\/api\/v1\/[^/]+\/[^/]+\/context\/pinned$/, () => ({ collections: [] })],
      ];

      mock[IDS.ProxyRequest] = (method: string, path: string, body: string) => {
        const [route, rawQuery] = path.split("?");
        const query = new URLSearchParams(rawQuery ?? "");
        for (const [routeMethod, pattern, handler] of REST_ROUTES) {
          if (routeMethod !== method) continue;
          const match = pattern.exec(route);
          if (!match) continue;
          return restJSON(handler(match.slice(1), body ? JSON.parse(body) : undefined, query));
        }
        // Loud, and it names its own fix. A 404 here would read to the app as
        // "the server has no such thing", which is a plausible answer — and a
        // plausible wrong answer is what lets a suite go green against a mock
        // that no longer resembles the server.
        const message = `[mock] no REST route for ${method} ${route} — add one to REST_ROUTES in e2e/mock-backend.ts`;
        console.error(message);
        (window as any).__mockUnhandledRoutes = [
          ...((window as any).__mockUnhandledRoutes ?? []),
          `${method} ${route}`,
        ];
        return { status: 501, body: JSON.stringify({ error: message }) };
      };

      // Bindings the shell calls on every project page.
      mock[IDS.StartWatching] = () => {};
      mock[IDS.StopWatching] = () => {};
      mock[IDS.UpdatePresence] = () => {};

      // Install on window for Call.ByID to find
      (window as any).__wailsMock = mock;

      // Also install a name-keyed map for test convenience
      const byName: Record<string, (...args: any[]) => any> = {};
      for (const [name, id] of Object.entries(IDS)) {
        if (mock[id as unknown as number]) {
          byName[name] = mock[id as unknown as number];
        }
      }
      (window as any).__wailsMockByName = byName;

      // Expose IDs so tests can monkey-patch __wailsMock by name lookup
      (window as any).__wailsIDs = IDS;

      (window as any).__mockProjects = projects;
      (window as any).__projectFiles = projectFiles;
    },
    { callIds: wailsCallIds(), screens: projectScreensFixtures() },
  );
}

/**
 * Bypasses the ServerConnect screen by setting a flag that makes the
 * mock backend start in "connected" mode with a workspace.
 *
 * IMPORTANT: Must be called BEFORE page.goto("/"), then await the
 * returned promise to wait for the app to become ready.
 *
 * Usage:
 *   await injectMockBackend(page);
 *   const ready = skipConnectionScreen(page);
 *   await page.goto("/");
 *   await ready;
 */
export async function skipConnectionScreen(page: Page) {
  // Set a flag that the addInitScript mock handler reads.
  await page.addInitScript(() => {
    (window as any).__skipConnection = true;
  });
  // Wait for the app shell to appear: either the empty-projects onboarding or,
  // when the workspace already has projects, the nav rail. Both are testids —
  // a readiness gate must never key on copy, which is how this suite spent a
  // fortnight red after the dashboard hero was reworded (#1363).
  await page
    .getByTestId("empty-projects")
    .or(page.getByTestId("nav-translate"))
    .first()
    .waitFor({ state: "visible", timeout: 10000 });
}

/**
 * Convenience: injects mock backend, navigates to the app, and skips
 * the connection screen so existing tests reach the main app directly.
 */
export async function setupLocalApp(page: Page) {
  await injectMockBackend(page);
  // Set up the skip flag before navigating.
  await page.addInitScript(() => {
    (window as any).__skipConnection = true;
  });
  await page.goto("/");
  // Wait for the app shell to appear: either the empty-projects onboarding or,
  // when the workspace already has projects, the nav rail. Both are testids —
  // a readiness gate must never key on copy, which is how this suite spent a
  // fortnight red after the dashboard hero was reworded (#1363).
  await page
    .getByTestId("empty-projects")
    .or(page.getByTestId("nav-translate"))
    .first()
    .waitFor({ state: "visible", timeout: 10000 });
  // Launch is the path that rotted last time — getConfig and getCurrentUser are
  // both REST — so it is worth asserting outright rather than leaving to
  // whatever the spec happens to look at next.
  await assertNoUnhandledRoutes(page);
}

/**
 * Fails with the offending paths if the app asked the mock for a REST route it
 * does not serve.
 *
 * Call it after a flow that exercises new ground. The mock answers an unknown
 * route with 501, never 404: a 404 is a legitimate server answer that a
 * component may render as a harmless empty state, so it would let a spec pass
 * while the mock quietly stopped resembling the server.
 */
export async function assertNoUnhandledRoutes(page: Page) {
  const unhandled = await page.evaluate(
    () => (window as unknown as { __mockUnhandledRoutes?: string[] }).__mockUnhandledRoutes ?? [],
  );
  if (unhandled.length > 0) {
    throw new Error(
      `the app called REST routes the mock does not serve:\n  ${[...new Set(unhandled)].join("\n  ")}\n` +
        `Add them to REST_ROUTES in e2e/mock-backend.ts.`,
    );
  }
}

/**
 * Opens the project's source view — its collections, the files inside them and
 * its streams. Opening a project lands on its overview, so every test that
 * works with files goes through here first.
 */
/**
 * Opens a project from the workspace's project grid, by name.
 *
 * Scoped to the cards on purpose. `getByText(name).first()` used to do this,
 * and it worked only for as long as the name appeared exactly once: the shell
 * now also puts it in the breadcrumb trail and on the panel holding the
 * project's sections, so a bare text match can resolve to a heading that is not
 * a link to anywhere.
 */
export async function openProjectByName(page: Page, name: string) {
  await page.locator('[data-testid^="project-card-"]').filter({ hasText: name }).first().click();
}

export async function openProjectSource(page: Page) {
  // Project sections live in the secondary panel beside the rail, not in the
  // rail itself — the rail stays the workspace so Context/Insights/Settings
  // remain reachable from inside a project.
  await page.getByTestId("subnav-source").click();
  await page.getByTestId("file-drop-zone").waitFor({ state: "visible", timeout: 10000 });
}
