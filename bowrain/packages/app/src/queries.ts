import {
  infiniteQueryOptions,
  keepPreviousData,
  queryOptions,
  type QueryClient,
} from "@tanstack/react-query";
import { t } from "@neokapi/i18n-react/runtime";
import type { ApiAdapter, ConvergenceEstimate, DocumentsRequest } from "@neokapi/ui";

export const configQueryOptions = (api: ApiAdapter) =>
  queryOptions({
    queryKey: ["config"],
    queryFn: () => api.getConfig(),
    staleTime: Infinity,
  });

/** Whether the server takes payments. While it does not, a trial has no end. */
export const paymentOpenQueryOptions = (api: ApiAdapter) =>
  queryOptions({
    queryKey: ["public-config"],
    queryFn: () => api.getPublicPlatformConfig(),
    select: (config) => config.payment_open === true,
    staleTime: 60_000,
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
 * A project: its name, languages, properties, collections, streams and sums.
 * The documents in it are read a page at a time (documentsQueryOptions).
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

/** How many documents one read of the list answers. */
const DOCUMENTS_PAGE = 50;

/**
 * The documents of a project a page at a time, with where the translations of
 * each stand. The key is outside the project's, as a run changes one block
 * after another and the list waits for the pause between them
 * (planInvalidations).
 */
export const documentsQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  stream: string,
  request: Omit<DocumentsRequest, "limit" | "offset">,
) =>
  infiniteQueryOptions({
    queryKey: ["documents", workspaceSlug, projectId, stream, request],
    queryFn: ({ pageParam }) =>
      api.readDocuments(
        workspaceSlug,
        projectId,
        { ...request, limit: DOCUMENTS_PAGE, offset: pageParam },
        stream,
      ),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => {
      const read = pages.reduce((n, p) => n + p.documents.length, 0);
      return last.documents.length > 0 && read < last.total ? read : undefined;
    },
    // The list stays on the page while a filter changes.
    placeholderData: keepPreviousData,
    staleTime: 30_000,
  });

/**
 * The last part of the key that says when a project's texts last changed, for
 * the pages that show a document (`useStreamPassages`).
 */
export const TEXTS_KEY = "texts";

/**
 * Refetches every cached read of one project after a mutation: the project's
 * own entry on every stream, the list of its documents, and the workspace's
 * project list, which Home and the project picker show.
 */
export function invalidateProjectQueries(
  queryClient: QueryClient,
  workspaceSlug: string,
  projectId: string,
): void {
  void queryClient.invalidateQueries({ queryKey: ["project", workspaceSlug, projectId] });
  void queryClient.invalidateQueries({ queryKey: ["documents", workspaceSlug, projectId] });
  void queryClient.invalidateQueries({ queryKey: ["projects", workspaceSlug] });
}

/** Refetches what follows from the languages a person reviews, once they chose others. */
export function invalidateReviewLanguages(
  queryClient: QueryClient,
  workspaceSlug: string,
  projectId: string,
): void {
  void queryClient.invalidateQueries({ queryKey: ["documents", workspaceSlug, projectId] });
  void queryClient.invalidateQueries({ queryKey: ["review-queue", workspaceSlug] });
  void queryClient.invalidateQueries({ queryKey: ["review-counts", workspaceSlug] });
}

// One run of the drafting. The key sits under the project's runs, so whatever
// refreshes them refreshes it.
export const convergenceRunQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  runId: string,
) =>
  queryOptions({
    queryKey: ["convergenceRuns", workspaceSlug, projectId, "run", runId],
    queryFn: () => api.getConvergenceRun(workspaceSlug, projectId, runId),
    staleTime: 15_000,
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

// The AI translations of a project made with an older prompt. The count reads the
// project's translations and changes with a new prompt or a decision on them,
// so a page keeps its answer.
export const olderPromptQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
) =>
  queryOptions({
    queryKey: ["olderPrompt", workspaceSlug, projectId],
    queryFn: () => api.getOlderPrompt(workspaceSlug, projectId),
    staleTime: 5 * 60_000,
  });

/** How often the estimate is read while the server counts the texts. */
const ESTIMATE_POLL_MS = 1_000;

// The provider-free pre-flight estimate for the next convergence run of one
// stream of a project (epic 019): fetched when the run-now consent dialog opens,
// for the stream the dialog starts a run of. Short staleTime so a re-open
// reflects a freshly-settled source or an added credit pack.
//
// The server returns the counts it has stored. When there are none or they are
// stale, the query starts a count, once, and then reads until it has ended.
export const convergenceEstimateQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  stream?: string,
) => {
  const queryKey = ["convergenceEstimate", workspaceSlug, projectId, stream ?? "main"];
  return queryOptions({
    queryKey,
    queryFn: async ({ client }) => {
      const before = client.getQueryState<ConvergenceEstimate>(queryKey);
      const waits =
        !!before?.data?.counting && Date.now() - before.dataUpdatedAt < 10 * ESTIMATE_POLL_MS;
      const stored = await api.estimateConvergence(workspaceSlug, projectId, stream);
      if (stored.counting || (stored.counted_at && !stored.stale)) return stored;
      if (!waits) {
        try {
          return await api.countConvergenceEstimate(workspaceSlug, projectId, stream);
        } catch (error) {
          if (!stored.counted_at) throw error;
        }
      }
      if (!stored.counted_at) throw new Error(t("The texts could not be counted"));
      return stored;
    },
    staleTime: 5_000,
    refetchInterval: ({ state }) =>
      state.data?.counting && !state.error ? ESTIMATE_POLL_MS : false,
  });
};

/** How many files of a project's first import wait until a person starts their translation. */
export const firstImportQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
) =>
  queryOptions({
    queryKey: ["first-import", workspaceSlug, projectId],
    queryFn: () => api.getFirstImport(workspaceSlug, projectId),
    staleTime: 5_000,
  });

/** What the server sells. A server without billing answers with an error, which stays. */
export const billingPlansQueryOptions = (api: ApiAdapter, workspaceSlug: string) =>
  queryOptions({
    queryKey: ["billing-plans", workspaceSlug],
    queryFn: () => api.billingGetPlans(workspaceSlug),
    staleTime: 5 * 60_000,
    retry: false,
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

/** Where AI drafting stands still, in the picked project or in every one the member may view. */
export const stoppedDraftingQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  project?: string,
  stream?: string,
) =>
  queryOptions({
    queryKey: ["stopped-drafting", workspaceSlug, project ?? "", project ? (stream ?? "") : ""],
    queryFn: () => api.listStoppedDrafting(workspaceSlug, { project, stream }),
    staleTime: 15_000,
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

/** How often the dashboard reads its counts again while checks are running. */
const CHECKS_PENDING_REFETCH_MS = 10_000;

/** Where each language of a project stands: how much is there, approved and ready to ship. */
export const translationDashboardQueryOptions = (
  api: ApiAdapter,
  workspaceSlug: string,
  projectId: string,
  stream?: string,
) =>
  queryOptions({
    queryKey: ["translationDashboard", workspaceSlug, projectId, stream ?? "main"],
    // The answer also lists documents, which no reader of this shows.
    queryFn: () => api.getTranslationDashboard(workspaceSlug, projectId, stream, { itemLimit: 1 }),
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
