import { useQuery } from "@tanstack/react-query";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";

/**
 * What the caller may do in the workspace. A page that has not read it yet, or
 * could not, says nothing about it: the server judges every write.
 */
export function useWorkspacePermissions() {
  const api = useApi();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";

  return useQuery({
    queryKey: ["caller-permissions", ws],
    queryFn: () => api.getWorkspacePermissions(ws),
    enabled: !!ws,
    staleTime: 60_000,
  });
}
