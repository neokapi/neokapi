// The project map (Apache-2.0): one tile per point, or per file or kind inside
// one point, or per value of a slice's axis, sized by how many blocks it holds
// and shaded by how they stand. Tap a tile to go in.

import { useMemo } from "react";
import { CoordinateChip, cn } from "@neokapi/ui-primitives";
import { useContainerWidth } from "@neokapi/concept-ui";
import { t } from "@neokapi/i18n-react/runtime";
import type { MapSummary, MapTile } from "../types";
import { lastSegment, pointAxes, squarify, tileTint, tileTone } from "./model";
import type { TileTone } from "./model";

export interface ProjectMapProps {
  summary: MapSummary;
  /** The tile to outline as where the reader stands: a point or file id. */
  current?: string;
  /** Called when a tile is tapped. */
  onOpen?: (tile: MapTile) => void;
  /** The docked form: no legend, smaller labels. */
  compact?: boolean;
  /** What a tile is called, when the caller names it (a slice's values). */
  labelOf?: (tile: MapTile) => string;
  /** Whether a tile can be tapped; every tile can when absent. */
  canOpen?: (tile: MapTile) => boolean;
  /** Leave the legend out, when the caller draws it once for several views. */
  hideLegend?: boolean;
  className?: string;
}

/** The id a tile is addressed by. */
export function tileId(tile: MapTile): string {
  return tile.ref.id;
}

export const TONE_CLASS: Record<TileTone, string> = {
  over_limit: "border-2 border-destructive bg-destructive/5",
  stale: "border border-warning bg-warning/25",
  awaiting_review: "",
  settled: "",
  empty: "border border-dashed bg-muted/40",
};

export const TINT_CLASS = {
  1: "border border-sky-500/20 bg-sky-500/10",
  2: "border border-sky-500/25 bg-sky-500/20",
  3: "border border-sky-500/30 bg-sky-500/30",
  4: "border border-sky-500/40 bg-sky-500/40",
} as const;

/** The outline and fill of a tile: its state, or a blue as deep as its share of the largest. */
export function tileClass(tile: Pick<MapTile, "blocks" | "health">, largest: number): string {
  const tone = tileTone(tile);
  return tone === "settled" || tone === "awaiting_review"
    ? TINT_CLASS[tileTint(tile.blocks, largest)]
    : TONE_CLASS[tone];
}

/** What a tile is called: a point by its axes, a file by its name. */
function TileLabel({ tile, compact }: { tile: MapTile; compact?: boolean }) {
  if (tile.ref.kind === "point") {
    const axes = pointAxes(tile.ref.id);
    if (!axes.length) {
      return <span className="truncate">{tile.ref.label || t("Project default")}</span>;
    }
    if (compact) {
      return <span className="truncate font-medium">{axes[axes.length - 1]!.value}</span>;
    }
    return (
      <span className="flex min-w-0 flex-wrap gap-1">
        {axes.map((a) => (
          <CoordinateChip key={a.axis} axis={a.axis} value={a.value} />
        ))}
      </span>
    );
  }
  const name = tile.ref.kind === "document" ? lastSegment(tile.ref.id) : tile.ref.id;
  return (
    <span className="truncate font-medium" title={tile.ref.id}>
      {name || t("No kind")}
    </span>
  );
}

export function ProjectMap({
  summary,
  current,
  onOpen,
  compact,
  labelOf,
  canOpen,
  hideLegend,
  className,
}: ProjectMapProps) {
  const largest = useMemo(
    () => summary.tiles.reduce((m, tile) => Math.max(m, tile.blocks), 0),
    [summary.tiles],
  );
  // The tiles are laid out in the box's own pixels, so they stay close to
  // square at any width. Before the box is measured (and in a test DOM, which
  // measures nothing) a nominal width stands in.
  const [boxRef, measured] = useContainerWidth<HTMLDivElement>();
  const width = measured || 600;
  const height = compact
    ? Math.round(Math.max(width * 1.1, 160))
    : Math.round(Math.min(Math.max(width * 0.34, 220), 380));
  const rects = useMemo(
    () => squarify(summary.tiles, (tile) => tile.blocks, width, height),
    [summary.tiles, width, height],
  );
  const empty = summary.tiles.filter((tile) => tile.blocks === 0);

  return (
    <div className={cn("flex flex-col gap-3", className)} data-testid="project-map">
      <div
        ref={boxRef}
        className="relative w-full overflow-hidden rounded-lg"
        style={{ height: rects.length > 0 ? height : undefined }}
      >
        {rects.map(({ item: tile, x, y, w, h }) => {
          const tone = tileTone(tile);
          const isCurrent = current !== undefined && tileId(tile) === current;
          const review = tile.health?.awaiting_review ?? 0;
          const stale = tile.health?.stale ?? 0;
          const over = tile.health?.over_limit ?? 0;
          // A tile too small for two lines keeps its name; the count is in its title.
          const tiny = w < 72 || h < 52;
          const toneClass = tileClass(tile, largest);
          const label = labelOf?.(tile);
          const openable = canOpen?.(tile) ?? true;
          return (
            <button
              key={`${tile.ref.kind}:${tile.ref.id}`}
              type="button"
              onClick={() => onOpen?.(tile)}
              disabled={!openable}
              aria-current={isCurrent ? "location" : undefined}
              data-testid="map-tile"
              data-value={summary.by === "axis" ? (tile.value ?? "") : tile.value}
              title={`${label ?? (tile.ref.label || tile.ref.id)} · ${tile.blocks}`}
              data-tone={tone}
              className={cn(
                "absolute flex flex-col items-start justify-between gap-1 overflow-hidden rounded-md p-2 text-left text-foreground transition-shadow hover:shadow-md focus-visible:outline-2 focus-visible:outline-ring disabled:cursor-default disabled:hover:shadow-none",
                toneClass,
                isCurrent && "ring-2 ring-foreground ring-offset-1 ring-offset-background",
                compact ? "text-[11px]" : "text-sm",
                tiny && "p-1",
              )}
              style={{
                left: `${(x / width) * 100}%`,
                top: y,
                width: `calc(${(w / width) * 100}% - 4px)`,
                height: Math.max(h - 4, 0),
              }}
            >
              {label !== undefined ? (
                <span className="truncate font-medium" translate="no">
                  {label}
                </span>
              ) : (
                <TileLabel tile={tile} compact={compact || w < 160} />
              )}
              <span
                hidden={tiny}
                className="flex flex-wrap gap-x-2 text-[11px] text-muted-foreground tabular-nums"
              >
                <span>
                  {t("{count, plural, one {# block} other {# blocks}}", { count: tile.blocks })}
                </span>
                {!compact && over > 0 && (
                  <span className="text-destructive">
                    {t("{count} over a limit", { count: over })}
                  </span>
                )}
                {!compact && stale > 0 && (
                  <span className="text-warning-ink">{t("{count} stale", { count: stale })}</span>
                )}
                {!compact && review > 0 && <span>{t("{count} to review", { count: review })}</span>}
              </span>
            </button>
          );
        })}
        {rects.length === 0 && (
          <p className="text-xs text-muted-foreground">{t("No blocks here yet.")}</p>
        )}
      </div>

      {empty.length > 0 && !compact && (
        <div className="flex flex-wrap gap-1.5">
          {empty.map((tile) => (
            <button
              key={`${tile.ref.kind}:${tile.ref.id}`}
              type="button"
              onClick={() => onOpen?.(tile)}
              className="rounded-md border border-dashed px-2 py-1 text-[11px] text-muted-foreground hover:bg-muted"
            >
              {t("{name}, no blocks", {
                name: labelOf?.(tile) ?? (tile.ref.label || tile.ref.id || "–"),
              })}
            </button>
          ))}
        </div>
      )}

      {!compact && !hideLegend && <MapLegend unavailable={summary.unavailable} />}
    </div>
  );
}

/**
 * What the plain blue of a tile says: only what was measured. A tile whose
 * texts wait for review is blue too, and names their number itself.
 */
function plainLabel(stale: boolean, overLimit: boolean): string {
  if (stale && overLimit) return t("Nothing stale, nothing over a limit");
  if (stale) return t("Nothing stale");
  if (overLimit) return t("Nothing over a limit");
  return t("Not measured yet");
}

/** What a tile's outline and fill say. An unmeasured state is drawn faded, with the reason as its title. */
export function MapLegend({ unavailable }: { unavailable: readonly string[] }) {
  const noStale = unavailable.find((u) => u.startsWith("stale"));
  const noOverLimit = unavailable.find((u) => u.startsWith("over_limit"));
  return (
    <ul className="flex flex-wrap items-center gap-x-4 gap-y-1 text-[11px] text-muted-foreground">
      <li className="flex items-center gap-1.5">
        <span className="size-3 rounded-sm border border-sky-500/40 bg-sky-500/30" />
        {plainLabel(!noStale, !noOverLimit)}
      </li>
      <li className={cn("flex items-center gap-1.5", noStale && "opacity-60")} title={noStale}>
        <span className="size-3 rounded-sm border border-warning bg-warning/25" />
        {noStale ? t("Stale (not measured yet)") : t("Stale")}
      </li>
      <li
        className={cn("flex items-center gap-1.5", noOverLimit && "opacity-60")}
        title={noOverLimit}
      >
        <span className="size-3 rounded-sm border-2 border-destructive" />
        {noOverLimit ? t("Over a limit (not measured yet)") : t("Over a limit in the last check")}
      </li>
    </ul>
  );
}
