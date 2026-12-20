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
  lazyRouteComponent,
  Outlet,
  redirect,
  type RouterHistory,
} from "@tanstack/react-router";
import type { QueryClient } from "@tanstack/react-query";
import type { ApiAdapter, User, Workspace } from "@neokapi/ui";
import {
  DashboardSkeleton,
  ProjectDetailSkeleton,
  EditorSkeleton,
  TablePageSkeleton,
  VoiceProfilesSkeleton,
  SettingsSkeleton,
  ExplorerSkeleton,
  TranslationDashboardSkeleton,
  ActivityFeedSkeleton,
  TaskBoardSkeleton,
  ErrorNotice,
  PageContainer,
} from "@neokapi/ui";
import { searchInstallationId, searchSetupAction, searchSetupState } from "./installation-id";
import {
  searchPlan,
  searchSeats,
  stashIntendedPlan,
  readIntendedPlan,
  clearIntendedPlan,
  type IntendedPlan,
} from "./intended-plan";
import { stashAcquisitionSource } from "./acquisition";
import type { PlatformAdapter } from "../platform";
import { RootLayout } from "./root-layout";
import { AuthLayout } from "./auth-layout";
import { resolveActiveWorkspace } from "./active-workspace";
import { WorkspaceLayout } from "./workspace-layout";
import { ProjectDashboardRoute } from "./workspace/dashboard";
import { ProjectDetailRoute } from "./workspace/project-detail";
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
  projectDetailQueryOptions,
  translationDashboardQueryOptions,
} from "../queries";

// ---------------------------------------------------------------------------
// Router context types
// ---------------------------------------------------------------------------

export interface RouterContext {
  queryClient: QueryClient;
  api: ApiAdapter;
  /**
   * The host's analytics seam, reached from `beforeLoad` so the signed-in user
   * is announced the moment the bootstrap says there is one — ahead of the
   * `$pageview` that same route resolution goes on to fire. Components reach
   * analytics through `useAnalytics()` instead; a route needs the seam directly
   * only because it runs before anything mounts. Optional: a shell that wires
   * no analytics (desktop) leaves it undefined.
   *
   * On the web host `identify` is also what starts analytics at all, so no
   * route may reach for `capture` on a path where the visitor has no session —
   * there is nothing running to capture into, by design (#1940).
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
  user: User;
  workspaces: Workspace[];
  activeWorkspace: Workspace;
}

// The feed and board skeletons are content, shown inline by their components
// too; as a route's pending state they sit in the page width of that route.
function WideActivityFeedSkeleton() {
  return (
    <PageContainer width="wide">
      <ActivityFeedSkeleton />
    </PageContainer>
  );
}

function FullActivityFeedSkeleton() {
  return (
    <PageContainer width="full" className="px-6 py-5">
      <ActivityFeedSkeleton />
    </PageContainer>
  );
}

function WideTaskBoardSkeleton() {
  return (
    <PageContainer width="wide">
      <TaskBoardSkeleton />
    </PageContainer>
  );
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
  // A landing CTA appends `?plan=<id>` (Team also `&seats=`) so a self-serve
  // paid tier can be pre-selected after signup. Validate both against the known
  // self-serve plans; ignore anything else (the server re-validates on checkout).
  validateSearch: (search: Record<string, unknown>): { plan?: IntendedPlan; seats?: number } => ({
    plan: searchPlan(search.plan),
    seats: searchSeats(search.seats),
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
    if (search.plan) stashIntendedPlan({ plan: search.plan, seats: search.seats });

    // The campaign or referrer this visit arrived with, stashed for the same
    // round-trip and for the same reason: the visitor who needs it is the one
    // with no session, and every line after an await is unreachable on that
    // path. It depends on the current URL alone.
    stashAcquisitionSource();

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
      // and unmarked. Analytics do not exist yet on this path — starting them
      // to record the hop would write a year-long identifier on the domain the
      // landing and documentation sites publish as cookieless, for someone who
      // has not signed in (#1940).
      window.location.href = "/api/v1/auth/login";
      await new Promise(() => {}); // Prevent render while redirecting
      throw new Error("unreachable");
    }

    // A session exists — the first point at which it does. Announcing the user
    // here is what starts analytics on the web host, and it happens before this
    // resolution fires its own `$pageview`, so the opening event of the session
    // is not the one spent starting up.
    analytics?.identify?.({ id: user.id, email: user.email, name: user.name });

    const workspaces = await workspacesPromise;

    // First-run users have no personal workspace yet — route them through
    // /welcome to pick a handle. We bias to the user's onboarded_at flag
    // (set by CompleteOnboarding) and fall back to "no workspaces" so older
    // accounts that predate the flag still resolve.
    if (!user.onboarded_at && (!workspaces || workspaces.length === 0)) {
      throw redirect({ to: "/welcome", search: { return_to: undefined }, replace: true });
    }

    if (!workspaces || workspaces.length === 0) {
      return; // Renders the "no workspaces" component below
    }

    // Prefer the last-used workspace if it still exists.
    const lastSlug = useUIStore.getState().lastWorkspaceSlug;
    const target = (lastSlug && workspaces.find((w) => w.slug === lastSlug)) || workspaces[0];

    // Plan passthrough: a fresh `?plan` (a returning, already-onboarded user who
    // clicked a landing CTA) or a stashed one (returned from OIDC without the
    // query string) routes to billing with the plan pre-selected instead of the
    // dashboard. Clear the stash so a later plain visit isn't hijacked.
    const intended = search.plan ? { plan: search.plan, seats: search.seats } : readIntendedPlan();
    if (intended) {
      clearIntendedPlan();
      throw redirect({
        to: "/$workspace/settings/billing",
        params: { workspace: target.slug },
        search: { plan: intended.plan, seats: intended.seats },
        replace: true,
      });
    }

    throw redirect({
      to: "/$workspace",
      params: { workspace: target.slug },
      replace: true,
    });
  },
  component: () => (
    <div className="flex items-center justify-center h-screen bg-background text-muted-foreground text-sm">
      No workspaces available. Please contact your administrator.
    </div>
  ),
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
  component: lazyRouteComponent(() => import("./github-setup"), "GithubSetupRoute"),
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
        // A link into a workspace (an Explore page someone shared) opens again
        // after sign-in: the server's callback redirects to this path.
        const here = `${window.location.pathname}${window.location.search}`;
        document.cookie = `bowrain_return_path=${encodeURIComponent(here)}; path=/; max-age=600; SameSite=Lax`;
        window.location.href = "/api/v1/auth/login";
        await new Promise(() => {});
        throw new Error("unreachable");
      }

      // Bounce un-onboarded users to /welcome before they can access any
      // workspace URL. This handles direct navigation/bookmarks.
      if (!fetchedUser.onboarded_at && (!fetchedWorkspaces || fetchedWorkspaces.length === 0)) {
        throw redirect({ to: "/welcome", search: { return_to: undefined }, replace: true });
      }

      // The session is established. On the web host this is what starts
      // analytics; a direct hit on a workspace URL reaches here without ever
      // passing through the index route, so the announcement has to live on
      // both entries.
      analytics?.identify?.({
        id: fetchedUser.id,
        email: fetchedUser.email,
        name: fetchedUser.name,
      });

      user = fetchedUser;
      workspaces = fetchedWorkspaces;
    }

    const resolved = resolveActiveWorkspace(workspaces, params.workspace);
    if (resolved.kind === "none") {
      // The index route already knows how to say "no workspaces"; hand over
      // rather than describing it a second time.
      throw redirect({ to: "/", search: { plan: undefined, seats: undefined }, replace: true });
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
      user,
      workspaces,
      activeWorkspace,
    } satisfies WorkspaceRouteContext;
  },
  component: WorkspaceLayout,
});

const dashboardRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "/",
  loader: async ({ context: { queryClient, api, activeWorkspace } }) => {
    await queryClient.ensureQueryData(projectsQueryOptions(api, activeWorkspace.slug));
  },
  pendingComponent: DashboardSkeleton,
  component: ProjectDashboardRoute,
});

/**
 * An editor surface always names a file, so its trailing splat must not be
 * empty. A splat matches the empty remainder too and, being one node deeper,
 * outranks the exact sibling path — without this a bare `…/s/main/review`
 * opens the per-file editor on no file instead of the project-level review
 * session. Returning `false` from a param parse declines the match, handing
 * the path to that sibling.
 *
 * The router types `params.parse` away for a route whose own params are the
 * splat, but the matcher honours it, hence the cast. The behaviour is pinned
 * in routes/index.test.ts, so a router upgrade that drops it fails there
 * rather than in production.
 */
const requireSplat = {
  parse: (raw: Record<string, string>) => (raw._splat ? raw : false),
} as unknown as { parse?: undefined };

/**
 * The overview's URL state. The collection a reader is inside is a search
 * param, so the overview and the item list it drills into are one route and a
 * drill-down is linkable. Shared with the route's former `/dashboard` address
 * so a redirect from there carries the reader's scope across.
 */
/**
 * The item whose preview is open, by name. Held in the URL so the reading
 * deep-links and Back closes it rather than leaving the list behind.
 */
const previewSearch = (search: Record<string, unknown>): string | undefined =>
  typeof search.preview === "string" && search.preview !== "" ? search.preview : undefined;

const languagesSearch = (
  search: Record<string, unknown>,
): {
  collection?: string;
  ungrouped?: boolean;
  items?: "all";
  axis?: string;
  preview?: string;
} => ({
  collection: typeof search.collection === "string" ? search.collection : undefined,
  ungrouped: search.ungrouped === true || search.ungrouped === "true" ? true : undefined,
  items: search.items === "all" ? "all" : undefined,
  axis: typeof search.axis === "string" ? search.axis : undefined,
  preview: previewSearch(search),
});

/**
 * The overview needs the project's name and the dashboard's default page of
 * stats. Both are primed here so the component's first render is a cache hit;
 * neither carries the project's item array.
 */
const languagesLoader = async ({
  context: { queryClient, api, activeWorkspace },
  params,
}: {
  context: WorkspaceRouteContext & { queryClient: QueryClient; api: ApiAdapter };
  params: { projectId: string; stream: string };
}) => {
  await Promise.all([
    queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    ),
    queryClient.ensureQueryData(
      translationDashboardQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    ),
  ]);
};

// Stream-scoped project routes.
//
// The stream root opens the project's landing page, the Overview. The
// languages page, with the project's collections and their ship readiness, is
// at `…/s/$stream/languages`, and its item list is one drill-down below
// (`?collection=` / `?items=all`). The file-centric source view, where
// collections, uploads and streams are managed, is a sibling at
// `…/s/$stream/source`.
const projectRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/languages",
  pendingComponent: TranslationDashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/translation-dashboard"),
    "TranslationDashboardRoute",
  ),
  validateSearch: languagesSearch,
  loader: languagesLoader,
});

/**
 * Whether a link carries the languages page's drill-down state. Only that
 * page's own keys count: a route's `search` also holds what parent routes
 * read, such as `theme`, and those say nothing about the languages page.
 */
const drilledDown = (search: Record<string, unknown>) => {
  const drill = languagesSearch(search);
  return Object.values(drill).some((v) => v !== undefined);
};

// The stream root. A link that carries the languages page's drill-down state
// lands on that page with it; any other lands on the Overview.
const projectIndexRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream",
  validateSearch: languagesSearch,
  beforeLoad: ({ params, search }) => {
    throw redirect(
      drilledDown(search)
        ? { to: "/$workspace/p/$projectId/s/$stream/languages", params, search, replace: true }
        : { to: "/$workspace/p/$projectId/s/$stream/overview", params, replace: true },
    );
  },
});

// Former addresses of the languages page. Links and bookmarks shipped pointing
// at both, so they stay reachable and land on the page at its current address,
// carrying the drill-down the reader was on.
const translationDashboardRedirectRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/dashboard",
  validateSearch: languagesSearch,
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/p/$projectId/s/$stream/languages",
      params,
      search,
      replace: true,
    });
  },
});

// The Overview's former address.
const projectMapRedirectRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/map",
  beforeLoad: ({ params }) => {
    throw redirect({ to: "/$workspace/p/$projectId/s/$stream/overview", params, replace: true });
  },
});

// The Overview, the Reader and Rules: the project screens over the server's
// routes. The Overview is a project's landing page: the projects list and the
// trail open it. The Reader's splat is the item's path, as the Overview's file
// rows and the Rules' evidence name it, and `?block=` names the block it opens
// at; `?row=` names the question Rules opens on.
//
// `/overview` was the languages page's address before it moved to
// `/languages`, so a link that still carries that page's drill-down state is
// sent on to it.
const projectOverviewRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/overview",
  validateSearch: languagesSearch,
  beforeLoad: ({ params, search }) => {
    if (drilledDown(search)) {
      throw redirect({
        to: "/$workspace/p/$projectId/s/$stream/languages",
        params,
        search,
        replace: true,
      });
    }
  },
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/project-overview"),
    "ProjectOverviewRoute",
  ),
});

const projectReaderRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/read/$",
  params: requireSplat,
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(() => import("./workspace/project-reader"), "ProjectReaderRoute"),
  validateSearch: (search: Record<string, unknown>): { block?: string } => ({
    block: typeof search.block === "string" && search.block !== "" ? search.block : undefined,
  }),
});

const projectRulesRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/rules",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(() => import("./workspace/project-rules"), "ProjectRulesRoute"),
  validateSearch: (search: Record<string, unknown>): { row?: string; assigned?: "me" } => ({
    row: typeof search.row === "string" && search.row !== "" ? search.row : undefined,
    assigned: search.assigned === "me" ? "me" : undefined,
  }),
});

// The project's source content: its collections, the files inside them, its
// streams, and the project-level actions (members, archive, settings). Reached
// from the sidebar beside the overview.
const projectSourceRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/source",
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectDetailQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
  pendingComponent: ProjectDetailSkeleton,
  component: ProjectDetailRoute,
  // `collection` names the one being read — the same parameter the overview
  // carries, so the two surfaces agree on how a collection is addressed and a
  // reader can link to one, reload on it, and go Back out of it.
  validateSearch: (search: Record<string, unknown>): { preview?: string; collection?: string } => ({
    preview: previewSearch(search),
    collection: typeof search.collection === "string" ? search.collection : undefined,
  }),
});

const projectSettingsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/settings",
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
  pendingComponent: SettingsSkeleton,
  component: ProjectSettingsRoute,
});

const translateRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/translate/$",
  params: requireSplat,
  component: lazyRouteComponent(() => import("./workspace/translate"), "TranslateRoute"),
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

const reviewRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/review/$",
  params: requireSplat,
  component: lazyRouteComponent(() => import("./workspace/review"), "ReviewRoute"),
  pendingComponent: EditorSkeleton,
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

// The dedicated project-level governed review session (walks all pending
// blocks across items + locales). Distinct from the per-item `review/$`
// surface above, which the exact path outranks; every project-level "review"
// entry point routes here.
const reviewSessionRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/review",
  component: lazyRouteComponent(() => import("./workspace/review-session"), "ReviewSessionRoute"),
  pendingComponent: EditorSkeleton,
  // The collection a reviewer entered from, pre-applied to the queue. Same
  // spelling as the overview's own scope, so the two surfaces hand off without
  // translating between vocabularies.
  validateSearch: (
    search: Record<string, unknown>,
  ): { collection?: string; ungrouped?: boolean; proposals?: boolean; pinned?: string } => ({
    collection: typeof search.collection === "string" ? search.collection : undefined,
    // A pinned collection opened as a review batch: the queue of its blocks.
    pinned: typeof search.pinned === "string" && search.pinned ? search.pinned : undefined,
    ungrouped: search.ungrouped === true || search.ungrouped === "true" ? true : undefined,
    // Opens the source proposals, as the review inbox's source approvals do.
    proposals: search.proposals === true || search.proposals === "true" ? true : undefined,
  }),
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await Promise.all([
      queryClient.ensureQueryData(
        projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
      ),
      queryClient.ensureQueryData(
        translationDashboardQueryOptions(
          api,
          activeWorkspace.slug,
          params.projectId,
          params.stream,
        ),
      ),
    ]);
  },
});

const preProcessRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/pre-process/$",
  params: requireSplat,
  component: lazyRouteComponent(() => import("./workspace/pre-process"), "PreProcessRoute"),
  pendingComponent: EditorSkeleton,
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

const automationsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/automations",
  component: lazyRouteComponent(() => import("./workspace/automations"), "AutomationsRoute"),
  pendingComponent: TablePageSkeleton,
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

const runsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/runs",
  component: lazyRouteComponent(() => import("./workspace/runs"), "RunsRoute"),
  pendingComponent: TablePageSkeleton,
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

const projectFeedRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/feed",
  component: lazyRouteComponent(() => import("./workspace/project-feed"), "ProjectFeedRoute"),
  pendingComponent: TablePageSkeleton,
  // A period of the Explore time lens opens the feed narrowed to it: `since`
  // and `until` bound it, and each `at` is an `axis:value` the entries sit at
  // (the feed route's `coordinate`). The explorer's `coordinate` is one point,
  // a different value, so the name differs.
  validateSearch: (
    search: Record<string, unknown>,
  ): { since?: string; until?: string; at?: string[] } => {
    const str = (key: string) =>
      typeof search[key] === "string" && search[key] !== "" ? (search[key] as string) : undefined;
    const raw = search.at;
    const at = (Array.isArray(raw) ? raw : [raw]).filter(
      (x): x is string => typeof x === "string" && x.includes(":"),
    );
    return {
      since: str("since"),
      until: str("until"),
      at: at.length ? at : undefined,
    };
  },
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

// One feed entry's own feed: the nodes a push, a review summary or a context
// change touched.
const projectFeedEntryRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/feed/$entry",
  component: lazyRouteComponent(
    () => import("./workspace/project-feed-entry"),
    "ProjectFeedEntryRoute",
  ),
  pendingComponent: TablePageSkeleton,
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

// A project's pinned collections. `collection` selects one, so its link is
// how a member shares it.
const projectPinnedRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/pinned",
  component: lazyRouteComponent(() => import("./workspace/project-pinned"), "ProjectPinnedRoute"),
  pendingComponent: TablePageSkeleton,
  validateSearch: (search: Record<string, unknown>): { collection?: string } => ({
    collection: typeof search.collection === "string" ? search.collection : undefined,
  }),
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

const connectorsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/connectors",
  component: lazyRouteComponent(() => import("./workspace/connectors"), "ConnectorsRoute"),
  pendingComponent: TablePageSkeleton,
  loader: async ({ context: { queryClient, api, activeWorkspace }, params }) => {
    await queryClient.ensureQueryData(
      projectQueryOptions(api, activeWorkspace.slug, params.projectId, params.stream),
    );
  },
});

// ── Context hub (AD-021) ─────────────────────────────────────────────────────
// One workspace surface entered through its governance profiles — the points
// content sits at — with Concepts (graph + list + per-concept story), Voice
// (profiles + correction loop), Content memory, Changes (change-sets) and
// Activity beneath them. The old standalone Terms is absorbed into Concepts, and
// Content memory is re-homed here from its own top-level route. Dashboard also
// hangs off this section, but the sidebar files it under Insights.

const contextRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "context",
  component: Outlet,
});

// /context → /context/profiles. Profiles is the hub's landing section: a
// workspace's context is a set of points before it is a set of concepts.
const contextIndexRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "/",
  beforeLoad: ({ params }) => {
    throw redirect({
      to: "/$workspace/context/profiles",
      params: { workspace: params.workspace },
      replace: true,
    });
  },
});

const contextProfilesRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "profiles",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-governance-profiles"),
    "ContextGovernanceProfilesRoute",
  ),
});

const contextProfileDetailRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "profiles/$slug",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-profile-detail"),
    "ContextProfileDetailRoute",
  ),
});

// The explorer stands at a point rather than listing one kind of thing, so its
// search params carry the scope tuple and a link resolves back to exactly where
// someone was standing. Only the dimensions the reader moved appear.
const explorerSearch = (
  search: Record<string, unknown>,
): {
  project?: string;
  stream?: string;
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
    project: str("project"),
    stream: str("stream"),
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
    // `doc=1` opens a block's document; a link written by hand may say true.
    doc: search.doc === 1 || search.doc === "1" || search.doc === true || undefined,
  };
};

const contextExplorerRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "explorer",
  pendingComponent: ExplorerSkeleton,
  component: lazyRouteComponent(() => import("./workspace/context-explorer"), "ExplorerRoute"),
  validateSearch: explorerSearch,
});

// Concepts is a list beside a detail pane, and the selected concept is the
// child segment: /concepts/$cid opens the list with that concept selected. The
// child renders nothing of its own, so moving the selection keeps the page,
// its search and its scroll position mounted.
const contextConceptsRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "concepts",
  pendingComponent: ExplorerSkeleton,
  component: lazyRouteComponent(() => import("./workspace/context-concepts"), "ConceptsRoute"),
});

const contextConceptStoryRoute = createRoute({
  getParentRoute: () => contextConceptsRoute,
  path: "$cid",
  component: () => null,
});

// "Changes", not "experiments": a change-set with a reach preview and an
// optional pilot is the only route a governed change takes, so the URL names
// the destination the sub-nav names.
const contextChangesRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "changes",
  pendingComponent: TablePageSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-experiments"),
    "ExperimentsRoute",
  ),
});

const contextChangeDetailRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "changes/$id",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-experiment-detail"),
    "ExperimentDetailRoute",
  ),
});

const contextActivityRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "activity",
  pendingComponent: FullActivityFeedSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-activity"),
    "ContextActivityRoute",
  ),
});

const contextMemoryRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "memory",
  pendingComponent: ExplorerSkeleton,
  component: lazyRouteComponent(() => import("./workspace/memory"), "MemoryRoute"),
});

const contextDashboardRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "dashboard",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-dashboard"),
    "ContextDashboardRoute",
  ),
});

// Context scan (AI brand onboarding — epic 016): paste/link/upload/repo intake,
// then a polled job page that flips into the confidence/attribution review.
const contextScanRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "scan",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/context-scan"), "ContextScanRoute"),
});

const contextScanJobRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "scan/$jobId",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-scan-job"),
    "ContextScanJobRoute",
  ),
});

// Voice — the voice profiles + correction loop, re-homed under the hub.
const contextVoiceRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "voice",
  component: Outlet,
});

const contextVoiceIndexRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "/",
  pendingComponent: VoiceProfilesSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-voice-profiles"),
    "ContextVoiceProfilesRoute",
  ),
});

const contextVoiceEditorRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "$profileId",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/context-editor"), "ContextEditorRoute"),
});

const contextVoiceReviewRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "review/$profileId",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/context-review"), "ContextReviewRoute"),
});

const contextVoiceMCPGuideRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "mcp-guide",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-mcp-guide"),
    "ContextMCPGuideRoute",
  ),
});

// Legacy /terms → Context · Concepts. Terminology now lives inside the graph.
const termsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "terms",
  beforeLoad: ({ params }) => {
    throw redirect({
      to: "/$workspace/context/concepts",
      params: { workspace: params.workspace },
      replace: true,
    });
  },
});

// Legacy /memory → Context · Content memory. The page has one home now
// (contextMemoryRoute); this only keeps older links and bookmarks resolving.
const memoryRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "memory",
  beforeLoad: ({ params }) => {
    throw redirect({
      to: "/$workspace/context/memory",
      params: { workspace: params.workspace },
      replace: true,
    });
  },
});

// Locale demand — live when a PostHog connector is configured; sample data
// otherwise. No plan-tier gating yet.
const localeDemandRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "locale-demand",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(() => import("./workspace/locale-demand"), "LocaleDemandRoute"),
});

const binRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "bin",
  pendingComponent: TablePageSkeleton,
  component: lazyRouteComponent(() => import("./workspace/bin"), "BinRoute"),
});

const auditlogRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "auditlog",
  pendingComponent: TablePageSkeleton,
  component: lazyRouteComponent(() => import("./workspace/auditlog"), "AuditLogRoute"),
});

const activitiesRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "activities",
  pendingComponent: WideActivityFeedSkeleton,
  component: lazyRouteComponent(() => import("./workspace/activities"), "ActivitiesRoute"),
});

const tasksRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "tasks",
  pendingComponent: WideTaskBoardSkeleton,
  component: lazyRouteComponent(() => import("./workspace/tasks"), "TasksRoute"),
});

// Workspace-level review inbox: projects with pending review, linking into
// each project's focused review session.
const reviewInboxRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "review-inbox",
  pendingComponent: WideTaskBoardSkeleton,
  component: lazyRouteComponent(() => import("./workspace/review-inbox"), "ReviewInboxRoute"),
});

const userSettingsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "user-settings",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/user-settings"), "UserSettingsRoute"),
});

const settingsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "settings",
  component: Outlet,
});

const settingsIndexRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "/",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/settings"), "SettingsIndexRoute"),
});

const settingsLanguagesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "languages",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/settings-languages"),
    "SettingsLanguagesRoute",
  ),
});

const settingsMembersRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "members",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/settings-members"),
    "SettingsMembersRoute",
  ),
});

const settingsRolesRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "roles",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/settings-roles"), "SettingsRolesRoute"),
});

const settingsGovernanceRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "governance",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/settings-governance"),
    "SettingsGovernanceRoute",
  ),
});

const settingsProvidersRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "providers",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/settings-providers"),
    "SettingsProvidersRoute",
  ),
});

const settingsTokensRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "tokens",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/settings-tokens"), "SettingsTokensRoute"),
});

const settingsSystemRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "system",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/settings-system"), "SettingsSystemRoute"),
});

const settingsBravoRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "bravo",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/settings-bravo"), "SettingsBravoRoute"),
});

const settingsBillingRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "billing",
  // `?plan`/`?seats` pre-select a plan when the user arrives from a landing CTA
  // (via the index route's plan passthrough) so the page can offer a one-click
  // "complete your upgrade".
  validateSearch: (search: Record<string, unknown>): { plan?: IntendedPlan; seats?: number } => ({
    plan: searchPlan(search.plan),
    seats: searchSeats(search.seats),
  }),
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/settings-billing"),
    "SettingsBillingRoute",
  ),
});

const pricingRoute = createRoute({
  getParentRoute: () => authLayout,
  path: "pricing",
  component: lazyRouteComponent(() => import("./pricing"), "PricingRoute"),
});

// ---------------------------------------------------------------------------
// Route tree
// ---------------------------------------------------------------------------

const routeTree = rootRoute.addChildren([
  indexRoute,
  authLayout.addChildren([
    joinRoute,
    claimRoute,
    githubSetupRoute,
    deviceVerifyRoute,
    deviceAuthorizedRoute,
    welcomeRoute,
    confirmEmailRoute,
    pricingRoute,
  ]),
  workspaceRoute.addChildren([
    dashboardRoute,
    projectIndexRoute,
    projectRoute,
    translationDashboardRedirectRoute,
    projectMapRedirectRoute,
    projectOverviewRoute,
    projectReaderRoute,
    projectRulesRoute,
    projectSourceRoute,
    projectSettingsRoute,
    translateRoute,
    reviewRoute,
    reviewSessionRoute,
    preProcessRoute,
    automationsRoute,
    runsRoute,
    projectFeedRoute,
    projectFeedEntryRoute,
    projectPinnedRoute,
    connectorsRoute,
    contextRoute.addChildren([
      contextIndexRoute,
      contextProfilesRoute,
      contextProfileDetailRoute,
      contextExplorerRoute,
      contextConceptsRoute.addChildren([contextConceptStoryRoute]),
      contextChangesRoute,
      contextChangeDetailRoute,
      contextActivityRoute,
      contextMemoryRoute,
      contextDashboardRoute,
      contextScanRoute,
      contextScanJobRoute,
      contextVoiceRoute.addChildren([
        contextVoiceIndexRoute,
        contextVoiceEditorRoute,
        contextVoiceReviewRoute,
        contextVoiceMCPGuideRoute,
      ]),
    ]),
    termsRoute,
    memoryRoute,
    localeDemandRoute,
    auditlogRoute,
    activitiesRoute,
    tasksRoute,
    reviewInboxRoute,
    userSettingsRoute,
    binRoute,
    settingsRoute.addChildren([
      settingsIndexRoute,
      settingsLanguagesRoute,
      settingsMembersRoute,
      settingsRolesRoute,
      settingsGovernanceRoute,
      settingsProvidersRoute,
      settingsTokensRoute,
      settingsSystemRoute,
      settingsBravoRoute,
      settingsBillingRoute,
    ]),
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

export function createBowrainRouter(context: RouterContext, opts?: { history?: RouterHistory }) {
  const router = createRouter({
    routeTree,
    context,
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
