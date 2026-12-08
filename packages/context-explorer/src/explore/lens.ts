// The logic behind Explore's lenses, with no React in it (Apache-2.0): which
// measures shade each lens, which of them the venue could not answer, how a
// tile is shaded, the order of a lens's groups, a period's link into the feed,
// and reading a lens from a link. The web map uses it; a client with its own
// components (the mobile app) can use it as it is.

import type {
  AxisFilter,
  Lens,
  LensQuery,
  LensShade,
  LensSummary,
  LensTile,
  MapAxis,
  RelationSubject,
} from "../types";
import { LENSES } from "../types";

/** A lens other than places: one the lens route answers. */
export type NodeLens = LensQuery["lens"];

/** One measure a lens tile is shaded by. */
export type LensMeasure = keyof LensShade;

/** The measures each lens shades its tiles by, most pressing first. */
export const LENS_MEASURES: Record<NodeLens, readonly LensMeasure[]> = {
  terms: ["breaks", "suggestions"],
  voices: ["failing_tone", "findings", "suggestions"],
  people: ["waiting", "suggestions"],
  time: [],
};

/** The grouping a lens asks for: terms by status, people by kind. */
export const LENS_GROUP_BY: Partial<Record<NodeLens, string>> = {
  terms: "status",
  people: "kind",
};

/** The order a lens's groups are drawn in; a value not listed follows them. */
export const LENS_GROUP_ORDER: Partial<Record<NodeLens, readonly string[]>> = {
  terms: ["approved", "suggested", "forbidden", "never_translate"],
  people: ["person", "agent", "tool"],
};

/** The kinds of operation a period counts, in the order the strip stacks them. */
export const PERIOD_KINDS = ["decision", "rule", "suggestion", "check", "push"] as const;
export type PeriodKind = (typeof PERIOD_KINDS)[number];

/** Reads a lens name from a link; anything else is the places lens. */
export function parseLens(s: string | undefined): Lens {
  return LENSES.includes(s as Lens) ? (s as Lens) : "places";
}

/** Reads a period length from a link: `week`, or the default `day`. */
export function parsePeriod(s: string | undefined): "day" | "week" | undefined {
  return s === "week" ? "week" : s === "day" ? "day" : undefined;
}

/**
 * The reason the venue gave for a measure it could not answer, or undefined
 * when it answered. An entry of `unavailable` is written `names: why`, with
 * the names separated by commas and "and": `findings and failing_tone: ...`.
 */
export function unavailableReason(
  unavailable: readonly string[],
  measure: string,
): string | undefined {
  for (const entry of unavailable) {
    const at = entry.indexOf(":");
    if (at <= 0) continue;
    const names = entry
      .slice(0, at)
      .split(/,\s*|\s+and\s+/u)
      .map((n) => n.trim());
    if (names.includes(measure)) return entry.slice(at + 1).trim();
  }
  return undefined;
}

/**
 * A tile's value of a measure: the count, or undefined when it was not
 * answered. Zero is an answer and stays zero.
 */
export function measureOf(tile: Pick<LensTile, "shade">, measure: LensMeasure): number | undefined {
  const v = tile.shade?.[measure];
  return typeof v === "number" ? v : undefined;
}

/** How a lens tile is shaded: `alert` before `attention` before settled. */
export type LensTone = "alert" | "attention" | "settled" | "empty";

/**
 * A tile's most pressing state. A term that some blocks break, and a voice
 * whose tone rules fail a check, are alerts. Open suggestions, findings that
 * only report, and reviews waiting on a person ask for attention.
 */
export function lensTone(lens: NodeLens, tile: Pick<LensTile, "size" | "shade">): LensTone {
  const n = (m: LensMeasure) => measureOf(tile, m) ?? 0;
  if (lens === "terms" && n("breaks") > 0) return "alert";
  if (lens === "voices" && n("failing_tone") > 0) return "alert";
  if (LENS_MEASURES[lens].some((m) => n(m) > 0)) return "attention";
  if (tile.size === 0) return "empty";
  return "settled";
}

/** A lens's tiles in its groups, in the lens's order, each group's tiles largest first. */
export function lensGroups(
  summary: Pick<LensSummary, "lens" | "tiles" | "group_by" | "groups">,
): { value: string; tiles: LensTile[] }[] {
  if (!summary.group_by) return [{ value: "", tiles: summary.tiles }];
  const order = LENS_GROUP_ORDER[summary.lens] ?? [];
  const by = new Map<string, LensTile[]>();
  for (const tile of summary.tiles) {
    const key = tile.group ?? "";
    by.set(key, [...(by.get(key) ?? []), tile]);
  }
  const rank = (v: string) => {
    const i = order.indexOf(v);
    return i < 0 ? order.length : i;
  };
  return [...by.entries()]
    .sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b))
    .map(([value, tiles]) => ({ value, tiles }));
}

/** Whether a people tile is an agent or a tool, which the lens draws as a tool. */
export function isToolActor(tile: Pick<LensTile, "group">): boolean {
  return tile.group === "agent" || tile.group === "tool";
}

/** The node a lens tile opens; a period opens the feed instead. */
export function lensTileRef(tile: LensTile): RelationSubject | undefined {
  if (tile.ref.kind === "period") return undefined;
  return { kind: tile.ref.kind, id: tile.ref.id, label: tile.ref.label };
}

/** A period of the time strip, as the project's feed is asked for it. */
export interface PeriodLink {
  /** RFC 3339: the period's first instant. */
  since: string;
  /** RFC 3339: the next period's first instant, not included. */
  until?: string;
  /** The category filters of the slice, as the feed's `coordinate=axis:value`. */
  coordinates: Record<string, string>;
}

/** The axes the feed cannot narrow by: they place files, not content. */
const STRUCTURE_AXES = new Set(["collection", "file"]);

/**
 * The feed for a period, narrowed by the slice's category filters. A filter
 * on the files with no value of an axis, or on an axis that is not a
 * category, has no coordinate the feed reads, so it is left out.
 */
export function periodLink(
  tile: Pick<LensTile, "ref" | "from" | "until">,
  where: readonly AxisFilter[],
  axes: readonly MapAxis[],
): PeriodLink {
  const coordinates: Record<string, string> = {};
  for (const f of where) {
    if (!f.value) continue;
    const axis = axes.find((a) => a.name === f.axis);
    const category = axis ? axis.kind === "category" : !STRUCTURE_AXES.has(f.axis);
    if (category) coordinates[f.axis] = f.value;
  }
  return { since: tile.from ?? tile.ref.id, until: tile.until, coordinates };
}

/** The filters a period link drops, so a surface can say the feed is wider than the slice. */
export function droppedFilters(
  where: readonly AxisFilter[],
  link: Pick<PeriodLink, "coordinates">,
): AxisFilter[] {
  return where.filter((f) => link.coordinates[f.axis] !== f.value);
}
