import { useMutation, useQueryClient } from "@tanstack/react-query";
import type { QueueEntry } from "@neokapi/project-screens";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";
import { ApiError } from "../errors/ApiError";
import type { ConflictAnswer } from "../types/api";

/**
 * What a refused answer says about the conflict: the entry as it reads now,
 * where a text changed since it was read, or that it is settled. Undefined for
 * every other refusal.
 */
export function conflictRefusal(error: unknown): { now: QueueEntry } | { ended: true } | undefined {
  if (!(error instanceof ApiError)) return undefined;
  const code = error.details?.code;
  if (error.status === 404 && code === "conflict_ended") return { ended: true };
  if (error.status === 409 && code === "stale" && error.details?.entry) {
    return { now: error.details.entry as QueueEntry };
  }
  return undefined;
}

/** Settles a conflict of the project. */
export function useDecideConflict(projectId: string) {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (v: { conflictId: string; answer: ConflictAnswer }) =>
      api.decideConflict(ws, projectId, v.conflictId, v.answer),
    onSuccess: () => {
      // The answer can write the source, which settles what was proposed about
      // it and changes the translations of it.
      void qc.invalidateQueries({ queryKey: ["source-proposals", ws, projectId] });
      void qc.invalidateQueries({ queryKey: ["review-translation"] });
    },
    onError: (error) => {
      // The queue lists the conflict as it was.
      if (conflictRefusal(error)) void qc.invalidateQueries({ queryKey: ["review-queue", ws] });
    },
  });
}
