// Explore: the queries behind the project map and the pages of things, and
// the routes that open a node. The answers are the server's navigation routes
// (GET /:ws/:id/context/*); the shared model in @neokapi/context-explorer
// reads them (a tile's state, the trail above a node, a shelf's bars), so the
// app and Bowrain web draw the same answer the same way.
import type {
  MapSummary,
  MapTile,
  NavItem,
  ProjectScope,
  RelationSubject,
  SimilarMode,
} from "@neokapi/bowrain-client";
import { parseRef, refString, tileTone } from "@neokapi/context-explorer/explore/model.ts";
import { keepPreviousData, useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { router } from "expo-router";

import { useAuth } from "./auth";
import { rememberOpened } from "./lastOpened";
import { filterKey, PROBE_AXIS, readMap, type SliceFilter } from "./slice";

export { parseRef, refString };

/** The query keys Explore's answers are cached under. */
export const exploreKeys = {
  map: (s: ProjectScope, point?: string, by?: string) =>
    ["explore-map", s.workspace, s.project, point ?? null, by ?? null] as const,
  /** A slice: the axis grouped by ("" before the answer names one) and the filters. */
  slice: (s: ProjectScope, groupBy: string, where: string) =>
    ["explore-map", s.workspace, s.project, "slice", groupBy, where] as const,
  node: (s: ProjectScope, ref: string) => ["explore-node", s.workspace, s.project, ref] as const,
  shelf: (s: ProjectScope, ref: string, relation: string) =>
    ["explore-shelf", s.workspace, s.project, ref, relation] as const,
  similar: (s: ProjectScope, block: string, mode: SimilarMode) =>
    ["explore-similar", s.workspace, s.project, block, mode] as const,
  uses: (s: ProjectScope, concept: string) =>
    ["explore-uses", s.workspace, s.project, concept] as const,
  search: (s: ProjectScope, q: string) => ["explore-search", s.workspace, s.project, q] as const,
  explain: (s: ProjectScope, block: string) =>
    ["explore-explain", s.workspace, s.project, block] as const,
  decision: (s: ProjectScope, id: string) =>
    ["explore-decision", s.workspace, s.project, id] as const,
};

/** The project map, or one point laid out by file. */
export function useExploreMap(scope: ProjectScope, point?: string) {
  const { client } = useAuth();
  const by = point !== undefined ? ("document" as const) : undefined;
  return useQuery({
    queryKey: exploreKeys.map(scope, point, by),
    queryFn: ({ signal }) => client.with({ signal }).contextMap(scope, { point, by }),
  });
}

/**
 * The project map grouped by one axis within the filters. Without a chosen
 * axis it asks by collection, which every project has, and the answer names
 * the axes to choose from. The previous slice stays on screen while the next
 * loads. `select` reads the cached answer defensively, because the persisted
 * cache can hold a shape an earlier version of the app wrote.
 */
export function useExploreSlice(
  scope: ProjectScope,
  groupBy: string | undefined,
  filters: readonly SliceFilter[],
) {
  const { client } = useAuth();
  const where = filters.map(({ axis, value }) => ({ axis, value }));
  return useQuery({
    queryKey: exploreKeys.slice(scope, groupBy ?? "", filterKey(where)),
    queryFn: ({ signal }) =>
      client.with({ signal }).contextMap(scope, { groupBy: groupBy ?? PROBE_AXIS, where }),
    select: readMap,
    placeholderData: keepPreviousData,
  });
}

/** A node and its shelves. */
export function useNode(scope: ProjectScope, ref: string) {
  const { client } = useAuth();
  return useQuery({
    queryKey: exploreKeys.node(scope, ref),
    queryFn: ({ signal }) => client.with({ signal }).contextNeighbours(scope, ref),
    enabled: ref !== "",
  });
}

/**
 * The pages of one shelf after the first, which the node's answer carries.
 * The first page comes from the node; this reads from its end.
 */
export function useShelfPages(
  scope: ProjectScope,
  ref: string,
  relation: string,
  first: number,
  total: number,
) {
  const { client } = useAuth();
  return useInfiniteQuery({
    queryKey: exploreKeys.shelf(scope, ref, relation),
    queryFn: ({ pageParam, signal }) =>
      client.with({ signal }).contextShelf(scope, ref, relation, pageParam),
    initialPageParam: first,
    getNextPageParam: (last, all) => {
      const seen = first + all.reduce((n, p) => n + p.items.length, 0);
      return last.items.length > 0 && seen < total ? seen : undefined;
    },
    enabled: false,
  });
}

/**
 * A node's own answer and nothing else: what it is called, where it sits. A
 * list whose items name a node without its text (a pinned item, what a push
 * touched) reads it per row. Asking for a relation no node has returns the
 * node with no shelves.
 */
export function subjectQuery(
  client: ReturnType<typeof useAuth>["client"],
  scope: ProjectScope,
  ref: RelationSubject,
) {
  return {
    queryKey: ["explore-subject", scope.workspace, scope.project, refString(ref)] as const,
    queryFn: ({ signal }: { signal: AbortSignal }) =>
      client.with({ signal }).contextNeighbours(scope, refString(ref), { relation: "subject" }),
    staleTime: 5 * 60 * 1000,
  };
}

/** A node's own answer, for a row that names it without its text. */
export function useSubject(scope: ProjectScope, ref: RelationSubject, enabled = true) {
  const { client } = useAuth();
  return useQuery({ ...subjectQuery(client, scope, ref), enabled });
}

/** The blocks like a block, one way of being alike at a time. */
export function useSimilar(scope: ProjectScope, block: string, mode: SimilarMode) {
  const { client } = useAuth();
  return useQuery({
    queryKey: exploreKeys.similar(scope, block, mode),
    queryFn: ({ signal }) => client.with({ signal }).contextSimilar(scope, block, mode),
    enabled: block !== "",
  });
}

/** How governance resolved for a block. */
export function useExplain(scope: ProjectScope, block: string) {
  const { client } = useAuth();
  return useQuery({
    queryKey: exploreKeys.explain(scope, block),
    queryFn: ({ signal }) => client.with({ signal }).contextExplain(scope, { block }),
    enabled: block !== "",
  });
}

/** How governance resolved for a block by its content key, or for a file. */
export function useExplainOf(scope: ProjectScope, subject: { block: string } | { path: string }) {
  const { client } = useAuth();
  const key = "block" in subject ? subject.block : `path:${subject.path}`;
  return useQuery({
    queryKey: exploreKeys.explain(scope, key),
    queryFn: ({ signal }) => client.with({ signal }).contextExplain(scope, subject),
    enabled: "block" in subject ? subject.block !== "" : subject.path !== "",
  });
}

/** Opens the "Why this?" sheet for a block by its content key, or for a file. */
export function openWhy(
  ws: string,
  project: string,
  subject: { block: string } | { path: string },
) {
  router.push({ pathname: "/[ws]/[project]/why", params: { ws, project, ...subject } });
}

/** A concept's recorded uses in the project. */
export function useConceptUses(scope: ProjectScope, concept: string) {
  const { client } = useAuth();
  return useQuery({
    queryKey: exploreKeys.uses(scope, concept),
    queryFn: ({ signal }) =>
      client.with({ signal }).conceptUses(scope.workspace, scope.project, concept),
    enabled: concept !== "",
  });
}

/** Terms whose wording matches a search. */
export function useTermSearch(scope: ProjectScope, q: string) {
  const { client } = useAuth();
  const query = q.trim();
  return useQuery({
    queryKey: exploreKeys.search(scope, query),
    queryFn: ({ signal }) =>
      client.with({ signal }).searchConcepts(scope.workspace, scope.project, query),
    enabled: query.length >= 2,
    staleTime: 60 * 1000,
  });
}

/** The tile states that ask for a look, most pressing first. */
const LOOK_ORDER = ["over_limit", "stale", "awaiting_review"] as const;

/**
 * The tiles the "Needs a look" shelf lists: every tile the server counts
 * anything over a limit, stale or awaiting review on, most pressing state
 * first and then by how many blocks it holds.
 */
export function needsALook(map: MapSummary | undefined): MapTile[] {
  // In a slice the tiles are the values of the axis within the filters, so
  // the shelf lists what needs a look in the slice on screen.
  const tiles = (map?.tiles ?? []).filter((t) =>
    (LOOK_ORDER as readonly string[]).includes(tileTone(t)),
  );
  const rank = (t: MapTile) => (LOOK_ORDER as readonly string[]).indexOf(tileTone(t));
  return tiles.sort((a, b) => rank(a) - rank(b) || b.blocks - a.blocks);
}

/** The reference a map tile opens, or undefined for a tile of block kinds. */
export function tileRef(tile: MapTile): RelationSubject | undefined {
  return tile.ref.kind === "kind" ? undefined : (tile.ref as RelationSubject);
}

/** A point's name as a person reads it: product / channel, or the project default. */
export function pointName(point: string | undefined, fallback: string): string {
  if (!point) return fallback;
  return point.split("/").filter(Boolean).join(" / ");
}

/** The words a node is called on a page. */
export function itemTitle(item: NavItem, projectDefault: string): string {
  const { ref } = item;
  if (ref.kind === "block") return item.text || ref.label || ref.id;
  if (ref.kind === "point") return pointName(ref.id, projectDefault);
  if (ref.kind === "document") return ref.id.split("/").filter(Boolean).pop() ?? ref.id;
  return ref.label || ref.id;
}

/** The projects of a workspace, in the cache Home reads too. */
export function useProjectsOf(ws: string, enabled = true) {
  const { client } = useAuth();
  return useQuery({
    queryKey: ["projects", ws],
    queryFn: ({ signal }) => client.with({ signal }).projects(ws),
    enabled: enabled && ws !== "",
  });
}

/**
 * A project's name from its workspace's projects, or undefined until they are
 * read. A page opened by a link reads them itself.
 */
export function useProjectName(ws: string, project: string): string | undefined {
  return useProjectsOf(ws).data?.find((p) => p.id === project)?.name;
}

/** Opens a node's page in the Context tab. */
export function openNode(ws: string, project: string, ref: RelationSubject) {
  const place = { ws, project, ref: refString(ref), label: ref.label ?? "" };
  rememberOpened("context", place);
  router.push({ pathname: "/explore/[ws]/[project]/node", params: place });
}
