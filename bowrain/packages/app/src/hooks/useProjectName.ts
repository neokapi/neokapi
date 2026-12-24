import { useCallback } from "react";
import { useQuery } from "@tanstack/react-query";
import { useApi } from "@neokapi/ui";
import { projectsQueryOptions } from "../queries";

/** Names a workspace's projects by id, from the list the project picker reads. */
export function useProjectName(workspaceSlug: string): (projectId: string) => string | undefined {
  const api = useApi();
  const { data: projects } = useQuery({
    ...projectsQueryOptions(api, workspaceSlug),
    enabled: !!workspaceSlug,
  });
  return useCallback((id: string) => projects?.find((p) => p.id === id)?.name, [projects]);
}
