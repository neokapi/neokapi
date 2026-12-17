// The project map: one tile per point (product × channel), per file inside
// one point, or per value of the axis a slice is grouped by. A tile's area is its block count and its state comes from the
// server's health counts, read through the shared model's tileTone, in the
// colours Bowrain web uses: over a limit draws a red outline, stale an amber
// one on an amber fill; any other tile is tinted by its share of the largest. Tapping a tile opens
// it. Plain views with absolute positions; the layout is src/lib/treemap.ts.
import type { MapTile } from "@neokapi/bowrain-client";
import { tileTint, tileTone, type TileTone } from "@neokapi/context-explorer/explore/model.ts";
import { useMemo } from "react";
import { Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { toneLabel } from "../../lib/labels";
import { useCSSVariable } from "uniwind";

import { pointName } from "../../lib/explore";
import { inset, mixHex, squarify } from "../../lib/treemap";

/** The smallest share of the map a tile gets, so a small point stays tappable. */
const MIN_SHARE = 0.04;
const TINTS = [0, 0.12, 0.25, 0.4, 0.55];

export interface ToneColors {
  paper: string;
  accent: string;
  ink: string;
  over: string;
  stale: string;
  muted: string;
  staleFill: string;
}

export function useToneColors(): ToneColors {
  const v = useCSSVariable([
    "--color-card",
    "--color-primary",
    "--color-foreground",
    "--color-reject",
    "--color-prism-2",
    "--color-muted",
    "--color-warning",
  ]);
  const at = (i: number, fb: string) => (typeof v[i] === "string" ? (v[i] as string) : fb);
  return {
    paper: at(0, "#ffffff"),
    accent: at(1, "#0060c1"),
    ink: at(2, "#192029"),
    over: at(3, "#dc2626"),
    stale: at(4, "#dbb155"),
    muted: at(5, "#ecf1f5"),
    staleFill: at(6, "#fef3c7"),
  };
}

/** The outline a tile's state draws, or none for a settled or empty tile. */
export function toneOutline(tone: TileTone, c: ToneColors): string | undefined {
  switch (tone) {
    case "over_limit":
      return c.over;
    case "stale":
      return c.stale;
    default:
      return undefined;
  }
}

/** A tile's fill: muted when empty, amber when stale, else tinted by its share of the largest. */
export function tileFill(tile: MapTile, largest: number, c: ToneColors): string {
  const tone = tileTone(tile);
  if (tone === "empty") return c.muted;
  if (tone === "stale") return c.staleFill;
  return mixHex(c.paper, c.accent, TINTS[tileTint(tile.blocks, largest)]);
}

/** A tile's name: a point by its axes, a file by its last segment. */
export function tileName(tile: MapTile, projectDefault: string): string {
  if (tile.ref.kind === "point") return pointName(tile.ref.id, projectDefault);
  if (tile.ref.kind === "document") return tile.ref.id.split("/").pop() ?? tile.ref.id;
  return tile.ref.label || tile.ref.id || projectDefault;
}

export function ExploreMap({
  tiles,
  width,
  height,
  onOpen,
  nameOf,
  isDisabled,
  minShare = MIN_SHARE,
}: {
  tiles: MapTile[];
  width: number;
  height: number;
  onOpen: (tile: MapTile) => void;
  /** A tile's name, when it is not the point's or the file's. */
  nameOf?: (tile: MapTile) => string;
  /** A tile a tap does nothing for. */
  isDisabled?: (tile: MapTile) => boolean;
  /** The smallest share of the map a tile gets. */
  minShare?: number;
}) {
  const c = useToneColors();
  const num = useMemo(() => new Intl.NumberFormat(activeLocale()), [activeLocale()]);
  const largest = tiles.reduce((m, tile) => Math.max(m, tile.blocks), 0);
  const total = tiles.reduce((s, tile) => s + tile.blocks, 0);
  const blocks = (tile: MapTile) =>
    t("{count, plural, one {{count} block} other {{count} blocks}}", { count: tile.blocks });
  const state = (tone: TileTone) => toneLabel(tone);
  const placed = useMemo(
    () =>
      squarify(tiles, (tile) => Math.max(tile.blocks, total * minShare, 1), {
        x: 0,
        y: 0,
        w: width,
        h: height,
      }),
    [tiles, total, width, height, minShare],
  );
  return (
    <View testID="explore-map" style={{ width, height }}>
      {placed.map((p) => {
        const tile = p.item;
        const tone = tileTone(tile);
        const outline = toneOutline(tone, c);
        const fill = tileFill(tile, largest, c);
        const rect = inset(p, 2);
        const name = nameOf ? nameOf(tile) : tileName(tile, t("Project default"));
        const disabled = isDisabled?.(tile) ?? false;
        const full = rect.w >= 72 && rect.h >= 44;
        const nameOnly = !full && rect.w >= 40 && rect.h >= 20;
        return (
          <Pressable
            key={`${tile.ref.kind}:${tile.ref.id}`}
            testID={`explore-tile-${tile.ref.id || "default"}`}
            accessibilityRole="button"
            accessibilityState={{ disabled }}
            accessibilityLabel={t("{name}, {blocks}, {state}", {
              name,
              blocks: blocks(tile),
              state: state(tone),
            })}
            disabled={disabled}
            onPress={() => onOpen(tile)}
            style={{
              position: "absolute",
              left: rect.x,
              top: rect.y,
              width: rect.w,
              height: rect.h,
              backgroundColor: fill,
              borderColor: outline,
              borderWidth: outline ? 2.5 : 0,
              borderRadius: 6,
              padding: full || nameOnly ? 6 : 0,
              overflow: "hidden",
            }}
          >
            {full || nameOnly ? (
              <Text numberOfLines={2} style={{ color: c.ink }} className="text-sm font-semibold">
                {name}
              </Text>
            ) : null}
            {full ? (
              <Text numberOfLines={1} style={{ color: c.ink }} className="text-xs opacity-75">
                {num.format(tile.blocks)}
              </Text>
            ) : null}
          </Pressable>
        );
      })}
    </View>
  );
}

/** The key under the map: a settled tile, then each state that asks for a look. */
export function MapLegend() {
  const c = useToneColors();
  const rows: { tone: TileTone; color: string; fill: string }[] = [
    { tone: "settled", color: "transparent", fill: mixHex(c.paper, c.accent, TINTS[3]) },
    { tone: "stale", color: c.stale, fill: c.staleFill },
    { tone: "over_limit", color: c.over, fill: c.paper },
  ];
  return (
    <View className="flex-row flex-wrap gap-x-4 gap-y-1 px-5">
      {rows.map((r) => (
        <View key={r.tone} className="flex-row items-center gap-1.5">
          <View
            style={{
              width: 14,
              height: 14,
              borderRadius: 3,
              borderWidth: 2.5,
              borderColor: r.color,
              backgroundColor: r.fill,
            }}
          />
          <Text className="text-muted-foreground text-sm">{toneLabel(r.tone)}</Text>
        </View>
      ))}
    </View>
  );
}
