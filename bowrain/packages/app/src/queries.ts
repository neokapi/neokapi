import { queryOptions, type QueryClient } from "@tanstack/react-query";
import type { ApiAdapter, TranslationDashboardItemOpts } from "@neokapi/ui";

export const configQueryOptions = (api: ApiAdapter) =>
  queryOptions({
    queryKey: ["config"],
    queryFn: () => api.getConfig(),
    staleTime: Infinity,
  });

export const currentUserQueryOptions = (api: ApiAdapter) =>
  queryOptions({
    queryKey: ["currentUser"],
    queryFn: () => api.getCurrentUser(),
    staleTime: 60_000,
  });

export const workspacesQueryOptions = (api: ApiAdapter) =>
  queryOptions({
    queryKey: ["workspaces"],
    queryFn: () => api.listWorkspaces(),
    staleTime: 30_000,
  });

export const projectsQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["projects", workspaceSlug],
    queryFn: () => api.listProjects(workspaceSlug),
    staleTime: 30_000,
  });

export const archivedProjectsQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["archived-projects", workspaceSlug],
    queryFn: () => api.listArchivedProjects(workspaceSlug),
    staleTime: 10_000,
  });

export const voiceProfilesQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["voice-profiles", workspaceSlug],
    queryFn: () => api.listVoiceProfiles(workspaceSlug),
    staleTime: 30_000,
  });

/**
 * The project as every surface but the source view reads it: name, locales,
 * properties, collections, streams and aggregates, with no embedded item array.
 *
 * The server builds that array with a block read per item, so on a project of
 * any size it dominated the load of every project route — including the ones
 * that only wanted the project's name. The item list itself belongs to the
 * overview's drill-down, which reads it paged and sorted from the dashboard
 * endpoint.
 *
 * The key is the plain project key because this is the shape the app reads
 * everywhere: the workspace layout resolves the sidebar's project from it, and
 * {@link projectDetailQueryOptions} takes a key of its own so the two never
 * overwrite each other.
 */
export const projectQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  stream?: string,
) =>
  queryOptions({
    queryKey: ["project", workspaceSlug, projectId, stream ?? "main"],
    queryFn: () => api.getProject(workspaceSlug, projectId, stream, { view: "summary" }),
    staleTime: 30_000,
  });

/**
 * The project with its items embedded — what the source view renders. Only that
 * surface asks for it; a mutation invalidating the `["project", ws, id]` prefix
 * refreshes this and the summary above together.
 */
export const projectDetailQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  stream?: string,
) =>
  queryOptions({
    queryKey: ["project", workspaceSlug, projectId, stream ?? "main", "full"],
    queryFn: () => api.getProject(workspaceSlug, projectId, stream, { view: "full" }),
    staleTime: 30_000,
  });

/**
 * The last part of the key that says when a project's texts last changed, for
 * the pages that show a document (`useStreamPassages`).
 */
export const TEXTS_KEY = "texts";

/**
 * Refetches every cached read of one project after a mutation: the project's
 * own entries (summary and full detail, every stream) and the workspace's
 * project list. The list carries each project's `item_count` and `word_count`,
 * which the workspace home cards and its Files stat render, so an upload or a
 * removed file that refreshed only the project's entry left the cards on their
 * previous counts until the list's stale time ran out.
 */
export function invalidateProjectQueries(
  queryClient: QueryClient,
  workspaceSlug: string,
  projectId: string,
): void {
  void queryClient.invalidateQueries({ queryKey: ["project", workspaceSlug, projectId] });
  void queryClient.invalidateQueries({ queryKey: ["projects", workspaceSlug] });
}

export const activitiesQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["activities", workspaceSlug],
    queryFn: () => api.listActivities(workspaceSlug, { limit: 20 }),
    staleTime: 30_000,
    refetchInterval: 60_000,
  });

export const convergenceRunsQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
) =>
  queryOptions({
    queryKey: ["convergenceRuns", workspaceSlug, projectId],
    queryFn: () => api.listConvergenceRuns(workspaceSlug, projectId, 20),
    staleTime: 15_000,
    refetchInterval: 30_000,
  });

// One stream's state and its recent views. The key sits under the project's
// run list, so whatever refreshes the runs refreshes the stream. Null from a
// server that predates stream state.
export const convergenceStreamQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  stream: string | undefined,
) =>
  queryOptions({
    queryKey: ["convergenceRuns", workspaceSlug, projectId, "stream", stream ?? "main"],
    queryFn: () => api.getConvergenceStream(workspaceSlug, projectId, stream ?? "main"),
    staleTime: 15_000,
    refetchInterval: 30_000,
  });

// The provider-free pre-flight estimate for the next convergence run of one
// stream of a project (epic 019): fetched when the run-now consent dialog opens,
// for the stream the dialog starts a run of. Short staleTime so a re-open
// reflects a freshly-settled source or an added credit pack.
export const convergenceEstimateQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  stream?: string,
) =>
  queryOptions({
    queryKey: ["convergenceEstimate", workspaceSlug, projectId, stream ?? "main"],
    queryFn: () => api.estimateConvergence(workspaceSlug, projectId, stream),
    staleTime: 5_000,
  });

/**
 * The task types that count as "review work for you". It travels to the server
 * as `?types=` — matched exactly, one IN-list — so the dashboard's count and
 * the review inbox's list are the same query, and a task counted on one
 * surface is always visible on the other.
 */
export const REVIEW_TASK_TYPES: readonly string[] = ["review", "review_terms", "source_review"];

export const myTasksQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["myTasks", workspaceSlug],
    queryFn: () => api.listMyTasks(workspaceSlug, { status: "open" }),
    staleTime: 30_000,
    refetchInterval: 60_000,
  });

/**
 * The caller's notifications and how many are unread. The server keeps one list
 * per person, over every workspace they are in.
 */
export const notificationsQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["notifications", workspaceSlug],
    queryFn: () => api.listNotifications(workspaceSlug),
    staleTime: 30_000,
    refetchInterval: 60_000,
  });

/**
 * The caller's open tasks counted over the whole set. The top bar's badge
 * reads `total` from this rather than the length of the page it happens to
 * show.
 */
export const myTaskCountsQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["myTaskCounts", workspaceSlug],
    queryFn: () => api.getTaskCounts(workspaceSlug, { assignee_id: "me", status: "open" }),
    staleTime: 30_000,
    refetchInterval: 60_000,
  });

/** The board's column totals: tasks by status, in one project or in all of them. */
export const taskCountsQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId?: string,
) =>
  queryOptions({
    queryKey: ["taskCounts", workspaceSlug, projectId ?? ""],
    queryFn: () => api.getTaskCounts(workspaceSlug, { project_id: projectId }),
    staleTime: 30_000,
  });

/** The caller's open review tasks, narrowed to {@link REVIEW_TASK_TYPES} server-side. */
export const myReviewTasksQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["myTasks", workspaceSlug, "review"],
    queryFn: () =>
      api.listMyTasks(workspaceSlug, { status: "open", types: [...REVIEW_TASK_TYPES] }),
    staleTime: 30_000,
    refetchInterval: 60_000,
  });

/** The same review-task filter's total, for the dashboard's loop-status card. */
export const myReviewTaskCountsQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["myTaskCounts", workspaceSlug, "review"],
    queryFn: () =>
      api.getTaskCounts(workspaceSlug, {
        assignee_id: "me",
        status: "open",
        types: [...REVIEW_TASK_TYPES],
      }),
    staleTime: 30_000,
    refetchInterval: 60_000,
  });

/** What waits for the reader in the workspace, by kind. The rail shows the total. */
export const reviewCountsQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  /** The picked project. Without one, every project the member may view. */
  project?: string,
  stream?: string,
) =>
  queryOptions({
    queryKey: ["review-counts", workspaceSlug, project ?? "", project ? (stream ?? "") : ""],
    queryFn: async () =>
      (
        await api.getReviewQueue(workspaceSlug, {
          project,
          stream: project ? stream : undefined,
          limit: 0,
        })
      ).counts,
    staleTime: 30_000,
    refetchInterval: 60_000,
  });

/** How many translations of a document wait for the reader, by language. */
export const documentWaitingQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  { project, stream, document }: { project: string; stream: string; document: string },
) =>
  queryOptions({
    // Under the project, so that a change of its content counts again.
    queryKey: ["project", workspaceSlug, project, stream, "waiting", document],
    queryFn: async () => {
      const { counts } = await api.getReviewQueue(workspaceSlug, {
        project,
        stream,
        document,
        limit: 0,
      });
      return new Map(counts?.languages.map(({ locale, waiting }) => [locale, waiting]));
    },
    staleTime: 30_000,
  });

/** Page size for the dashboard's per-file table (server-sorted, lazy-loaded). */
export const DASHBOARD_ITEM_PAGE_SIZE = 100;

/**
 * Default item paging for the dashboard query: first page, name ascending.
 * The route loader primes the cache with exactly these options so the
 * component's initial render is a cache hit.
 */
export const defaultDashboardItemOpts: TranslationDashboardItemOpts = {
  itemLimit: DASHBOARD_ITEM_PAGE_SIZE,
  itemSort: "name",
  itemDir: "asc",
};

/** How often the dashboard reads its counts again while checks are running. */
const CHECKS_PENDING_REFETCH_MS = 10_000;

export const translationDashboardQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  stream?: string,
  itemOpts: TranslationDashboardItemOpts = defaultDashboardItemOpts,
) =>
  queryOptions({
    queryKey: [
      "translationDashboard",
      workspaceSlug,
      projectId,
      stream ?? "main",
      itemOpts.itemCollection ?? "",
      itemOpts.itemUngrouped ?? false,
      itemOpts.itemLimit ?? 0,
      itemOpts.itemOffset ?? 0,
      itemOpts.itemSort ?? "name",
      itemOpts.itemDir ?? "asc",
    ],
    queryFn: () => api.getTranslationDashboard(workspaceSlug, projectId, stream, itemOpts),
    staleTime: 30_000,
    // Freshness is SSE-driven: useWorkspaceEvents invalidates the
    // ["translationDashboard", ws, id] prefix (debounced) on block/item/
    // stream/flow/connector change events. The long interval is only a
    // safety net for missed frames (dropped SSE connection). While the server
    // is still checking translations the counts move without an event, so the
    // page reads them again until none waits.
    refetchInterval: (query) =>
      query.state.data?.locale_stats.some((l) => (l.check_pending_blocks ?? 0) > 0)
        ? CHECKS_PENDING_REFETCH_MS
        : 300_000,
  });

// Measured steerability: the project's per-locale model sweep measurements
// plus the instance gate. Refreshed on demand from the settings panel (no
// polling — a sweep lands on the next visit or explicit refetch).
export const modelRecommendationsQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
) =>
  queryOptions({
    queryKey: ["modelRecommendations", workspaceSlug, projectId],
    queryFn: () => api.getModelRecommendations(workspaceSlug, projectId),
    staleTime: 30_000,
  });
