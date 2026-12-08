// The logic behind a slice of the project map, with no React in it
// (Apache-2.0): which axis to group by next, the filter chips, how each kind of
// axis is drawn, a range's bounds, a geo slice's containment tree, and which
// tiles need a look. The web map uses it; a client with its own components
// (the mobile app) can use it as it is.

import type { AxisFilter, Lens, MapAxis, MapAxisKind, MapTile } from "../types";
import { tileTone } from "./model";

/**
 * The tiles a reader should look at first: those with anything over a limit
 * or stale, over a limit first and then by how many blocks they hold. It
 * ranks the tiles it is given, so on a slice it reads that slice alone.
 */
export function needsALook<T extends Pick<MapTile, "blocks" | "health">>(tiles: readonly T[]): T[] {
  const rank = (tile: T) => (tileTone(tile) === "over_limit" ? 0 : 1);
  return tiles
    .filter((tile) => {
      const tone = tileTone(tile);
      return tone === "over_limit" || tone === "stale";
    })
    .sort((a, b) => rank(a) - rank(b) || b.blocks - a.blocks);
}

/** Where a slice stands: the axis it groups by and the filters it keeps. */
export interface SliceState {
  /** Undefined until the reader or the first answer picks one. */
  groupBy?: string;
  where: AxisFilter[];
  /**
   * The lens the map is drawn through; absent is places, the map itself. The
   * filters apply to every lens.
   */
  lens?: Lens;
  /** The time strip's period, when the reader picked one: `day` or `week`. */
  period?: "day" | "week";
}

/** How a slice is drawn, by the kind of the axis it groups by. */
export type SliceDrawing = "treemap" | "sequence" | "bands" | "geo";

/**
 * The drawing for an axis kind: tiles for categories and for collections and
 * files, steps for an ordered axis, bands for a range, a map for places.
 */
export function drawingFor(kind: MapAxisKind | undefined): SliceDrawing {
  switch (kind) {
    case "ordered":
      return "sequence";
    case "range":
      return "bands";
    case "geo":
      return "geo";
    default:
      return "treemap";
  }
}

/** The axis that groups the files one tile per file. */
export const FILE_AXIS = "file";

/** The axis a slice is first grouped by, before any answer names its axes. */
export const OPENING_AXIS = "collection";

/**
 * The first axis worth grouping by: the coarsest one that splits the slice
 * (more than one value) and is not filtered. When none splits it, the files.
 */
export function defaultAxis(axes: readonly MapAxis[], where: readonly AxisFilter[]): string {
  const filtered = new Set(where.map((f) => f.axis));
  return axes.find((a) => a.values > 1 && !filtered.has(a.name))?.name ?? FILE_AXIS;
}

/**
 * The axis to group by after `current`: the next one in `axes` (coarse to
 * fine) that splits the slice and is not filtered. When no later axis splits
 * it, the files.
 */
export function nextAxis(
  axes: readonly MapAxis[],
  where: readonly AxisFilter[],
  current: string | undefined,
): string {
  const at = axes.findIndex((a) => a.name === current);
  return defaultAxis(at < 0 ? axes : axes.slice(at + 1), where);
}

/**
 * Whether the slice should move past the axis it groups by: the reader did not
 * pick it, it splits nothing, and a later axis does. A tap picks the next axis
 * from the answer before the filter was added, so an axis can turn out to hold
 * one value once the answer for the narrower slice arrives.
 */
export function shouldAdvance(
  axes: readonly MapAxis[],
  where: readonly AxisFilter[],
  current: string,
): boolean {
  if (current === FILE_AXIS) return false;
  const axis = axes.find((a) => a.name === current);
  if (axis && axis.values > 1) return false;
  return nextAxis(axes, where, current) !== current;
}

/**
 * The filters with `filter` added. A filter on the same axis is replaced, so
 * tapping Norway inside `market: nordics` narrows the market rather than
 * keeping both.
 */
export function withFilter(where: readonly AxisFilter[], filter: AxisFilter): AxisFilter[] {
  const at = where.findIndex((f) => f.axis === filter.axis);
  if (at < 0) return [...where, filter];
  const next = [...where];
  next[at] = filter;
  return next;
}

/** The filters without the one at `index`. */
export function withoutFilter(where: readonly AxisFilter[], index: number): AxisFilter[] {
  return where.filter((_, i) => i !== index);
}

/**
 * A filter written `axis=value`, as a link and the routes carry it. An empty
 * value, `axis=`, keeps the files on no value of the axis: the slice's
 * "not set" tile.
 */
export function formatFilter(filter: AxisFilter): string {
  return `${filter.axis}=${filter.value}`;
}

/** Reads `axis=value`, or `axis=` for the files on no value; undefined with no axis. */
export function parseFilter(s: string): AxisFilter | undefined {
  const at = s.indexOf("=");
  if (at <= 0) return undefined;
  const axis = s.slice(0, at).trim();
  const value = s.slice(at + 1).trim();
  if (!axis) return undefined;
  return { axis, value };
}

/** An interval of a range axis: `13-17`, `18-` (and over), `-12` (and under). */
export interface RangeBounds {
  low?: number;
  high?: number;
}

/** Reads a range value; undefined when it is not one. */
export function parseRange(value: string): RangeBounds | undefined {
  const m = /^\s*(\d+(?:\.\d+)?)?\s*-\s*(\d+(?:\.\d+)?)?\s*$/u.exec(value);
  if (!m || (m[1] === undefined && m[2] === undefined)) return undefined;
  return {
    low: m[1] === undefined ? undefined : Number(m[1]),
    high: m[2] === undefined ? undefined : Number(m[2]),
  };
}

/** One tile of a geo slice in the containment tree of the slice's places. */
export interface PlaceNode<T> {
  tile: T;
  /** How many of the slice's other places contain this one. */
  depth: number;
}

/**
 * The tiles of a geo slice as a containment tree: each place follows the
 * places of the slice that contain it and is indented by how many do.
 * Siblings sort largest first. A tile with no value ("Not set") comes last.
 */
export function placeTree<T extends Pick<MapTile, "value" | "place" | "blocks">>(
  tiles: readonly T[],
): PlaceNode<T>[] {
  const ids = new Set(tiles.map((tile) => tile.value ?? "").filter(Boolean));
  const weight = new Map(tiles.map((tile) => [tile.value ?? "", tile.blocks]));
  const chainOf = (tile: T): string[] => {
    const value = tile.value ?? "";
    const path = (tile.place?.path ?? []).filter((id) => id !== value && ids.has(id));
    return [...path, value];
  };
  const placed = tiles
    .filter((tile) => tile.value)
    .map((tile) => ({ tile, chain: chainOf(tile) }))
    .sort((a, b) => {
      const n = Math.min(a.chain.length, b.chain.length);
      for (let i = 0; i < n; i++) {
        const x = a.chain[i]!;
        const y = b.chain[i]!;
        if (x !== y) return (weight.get(y) ?? 0) - (weight.get(x) ?? 0) || x.localeCompare(y);
      }
      return a.chain.length - b.chain.length;
    });
  return [
    ...placed.map(({ tile, chain }) => ({ tile, depth: chain.length - 1 })),
    ...tiles.filter((tile) => !tile.value).map((tile) => ({ tile, depth: 0 })),
  ];
}
