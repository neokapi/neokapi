// The slice of the project map Explore shows: the axis it is grouped by and
// the filters chosen by tapping tiles. The server groups and counts
// (GET /:ws/:id/context/map?group_by=&where=); this file only reads its answer
// and decides what a tap asks for next. Pure functions, so the screen and the
// tests share them.
import type {
  AxisFilter,
  MapAxis,
  MapAxisKind,
  MapSummary,
  MapTile,
} from "@neokapi/bowrain-client";

/** A filter as the trail shows it: the axis, the value, and the tile's name when tapped. */
export interface SliceFilter extends AxisFilter {
  label?: string;
}

/** The axis the first request groups by, before the answer names the axes. Every project has it. */
export const PROBE_AXIS = "collection";

/** The axes with a name the app translates when the recipe gives none. */
export const KNOWN_AXES = ["product", "channel", "collection", "file"] as const;

const KINDS: readonly MapAxisKind[] = ["category", "ordered", "range", "geo", "structure"];

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function str(v: unknown): string | undefined {
  return typeof v === "string" ? v : undefined;
}

function num(v: unknown): number {
  return typeof v === "number" && Number.isFinite(v) ? v : 0;
}

function readAxis(raw: unknown): MapAxis | undefined {
  if (!isRecord(raw) || !str(raw.name)) return undefined;
  const kind = KINDS.includes(raw.kind as MapAxisKind) ? (raw.kind as MapAxisKind) : "category";
  return {
    name: raw.name as string,
    kind,
    label: str(raw.label) || undefined,
    unit: str(raw.unit) || undefined,
    values: num(raw.values),
  };
}

function readTile(raw: unknown): MapTile | undefined {
  if (!isRecord(raw) || !isRecord(raw.ref) || !str(raw.ref.kind)) return undefined;
  const ref = raw.ref as MapTile["ref"];
  const health = isRecord(raw.health) ? (raw.health as MapTile["health"]) : {};
  const place = isRecord(raw.place) ? (raw.place as MapTile["place"]) : undefined;
  return {
    ...(raw as unknown as MapTile),
    ref: { ...ref, id: str(ref.id) ?? "" },
    blocks: num(raw.blocks),
    translatable: num(raw.translatable),
    health,
    value: str(raw.value),
    place: place && Array.isArray(place.path) ? place : place ? { ...place, path: [] } : undefined,
  };
}

/**
 * The map answer read defensively. The query cache persists on the device and
 * outlives an app update, so an entry may hold any earlier shape: anything
 * that is not an object reads as no answer, and missing lists read as empty.
 */
export function readMap(raw: unknown): MapSummary | undefined {
  if (!isRecord(raw)) return undefined;
  const list = (v: unknown) => (Array.isArray(v) ? v : []);
  const axes = Array.isArray(raw.axes)
    ? raw.axes.map(readAxis).filter((a): a is MapAxis => a !== undefined)
    : undefined;
  const by = str(raw.by);
  return {
    by: by === "axis" || by === "document" || by === "kind" ? by : "point",
    point: str(raw.point),
    zoom: raw.zoom === true,
    tiles: list(raw.tiles)
      .map(readTile)
      .filter((t): t is MapTile => t !== undefined),
    blocks: num(raw.blocks),
    unavailable: list(raw.unavailable).filter((s): s is string => typeof s === "string"),
    notes: list(raw.notes).filter((s): s is string => typeof s === "string"),
    group_by: str(raw.group_by) || undefined,
    axis: readAxis(raw.axis),
    where: Array.isArray(raw.where)
      ? raw.where.filter(
          (f): f is AxisFilter => isRecord(f) && !!str(f.axis) && typeof f.value === "string",
        )
      : undefined,
    axes,
    files: typeof raw.files === "number" ? raw.files : undefined,
  };
}

/**
 * Whether the answer is a slice. A server older than slices answers with the
 * map of points, which the screen draws as it always has.
 */
export function isSlice(map: MapSummary | undefined): map is MapSummary & { axes: MapAxis[] } {
  return map?.by === "axis" && Array.isArray(map.axes);
}

/** The axis a slice opens on: the coarsest that splits it, else the first. */
export function defaultGroup(axes: readonly MapAxis[]): string {
  return (axes.find((a) => a.values > 1) ?? axes[0])?.name ?? PROBE_AXIS;
}

/**
 * The axis to group by after filtering `current` to one value: the next finer
 * axis that splits the slice and has no filter, else the first such axis from
 * the start, else the files.
 */
export function nextGroup(
  axes: readonly MapAxis[],
  current: string,
  filters: readonly AxisFilter[],
): string {
  const taken = new Set([current, ...filters.map((f) => f.axis)]);
  const open = (a: MapAxis) => a.values > 1 && !taken.has(a.name);
  const at = axes.findIndex((a) => a.name === current);
  return (
    axes.slice(at + 1).find(open)?.name ??
    axes.slice(0, Math.max(at, 0)).find(open)?.name ??
    (current === "file" ? current : "file")
  );
}

/** What tapping a tile of a slice does. */
export type TileAction =
  | { kind: "filter"; filters: SliceFilter[]; groupBy: string }
  | { kind: "open"; ref: { kind: "document"; id: string; label?: string } }
  | { kind: "none" };

/**
 * A file opens its page. Any other tile adds `group_by = value` to the
 * filters and groups by the next axis. Not set, the empty value, filters to
 * the files on no value of the axis: the server reads `axis=` that way.
 */
export function tapTile(
  map: MapSummary & { axes: MapAxis[] },
  filters: readonly SliceFilter[],
  tile: MapTile,
  label?: string,
): TileAction {
  if (tile.ref.kind === "document") {
    return { kind: "open", ref: { kind: "document", id: tile.ref.id, label: tile.ref.label } };
  }
  const axis = map.group_by;
  const value = tile.value ?? "";
  // Every file has a collection and a path, so neither has a Not set tile.
  if (!axis || (value === "" && (axis === "collection" || axis === "file")))
    return { kind: "none" };
  const next: SliceFilter[] = [...filters.filter((f) => f.axis !== axis), { axis, value, label }];
  return { kind: "filter", filters: next, groupBy: nextGroup(map.axes, axis, next) };
}

/** The filters as one stable string, for a query key. */
export function filterKey(filters: readonly AxisFilter[]): string {
  return filters
    .map((f) => `${f.axis}=${f.value}`)
    .sort()
    .join("&");
}

/** A range value's bounds: "13-17", "18-" (and over), "-12" (up to). */
export function rangeBounds(value: string): { lo?: string; hi?: string } {
  const at = value.indexOf("-");
  if (at < 0) return { lo: value, hi: value };
  const lo = value.slice(0, at).trim();
  const hi = value.slice(at + 1).trim();
  return { lo: lo || undefined, hi: hi || undefined };
}

/** The tiles of a geo slice grouped by the places that hold them. */
export interface PlaceGroup {
  /** The place ids above the tiles, from the world down. */
  path: string[];
  tiles: MapTile[];
  blocks: number;
}

/**
 * Groups a geo slice's tiles by containment: tiles whose places sit under the
 * same parent share a group, and the groups run in path order, so the world
 * comes before Europe and Norway before Oslo. A tile with no place (Not set)
 * forms the last group.
 */
export function placeGroups(tiles: readonly MapTile[]): PlaceGroup[] {
  const groups = new Map<string, PlaceGroup>();
  const unplaced: MapTile[] = [];
  for (const tile of tiles) {
    const path = tile.place?.path ?? [];
    if (path.length === 0) {
      unplaced.push(tile);
      continue;
    }
    const parent = path.slice(0, -1);
    const key = parent.join("\u0000");
    const g = groups.get(key) ?? { path: parent, tiles: [], blocks: 0 };
    g.tiles.push(tile);
    g.blocks += tile.blocks;
    groups.set(key, g);
  }
  const out = [...groups.values()].sort(
    (a, b) => a.path.length - b.path.length || a.path.join("/").localeCompare(b.path.join("/")),
  );
  if (unplaced.length > 0) {
    out.push({ path: [], tiles: unplaced, blocks: unplaced.reduce((s, t) => s + t.blocks, 0) });
  }
  return out;
}

/**
 * A place id as a person reads it: the name a tile of the answer gives it, or
 * the id with its hyphens read as spaces ("northern-europe" → "Northern europe").
 */
export function placeName(id: string, tiles: readonly MapTile[]): string {
  const named = tiles.find((t) => t.value === id && t.place?.name);
  if (named?.place?.name) return named.place.name;
  const words = id.replace(/-/g, " ");
  return words.charAt(0).toUpperCase() + words.slice(1);
}
