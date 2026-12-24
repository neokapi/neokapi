// The project in one read: its counts, what waits, its files. Home and
// Content → Documents draw from it, and share the answer.
//
// The backend answers from what it already holds. It is read again when the
// store sync finishes, when the files change and when the context changes.

import { useEffect, useRef } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { api } from "./useApi";
import { qk } from "../lib/queryKeys";
import { useInvalidateOnEvent } from "./useInvalidateOnEvent";
import { useStoreSyncState } from "./useProjectStoreSync";
import type { OverviewSummary } from "../types/api";

export interface OverviewSummaryRead {
  summary: OverviewSummary | null;
  error: unknown;
  /** The block cache is being brought up to date with the files. */
  syncing: boolean;
}

/**
 * `given` is a summary already read, for Storybook and tests. `enabled` false
 * reads nothing, for a page that only sometimes asks.
 */
export function useOverviewSummary(
  tabID: string,
  given?: OverviewSummary,
  enabled = true,
): OverviewSummaryRead {
  const qc = useQueryClient();
  const key = qk.overviewSummary(tabID);
  const query = useQuery({
    queryKey: key,
    queryFn: () => api.overviewSummary(tabID),
    enabled: enabled && !given,
    placeholderData: (previous) => previous,
  });
  useInvalidateOnEvent(["project:extracted", "project-files-changed", "workspace:changed"], [key]);

  // The store sync records when it found the cache current, so the summary is
  // read again each time one settles.
  const { syncing } = useStoreSyncState(tabID);
  const wasSyncing = useRef(syncing);
  useEffect(() => {
    if (wasSyncing.current && !syncing) void qc.invalidateQueries({ queryKey: key });
    wasSyncing.current = syncing;
  }, [syncing, qc, key]);

  return { summary: given ?? query.data ?? null, error: query.error, syncing };
}
