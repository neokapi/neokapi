// The lenses of Explore: the project laid out by terms, voice profiles,
// people or time instead of by place (GET /:ws/:id/context/lens). The server
// sizes each tile, counts what shades it and leaves out a measure it could
// not answer. Which measures shade a lens, how a tile is toned, the order of
// its groups and a period's link into the feed come from the shared model in
// @neokapi/context-explorer (explore/lens.ts), which Bowrain web draws with
// too; this file reads the answer defensively and holds the app's query and
// route.
import type {
  AxisFilter,
  LensGroup,
  LensShade,
  LensSummary,
  LensTile,
  MapAxis,
  ProjectScope,
} from "@neokapi/bowrain-client";
import {
  droppedFilters,
  LENS_GROUP_BY,
  LENS_MEASURES,
  lensTone as sharedTone,
  measureOf,
  periodLink,
  unavailableReason,
  type NodeLens,
} from "@neokapi/context-explorer/explore/lens.ts";
import { keepPreviousData, useQuery } from "@tanstack/react-query";
import { router } from "expo-router";

import { useAuth } from "./auth";
import { filterKey, type SliceFilter } from "./slice";

export {
  isToolActor,
  LENS_MEASURES,
  lensGroups,
  measureOf,
  PERIOD_KINDS,
} from "@neokapi/context-explorer/explore/lens.ts";

export type LensName = NodeLens;

const SIZES = ["blocks", "decisions", "operations"] as const;
const REF_KINDS = ["concept", "voice", "person", "period"];
const SHADES: readonly (keyof LensShade)[] = [
  "breaks",
  "suggestions",
  "findings",
  "failing_tone",
  "waiting",
];

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function str(v: unknown): string | undefined {
  return typeof v === "string" ? v : undefined;
}

function count(v: unknown): number | undefined {
  return typeof v === "number" && Number.isFinite(v) ? v : undefined;
}

function readShade(raw: unknown): LensShade {
  const out: LensShade = {};
  if (!isRecord(raw)) return out;
  // An absent measure stays absent: it is one the server could not answer.
  for (const k of SHADES) {
    const n = count(raw[k]);
    if (n !== undefined) out[k] = n;
  }
  return out;
}

function readTile(raw: unknown): LensTile | undefined {
  if (!isRecord(raw) || !isRecord(raw.ref)) return undefined;
  const kind = str(raw.ref.kind);
  const id = str(raw.ref.id);
  if (!kind || !REF_KINDS.includes(kind) || id === undefined) return undefined;
  const kinds: Record<string, number> = {};
  if (isRecord(raw.kinds)) {
    for (const [k, v] of Object.entries(raw.kinds)) {
      const n = count(v);
      if (n !== undefined) kinds[k] = n;
    }
  }
  return {
    ref: { kind: kind as LensTile["ref"]["kind"], id, label: str(raw.ref.label) || undefined },
    group: str(raw.group) || undefined,
    size: count(raw.size) ?? 0,
    uses: count(raw.uses),
    shade: readShade(raw.shade),
    points: count(raw.points),
    kinds,
    from: str(raw.from),
    until: str(raw.until),
  };
}

function readGroup(raw: unknown): LensGroup | undefined {
  if (!isRecord(raw) || str(raw.value) === undefined) return undefined;
  return { value: raw.value as string, tiles: count(raw.tiles) ?? 0, size: count(raw.size) ?? 0 };
}

/**
 * A lens answer read defensively. The query cache persists on the device and
 * outlives an app update, so an entry may hold any earlier shape: anything
 * that is not an object reads as no answer, and missing lists read as empty.
 */
export function readLens(raw: unknown, lens: LensName): LensSummary | undefined {
  if (!isRecord(raw)) return undefined;
  const list = (v: unknown) => (Array.isArray(v) ? v : []);
  const strings = (v: unknown) => list(v).filter((s): s is string => typeof s === "string");
  const size = SIZES.find((s) => s === raw.size);
  const period = raw.period === "week" ? "week" : raw.period === "day" ? "day" : undefined;
  return {
    lens,
    size: size ?? (lens === "people" ? "decisions" : lens === "time" ? "operations" : "blocks"),
    group_by: str(raw.group_by) || undefined,
    groups: Array.isArray(raw.groups)
      ? raw.groups.map(readGroup).filter((g): g is LensGroup => g !== undefined)
      : undefined,
    where: list(raw.where).filter(
      (f): f is AxisFilter => isRecord(f) && !!str(f.axis) && typeof f.value === "string",
    ),
    period,
    tiles: list(raw.tiles)
      .map(readTile)
      .filter((t): t is LensTile => t !== undefined),
    total: count(raw.total) ?? 0,
    files: count(raw.files) ?? 0,
    filtered: raw.filtered === true,
    unavailable: strings(raw.unavailable),
    notes: strings(raw.notes),
  };
}

/** The query key of a lens; under the map's prefix, so a pull refreshes both. */
export function lensKey(s: ProjectScope, lens: LensName, where: string, period?: "day" | "week") {
  return ["explore-map", s.workspace, s.project, "lens", lens, where, period ?? null] as const;
}

/** How many periods the time strip asks for. */
export const PERIODS = { day: 14, week: 12 } as const;

/** One lens of the project within the slice's filters. */
export function useLens(
  scope: ProjectScope,
  lens: LensName,
  filters: readonly SliceFilter[],
  period: "day" | "week" = "day",
) {
  const { client } = useAuth();
  const where = filters.map(({ axis, value }) => ({ axis, value }));
  const time = lens === "time";
  return useQuery({
    queryKey: lensKey(scope, lens, filterKey(where), time ? period : undefined),
    queryFn: ({ signal }) =>
      client.with({ signal }).contextLens(scope, {
        lens,
        groupBy: LENS_GROUP_BY[lens],
        where,
        ...(time ? { period, periods: PERIODS[period] } : {}),
      }),
    select: (raw: unknown) => readLens(raw, lens),
    placeholderData: keepPreviousData,
  });
}

/** Whether the server could not answer this measure (an `unavailable` line names it). */
export function unanswered(answer: Pick<LensSummary, "unavailable">, measure: string): boolean {
  return unavailableReason(answer.unavailable, measure) !== undefined;
}

/**
 * How a lens tile is drawn: the shared tone (a break or a failing tone rule
 * is an alert; a suggestion, a finding or a waiting review asks for
 * attention), or not answered when the server answered none of its measures.
 */
export type LensTone = ReturnType<typeof sharedTone> | "unanswered";

export function lensTone(tile: LensTile, lens: LensName): LensTone {
  const measures = LENS_MEASURES[lens];
  if (measures.length > 0 && measures.every((m) => measureOf(tile, m) === undefined)) {
    return "unanswered";
  }
  return sharedTone(lens, tile);
}

/**
 * Opens the feed of one period of the time lens, narrowed by the filters the
 * feed can read (an axis value an entry sits at). The filters it cannot read
 * travel along, so the period's screen can say the feed is wider.
 */
export function openPeriod(
  ws: string,
  project: string,
  tile: LensTile,
  filters: readonly AxisFilter[],
  axes: readonly MapAxis[] | undefined,
) {
  if (!tile.from || !tile.until) return;
  const link = periodLink(tile, filters, axes ?? []);
  const dropped = droppedFilters(filters, link);
  router.push({
    pathname: "/explore/[ws]/[project]/period",
    params: {
      ws,
      project,
      since: link.since,
      until: link.until ?? tile.until,
      label: tile.ref.label ?? tile.ref.id,
      coordinates: new URLSearchParams(link.coordinates).toString(),
      wider: new URLSearchParams(dropped.map((f) => [f.axis, f.value])).toString(),
    },
  });
}

/** The coordinates a period's route carries, read back. */
export function readCoordinates(raw: string | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  if (!raw) return out;
  for (const [k, v] of new URLSearchParams(raw)) if (k) out[k] = v;
  return out;
}
