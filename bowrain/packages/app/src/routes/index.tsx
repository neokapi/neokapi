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
  parseSearchWith,
  redirect,
  retainSearchParams,
  stringifySearchWith,
  type RouterHistory,
} from "@tanstack/react-router";
import type { QueryClient } from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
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
import { passageSearch, signIn } from "../passage-link";
import type { PlatformAdapter } from "../platform";
import { RootLayout } from "./root-layout";
import { AuthLayout } from "./auth-layout";
import { resolveActiveWorkspace } from "./active-workspace";
import { WorkspaceLayout } from "./workspace-layout";
import { inProject, projectSearch, type ProjectSearch } from "./project-scope";
import { byProject, chooseProject } from "./workspace/choose-project";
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

/** loadProject, with the project's language figures. */
const loadLanguages = async (opts: { context: AppContext; deps: PickedProject }) => {
  const { context, deps } = opts;
  await Promise.all([
    loadProject(opts),
    deps.project &&
      context.queryClient.ensureQueryData(
        translationDashboardQueryOptions(
          context.api,
          context.activeWorkspace.slug,
          deps.project,
          deps.stream,
        ),
      ),
  ]);
};

// ── Home ─────────────────────────────────────────────────────────────────────

const homeRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "/",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: DashboardSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/project-overview"), "ProjectOverviewRoute"),
    ProjectDashboardRoute,
  ),
});

const activityRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "activity",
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
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: WideActivityFeedSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/project-feed"), "ProjectFeedRoute"),
    lazyRouteComponent(() => import("./workspace/activities"), "ActivitiesRoute"),
  ),
});

// One feed entry's own feed: the nodes a push, a review summary or a context
// change touched.
const activityEntryRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "activity/$entry",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: TablePageSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/project-feed-entry"), "ProjectFeedEntryRoute"),
    chooseProject(() => t("Activity")),
  ),
});

// What was done to terms, rules and voice, session by session.
const activityContextRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "activity/context",
  pendingComponent: FullActivityFeedSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-activity"),
    "ContextActivityRoute",
  ),
});

const tasksRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "tasks",
  pendingComponent: WideTaskBoardSkeleton,
  component: lazyRouteComponent(() => import("./workspace/tasks"), "TasksRoute"),
});

const runsRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "runs",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: TablePageSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/runs"), "RunsRoute"),
    chooseProject(() => t("Runs")),
  ),
});

// ── Review ───────────────────────────────────────────────────────────────────

// One project's queue of translations, or what waits in each project.
const reviewRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "review",
  validateSearch: (
    search: Record<string, unknown>,
  ): { collection?: string; ungrouped?: boolean; proposals?: boolean; pinned?: string } => ({
    // The collection the reviewer came from, spelled as Content spells it.
    collection: typeof search.collection === "string" ? search.collection : undefined,
    // A pinned collection opened as a review batch: the queue of its blocks.
    pinned: typeof search.pinned === "string" && search.pinned ? search.pinned : undefined,
    ungrouped: search.ungrouped === true || search.ungrouped === "true" ? true : undefined,
    // Opens the source proposals, as the review inbox's source approvals do.
    proposals: search.proposals === true || search.proposals === "true" ? true : undefined,
  }),
  loaderDeps: projectDeps,
  loader: loadLanguages,
  pendingComponent: EditorSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/review-session"), "ReviewSessionRoute"),
    lazyRouteComponent(() => import("./workspace/review-inbox"), "ReviewInboxRoute"),
  ),
});

const suggestionsRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "review/suggestions",
  validateSearch: (search: Record<string, unknown>): { row?: string; assigned?: "me" } => ({
    row: typeof search.row === "string" && search.row !== "" ? search.row : undefined,
    assigned: search.assigned === "me" ? "me" : undefined,
  }),
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: DashboardSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/project-rules"), "SuggestionsRoute"),
    chooseProject(() => t("Suggestions")),
  ),
});

const changesRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "review/changes",
  pendingComponent: TablePageSkeleton,
  component: lazyRouteComponent(() => import("./workspace/context-changes"), "ChangesRoute"),
});

const changeDetailRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "review/changes/$id",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-change-detail"),
    "ChangeDetailRoute",
  ),
});

const voiceRulesRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "review/voice-rules",
  validateSearch: (search: Record<string, unknown>): { profile?: string } => ({
    profile: typeof search.profile === "string" && search.profile ? search.profile : undefined,
  }),
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/context-review"), "ContextReviewRoute"),
});

// ── Content ──────────────────────────────────────────────────────────────────

/**
 * The item whose preview is open, by name. Held in the URL so the reading
 * deep-links and Back closes it rather than leaving the list behind.
 */
const previewSearch = (search: Record<string, unknown>): string | undefined =>
  typeof search.preview === "string" && search.preview !== "" ? search.preview : undefined;

// The project's collections, the files inside them, its streams, and the
// project-level actions (members, archive, settings).
const documentsRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "content",
  // `collection` names the one being read, spelled as the languages page spells
  // it, so a reader can link to it, reload on it, and go Back out of it.
  validateSearch: (search: Record<string, unknown>): { preview?: string; collection?: string } => ({
    preview: previewSearch(search),
    collection: typeof search.collection === "string" ? search.collection : undefined,
  }),
  loaderDeps: projectDeps,
  loader: async (opts) => {
    const { context, deps } = opts as unknown as { context: AppContext; deps: PickedProject };
    if (!deps.project) return loadProject({ context, deps });
    await context.queryClient.ensureQueryData(
      projectDetailQueryOptions(
        context.api,
        context.activeWorkspace.slug,
        deps.project,
        deps.stream,
      ),
    );
  },
  pendingComponent: ProjectDetailSkeleton,
  component: byProject(
    ProjectDetailRoute,
    chooseProject(() => t("Documents")),
  ),
});

// The languages page keeps the collection the reader is inside in its search,
// so the page and the item list it drills into are one route and a drill-down
// is linkable.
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

const languagesRoute = createRoute({
  getParentRoute: () => placesRoute,
  path: "content/languages",
  validateSearch: languagesSearch,
  loaderDeps: projectDeps,
  loader: loadLanguages,
  pendingComponent: TranslationDashboardSkeleton,
  component: byProject(
    lazyRouteComponent(
      () => import("./workspace/translation-dashboard"),
      "TranslationDashboardRoute",
    ),
    chooseProject(() => t("Languages")),
  ),
});

// ── A document ───────────────────────────────────────────────────────────────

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

// Reading a document, with its findings and the rules that apply. The splat is
// the item's path and `?block=` names the block it opens at.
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

// A place in a document, by the link that opens it on every device. The address
// names no screen, so what the page draws can change and a link stays valid.
const passageRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/at/$",
  params: requireSplat,
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(() => import("./workspace/project-reader"), "PassageRoute"),
  validateSearch: passageSearch,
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

const documentReviewRoute = createRoute({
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
  pendingComponent: TablePageSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/project-pinned"), "ProjectPinnedRoute"),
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
  pendingComponent: ExplorerSkeleton,
  component: lazyRouteComponent(() => import("./workspace/context-concepts"), "ConceptsRoute"),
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
  pendingComponent: DashboardSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/project-rules"), "KeptRulesRoute"),
    chooseProject(() => t("Rules")),
  ),
});

const contextMemoryRoute = createRoute({
  getParentRoute: () => contextRoute,
  path: "memory",
  pendingComponent: ExplorerSkeleton,
  component: lazyRouteComponent(() => import("./workspace/memory"), "MemoryRoute"),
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

// Where each voice applies: the points content sits at, each with the voice,
// terms and changes bound there.
const contextVoiceAppliesRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "applies",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-governance-profiles"),
    "ContextGovernanceProfilesRoute",
  ),
});

const contextVoiceAppliesDetailRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "applies/$slug",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-profile-detail"),
    "ContextProfileDetailRoute",
  ),
});

// How closely the content keeps to the voice, by project and over time.
const contextVoiceComplianceRoute = createRoute({
  getParentRoute: () => contextVoiceRoute,
  path: "compliance",
  pendingComponent: DashboardSkeleton,
  component: lazyRouteComponent(
    () => import("./workspace/context-dashboard"),
    "ContextDashboardRoute",
  ),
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

// ── Settings ─────────────────────────────────────────────────────────────────

const settingsRoute = createRoute({
  getParentRoute: () => placesRoute,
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

const settingsAuditLogRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "auditlog",
  pendingComponent: TablePageSkeleton,
  component: lazyRouteComponent(() => import("./workspace/auditlog"), "AuditLogRoute"),
});

const settingsBinRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "bin",
  pendingComponent: TablePageSkeleton,
  component: lazyRouteComponent(() => import("./workspace/bin"), "BinRoute"),
});

const settingsProjectRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "project",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: SettingsSkeleton,
  component: byProject(
    ProjectSettingsRoute,
    chooseProject(() => t("Project settings")),
  ),
});

const settingsAutomationsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "automations",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: TablePageSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/automations"), "AutomationsRoute"),
    chooseProject(() => t("Automations")),
  ),
});

const settingsConnectorsRoute = createRoute({
  getParentRoute: () => settingsRoute,
  path: "connectors",
  loaderDeps: projectDeps,
  loader: loadProject,
  pendingComponent: TablePageSkeleton,
  component: byProject(
    lazyRouteComponent(() => import("./workspace/connectors"), "ConnectorsRoute"),
    chooseProject(() => t("Connectors")),
  ),
});

// ── Outside the places ───────────────────────────────────────────────────────

const userSettingsRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "user-settings",
  pendingComponent: SettingsSkeleton,
  component: lazyRouteComponent(() => import("./workspace/user-settings"), "UserSettingsRoute"),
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

const runsLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/runs",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/runs",
      params: { workspace: params.workspace },
      search: linkSearch(search, params.projectId, params.stream),
      replace: true,
    });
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

const languagesLinkRoute = createRoute({
  getParentRoute: () => workspaceRoute,
  path: "p/$projectId/s/$stream/languages",
  beforeLoad: ({ params, search }) => {
    throw redirect({
      to: "/$workspace/content/languages",
      params: { workspace: params.workspace },
      search: linkSearch(search, params.projectId, params.stream),
      replace: true,
    });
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
      to: "/$workspace/review/changes/$id",
      params: { workspace: params.workspace, id: params.id },
      search,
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
  component: lazyRouteComponent(() => import("./pricing"), "PricingRoute"),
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
    pricingRoute,
  ]),
  workspaceRoute.addChildren([
    placesRoute.addChildren([
      homeRoute,
      activityRoute,
      activityContextRoute,
      activityEntryRoute,
      tasksRoute,
      runsRoute,
      reviewRoute,
      suggestionsRoute,
      changesRoute,
      changeDetailRoute,
      voiceRulesRoute,
      documentsRoute,
      languagesRoute,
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
          contextVoiceMCPGuideRoute,
        ]),
      ]),
      settingsRoute.addChildren([
        settingsIndexRoute,
        settingsLanguagesRoute,
        settingsMembersRoute,
        settingsRolesRoute,
        settingsGovernanceRoute,
        settingsProvidersRoute,
        settingsTokensRoute,
        settingsAuditLogRoute,
        settingsBinRoute,
        settingsSystemRoute,
        settingsBillingRoute,
        settingsProjectRoute,
        settingsAutomationsRoute,
        settingsConnectorsRoute,
      ]),
    ]),
    projectReaderRoute,
    passageRoute,
    translateRoute,
    documentReviewRoute,
    preProcessRoute,
    userSettingsRoute,
    projectLinkRoute,
    streamLinkRoute,
    runsLinkRoute,
    reviewLinkRoute,
    languagesLinkRoute,
    pinnedLinkRoute,
    changeLinkRoute,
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
