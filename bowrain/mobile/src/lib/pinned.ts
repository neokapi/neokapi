// Pinned collections: named sets of context nodes the project's team keeps
// at hand (GET and POST /:ws/:id/context/pinned). Every collection is shared
// with the team; the server decides who may rename or delete one and answers
// a refusal with 403. Each change answers with the collection as the server
// folds it, which replaces the cached list entry.
import type { PinnedCollection, ProjectScope, RelationSubject } from "@neokapi/bowrain-client";
import { collectionsHolding as holding } from "@neokapi/context-explorer/pinned.ts";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { useAuth } from "./auth";
import { refString } from "./explore";

/** The query key of a project's pinned collections. */
export function pinnedKey(s: ProjectScope) {
  return ["pinned", s.workspace, s.project] as const;
}

/** The project's pinned collections. */
export function usePinned(scope: ProjectScope, enabled = true) {
  const { client } = useAuth();
  return useQuery({
    queryKey: pinnedKey(scope),
    queryFn: ({ signal }) => client.with({ signal }).pinnedCollections(scope),
    enabled: enabled && scope.workspace !== "" && scope.project !== "",
  });
}

/** Replaces one collection in the cached list, or adds it. */
function putCollection(list: PinnedCollection[] | undefined, col: PinnedCollection) {
  const rest = (list ?? []).filter((c) => c.id !== col.id);
  return [...rest, col];
}

/** The changes a person makes to the project's collections. */
export function usePinnedChanges(scope: ProjectScope) {
  const { client } = useAuth();
  const qc = useQueryClient();
  const key = pinnedKey(scope);
  const put = (col: PinnedCollection) =>
    qc.setQueryData<PinnedCollection[]>(key, (list) => putCollection(list, col));
  const settle = () => qc.invalidateQueries({ queryKey: key });
  return {
    create: useMutation({
      mutationFn: (v: { name: string; refs?: RelationSubject[] }) =>
        client.createPinned(scope, {
          name: v.name,
          items: (v.refs ?? []).map((r) => ({ ref: refString(r) })),
        }),
      onSuccess: put,
      onSettled: settle,
    }),
    rename: useMutation({
      mutationFn: (v: { id: string; name: string }) =>
        client.renamePinned(scope, v.id, { name: v.name }),
      onSuccess: put,
      onSettled: settle,
    }),
    remove: useMutation({
      mutationFn: (id: string) => client.deletePinned(scope, id),
      onSuccess: (_d, id) =>
        qc.setQueryData<PinnedCollection[]>(key, (list) => (list ?? []).filter((c) => c.id !== id)),
      onSettled: settle,
    }),
    pin: useMutation({
      mutationFn: (v: { id: string; ref: RelationSubject }) =>
        client.pin(scope, v.id, [{ ref: refString(v.ref) }]),
      onSuccess: put,
      onSettled: settle,
    }),
    unpin: useMutation({
      mutationFn: (v: { id: string; ref: RelationSubject }) =>
        client.unpin(scope, v.id, [refString(v.ref)]),
      onSuccess: put,
      onSettled: settle,
    }),
  };
}

/** The collections a node is pinned in, by the shared model's reading. */
export function collectionsHolding(
  list: readonly PinnedCollection[] | undefined,
  ref: RelationSubject,
): PinnedCollection[] {
  return holding(list ?? [], ref);
}
