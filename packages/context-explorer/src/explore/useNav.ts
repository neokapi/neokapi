// The reads a Focus page makes, over the explorer's data source (Apache-2.0).

import { useCallback } from "react";
import { useResource } from "@neokapi/concept-ui";
import type { ResourceState } from "@neokapi/concept-ui";
import type { ContextDataSource } from "../source";
import type {
  LensQuery,
  LensSummary,
  MapSlice,
  MapSummary,
  NeighboursAnswer,
  RelationSubject,
  Shelf,
  SimilarAnswer,
  SimilarMode,
} from "../types";

/** How many items a shelf shows before "Show more". */
export const SHELF_PAGE = 8;

/** A node and its shelves, or null when the source cannot answer. */
export function useNeighbours(
  source: ContextDataSource,
  node: RelationSubject | undefined,
): ResourceState<NeighboursAnswer | null> {
  return useResource<NeighboursAnswer | null>(
    () => (source.neighbours && node ? source.neighbours(node, { limit: SHELF_PAGE }) : null),
    [source, node?.kind, node?.id],
  );
}

/** The next page of one of a node's shelves. */
export function useShelfPager(
  source: ContextDataSource,
  node: RelationSubject | undefined,
): ((relation: string) => (offset: number) => Promise<Shelf>) | undefined {
  const pager = useCallback(
    (relation: string) => async (offset: number) => {
      const answer = await source.neighbours!(node!, { relation, offset, limit: SHELF_PAGE });
      const shelf = answer.shelves.find((s) => s.relation === relation);
      return shelf ?? { relation, kind: "block" as const, total: 0, items: [] };
    },
    [source, node?.kind, node?.id],
  );
  return source.neighbours && node ? pager : undefined;
}

/** The blocks like one block, in one mode. */
export function useSimilar(
  source: ContextDataSource,
  block: string | undefined,
  mode: SimilarMode,
): ResourceState<SimilarAnswer | null> {
  return useResource<SimilarAnswer | null>(
    () => (source.similar && block ? source.similar(block, mode, SHELF_PAGE) : null),
    [source, block, mode],
  );
}

/** The project map, or one point laid out by document or kind. */
export function useMap(
  source: ContextDataSource,
  zoom?: { point: string; by?: "document" | "kind" },
  enabled = true,
): ResourceState<MapSummary | null> {
  return useResource<MapSummary | null>(
    () => (enabled && source.map ? source.map(zoom) : null),
    [source, zoom?.point, zoom?.by, enabled],
  );
}

/** A slice of the project map: its files grouped by an axis within filters. */
export function useMapSlice(
  source: ContextDataSource,
  slice: MapSlice | undefined,
): ResourceState<MapSummary | null> {
  const where = (slice?.where ?? []).map((f) => `${f.axis}=${f.value}`).join("\n");
  return useResource<MapSummary | null>(
    () => (slice && source.mapSlice ? source.mapSlice(slice) : null),
    [source, slice?.groupBy, where, !!slice],
  );
}

/** A lens over the project within the slice's filters, or null when the source has none. */
export function useLens(
  source: ContextDataSource,
  query: LensQuery | undefined,
): ResourceState<LensSummary | null> {
  const where = (query?.where ?? []).map((f) => `${f.axis}=${f.value}`).join("\n");
  return useResource<LensSummary | null>(
    () => (query && source.lens ? source.lens(query) : null),
    [source, query?.lens, query?.groupBy, query?.period, query?.periods, where, !!query],
  );
}
