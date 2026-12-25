// Change-set hooks for the context graph (AD-021): the draft → in_review →
// approved → merged lifecycle, its ordered ops, reviews, and what a change-set
// does to stored content.
import { useQuery, useMutation, useQueryClient } from "@tanstack/react-query";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";
import { invalidateConceptAggregates } from "./useConceptsApi";
import type {
  ChangeSetStatus,
  CreateChangeSetRequest,
  AddChangeSetOpRequest,
  ReviewRequest,
} from "../types/brand-graph";

function useWs() {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  return { api, ws };
}

// ── List + single change-set ────────────────────────────────────────────────

export function useChangesets(status?: ChangeSetStatus) {
  const { api, ws } = useWs();
  return useQuery({
    queryKey: ["changesets", ws, status ?? "all"],
    queryFn: () => api.listChangesets(ws, status),
    enabled: !!ws,
    staleTime: 10_000,
  });
}

export function useChangeset(changesetId: string) {
  const { api, ws } = useWs();
  return useQuery({
    queryKey: ["changeset", ws, changesetId],
    queryFn: () => api.getChangeset(ws, changesetId),
    enabled: !!ws && !!changesetId,
    staleTime: 5_000,
  });
}

/** Reads again what a merged change-set wrote: the terms, the graph and the voices. */
function invalidateMerged(qc: ReturnType<typeof useQueryClient>, ws: string) {
  invalidateConceptAggregates(qc, ws);
  for (const read of ["concept", "concept-story", "graph", "voice-profiles"]) {
    void qc.invalidateQueries({ queryKey: [read, ws] });
  }
}

/** A change to put before a reviewer: the change-set's name and the op it holds. */
export interface ChangeProposal extends CreateChangeSetRequest {
  op: AddChangeSetOpRequest;
}

/**
 * Open a change-set holding one op and submit it for review. Where nobody else
 * may approve what the owner of the workspace sends, it comes back merged. When a
 * step fails, the draft is abandoned, so no half-made change waits in the list.
 */
export function useProposeChange() {
  const { api, ws } = useWs();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async ({ op, ...request }: ChangeProposal) => {
      const draft = await api.createChangeset(ws, request);
      try {
        await api.appendChangesetOp(ws, draft.id, op);
        return await api.submitChangeset(ws, draft.id);
      } catch (error) {
        await api.abandonChangeset(ws, draft.id).catch(() => undefined);
        throw error;
      }
    },
    onSuccess: ({ status }) => {
      if (status === "merged") invalidateMerged(qc, ws);
    },
    onSettled: () => {
      void qc.invalidateQueries({ queryKey: ["changesets", ws] });
    },
  });
}

// ── Ops ──────────────────────────────────────────────────────────────────────

function invalidateAfterOpEdit(
  qc: ReturnType<typeof useQueryClient>,
  ws: string,
  changesetId: string,
) {
  void qc.invalidateQueries({ queryKey: ["changeset", ws, changesetId] });
}

export function useRemoveChangesetOp(changesetId: string) {
  const { api, ws } = useWs();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (seq: number) => api.removeChangesetOp(ws, changesetId, seq),
    onSuccess: () => invalidateAfterOpEdit(qc, ws, changesetId),
  });
}

// ── Lifecycle ────────────────────────────────────────────────────────────────

function invalidateLifecycle(
  qc: ReturnType<typeof useQueryClient>,
  ws: string,
  changesetId: string,
) {
  void qc.invalidateQueries({ queryKey: ["changeset", ws, changesetId] });
  void qc.invalidateQueries({ queryKey: ["changesets", ws] });
}

export function useSubmitChangeset(changesetId: string) {
  const { api, ws } = useWs();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.submitChangeset(ws, changesetId),
    onSuccess: ({ status }) => {
      if (status === "merged") invalidateMerged(qc, ws);
    },
    // A change that could not be merged at once is open for its next step.
    onSettled: () => invalidateLifecycle(qc, ws, changesetId),
  });
}

export function useApproveChangeset(changesetId: string) {
  const { api, ws } = useWs();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (req?: ReviewRequest) => api.approveChangeset(ws, changesetId, req),
    onSuccess: () => invalidateLifecycle(qc, ws, changesetId),
    // An approval is refused when the change says something else by now.
    onError: () => invalidateLifecycle(qc, ws, changesetId),
  });
}

export function useRejectChangeset(changesetId: string) {
  const { api, ws } = useWs();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (req?: ReviewRequest) => api.rejectChangeset(ws, changesetId, req),
    onSuccess: () => invalidateLifecycle(qc, ws, changesetId),
  });
}

export function useMergeChangeset(changesetId: string) {
  const { api, ws } = useWs();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.mergeChangeset(ws, changesetId),
    onSuccess: () => {
      invalidateLifecycle(qc, ws, changesetId);
      invalidateMerged(qc, ws);
    },
    // A refused merge can send the change back for approval.
    onError: () => invalidateLifecycle(qc, ws, changesetId),
  });
}

export function useAbandonChangeset(changesetId: string) {
  const { api, ws } = useWs();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: () => api.abandonChangeset(ws, changesetId),
    onSuccess: () => invalidateLifecycle(qc, ws, changesetId),
  });
}

// ── Impact ───────────────────────────────────────────────────────────────────

/**
 * Look up what a change-set affects now. A submitted one carries the totals and
 * the first places as they were then (`impact_summary`, `affected`); this walk
 * reads the workspace again.
 */
export function useMeasureChangesetBlastRadius(changesetId: string) {
  const { api, ws } = useWs();
  return useMutation({
    mutationFn: () => api.refreshChangesetBlastRadius(ws, changesetId),
  });
}
