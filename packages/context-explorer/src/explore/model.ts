// The logic behind Explore's pages, with no React in it (Apache-2.0): node
// references, the axes of a point, the project map's layout and shading, the
// trail of places above a node, and which shelves a page draws. The web pages
// in this directory use it; a client with its own components (the mobile app)
// can use it as it is.

import type { MapTile, NavItem, NodeKind, RelationSubject, Shelf, TileHealth } from "../types";

/** The kinds a reference may name, as `core/contextnav.ParseRef` reads them. */
const NODE_KINDS: readonly NodeKind[] = [
  "block",
  "concept",
  "point",
  "collection",
  "document",
  "voice",
  "decision",
  "person",
];

/** A node written `kind:id`, the form the navigation routes take. */
export function refString(ref: Pick<RelationSubject, "kind" | "id">): string {
  return `${ref.kind}:${ref.id}`;
}

/**
 * Reads a `kind:id` reference. `term:` names a concept. A point and a person
 * may have an empty id: the project default, and the person at the keyboard.
 */
export function parseRef(s: string | undefined): RelationSubject | undefined {
  if (!s) return undefined;
  const at = s.indexOf(":");
  if (at < 0) return undefined;
  let kind = s.slice(0, at).trim().toLowerCase();
  const id = s.slice(at + 1);
  if (kind === "term") kind = "concept";
  if (!NODE_KINDS.includes(kind as NodeKind)) return undefined;
  if (!id && kind !== "point" && kind !== "person") return undefined;
  return { kind: kind as NodeKind, id };
}

/** One axis of a point, as a coordinate chip draws it. */
export interface PointAxis {
  axis: "product" | "channel";
  value: string;
}

/**
 * The axes of a point written `profile/channel`. A point with one half set is
 * a channel when it has no slash, which is how `contextnav.PointKey` writes a
 * point whose profile is unset. The project default has no axes.
 */
export function pointAxes(point: string | undefined): PointAxis[] {
  if (!point) return [];
  const slash = point.indexOf("/");
  if (slash < 0) return [{ axis: "channel", value: point }];
  const product = point.slice(0, slash);
  const channel = point.slice(slash + 1);
  const axes: PointAxis[] = [];
  if (product) axes.push({ axis: "product", value: product });
  if (channel) axes.push({ axis: "channel", value: channel });
  return axes;
}

/** The tile's most pressing state, which picks its outline and fill. */
export type TileTone = "over_limit" | "stale" | "awaiting_review" | "settled" | "empty";

/** How a tile is shaded: over a limit before stale before awaiting review. */
export function tileTone(tile: Pick<MapTile, "blocks" | "health">): TileTone {
  const h: TileHealth = tile.health ?? {};
  if ((h.over_limit ?? 0) > 0) return "over_limit";
  if ((h.stale ?? 0) > 0) return "stale";
  if ((h.awaiting_review ?? 0) > 0) return "awaiting_review";
  if (tile.blocks === 0) return "empty";
  return "settled";
}

/**
 * How deep a settled tile's blue is, from 1 (lightest) to 4, by its share of
 * the largest tile's blocks. Size already says how much content a tile holds;
 * the tint repeats it so a small map still reads at a glance.
 */
export function tileTint(blocks: number, largest: number): 1 | 2 | 3 | 4 {
  if (largest <= 0 || blocks <= 0) return 1;
  const share = blocks / largest;
  if (share > 0.75) return 4;
  if (share > 0.4) return 3;
  if (share > 0.15) return 2;
  return 1;
}

/** A tile's place in the map, in the units of the box it was laid out in. */
export interface TileRect<T> {
  item: T;
  x: number;
  y: number;
  w: number;
  h: number;
}

/**
 * Lays tiles out as a squarified treemap (Bruls, Huizing and van Wijk, 2000):
 * each tile's area is proportional to its weight, and rows are chosen so the
 * tiles stay close to square. Tiles of weight zero get no area and are left
 * out; the caller lists them separately.
 */
export function squarify<T>(
  items: readonly T[],
  weight: (item: T) => number,
  width: number,
  height: number,
): TileRect<T>[] {
  const weighted = items
    .map((item) => ({ item, w: Math.max(0, weight(item)) }))
    .filter((e) => e.w > 0)
    .sort((a, b) => b.w - a.w);
  const total = weighted.reduce((sum, e) => sum + e.w, 0);
  if (!total || width <= 0 || height <= 0) return [];
  const scale = (width * height) / total;
  const areas = weighted.map((e) => ({ item: e.item, area: e.w * scale }));

  const out: TileRect<T>[] = [];
  let x = 0;
  let y = 0;
  let w = width;
  let h = height;
  let row: { item: T; area: number }[] = [];

  const worst = (r: { area: number }[], side: number): number => {
    const sum = r.reduce((s, e) => s + e.area, 0);
    let max = 0;
    let min = Infinity;
    for (const e of r) {
      max = Math.max(max, e.area);
      min = Math.min(min, e.area);
    }
    const s2 = side * side;
    const sum2 = sum * sum;
    return Math.max((s2 * max) / sum2, sum2 / (s2 * min));
  };

  const layoutRow = (r: { item: T; area: number }[]) => {
    const sum = r.reduce((s, e) => s + e.area, 0);
    if (w >= h) {
      // A column on the left, as wide as the row's area over the height.
      const colW = sum / h;
      let cy = y;
      for (const e of r) {
        const eh = e.area / colW;
        out.push({ item: e.item, x, y: cy, w: colW, h: eh });
        cy += eh;
      }
      x += colW;
      w -= colW;
    } else {
      const rowH = sum / w;
      let cx = x;
      for (const e of r) {
        const ew = e.area / rowH;
        out.push({ item: e.item, x: cx, y, w: ew, h: rowH });
        cx += ew;
      }
      y += rowH;
      h -= rowH;
    }
  };

  for (const e of areas) {
    const side = Math.min(w, h);
    if (row.length === 0 || worst([...row, e], side) <= worst(row, side)) {
      row.push(e);
    } else {
      layoutRow(row);
      row = [e];
    }
  }
  if (row.length) layoutRow(row);
  return out;
}

/** One place above a node, from the project down. */
export interface TrailStep {
  /** The node to open, or undefined for the project's map. */
  ref?: RelationSubject;
  label: string;
}

/**
 * The places above a node, coarsest first and ending with the node itself:
 * its point, then its file, then the node. The project is the caller's to
 * prepend, since only the caller knows its name.
 */
export function trailOf(subject: NavItem): TrailStep[] {
  const steps: TrailStep[] = [];
  const kind = subject.ref.kind;
  if (kind !== "point" && subject.point !== undefined && subject.point !== "") {
    steps.push({ ref: { kind: "point", id: subject.point }, label: subject.point });
  }
  if ((kind === "block" || kind === "decision") && subject.document) {
    steps.push({
      ref: { kind: "document", id: subject.document },
      label: lastSegment(subject.document),
    });
  }
  steps.push({ ref: subject.ref, label: nodeLabel(subject) });
  return steps;
}

/** The last segment of a slash-separated path. */
export function lastSegment(path: string): string {
  const parts = path.split("/").filter(Boolean);
  return parts[parts.length - 1] ?? path;
}

/**
 * What a node is called on a page: a block by its text, a document by its
 * file name, anything else by its label or its id.
 */
export function nodeLabel(item: NavItem): string {
  const { ref } = item;
  if (ref.kind === "block" && item.text) return item.text;
  if (ref.kind === "document") return lastSegment(ref.id);
  return ref.label || ref.id;
}

/** The shelf with this relation, if the answer carries one. */
export function shelfOf(shelves: readonly Shelf[], relation: string): Shelf | undefined {
  return shelves.find((s) => s.relation === relation);
}

/** A shelf's items with a weight, as bars: each item's share of the largest. */
export function bars(items: readonly NavItem[]): { item: NavItem; share: number }[] {
  const largest = items.reduce((m, i) => Math.max(m, i.weight ?? 0), 0);
  return items.map((item) => ({
    item,
    share: largest > 0 ? (item.weight ?? 0) / largest : 0,
  }));
}
