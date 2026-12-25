// The workspace's key for the project of a tab, which the operation log names a
// project by. The digest's first read carries it, and this shares that read.

import { useQuery } from "@tanstack/react-query";
import { api } from "./useApi";
import { qk } from "../lib/queryKeys";

/** `enabled` false reads nothing. */
export function useProjectKey(tabID: string, enabled = true) {
  const digest = useQuery({
    queryKey: qk.projectContextDigest(tabID, ""),
    queryFn: () => api.projectContextDigest(tabID, ""),
    enabled,
  });
  return { key: digest.data?.project, isPending: digest.isPending, error: digest.error };
}
