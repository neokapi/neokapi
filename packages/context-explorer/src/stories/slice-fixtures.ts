// Slices of the KapiMart project for the map's stories and tests: one answer
// per kind of axis, shaped as `GET /context/map?group_by=` answers them.

import type { ContextDataSource } from "../source";
import type { MapAxis, MapSlice, MapSummary, MapTile, TilePlace } from "../types";
import { makeExploreSource } from "./explore-fixtures";

/** The axes the project's files sit on, coarse to fine, as the whole project holds them. */
export const SLICE_AXES: MapAxis[] = [
  { name: "brand", kind: "category", values: 2 },
  { name: "product", kind: "category", values: 1 },
  { name: "channel", kind: "category", values: 5 },
  { name: "mode", kind: "category", values: 4 },
  { name: "market", kind: "geo", label: "Market", values: 6 },
  { name: "audience", kind: "category", label: "Audience", values: 3 },
  { name: "age", kind: "range", label: "Reader age", unit: "years", values: 3 },
  { name: "lifecycle", kind: "ordered", label: "Lifecycle", values: 2 },
  { name: "collection", kind: "structure", values: 5 },
  { name: "file", kind: "structure", values: 18 },
];

const settled = (n: number) => ({ stale: 0, awaiting_review: 0, over_limit: 0, settled: n });

// The files on no value of the axis come as a tile with no value, as the
// server writes it (the empty value is left out of the JSON).
function tile(value: string, blocks: number, files: number, extra: Partial<MapTile> = {}): MapTile {
  return {
    ref: { kind: "coordinate", id: value },
    ...(value ? { value } : {}),
    blocks,
    translatable: blocks,
    files,
    health: settled(blocks),
    ...extra,
  };
}

function place(name: string, type: string, path: string[], centroid?: number[]): TilePlace {
  return centroid ? { name, type, path, centroid } : { name, type, path };
}

function slice(groupBy: string, tiles: MapTile[], axes = SLICE_AXES): MapSummary {
  const axis = axes.find((a) => a.name === groupBy) ?? {
    name: groupBy,
    kind: "category" as const,
    values: tiles.length,
  };
  return {
    by: "axis",
    group_by: groupBy,
    axis,
    axes,
    tiles,
    blocks: tiles.reduce((s, t) => s + t.blocks, 0),
    files: tiles.reduce((s, t) => s + (t.files ?? 0), 0),
    unavailable: [],
    notes: [],
  };
}

/** By brand: two categories, one with stale blocks and one over a limit. */
export const SLICE_BRAND = slice("brand", [
  tile("kapimart", 810, 16, {
    health: { stale: 6, awaiting_review: 3, over_limit: 0, settled: 674 },
  }),
  tile("bowmart", 25, 2, { health: { stale: 0, awaiting_review: 0, over_limit: 2, settled: 23 } }),
]);

/** By channel, with files on no channel. */
export const SLICE_CHANNEL = slice("channel", [
  tile("store", 346, 5),
  tile("web", 273, 7),
  tile("legal", 177, 2),
  tile("app", 14, 2),
  tile("", 25, 2),
]);

/** By lifecycle, an ordered axis: preview before current. */
export const SLICE_LIFECYCLE = slice("lifecycle", [
  tile("preview", 25, 2),
  tile("current", 810, 16, {
    health: { stale: 4, awaiting_review: 0, over_limit: 0, settled: 679 },
  }),
]);

/** By reader age, a range axis: bands by lower bound. */
export const SLICE_AGE = slice("age", [
  tile("13-", 644, 14),
  tile("13-17", 14, 2),
  tile("18-", 177, 2),
]);

/** By market, a geo axis: countries with shapes, a city with a centroid, and places with neither. */
export const SLICE_MARKET = slice("market", [
  tile("nordics", 346, 5, {
    ref: { kind: "coordinate", id: "nordics", label: "Nordics" },
    place: place("Nordics", "territory", ["world", "europe", "northern-europe", "nordics"]),
  }),
  tile("world", 273, 7, {
    ref: { kind: "coordinate", id: "world", label: "World" },
    place: place("World", "world", ["world"]),
  }),
  tile("no", 177, 2, {
    ref: { kind: "coordinate", id: "no", label: "Norway" },
    place: place("Norway", "country", ["world", "europe", "northern-europe", "no"], [60.47, 8.47]),
  }),
  tile("de", 25, 2, {
    ref: { kind: "coordinate", id: "de", label: "Germany" },
    health: { stale: 3, awaiting_review: 0, over_limit: 0, settled: 22 },
    place: place("Germany", "country", ["world", "europe", "western-europe", "de"], [51.17, 10.45]),
  }),
  tile("oslo", 10, 1, {
    ref: { kind: "coordinate", id: "oslo", label: "Oslo" },
    place: place(
      "Oslo",
      "locality",
      ["world", "europe", "northern-europe", "no", "no-03", "oslo"],
      [59.91, 10.75],
    ),
  }),
  tile("grunerlokka", 4, 1, {
    ref: { kind: "coordinate", id: "grunerlokka", label: "Grünerløkka" },
    place: place("Grünerløkka", "neighbourhood", [
      "world",
      "europe",
      "northern-europe",
      "no",
      "no-03",
      "oslo",
      "grunerlokka",
    ]),
  }),
]);

/** By file: one tile per file, each opening its page. */
export const SLICE_FILES = slice(
  "file",
  [
    { file: "marketing/en/onboarding-deck.pptx", blocks: 14 },
    { file: "marketing/en/welcome-letter.docx", blocks: 11 },
  ].map(({ file, blocks }) => ({
    ref: { kind: "document" as const, id: file },
    value: file,
    blocks,
    translatable: blocks,
    files: 1,
    health: settled(blocks),
  })),
  SLICE_AXES.map((a) => ({ ...a, values: a.name === "file" ? 2 : 1 })),
);

const BY_AXIS: Record<string, MapSummary> = {
  brand: SLICE_BRAND,
  channel: SLICE_CHANNEL,
  lifecycle: SLICE_LIFECYCLE,
  age: SLICE_AGE,
  market: SLICE_MARKET,
  file: SLICE_FILES,
};

/**
 * The slice for a request: the fixture of its axis with the filters echoed.
 * Inside a filter on brand the axes narrow, so the next axis that splits the
 * slice is channel; an axis with no fixture answers with the channels.
 */
export function sliceFor(req: MapSlice): MapSummary {
  const base = BY_AXIS[req.groupBy] ?? { ...SLICE_CHANNEL, group_by: req.groupBy };
  const where = req.where ?? [];
  const axes = where.some((f) => f.axis === "brand")
    ? (base.axes ?? []).map((a) =>
        a.name === "brand" || a.name === "lifecycle" ? { ...a, values: 1 } : a,
      )
    : base.axes;
  return { ...base, axes, where: where.length ? where : undefined };
}

/** The Explore source with slices: every map question answered from the fixtures above. */
export function makeSliceSource(): ContextDataSource & { asked: MapSlice[] } {
  const asked: MapSlice[] = [];
  return {
    ...makeExploreSource(),
    asked,
    mapSlice: (req) => {
      asked.push(req);
      return sliceFor(req);
    },
  };
}
