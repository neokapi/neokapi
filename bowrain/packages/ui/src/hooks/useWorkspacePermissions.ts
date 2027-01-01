import { useCallback } from "react";
import { queryOptions, useQuery, useQueryClient } from "@tanstack/react-query";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";
import type { ApiAdapter } from "../api/adapter";

/** What the caller may do in the workspace `ws`. */
export const workspacePermissionsQueryOptions = (api: ApiAdapter, ws: string) =>
  queryOptions({
    queryKey: ["caller-permissions", ws],
    queryFn: () => api.getWorkspacePermissions(ws),
    enabled: !!ws,
    staleTime: 60_000,
  });

/**
 * What the caller may do in the workspace. A page that has not read it yet, or
 * could not, says nothing about it: the server judges every write.
 */
export function useWorkspacePermissions() {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  return useQuery(workspacePermissionsQueryOptions(api, activeWorkspace?.slug ?? ""));
}

/** Reads what the caller may do again, after a change of a role, a team or a rule. */
export function usePermissionsChanged(workspace: string): () => Promise<void> {
  const queryClient = useQueryClient();
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: ["caller-permissions", workspace] }),
    [queryClient, workspace],
  );
}
