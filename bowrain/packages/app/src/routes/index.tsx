// Flow editing lives project-scoped under Automations › Flows
// (ProjectFlowsEditor over the flow-definition REST API); there is deliberately
// no workspace-level flows route because flow definitions are per-project.
// If one is ever added, render the shared `@neokapi/flow-editor` via the same
// `defToSpec` / `specToDef` adapter the desktop FlowBuilder uses — do NOT fork
// the editor for the web.
import {
  createRootRouteWithContext,
  createRoute,
  createRouter,
  Outlet,
  parseSearchWith,
  redirect,
  retainSearchParams,
  stringifySearchWith,
  type RouterHistory,
} from "@tanstack/react-router";
import type { QueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import type { ApiAdapter, Bought, FeedLedShow, User, Workspace } from "@neokapi/ui";
import { FEED_LED_SHOWS } from "@neokapi/bowrain-client";
import {
  AppliesSkeleton,
  ArchivedProjectsSkeleton,
  AuditLogSkeleton,
  AutomationsSkeleton,
  BrowserSkeleton,
  ComplianceSkeleton,
  ConnectionsSkeleton,
  DocumentSkeleton,
  DocumentsSkeleton,
  EditorSkeleton,
  ExplorerSkeleton,
  FeedEntrySkeleton,
  FormSkeleton,
  HomeSkeleton,
  PinnedSkeleton,
  PlaceSkeleton,
  ProjectDocumentsSkeleton,
  ProjectExplorerSkeleton,
  ProjectPeopleSkeleton,
  ReviewSkeleton,
  RulesSkeleton,
  RunSkeleton,
  SettingsListSkeleton,
  SettingsSkeleton,
  SettingsTableSkeleton,
  VoiceProfileSkeleton,
  VoiceProfilesSkeleton,
  ErrorNotice,
} from "@neokapi/ui";
import { searchInstallationId, searchSetupAction, searchSetupState } from "./installation-id";
import {
  searchPlan,
  stashIntendedPlan,
  readIntendedPlan,
  clearIntendedPlan,
  type IntendedPlan,
} from "./intended-plan";
import { paySearch, searchBought } from "./pay-search";
import { followUsageAnswer } from "../usage-data";
import { documentsSearch } from "./workspace/documents-address";
import { feedSearch } from "./workspace/feed-address";
import { changeAddress, reviewSearch } from "./workspace/review-address";
import { passagePage, passageRouteOptions, passageSearch, signIn } from "../passage-link";
import type { PlatformAdapter } from "../platform";
import { RootLayout } from "./root-layout";
import { AuthLayout } from "./auth-layout";
import { lazyRoute } from "./lazy-route";
import { resolveActiveWorkspace } from "./active-workspace";
import { WorkspaceLayout } from "./workspace-layout";
import { inProject, projectSearch, type ProjectSearch } from "./project-scope";
import { byProject, chooseProject } from "./workspace/choose-project";
import { ProjectHomeRoute, WorkspaceHomeRoute } from "./workspace/home";
import { ProjectSettingsRoute } from "./workspace/project-settings";
import { JoinRoute } from "./auth/join";
import { ClaimRoute } from "./auth/claim";
import { DeviceVerifyRoute } from "./auth/device-verify";
import { DeviceAuthorizedRoute } from "./auth/device-authorized";
import { WelcomeRoute } from "./auth/welcome";
import { ConfirmEmailRoute } from "./auth/confirm-email";
import { useUIStore } from "../stores/ui-store";
import {
  configQueryOptions,
  currentUserQueryOptions,
  workspacesQueryOptions,
  projectsQueryOptions,
  projectQueryOptions,
} from "../queries";

// ---------------------------------------------------------------------------
// Router context types
// ---------------------------------------------------------------------------

export interface RouterContext {
  queryClient: QueryClient;
  api: ApiAdapter;
  /**
   * The host's analytics seam, reached from `beforeLoad` so usage data follows
   * the person's answer (`followUsageAnswer`) before the route resolution fires
   * its `$pageview`. Components reach analytics through `useAnalytics()`
   * instead; a route needs the seam directly only because it runs before
   * anything mounts. Without a session, or before a yes, nothing runs, and a
   * `capture` is dropped.
   */
  analytics?: PlatformAdapter["analytics"];
}

export interface WorkspaceRouteContext {
  serverMode: "standalone" | "server";
  /**
   * Whether this deployment runs the brand-scan job system (the server's
   * `features.context_scan` capability bit). Gates the hosted-scan entry points
   * so servers without it (SQLite/standalone) do not advertise a flow that
   * would fail with "context scan system not configured".
   */
  contextScanAvailable: boolean;
  /** Whether the server sends emails. An older server that does not say does. */
  sendsEmail: boolean;
  user: User;
  workspaces: Workspace[];
  activeWorkspace: Workspace;
}

// ---------------------------------------------------------------------------
// Root
// ---------------------------------------------------------------------------

export const rootRoute = createRootRouteWithContext<RouterContext>()({
  component: RootLayout,
});

const indexRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  // A pricing page appends `?plan=<id>`, so that the payment for the chosen plan
  // opens after signup. Validate it against the known self-serve plans; ignore
  // anything else (the server re-validates on checkout).
  validateSearch: (search: Record<string, unknown>): { plan?: IntendedPlan } => ({
    plan: searchPlan(search.plan),
  }),
  beforeLoad: async ({ context: { queryClient, api, analytics }, search }) => {
    // Carry the intended plan across the OIDC round-trip, BEFORE anything is
    // awaited. The visitor who needs this is the one who has no session, and
    // that path runs through fetches that never settle: `fetchJSON`'s
    // unrecoverable-401 branch calls `onSessionExpired` and then returns a
    // promise that blocks forever while the page leaves for the identity
    // provider. Anything stashed behind an await is therefore never stashed on
    // the only path that needs it. The plan depends on `search` alone, so it
    // does not have to wait for the bootstrap at all.
    if (search.plan) stashIntendedPlan({ plan: search.plan });

    // Fire all three bootstrap fetches at once — config only decides how the
    // OTHER two are consumed, so waiting for it before starting them just
    // serializes the waterfall. In standalone mode the user/workspaces
    // results are ignored (rejections swallowed below).
    const configPromise = queryClient.ensureQueryData(configQueryOptions(api));
    const userPromise = queryClient.ensureQueryData(currentUserQueryOptions(api));
    const workspacesPromise = queryClient.ensureQueryData(workspacesQueryOptions(api));
    userPromise.catch(() => {});
    workspacesPromise.catch(() => {});

    const config = await configPromise;

    if (config.mode === "standalone") {
      // Standalone has no billing surface, so a plan from a landing CTA means
      // nothing here — drop it rather than leave it to hijack a later visit.
      clearIntendedPlan();
      throw redirect({
        to: "/$workspace",
        params: { workspace: "local" },
        replace: true,
      });
    }

    // Server mode — the user/workspaces fetches are already in flight. Whether
    // there is a session is decided by the user fetch ALONE: `getCurrentUser`
    // answers an unauthenticated 401 with `null`, while `listWorkspaces` goes
    // through `fetchJSON`, whose 401 branch never settles. Awaiting the two
    // together would put every line below behind a promise that, for an
    // anonymous visitor, resolves never.
    const user = await userPromise;

    if (!user) {
      // A visitor with no session leaves for the identity provider unmeasured
      // and unmarked, and nothing of an earlier session stays behind.
      followUsageAnswer(analytics, null);
      window.location.href = "/api/v1/auth/login";
      await new Promise(() => {}); // Prevent render while redirecting
      throw new Error("unreachable");
    }

    // A session exists, with the person's answer about usage data. After a yes
    // this starts it before the resolution fires its own `$pageview`.
    followUsageAnswer(analytics, user);

    const workspaces = await workspacesPromise;

    // First-run users have no personal workspace yet — route them through
    // /welcome to pick a handle. We bias to the user's onboarded_at flag
    // (set by CompleteOnboarding) and fall back to "no workspaces" so older
    // accounts that predate the flag still resolve.
    if (!user.onboarded_at && (!workspaces || workspaces.length === 0)) {
      throw redirect({ to: "/welcome", search: { return_to: undefined }, replace: true });
    }

    if (!workspaces || workspaces.length === 0) {
      return; // Renders NoWorkspacePage
    }

    // Prefer the last-used workspace if it still exists.
    const lastSlug = useUIStore.getState().lastWorkspaceSlug;
    const target = (lastSlug && workspaces.find((w) => w.slug === lastSlug)) || workspaces[0];

    // Plan passthrough: a fresh `?plan` (a returning, already-onboarded user who
    // chose a plan on a pricing page) or a stashed one (returned from OIDC without
    // the query string) routes to the payment page of that plan instead of the
    // dashboard. That page leads on to Billing for a workspace that cannot buy it.
    // Clear the stash so a later plain visit isn't hijacked.
    const intended = search.plan ? { plan: search.plan } : readIntendedPlan();
    if (intended) {
      clearIntendedPlan();
      throw redirect({
        to: "/$workspace/settings/billing/pay",
        params: { workspace: target.slug },
        search: { plan: intended.plan },
        replace: true,
      });
    }

    throw redirect({
      to: "/$workspace",
      params: { workspace: target.slug },
      replace: true,
    });
  },
  component: lazyRoute(() => import("./no-workspace"), "NoWorkspacePage"),
});

// ---------------------------------------------------------------------------
// Auth routes (no workspace prefix)
// ---------------------------------------------------------------------------

const authLayout = createRoute({
  getParentRoute: () => rootRoute,
  id: "auth",
  component: AuthLayout,
});

const joinRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "join/$code",
  component: JoinRoute,
});

const claimRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "claim/$token",
  component: ClaimRoute,
});

const deviceVerifyRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "device/verify",
  component: DeviceVerifyRoute,
});

const deviceAuthorizedRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "device/authorized",
  component: DeviceAuthorizedRoute,
});

const githubSetupRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "github/setup",
  validateSearch: (search: Record<string, unknown>) => ({
    installation_id: searchInstallationId(search.installation_id),
    // GitHub appends setup_action=install|update; the page treats both the
    // same, keeping it only to tell "arrived from GitHub" apart from a
    // hand-typed URL when the installation id is missing.
    setup_action: searchSetupAction(search.setup_action),
    // The GitHub sign-in returns a code and the state Bowrain sent with it.
    // The server spends both to connect the installations the user
    // administers. Undeclared search params are stripped by the router, so
    // they have to be validated here to reach the page at all.
    code: searchSetupState(search.code),
    state: searchSetupState(search.state),
  }),
  component: lazyRoute(() => import("./github-setup"), "GithubSetupRoute"),
});

const welcomeRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "welcome",
  validateSearch: (search: Record<string, unknown>) => ({
    return_to: typeof search.return_to === "string" ? search.return_to : undefined,
  }),
  component: WelcomeRoute,
});

const confirmEmailRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "account/confirm-email",
  validateSearch: (search: Record<string, unknown>): { token?: string } => ({
    token: typeof search.token === "string" ? search.token : undefined,
  }),
  component: ConfirmEmailRoute,
});

// The phone app and the desktop app open this page in the browser, where the person may
// have no session yet.
const deleteAccountRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "account/delete",
  validateSearch: (search: Record<string, unknown>): { problem?: string } => ({
    problem: typeof search.problem === "string" ? search.problem : undefined,
  }),
  beforeLoad: async ({ context: { queryClient, api, analytics } }) => {
    const config = await queryClient.ensureQueryData(configQueryOptions(api));
    if (config.mode === "standalone") {
      throw redirect({ to: "/", search: { plan: undefined }, replace: true });
    }
    const user = await queryClient.ensureQueryData(currentUserQueryOptions(api));
    followUsageAnswer(analytics, user);
    if (!user) {
      signIn();
      await new Promise(() => {});
    }
  },
  component: lazyRoute(() => import("./auth/delete-account"), "DeleteAccountRoute"),
});

// A sign-in for an app or a terminal has a state in its address.
const signInRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "signin",
  validateSearch: (search: Record<string, unknown>): { state?: string } => ({
    state: typeof search.state === "string" ? search.state : undefined,
  }),
  component: lazyRoute(() => import("./auth/sign-in"), "SignInRoute"),
});

const passkeyOfferRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "signin/passkey",
  validateSearch: (search: Record<string, unknown>): { next?: string } => ({
    next: typeof search.next === "string" ? search.next : undefined,
  }),
  component: lazyRoute(() => import("./auth/sign-in"), "PasskeyOfferRoute"),
});

// The server sends a browser here that comes back from a fresh sign-in without a session.
const sessionEndedRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "account/session-ended",
  validateSearch: (search: Record<string, unknown>): { return?: string } => ({
    return: typeof search.return === "string" ? search.return : undefined,
  }),
  component: lazyRoute(() => import("./auth/session-ended"), "SessionEndedRoute"),
});

const accountDeletedRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "account/deleted",
  beforeLoad: ({ context: { queryClient, analytics } }) => {
    // Nothing of the person stays in this browser.
    followUsageAnswer(analytics, null);
    useUIStore.getState().setLastWorkspaceSlug(null);
    queryClient.clear();
  },
  component: lazyRoute(() => import("./auth/delete-account"), "AccountDeletedPage"),
});

// The account page without a workspace in its address, as the phone app links to
// it. A person with no session is sent through the workspace route, which signs
// them in and returns here.
const accountRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "settings",
  beforeLoad: async ({ context: { queryClient, api } }) => {
    const user = await queryClient.ensureQueryData(currentUserQueryOptions(api));
    const workspaces = user ? await queryClient.ensureQueryData(workspacesQueryOptions(api)) : [];
    const lastSlug = useUIStore.getState().lastWorkspaceSlug;
    const target = workspaces.find((w) => w.slug === lastSlug) ?? workspaces[0];
    throw redirect({
      to: "/$workspace/user-settings",
      params: { workspace: target?.slug ?? "account" },
      replace: true,
    });
  },
});

// ---------------------------------------------------------------------------
// Workspace routes
// ---------------------------------------------------------------------------

const workspaceRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "$workspace",
  beforeLoad: async ({ context: { queryClient, api, analytics }, params }) => {
    // Start every bootstrap fetch in parallel — config is only consumed after
    // the others are needed, so awaiting it first would serialize three
    // round-trips into a waterfall. Standalone mode ignores the user/workspace
    // results (rejections swallowed below).
    const configPromise = queryClient.ensureQueryData(configQueryOptions(api));
    const userPromise = queryClient.ensureQueryData(currentUserQueryOptions(api));
    const workspacesPromise = queryClient.ensureQueryData(workspacesQueryOptions(api));
    userPromise.catch(() => {});
    workspacesPromise.catch(() => {});

    // Warm the child dashboard loader's projects query with the URL slug —
    // it does not depend on the fetches above, so it rides along instead of
    // becoming a third serial hop. prefetchQuery ignores errors (a stale/bad
    // slug simply leaves the cache cold and the loader refetches correctly
    // after the redirect below).
    void queryClient.prefetchQuery(projectsQueryOptions(api, params.workspace));

    const config = await configPromise;

    let user: User;
    let workspaces: Workspace[];
    let serverMode: "standalone" | "server";

    if (config.mode === "standalone") {
      serverMode = "standalone";
      user = { id: "local", email: "", name: "Local User", avatar_url: "" };
      workspaces = [
        {
          id: "local",
          name: "Local",
          slug: "local",
          description: "",
          logo_url: "",
          type: "personal",
          role: "owner",
        },
      ];
    } else {
      serverMode = "server";
      const [fetchedUser, fetchedWorkspaces] = await Promise.all([userPromise, workspacesPromise]);

      if (!fetchedUser) {
        followUsageAnswer(analytics, null);
        // A link into a workspace (an Explore page someone shared) opens again
        // after sign-in.
        signIn();
        await new Promise(() => {});
        throw new Error("unreachable");
      }

      // Bounce un-onboarded users to /welcome before they can access any
      // workspace URL. This handles direct navigation/bookmarks.
      if (!fetchedUser.onboarded_at && (!fetchedWorkspaces || fetchedWorkspaces.length === 0)) {
        throw redirect({ to: "/welcome", search: { return_to: undefined }, replace: true });
      }

      // A direct hit on a workspace URL reaches here without ever passing
      // through the index route, so both entries follow the person's answer.
      followUsageAnswer(analytics, fetchedUser);

      user = fetchedUser;
      workspaces = fetchedWorkspaces;
    }

    const resolved = resolveActiveWorkspace(workspaces, params.workspace);
    if (resolved.kind === "none") {
      // The index route already knows how to say "no workspaces"; hand over
      // rather than describing it a second time.
      throw redirect({ to: "/", search: { plan: undefined }, replace: true });
    }
    if (resolved.kind === "fallback") {
      throw redirect({
        to: "/$workspace",
        params: { workspace: resolved.workspace.slug },
        replace: true,
      });
    }

    const activeWorkspace = resolved.workspace;
    useUIStore.getState().setLastWorkspaceSlug(activeWorkspace.slug);

    return {
      serverMode,
      contextScanAvailable: config.features?.context_scan === true,
      sendsEmail: config.features?.email !== false,
      user,
      workspaces,
      activeWorkspace,
    } satisfies WorkspaceRouteContext;
  },
  component: WorkspaceLayout,
});

// ---------------------------------------------------------------------------
// The places: Home, Review, Content, Context, then Settings
// ---------------------------------------------------------------------------

/**
 * The parent of every place. It reads the picked project off the address and
 * keeps it while the reader moves between places. A navigation that names
 * `project`, as undefined too, replaces it.
 *
 * A document is outside: its address names the project in its path.
 */
const placesRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  id: "places",
  validateSearch: projectSearch,
  search: { middlewares: [retainSearchParams<ProjectSearch>(["project", "stream"])] },
  component: Outlet,
});

type AppContext = WorkspaceRouteContext & { queryClient: QueryClient; api: ApiAdapter };

/** The picked project as a loader dependency, so a pick loads the page again. */
const projectDeps = ({ search }: { search: ProjectSearch }) => ({
  project: search.project,
  stream: (search.project && search.stream) || "main",
});
type PickedProject = ReturnType<typeof projectDeps>;

/** Loads the picked project's summary, or the list of projects to choose from. */
const loadProject = async ({
  context: { queryClient, api, activeWorkspace },
  deps: { project, stream },
}: {
  context: AppContext;
  deps: PickedProject;
}) => {
  const ws = activeWorkspace.slug;
  if (project) await queryClient.ensureQueryData(projectQueryOptions(api, ws, project, stream));
  else await queryClient.ensureQueryData(projectsQueryOptions(api, ws));
};

// ── Home ─────────────────────────────────────────────────────────────────────

const homeRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "/",
  // A period of the Explore time lens opens the feed of Home narrowed to it.
  validateSearch: feedSearch,
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: HomeSkeleton,
  component: byProject(ProjectHomeRoute, WorkspaceHomeRoute),
});

// One feed entry's own feed: the nodes a push, a review summary or a context
// change touched.
const activityEntryRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "activity/$entry",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: FeedEntrySkeleton,
  component: byProject(
    lazyRoute(() => import("./workspace/project-feed-entry"), "ProjectFeedEntryRoute"),
    chooseProject(() => t("Activity")),
  ),
});

// The texts behind a number of a decision's entry: checked, drafted again, waiting.
const activityLedToRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "activity/$entry/led-to",
  validateSearch: (search: Record<string, unknown>): { show?: FeedLedShow } => ({
    show: FEED_LED_SHOWS.find((s) => s === search.show),
  }),
  pendingComponent: FeedEntrySkeleton,
  component: lazyRoute(() => import("./workspace/feed-led-to"), "FeedLedToRoute"),
});

// One run of the drafting: how far it is, and what it waits for.
const runRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "runs/$run",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: RunSkeleton,
  component: byProject(
    lazyRoute(() => import("./workspace/run"), "RunRoute"),
    chooseProject(() => t("Drafting")),
  ),
});

// ── Review ───────────────────────────────────────────────────────────────────

// Everything that waits for the reader, as one queue.
const reviewRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "review",
  validateSearch: reviewSearch,
  // Stored notifications and the phone app ask for the source proposals by a
  // name of their own.
  beforeLoad: ({ location, params }) => {
    const { proposals, ...search } = location.search as Record<string, unknown>;
    if (proposals !== true && proposals !== "true") return;
    throw redirect({
      to: "/$workspace/review",
      params: { workspace: params.workspace },
      search: { ...search, kind: "source" },
      replace: true,
    });
  },
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: ReviewSkeleton,
  component: lazyRoute(() => import("./workspace/review"), "ReviewRoute"),
});

// ── Content ──────────────────────────────────────────────────────────────────

// The documents of the picked project, and the projects while none is picked.
const documentsRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "content",
  validateSearch: documentsSearch,
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: byProject(ProjectDocumentsSkeleton, DocumentsSkeleton),
  component: byProject(
    lazyRoute(() => import("./workspace/documents"), "DocumentsRoute"),
    lazyRoute(() => import("./workspace/documents-projects"), "DocumentsOfProjects"),
  ),
});

// ── A document ───────────────────────────────────────────────────────────────

/**
 * An editor surface always names a file, so its trailing splat must not be
 * empty. A splat matches the empty remainder too: without this a bare
 * `…/s/main/translate` opens the editor on no file. Returning `false` from a
 * param parse declines the match.
 *
 * The router types `params.parse` away for a route whose own params are the
 * splat, but the matcher honours it, hence the cast. The behaviour is pinned
 * in routes/index.test.ts, so a router upgrade that drops it fails there
 * rather than in production.
 */
const requireSplat = {
  parse: (raw: Record<string, string>) => (raw._splat ? raw : false),
} as unknown as { parse?: undefined };

// The address a document had when its findings and rules were a page of their
// own. Links and bookmarks to it open the document at the same block.
const readRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/read/$",
  params: requireSplat,
  validateSearch: passageSearch,
  beforeLoad: ({ params: { workspace, projectId, stream, _splat = "" }, search: { block } }) => {
    throw redirect({
      ...passagePage(
        { ws: workspace, projectId, stream },
        { doc: _splat, ...(block !== undefined && { block: String(block) }) },
      ),
      replace: true,
    });
  },
});

// A place in a document, by the link that opens it on every device. The address
// names no screen, so what the page draws can change and a link stays valid.
const passageRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/at/$",
  params: requireSplat,
  pendingComponent: DocumentSkeleton,
  component: lazyRoute(() => import("./workspace/document"), "DocumentRoute"),
  ...passageRouteOptions,
});

const translateRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/translate/$",
  params: requireSplat,
  component: lazyRoute(() => import("./workspace/translate"), "TranslateRoute"),
  pendingComponent: EditorSkeleton,
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
  validateSearch: (
    search: Record<string, unknown>,
  ): { locale?: string; block?: string; layout?: string } => ({
    locale: typeof search.locale === "string" ? search.locale : undefined,
    block: typeof search.block === "string" ? search.block : undefined,
    layout: typeof search.layout === "string" ? search.layout : undefined,
  }),
});

const preProcessRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/pre-process/$",
  params: requireSplat,
  component: lazyRoute(() => import("./workspace/pre-process"), "PreProcessRoute"),
  pendingComponent: EditorSkeleton,
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

// ── Context ──────────────────────────────────────────────────────────────────

const contextRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "context",
  component: Outlet,
});

const contextIndexRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "/",
  beforeLoad: ({ params }) => {
    throw redirect({
      to: "/$workspace/context/explorer",
      params: { workspace: params.workspace },
      replace: true,
    });
  },
});

// The explorer stands at a point rather than listing one kind of thing, so its
// search params carry the scope tuple and a link resolves back to exactly where
// someone was standing. Only the dimensions the reader moved appear.
const explorerSearch = (
  search: Record<string, unknown>,
): {
  collection?: string;
  path?: string;
  coordinate?: string;
  locale?: string;
  view?: "map" | "focus" | "impact";
  node?: string;
  zoom?: string;
  group?: string;
  where?: string[];
  lens?: string;
  period?: string;
  term?: string;
  doc?: boolean;
} => {
  const str = (key: string) =>
    typeof search[key] === "string" ? (search[key] as string) : undefined;
  // The Map's filters, each `axis=value`: one filter may arrive as a string.
  const list = (key: string) => {
    const v = search[key];
    const items = (Array.isArray(v) ? v : [v]).filter(
      (x): x is string => typeof x === "string" && x !== "",
    );
    return items.length ? items : undefined;
  };
  return {
    collection: str("collection"),
    path: str("path"),
    coordinate: str("coordinate"),
    locale: str("locale"),
    view: str("view") === "focus" ? "focus" : str("view") === "impact" ? "impact" : undefined,
    node: str("node"),
    zoom: str("zoom"),
    group: str("group"),
    where: list("where"),
    lens: str("lens"),
    period: str("period"),
    term: str("term"),
  };
};

const contextExplorerRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "explorer",
  pendingComponent: byProject(ProjectExplorerSkeleton, ExplorerSkeleton),
  component: lazyRoute(() => import("./workspace/context-explorer"), "ExplorerRoute"),
  validateSearch: explorerSearch,
});

// A project's pinned collections. `collection` selects one, so its link is
// how a member shares it.
const contextPinnedRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "explorer/pinned",
  validateSearch: (search: Record<string, unknown>): { collection?: string } => ({
    collection: typeof search.collection === "string" ? search.collection : undefined,
  }),
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: PinnedSkeleton,
  component: byProject(
    lazyRoute(() => import("./workspace/project-pinned"), "ProjectPinnedRoute"),
    chooseProject(() => t("Pinned")),
  ),
});

// Terms is a list beside a detail pane, and the selected term is the child
// segment: /terms/$cid opens the list with it selected. The child renders
// nothing of its own, so moving the selection keeps the page, its search and
// its scroll position mounted.
const contextTermsRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "terms",
  pendingComponent: BrowserSkeleton,
  component: lazyRoute(() => import("./workspace/context-concepts"), "ConceptsRoute"),
});

const contextTermRoute = createRoute({
  getParentRoute: () => contextTermsRoute,
  path: "$cid",
  component: () => null,
});

const contextRulesRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "rules",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: RulesSkeleton,
  component: byProject(
    lazyRoute(() => import("./workspace/project-rules"), "KeptRulesRoute"),
    chooseProject(() => t("Rules")),
  ),
});

const contextMemoryRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "memory",
  pendingComponent: BrowserSkeleton,
  component: lazyRoute(() => import("./workspace/memory"), "MemoryRoute"),
});

// Context scan (AI brand onboarding — epic 016): paste/link/upload/repo intake,
// then a polled job page that flips into the confidence/attribution review.
const contextScanRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "scan",
  pendingComponent: FormSkeleton,
  component: lazyRoute(() => import("./workspace/context-scan"), "ContextScanRoute"),
});

const contextScanJobRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "scan/$jobId",
  pendingComponent: FormSkeleton,
  component: lazyRoute(() => import("./workspace/context-scan-job"), "ContextScanJobRoute"),
});

const contextVoiceRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "voice",
  component: Outlet,
});

const contextVoiceIndexRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "/",
  pendingComponent: VoiceProfilesSkeleton,
  component: lazyRoute(
    () => import("./workspace/context-voice-profiles"),
    "ContextVoiceProfilesRoute",
  ),
});

const contextVoiceEditorRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "$profileId",
  pendingComponent: VoiceProfileSkeleton,
  component: lazyRoute(() => import("./workspace/context-editor"), "ContextEditorRoute"),
});

// Where each voice applies: the points content sits at, each with the voice,
// terms and changes bound there.
const contextVoiceAppliesRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "applies",
  pendingComponent: AppliesSkeleton,
  component: lazyRoute(
    () => import("./workspace/context-governance-profiles"),
    "ContextGovernanceProfilesRoute",
  ),
});

const contextVoiceAppliesDetailRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "applies/$slug",
  pendingComponent: PlaceSkeleton,
  component: lazyRoute(
    () => import("./workspace/context-profile-detail"),
    "ContextProfileDetailRoute",
  ),
});

// How closely the content keeps to the voice, by project and over time.
const contextVoiceComplianceRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "compliance",
  pendingComponent: ComplianceSkeleton,
  component: lazyRoute(() => import("./workspace/context-compliance"), "ContextComplianceRoute"),
});

// ── Settings ─────────────────────────────────────────────────────────────────

const settingsRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "settings",
  component: Outlet,
});

const settingsIndexRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: SettingsSkeleton,
  component: byProject(
    ProjectSettingsRoute,
    lazyRoute(() => import("./workspace/settings-general"), "WorkspaceGeneralRoute"),
  ),
});

const settingsArchivedRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "archived",
  pendingComponent: ArchivedProjectsSkeleton,
  component: lazyRoute(() => import("./workspace/archived-projects"), "ArchivedProjectsRoute"),
});

const settingsPeopleRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "people",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: byProject(ProjectPeopleSkeleton, SettingsListSkeleton),
  component: byProject(
    lazyRoute(() => import("./workspace/settings-people"), "ProjectPeopleRoute"),
    lazyRoute(() => import("./workspace/settings-people"), "WorkspacePeopleRoute"),
  ),
});

const settingsRolesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "people/roles",
  pendingComponent: SettingsTableSkeleton,
  component: lazyRoute(() => import("./workspace/settings-people"), "RolesRoute"),
});

const settingsGovernanceRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "people/governance",
  pendingComponent: SettingsSkeleton,
  component: lazyRoute(() => import("./workspace/settings-people"), "GovernanceRoute"),
});

const settingsAuditLogRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "people/audit-log",
  pendingComponent: AuditLogSkeleton,
  component: lazyRoute(() => import("./workspace/audit-log"), "AuditLogRoute"),
});

const settingsConnectionsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "connections",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: byProject(ConnectionsSkeleton, SettingsListSkeleton),
  component: byProject(
    lazyRoute(() => import("./workspace/settings-connections"), "ProjectConnectionsRoute"),
    lazyRoute(() => import("./workspace/settings-connections"), "WorkspaceConnectionsRoute"),
  ),
});

const settingsAssistantRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "connections/assistant",
  pendingComponent: SettingsSkeleton,
  component: lazyRoute(() => import("./workspace/settings-connections"), "AssistantGuideRoute"),
});

const settingsBillingRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "billing",
  // `?payment` is the payment form that a bank sent the owner back from, and `?card`
  // is the form for a new card. `?bought` is what the owner paid for on the payment page.
  validateSearch: (
    search: Record<string, unknown>,
  ): { payment?: string; card?: string; bought?: Bought } => ({
    payment: typeof search.payment === "string" ? search.payment : undefined,
    card: typeof search.card === "string" ? search.card : undefined,
    bought: searchBought(search.bought),
  }),
  pendingComponent: SettingsSkeleton,
  component: lazyRoute(() => import("./workspace/settings-billing"), "SettingsBillingRoute"),
});

const payRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "billing/pay",
  validateSearch: paySearch,
  pendingComponent: SettingsSkeleton,
  component: lazyRoute(() => import("./workspace/pay"), "PayRoute"),
});

const settingsAutomationsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "automations",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: AutomationsSkeleton,
  component: byProject(
    lazyRoute(() => import("./workspace/automations"), "AutomationsRoute"),
    chooseProject(() => t("Automations"), { inSettings: true }),
  ),
});

// ── Outside the places ───────────────────────────────────────────────────────

const userSettingsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "user-settings",
  pendingComponent: SettingsSkeleton,
  component: lazyRoute(() => import("./workspace/user-settings"), "UserSettingsRoute"),
});

// ── Addresses released software links to ──────────────────────────────────────
// The kapi-bowrain plugin, sent emails, stored notifications, pull request
// comments, the phone app and copied links carry these. index.test.ts names
// who sends each one. The query of a link goes along to the page it opens.

/** The query a link came with, and the project and stream its path named. */
const linkSearch = (search: object, projectId: string, stream?: string) => ({
  ...search,
  ...inProject(projectId, stream),
});

const projectLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/content",
      params: { workspace: params.workspace },
      search: linkSearch(search, params.projectId),
      replace: true,
    });
  },
});

const streamLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/content",
      params: { workspace: params.workspace },
      search: linkSearch(search, params.projectId, params.stream),
      replace: true,
    });
  },
});

// Home holds what the pages of a project's activity, runs and languages showed.
const HOME_PAGES = ["activity", "activity/context", "runs"] as const;
const homeLinkRoutes = HOME_PAGES.map((path) =>
  createRoute({
    getParentRoute: () => workspaceRoute,
    path,
    beforeLoad: ({ params, search }) => {
      throw redirect({ to: "/$workspace", params, search, replace: true });
    },
  }),
);

const projectRunsLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/runs",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace",
      params: { workspace: params.workspace },
      search: linkSearch(search, params.projectId, params.stream),
      replace: true,
    });
  },
});

// What waits for somebody stands in Review.
const tasksLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "tasks",
  beforeLoad: ({ params, search }) => {
    throw redirect({ to: "/$workspace/review", params, search, replace: true });
  },
});

/** The documents in the language an address names, or Home, which lists the languages. */
const languagesPage = (workspace: string, search: ProjectSearch) =>
  redirect({
    to: documentsSearch({ ...search }).locale ? "/$workspace/content" : "/$workspace",
    params: { workspace },
    search,
    replace: true,
  });

const languagesLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "content/languages",
  beforeLoad: ({ params, search }) => {
    throw languagesPage(params.workspace, search);
  },
});

const reviewLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/review",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/review",
      params: { workspace: params.workspace },
      search: linkSearch(search, params.projectId, params.stream),
      replace: true,
    });
  },
});

const projectLanguagesLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/languages",
  beforeLoad: ({ params, search }) => {
    throw languagesPage(params.workspace, linkSearch(search, params.projectId, params.stream));
  },
});

const pinnedLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/pinned",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/context/explorer/pinned",
      params: { workspace: params.workspace },
      search: linkSearch(search, params.projectId, params.stream),
      replace: true,
    });
  },
});

const changeLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "context/changes/$id",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/review",
      params: { workspace: params.workspace },
      search: { ...search, item: changeAddress(params.id) },
      replace: true,
    });
  },
});

const reviewChangeLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "review/changes/$id",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/review",
      params: { workspace: params.workspace },
      search: { ...search, item: changeAddress(params.id) },
      replace: true,
    });
  },
});

const voiceScoresLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "context/dashboard",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/context/voice/compliance",
      params: { workspace: params.workspace },
      search,
      replace: true,
    });
  },
});

const pricingRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "pricing",
  component: lazyRoute(() => import("./pricing"), "PricingRoute"),
});

// ---------------------------------------------------------------------------
// Route tree
// ---------------------------------------------------------------------------

const routeTree = rootRoute.addChildren([
  indexRoute,
  accountRoute,
  authLayout.addChildren([
    joinRoute,
    claimRoute,
    githubSetupRoute,
    deviceVerifyRoute,
    deviceAuthorizedRoute,
    welcomeRoute,
    confirmEmailRoute,
    deleteAccountRoute,
    accountDeletedRoute,
    sessionEndedRoute,
    signInRoute,
    passkeyOfferRoute,
    pricingRoute,
  ]),
  workspaceRoute.addChildren([
    placesRoute.addChildren([
      homeRoute,
      activityEntryRoute,
      activityLedToRoute,
      runRoute,
      reviewRoute,
      documentsRoute,
      contextRoute.addChildren([
        contextIndexRoute,
        contextExplorerRoute,
        contextPinnedRoute,
        contextTermsRoute.addChildren([contextTermRoute]),
        contextRulesRoute,
        contextMemoryRoute,
        contextScanRoute,
        contextScanJobRoute,
        contextVoiceRoute.addChildren([
          contextVoiceIndexRoute,
          contextVoiceEditorRoute,
          contextVoiceAppliesRoute,
          contextVoiceAppliesDetailRoute,
          contextVoiceComplianceRoute,
        ]),
      ]),
      settingsRoute.addChildren([
        settingsIndexRoute,
        settingsArchivedRoute,
        settingsPeopleRoute,
        settingsRolesRoute,
        settingsGovernanceRoute,
        settingsAuditLogRoute,
        settingsConnectionsRoute,
        settingsAssistantRoute,
        settingsAutomationsRoute,
        settingsBillingRoute,
        payRoute,
      ]),
    ]),
    readRoute,
    passageRoute,
    translateRoute,
    preProcessRoute,
    userSettingsRoute,
    projectLinkRoute,
    streamLinkRoute,
    ...homeLinkRoutes,
    projectRunsLinkRoute,
    tasksLinkRoute,
    reviewLinkRoute,
    languagesLinkRoute,
    projectLanguagesLinkRoute,
    pinnedLinkRoute,
    changeLinkRoute,
    reviewChangeLinkRoute,
    voiceScoresLinkRoute,
  ]),
]);

// ---------------------------------------------------------------------------
// Router factory
// ---------------------------------------------------------------------------

// Each shell (web, desktop) builds its own router with its ApiAdapter +
// QueryClient baked into the context. The route tree is shared.
//
// `history` lets a shell override the default browser history: the desktop
// (Wails webview) passes a hash history so route changes and refreshes never
// hit the asset server (which would 404 on a deep path). Omitted on the web,
// where createRouter defaults to browser history.
// Branded fallback for any route that throws in a loader or on render and does
// not set its own errorComponent — matching the loading polish already wired
// via the skeleton pending components. `reset` re-attempts the failed boundary.
// `error` is `unknown` because a boundary catches whatever was thrown, not just
// an Error; ErrorNotice normalises it through parseAppError.
function RouteErrorComponent({ error, reset }: { error: unknown; reset: () => void }) {
  return (
    <div className="flex min-h-[60vh] items-center justify-center p-6">
      <ErrorNotice error={error} onRetry={reset} className="max-w-lg" />
    </div>
  );
}

/**
 * Reads a value of a query. The router takes JSON, so `404` is a number, and it
 * writes the value back into the address. A number that would be written another
 * way stays text: a block of a file can be called `1.10`.
 */
function readSearchValue(text: string): unknown {
  const value: unknown = JSON.parse(text);
  if (typeof value === "number" && String(value) !== text) {
    throw new SyntaxError("not how this number is written");
  }
  return value;
}

export function createBowrainRouter(context: RouterContext, opts?: { history?: RouterHistory }) {
  const router = createRouter({
    routeTree,
    context,
    parseSearch: parseSearchWith(readSearchValue),
    stringifySearch: stringifySearchWith(JSON.stringify, readSearchValue),
    defaultPendingMinMs: 0,
    defaultPendingMs: 100,
    defaultErrorComponent: RouteErrorComponent,
    ...(opts?.history ? { history: opts.history } : {}),
  });
  // The page names the route pattern it shows (`/$workspaceSlug/settings`),
  // so the render-location collector records a string at its screen rather
  // than at one workspace's URL.
  if (typeof document !== "undefined") {
    router.subscribe("onResolved", () => {
      const { matches } = router.state;
      const leaf = matches[matches.length - 1];
      if (leaf) document.documentElement.setAttribute("data-kapi-route", leaf.fullPath);
    });
  }
  return router;
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createBowrainRouter>;
  }
}
