// A project's pinned collections over the workspace API: one query, and the
// changes that write through the project's log. Each change answers with the
// collection as the log folds it afterwards, which replaces the cached copy, so
// the navigation count and every Pin button agree without a refetch.
import { useCallback, useMemo } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { PinnedCollection, PinnedItemInput } from "@neokapi/context-explorer";
import { useApi } from "../context/ApiContext";
import { useWorkspace } from "../context/WorkspaceContext";

/** The query key of a project's pinned collections. */
export function pinnedKey(workspace: string, projectId: string | undefined) {
  return ["pinned", workspace, projectId ?? ""] as const;
}

export interface PinnedApi {
  /** The collections, oldest first; undefined while they load or when the server has none. */
  collections: PinnedCollection[] | undefined;
  /** True when the server answers pinned collections. */
  available: boolean;
  isLoading: boolean;
  error: Error | null;
  create: (name: string, items?: PinnedItemInput[]) => Promise<PinnedCollection>;
  rename: (id: string, name: string, description?: string) => Promise<PinnedCollection>;
  remove: (id: string) => Promise<void>;
  pin: (id: string, items: PinnedItemInput[]) => Promise<PinnedCollection>;
  unpin: (id: string, refs: string[]) => Promise<PinnedCollection>;
}

export function usePinned(projectId: string | undefined): PinnedApi {
  const api = useApi();
  const queryClient = useQueryClient();
  const { activeWorkspace } = useWorkspace();
  const ws = activeWorkspace?.slug ?? "";
  const available = !!api.listPinned;

  const query = useQuery({
    queryKey: pinnedKey(ws, projectId),
    queryFn: () => api.listPinned!(ws, projectId!),
    enabled: !!ws && !!projectId && available,
    staleTime: 30_000,
  });

  const put = useCallback(
    (collection: PinnedCollection) => {
      queryClient.setQueryData<PinnedCollection[]>(pinnedKey(ws, projectId), (prev) => {
        const list = prev ?? [];
        const at = list.findIndex((c) => c.id === collection.id);
        if (at < 0) return [...list, collection];
        const next = list.slice();
        next[at] = collection;
        return next;
      });
      return collection;
    },
    [queryClient, ws, projectId],
  );

  return useMemo<PinnedApi>(() => {
    const need = () => {
      if (!ws || !projectId) throw new Error("Choose a project to pin into.");
    };
    return {
      collections: query.data,
      available,
      isLoading: query.isLoading,
      error: query.error,
      create: async (name, items) => {
        need();
        return put(await api.createPinned!(ws, projectId!, { name, items }));
      },
      rename: async (id, name, description) => {
        need();
        return put(await api.renamePinned!(ws, projectId!, id, { name, description }));
      },
      remove: async (id) => {
        need();
        await api.deletePinned!(ws, projectId!, id);
        queryClient.setQueryData<PinnedCollection[]>(pinnedKey(ws, projectId), (prev) =>
          (prev ?? []).filter((c) => c.id !== id),
        );
      },
      pin: async (id, items) => {
        need();
        return put(await api.pinItems!(ws, projectId!, id, items));
      },
      unpin: async (id, refs) => {
        need();
        return put(await api.unpinItems!(ws, projectId!, id, refs));
      },
    };
  }, [api, ws, projectId, query.data, query.isLoading, query.error, available, put, queryClient]);
}
