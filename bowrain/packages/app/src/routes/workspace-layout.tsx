import { useState, useCallback, useMemo, useEffect } from "react";
import { usePlatform } from "../platform";
import { setPendingSavesUser } from "../pendingSaves";
import { useSignOutGuard } from "../useSignOutGuard";
import {
  Outlet,
  useNavigate,
  useParams,
  useRouteContext,
  useLocation,
} from "@tanstack/react-router";
import {
  AppShell,
  TopBar,
  StreamSelector,
  AuthProvider,
  WorkspaceProvider,
  StreamProvider,
  CreateWorkspaceDialog,
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  useApi,
  type User,
  type Place,
  type Workspace,
  type ProjectInfo,
  type StreamInfo,
  StreamActionsProvider,
  useStreamActions,
  placeItem,
  ProjectPicker,
  type BreadcrumbItem,
} from "@neokapi/ui";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { queueTotal } from "@neokapi/project-screens";
import { useUIStore } from "../stores/ui-store";
import { pageFromPath, pageTarget } from "./places";
import { allProjects, inProject, usePickedSearch, useProjectScope } from "./project-scope";
import { taskTarget } from "./task-target";
import {
  activitiesQueryOptions,
  projectQueryOptions,
  projectsQueryOptions,
  myTaskCountsQueryOptions,
  myTasksQueryOptions,
  reviewCountsQueryOptions,
} from "../queries";
import { useWorkspaceEvents } from "../hooks/useWorkspaceEvents";
import { useDesktopFreshness } from "../hooks/useDesktopFreshness";
import { useConnectivity } from "../hooks/useConnectivity";
import { useNotifications } from "../hooks/useNotifications";
import { useProjectName } from "../hooks/useProjectName";
import type { WorkspaceRouteContext } from ".";

/**
 * The document a path opens, by its name: everything after the surface segment
 * of `/<ws>/p/<project>/s/<stream>/<surface>/<name>`. A name is a path and keeps
 * its slashes, so it spans as many segments as it has parts.
 */
function documentFromPath(pathname: string, workspace: string): string | undefined {
  const prefix = `/${workspace}/p/`;
  if (!pathname.startsWith(prefix)) return undefined;
  const parts = pathname.slice(prefix.length).split("/");
  return parts.length > 4 ? parts.slice(4).map(decodeURIComponent).join("/") : undefined;
}

// ---------------------------------------------------------------------------
// Workspace layout shell
// ---------------------------------------------------------------------------

/** Top bar with activity/task indicators — fetches data via React Query. */
function ConnectedTopBar({
  user,
  onSignOut,
  onSettings,
  workspaceSlug,
  onViewAllActivities,
  onViewAllTasks,
  onTaskClick,
  onCompleteTask,
}: {
  user: User | null;
  onSignOut?: () => void;
  onSettings?: () => void;
  workspaceSlug: string;
  onViewAllActivities?: () => void;
  onViewAllTasks?: () => void;
  onTaskClick?: (task: import("@neokapi/ui").TaskInfo) => void;
  onCompleteTask?: (taskId: string) => void;
}) {
  const api = useApi();
  const queryClient = useQueryClient();
  const connectivity = useConnectivity();
  const notifications = useNotifications(workspaceSlug);

  const { data: activitiesData } = useQuery(activitiesQueryOptions(api, workspaceSlug));
  const projectName = useProjectName(workspaceSlug);
  const { data: myTasksData } = useQuery(myTasksQueryOptions(api, workspaceSlug));
  // The dropdown shows one page; the badge counts every open task assigned to
  // the caller, which only the server can answer.
  const { data: myTaskCounts } = useQuery(myTaskCountsQueryOptions(api, workspaceSlug));

  const markSeen = useCallback(() => {
    void api.markActivitiesSeen(workspaceSlug).then(() => {
      void queryClient.invalidateQueries({
        queryKey: ["activities", workspaceSlug],
      });
    });
  }, [api, workspaceSlug, queryClient]);

  return (
    <TopBar
      {...notifications}
      user={user}
      onSignOut={onSignOut}
      onSettings={onSettings}
      connectionState={connectivity.state}
      onRetryConnection={connectivity.retry}
      activities={activitiesData?.activities}
      newActivityCount={activitiesData?.new_count}
      projectName={projectName}
      myTasks={myTasksData?.tasks}
      myTaskCount={myTaskCounts?.total}
      onViewAllActivities={onViewAllActivities}
      onMarkActivitiesSeen={markSeen}
      onViewAllTasks={onViewAllTasks}
      onTaskClick={onTaskClick}
      onCompleteTask={onCompleteTask}
    />
  );
}

/** The stream of the picked project, with the actions the page offers on it. */
function PickedStream({
  project,
  stream,
  onStreamChange,
}: {
  project: ProjectInfo;
  stream: string;
  onStreamChange: (name: string) => void;
}) {
  const { actions } = useStreamActions();
  const streams = project.streams ?? [];
  if (streams.length === 0) return null;

  return (
    <StreamSelector
      streams={streams}
      activeStream={streams.find((s: StreamInfo) => s.name === stream) ?? null}
      defaultStream={project.default_stream}
      onStreamChange={(s: StreamInfo) => onStreamChange(s.name)}
      onCreateStream={actions.onCreateStream}
      onEditStream={actions.onEditStream}
      onMergeStream={actions.onMergeStream}
      onDiffStream={actions.onDiffStream}
      onDeleteStream={actions.onDeleteStream}
    />
  );
}

export function WorkspaceLayout() {
  const navigate = useNavigate();
  const { workspace: workspaceSlug } = useParams({ strict: false });
  const { projectId, stream } = useProjectScope();
  const queryClient = useQueryClient();
  const adapter = useApi();
  const platform = usePlatform();

  // What waits where Review opens: in the picked project, or in every project
  // the member may view.
  const { data: reviewCounts } = useQuery({
    ...reviewCountsQueryOptions(adapter, workspaceSlug ?? "", projectId, stream),
    enabled: !!workspaceSlug,
  });

  // Data from route beforeLoad — already fetched, no loading state needed.
  const { serverMode, user, workspaces, activeWorkspace } = useRouteContext({
    strict: false,
  }) as WorkspaceRouteContext;

  // The signed-in user is announced from the route's `beforeLoad`, not here:
  // that runs before the first `$pageview` of the session, and on the web host
  // it is also what starts analytics at all (#1940).

  // Workspace group analytics (epic 018): scope subsequent events to the
  // active workspace so funnels can be cut per workspace. Standalone mode has
  // no real workspace identity, so it stays out of group analytics.
  useEffect(() => {
    if (serverMode === "server" && activeWorkspace?.id) {
      platform.analytics?.group?.("workspace", activeWorkspace.id);
    }
  }, [serverMode, activeWorkspace?.id, platform]);

  const setLastWorkspaceSlug = useUIStore((s) => s.setLastWorkspaceSlug);

  const [showCreateWs, setShowCreateWs] = useState(false);
  const [signedOut, setSignedOut] = useState(false);

  // Reactive pathname — triggers re-render on every navigation.
  const { pathname } = useLocation();

  const { place, tab } = pageFromPath(pathname, workspaceSlug ?? "");
  const documentName = documentFromPath(pathname, workspaceSlug ?? "");

  const ws = activeWorkspace.slug;

  // Subscribe to the workspace's unified change-event stream so every view
  // stays fresh when content changes from outside it (another user's edit, a
  // kapi push, a connector sync, an automation/flow completion, a
  // stream/member/brand/term change). Scope to the active project when the URL
  // is on a project route to reduce noise; otherwise stream the whole
  // workspace. Yjs collab WS keeps handling per-cursor presence.
  // The change-event stream is a same-origin request with the session cookie,
  // which only works in the browser. On the desktop the server is reached over
  // Wails with a keychain token, and freshness arrives via the backend-event
  // bridge instead, so pass no slug to keep the stream off (the hook early-
  // returns on an empty slug).
  useWorkspaceEvents(platform.kind === "web" ? ws : undefined, projectId, user?.id);
  // Desktop freshness: the Go SSE→Wails-events watcher, invalidating the same
  // caches. No-op on web (the hook gates on kind === "desktop").
  useDesktopFreshness(ws, projectId);

  // The projects the picker offers. The picked one's own record carries its
  // streams; until it loads, the list names it.
  const { data: projects = [] } = useQuery(projectsQueryOptions(adapter, ws));
  const { data: fetchedProject } = useQuery({
    ...projectQueryOptions(adapter, ws, projectId ?? "", stream),
    enabled: !!projectId,
  });
  const project = projectId
    ? (fetchedProject ?? projects.find((p) => p.id === projectId))
    : undefined;

  const pickedSearch = usePickedSearch();
  /** Opens a page of a place, on the picked project. */
  const openPage = useCallback(
    (to: Place, page?: string) =>
      void navigate({
        to: pageTarget(to, page),
        params: { workspace: ws },
        search: pickedSearch,
      }),
    [navigate, ws, pickedSearch],
  );

  /**
   * Picks a project, or all of them, and stays on the page's tab. A page below
   * the tab (a document, one entry) belongs to the project left, so the pick
   * opens the tab itself.
   */
  const pickProject = useCallback(
    (id: string | undefined) =>
      void navigate({
        to: pageTarget(place ?? "home", tab),
        params: { workspace: ws },
        search: inProject(id, projects.find((p) => p.id === id)?.default_stream),
      }),
    [navigate, ws, place, tab, projects],
  );

  // A document names its stream in the path, a place in its search.
  const handleStreamChange = useCallback(
    (next: string) => {
      if (documentName) {
        const to = pathname.replace(/\/s\/[^/]+/, `/s/${encodeURIComponent(next)}`);
        void navigate({ to, replace: true } as Parameters<typeof navigate>[0]);
        return;
      }
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({ ...prev, ...inProject(projectId, next) }),
        replace: true,
      });
    },
    [navigate, pathname, documentName, projectId],
  );

  // The trail starts at the page's tab. A document adds its name, and a route
  // adds what only it can name, through useBreadcrumbExtra.
  const breadcrumbs = useMemo<BreadcrumbItem[]>(() => {
    const item = place && placeItem(place);
    const label = item?.tabs.find((i) => i.id === tab)?.label;
    if (!item || !label) return [];
    return [
      { label, onClick: () => openPage(item.id, tab), testId: "trail-tab" },
      ...(documentName ? [{ label: documentName }] : []),
    ];
  }, [place, tab, documentName, openPage]);

  // -----------------------------------------------------------------------
  // Handlers
  // -----------------------------------------------------------------------

  // Unsaved edits belong to this user on this server; they are sent and
  // listed only while the same user is signed in, whichever workspace is open.
  const userId = user?.id ?? "";
  useEffect(() => {
    setPendingSavesUser(userId || null);
    return () => setPendingSavesUser(null);
  }, [userId]);

  const handleSignOut = useCallback(async () => {
    // Desktop signs out at the host: the OIDC cookie/redirect round-trip below
    // is a browser flow with no meaning in the webview (Bearer-token auth). The
    // host clears the keychain token and disconnects; the connection gate then
    // returns to ServerConnect.
    if (platform.signOut) {
      queryClient.clear();
      await platform.signOut();
      return;
    }
    try {
      const resp = await fetch("/api/v1/auth/logout", {
        method: "POST",
        credentials: "same-origin",
        // Cookie-authenticated mutation: send the CSRF header the server
        // requires on the cookie auth path (this route bypasses RestApiAdapter).
        headers: { "X-Bowrain-Csrf": "1" },
      });
      if (resp.ok) {
        const data = await resp.json();
        // The server returns a fully-formed, provider-appropriate end_session_url
        // (Cognito or Keycloak); redirect to it verbatim to terminate the upstream
        // SSO session. The IdP returns the browser to our origin afterward.
        if (data.end_session_url) {
          queryClient.clear();
          window.location.href = data.end_session_url;
          return;
        }
      }
    } catch {
      // Best-effort
    }
    queryClient.clear();
    setSignedOut(true);
  }, [queryClient, platform]);

  // Signing out with edits the server has not taken asks first: signing out
  // discards them.
  const { request: requestSignOut, dialog: signOutDialog } = useSignOutGuard(handleSignOut);

  const handleSelectWorkspace = useCallback(
    (selectedWs: Workspace) => {
      setLastWorkspaceSlug(selectedWs.slug);
      void navigate({
        to: "/$workspace",
        params: { workspace: selectedWs.slug },
        // The picked project belongs to the workspace left.
        search: allProjects,
      });
    },
    [navigate, setLastWorkspaceSlug],
  );

  const handleWorkspaceCreated = useCallback(
    async (createdWs: Workspace) => {
      setLastWorkspaceSlug(createdWs.slug);
      setShowCreateWs(false);
      await queryClient.refetchQueries({ queryKey: ["workspaces"] });
      void navigate({
        to: "/$workspace",
        params: { workspace: createdWs.slug },
        search: allProjects,
      });
    },
    [setLastWorkspaceSlug, navigate, queryClient],
  );

  // -----------------------------------------------------------------------
  // Render
  // -----------------------------------------------------------------------

  // After sign-out: show signed-out card or redirect to OIDC.
  if (signedOut) {
    if (serverMode === "server") {
      return (
        <>
          <div className="relative z-10 flex items-center justify-center h-screen flex-col gap-6 text-foreground">
            <Card className="min-w-[360px]">
              <CardHeader className="items-center text-center">
                <CardTitle className="text-xl font-semibold">Signed out</CardTitle>
                <p className="text-sm text-muted-foreground">
                  You have been signed out successfully.
                </p>
              </CardHeader>
              <CardContent className="flex flex-col gap-4">
                <Button
                  onClick={() => {
                    window.location.href = "/api/v1/auth/login";
                  }}
                  className="w-full"
                  size="lg"
                >
                  Sign in again
                </Button>
              </CardContent>
            </Card>
          </div>
        </>
      );
    }
    // Standalone: shouldn't happen, but reload to recover.
    window.location.href = "/";
    return null;
  }

  // The full-height pages lay out fixed panes and scroll inside them, so the
  // shell's scroll container is off for them. Any other page is a document that
  // grows past the window and needs it.
  const isSelfScrollingRoute = place === "review";

  return (
    <AuthProvider initialUser={user}>
      <WorkspaceProvider
        key={activeWorkspace.slug}
        initialWorkspace={activeWorkspace}
        initialWorkspaces={workspaces}
      >
        <StreamActionsProvider>
          <AppShell
            workspaces={workspaces}
            activeWorkspace={activeWorkspace}
            onSelectWorkspace={handleSelectWorkspace}
            onCreateWorkspace={serverMode === "server" ? () => setShowCreateWs(true) : undefined}
            place={place}
            tab={tab}
            onOpen={openPage}
            counts={{ review: queueTotal(reviewCounts) }}
            projectName={projectId ? (project?.name ?? projectId) : undefined}
            breadcrumbs={breadcrumbs}
            pickerSlot={
              <>
                <ProjectPicker projects={projects} projectId={projectId} onPick={pickProject} />
                {project && (
                  <PickedStream
                    project={project}
                    stream={stream}
                    onStreamChange={handleStreamChange}
                  />
                )}
              </>
            }
            headerSlot={
              <ConnectedTopBar
                user={user}
                onSignOut={serverMode === "server" ? requestSignOut : undefined}
                onSettings={
                  serverMode === "server"
                    ? () =>
                        void navigate({
                          to: "/$workspace/user-settings",
                          params: { workspace: ws },
                        })
                    : undefined
                }
                workspaceSlug={ws}
                onViewAllActivities={() => openPage("home", "activity")}
                onViewAllTasks={() => openPage("home", "tasks")}
                onTaskClick={(task) => {
                  const target = taskTarget(ws, task);
                  if (target) void navigate(target);
                }}
                onCompleteTask={async (taskId) => {
                  await adapter.completeTask(ws, taskId);
                  void queryClient.invalidateQueries({
                    queryKey: ["myTasks", ws],
                  });
                  void queryClient.invalidateQueries({
                    queryKey: ["tasks", ws],
                  });
                  void queryClient.invalidateQueries({
                    queryKey: ["myTaskCounts", ws],
                  });
                  void queryClient.invalidateQueries({
                    queryKey: ["taskCounts", ws],
                  });
                }}
              />
            }
            contentClassName={isSelfScrollingRoute ? "overflow-hidden" : "overflow-auto"}
          >
            <StreamProvider initialStream={stream} onStreamChange={handleStreamChange}>
              <Outlet />
            </StreamProvider>
          </AppShell>
        </StreamActionsProvider>

        {signOutDialog}
        <CreateWorkspaceDialog
          open={showCreateWs}
          onOpenChange={setShowCreateWs}
          onCreate={handleWorkspaceCreated}
        />
      </WorkspaceProvider>
    </AuthProvider>
  );
}
