import { useQuery } from "@tanstack/react-query";
import { qk } from "../lib/queryKeys";
import type { ProjectHandles } from "../types/api";
import { api } from "./useApi";
import { useInvalidateOnEvent } from "./useInvalidateOnEvent";

/**
 * The terms store and the content memory of an open project, each empty while
 * the project has none.
 *
 * A project gets its first entry while its tab is open: a person keeps a
 * suggestion, or kapi writes one. A store that was missing is therefore asked
 * for again when a page that needs it opens, and when the workspace changes.
 *
 * `loading` is true until the first answer, when it is not known yet whether the
 * project has a store.
 */
export function useProjectHandles(
  tabID: string | undefined,
  enabled = true,
): Partial<ProjectHandles> & { loading: boolean } {
  const key = qk.projectHandles(tabID ?? "");
  const { data, isLoading } = useQuery({
    queryKey: key,
    queryFn: () => api.getProjectHandles(tabID!),
    enabled: enabled && !!tabID,
    staleTime: ({ state: { data: found } }) =>
      found?.termsHandle && found.memoryHandle ? 30_000 : 0,
  });
  useInvalidateOnEvent("workspace:changed", [key]);
  return { ...(tabID ? data : undefined), loading: isLoading };
}
