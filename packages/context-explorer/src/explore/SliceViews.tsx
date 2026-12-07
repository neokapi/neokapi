// The drawings of a slice whose axis is not a set of categories (Apache-2.0):
// an ordered axis as steps from left to right, a range as bands as wide as
// their blocks. Each tile is a button that narrows the slice to its value.

import { Fragment } from "react";
import { cn } from "@neokapi/ui-primitives";
import { t } from "@neokapi/i18n-react/runtime";
import { ChevronRight } from "lucide-react";
import type { MapAxis, MapTile } from "../types";
import { sliceValueLabel } from "./labels";
import { tileTone } from "./model";
import { tileClass } from "./ProjectMap";

export interface SliceViewProps {
  tiles: readonly MapTile[];
  axis?: MapAxis;
  /** Called when a tile is tapped, the "not set" tile included. */
  onOpen: (tile: MapTile) => void;
}

/** A tile's blocks, files and anything that needs a look, as one line of counts. */
export function TileCounts({ tile, className }: { tile: MapTile; className?: string }) {
  const over = tile.health?.over_limit ?? 0;
  const stale = tile.health?.stale ?? 0;
  const review = tile.health?.awaiting_review ?? 0;
  return (
    <span
      className={cn(
        "flex flex-wrap gap-x-2 text-[11px] text-muted-foreground tabular-nums",
        className,
      )}
    >
      <span>{t("{count, plural, one {# block} other {# blocks}}", { count: tile.blocks })}</span>
      {tile.files !== undefined && (
        <span>{t("{count, plural, one {# file} other {# files}}", { count: tile.files })}</span>
      )}
      {over > 0 && (
        <span className="text-destructive">{t("{count} over a limit", { count: over })}</span>
      )}
      {stale > 0 && (
        <span className="text-warning-ink">{t("{count} stale", { count: stale })}</span>
      )}
      {review > 0 && <span>{t("{count} to review", { count: review })}</span>}
    </span>
  );
}

function largestOf(tiles: readonly MapTile[]): number {
  return tiles.reduce((m, tile) => Math.max(m, tile.blocks), 0);
}

/** The files on no value of the axis, drawn apart from the values. Tapping it keeps them. */
export function NotSet({
  tile,
  axis,
  onOpen,
  className,
}: {
  tile: MapTile;
  axis?: MapAxis;
  onOpen: (tile: MapTile) => void;
  className?: string;
}) {
  return (
    <button
      type="button"
      onClick={() => onOpen(tile)}
      data-testid="map-tile"
      data-value=""
      data-tone="empty"
      className={cn(
        "flex w-full flex-col gap-1 rounded-md border border-dashed bg-muted/40 p-2 text-left text-sm text-foreground transition-shadow hover:shadow-md focus-visible:outline-2 focus-visible:outline-ring",
        className,
      )}
      title={t("Files with no value on this axis")}
    >
      <span className="font-medium">{sliceValueLabel(tile, axis)}</span>
      <TileCounts tile={tile} />
    </button>
  );
}

/**
 * An ordered axis as a sequence: one step per value in the declared order,
 * left to right, with a bar under each step as long as its share of the
 * largest. The steps wrap on a narrow screen.
 */
export function SequenceView({ tiles, axis, onOpen }: SliceViewProps) {
  const valued = tiles.filter((tile) => tile.value);
  const unset = tiles.filter((tile) => !tile.value);
  const largest = largestOf(valued);
  return (
    <div className="flex flex-col gap-3" data-testid="slice-sequence">
      <ol className="flex flex-wrap items-stretch gap-y-2">
        {valued.map((tile, i) => (
          <Fragment key={tile.value}>
            <li className="flex min-w-40 flex-1">
              <button
                type="button"
                onClick={() => onOpen(tile)}
                data-testid="map-tile"
                data-value={tile.value}
                data-tone={tileTone(tile)}
                title={`${sliceValueLabel(tile, axis)} · ${tile.blocks}`}
                className={cn(
                  "flex w-full flex-col gap-2 rounded-md p-3 text-left text-sm text-foreground transition-shadow hover:shadow-md focus-visible:outline-2 focus-visible:outline-ring",
                  tileClass(tile, largest),
                )}
              >
                <span className="flex items-baseline gap-2">
                  <span className="text-[11px] text-muted-foreground tabular-nums">{i + 1}</span>
                  <span className="truncate font-medium" translate="no">
                    {sliceValueLabel(tile, axis)}
                  </span>
                </span>
                <span className="h-1.5 w-full overflow-hidden rounded-full bg-background/60">
                  <span
                    className="block h-full rounded-full bg-sky-600/60"
                    style={{ width: `${largest > 0 ? (tile.blocks / largest) * 100 : 0}%` }}
                  />
                </span>
                <TileCounts tile={tile} />
              </button>
            </li>
            {i < valued.length - 1 && (
              <li aria-hidden className="flex items-center px-1 text-muted-foreground">
                <ChevronRight className="size-4" />
              </li>
            )}
          </Fragment>
        ))}
      </ol>
      {unset.map((tile) => (
        <NotSet key="unset" tile={tile} axis={axis} onOpen={onOpen} />
      ))}
    </div>
  );
}

/**
 * A range axis as bands: one per interval, in order of its lower bound, each
 * as wide as its share of the blocks and labelled by its interval and unit.
 * A band too narrow to read keeps a minimum width; its counts are in its title.
 */
export function BandsView({ tiles, axis, onOpen }: SliceViewProps) {
  const valued = tiles.filter((tile) => tile.value);
  const unset = tiles.filter((tile) => !tile.value);
  const largest = largestOf(valued);
  return (
    <div className="flex flex-col gap-3" data-testid="slice-bands">
      <div className="flex h-32 w-full gap-1">
        {valued.map((tile) => (
          <button
            key={tile.value}
            type="button"
            onClick={() => onOpen(tile)}
            data-testid="map-tile"
            data-value={tile.value}
            data-tone={tileTone(tile)}
            title={`${sliceValueLabel(tile, axis)} · ${tile.blocks}`}
            className={cn(
              "flex min-w-14 flex-col justify-between gap-1 overflow-hidden rounded-md p-2 text-left text-sm text-foreground transition-shadow hover:shadow-md focus-visible:outline-2 focus-visible:outline-ring",
              tileClass(tile, largest),
            )}
            style={{ flexGrow: Math.max(tile.blocks, 0), flexBasis: 0 }}
          >
            <span className="line-clamp-2 font-medium" translate="no">
              {sliceValueLabel(tile, axis)}
            </span>
            <TileCounts tile={tile} />
          </button>
        ))}
      </div>
      {unset.map((tile) => (
        <NotSet key="unset" tile={tile} axis={axis} onOpen={onOpen} />
      ))}
    </div>
  );
}
