// The parts of a slice of the project map: the "Group by" row, the trail of
// filters, and a drawing for each kind of axis. A category or structure axis
// (collection, file) draws as the treemap; an ordered axis as a sequence in
// its declared order; a range as bands whose height follows the blocks; a geo
// axis as tiles grouped under the places that hold them (the app draws no
// map, which would need a native SVG module). The server orders the tiles for
// the kind, and these draw them in that order.
import type { MapAxis, MapTile } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { tileTone } from "@neokapi/context-explorer/explore/model.ts";
import type { TFunction } from "i18next";
import { useMemo } from "react";
import { Pressable, ScrollView, Text, View } from "react-native";
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

import { KNOWN_AXES, placeGroups, placeName, rangeBounds, type SliceFilter } from "../../lib/slice";
import { ExploreMap, tileFill, toneOutline, useToneColors } from "./ExploreMap";
import { Chip } from "./parts";

/** An axis's name: the recipe's label, the app's name for a known axis, or the axis itself, capitalised. */
export function axisName(name: string, axes: readonly MapAxis[] | undefined, t: TFunction): string {
  const label = axes?.find((a) => a.name === name)?.label;
  if (label) return label;
  if ((KNOWN_AXES as readonly string[]).includes(name)) return t(`explore.axis.${name}`);
  return name.charAt(0).toUpperCase() + name.slice(1);
}

/** A range value as a person reads it: 13–17, 18 and over, up to 12. */
export function rangeName(value: string, t: TFunction): string {
  const { lo, hi } = rangeBounds(value);
  if (lo && hi) return lo === hi ? lo : t("explore.range.between", { lo, hi });
  if (lo) return t("explore.range.from", { lo });
  if (hi) return t("explore.range.upTo", { hi });
  return value;
}

/** A slice tile's name: a file by its last segment, a place by its name, Not set for the empty value. */
export function valueName(tile: MapTile, axis: MapAxis | undefined, t: TFunction): string {
  if (tile.ref.kind === "document") return tile.ref.id.split("/").pop() ?? tile.ref.id;
  const value = tile.value ?? tile.ref.id;
  if (value === "") return t("explore.notSet");
  if (tile.place?.name) return tile.place.name;
  if (tile.ref.label) return tile.ref.label;
  if (axis?.kind === "range") return rangeName(value, t);
  return value;
}

/** The "Group by" row: one chip per axis the slice can be grouped by. */
export function AxisPicker({
  axes,
  selected,
  onSelect,
}: {
  axes: readonly MapAxis[];
  selected: string | undefined;
  onSelect: (axis: string) => void;
}) {
  const { t } = useTranslation();
  return (
    <View className="gap-1.5">
      <Text className="text-muted-foreground px-5 text-sm font-medium">{t("explore.groupBy")}</Text>
      <ScrollView
        horizontal
        showsHorizontalScrollIndicator={false}
        contentContainerClassName="gap-2 px-4"
        testID="explore-axes"
      >
        {axes.map((a) => (
          <Chip
            key={a.name}
            testID={`explore-axis-${a.name}`}
            label={axisName(a.name, axes, t)}
            selected={a.name === selected}
            onPress={() => onSelect(a.name)}
          />
        ))}
      </ScrollView>
    </View>
  );
}

/** One filter in the trail; tapping it removes it. */
function FilterChip({
  label,
  onRemove,
  testID,
}: {
  label: string;
  onRemove: () => void;
  testID: string;
}) {
  const { t } = useTranslation();
  const ink = useCSSVariable("--color-foreground");
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      accessibilityLabel={t("explore.removeFilter", { filter: label })}
      onPress={onRemove}
      className="bg-card border-primary min-h-11 flex-row items-center gap-1.5 rounded-full border px-3.5 active:opacity-70"
    >
      <Text numberOfLines={1} className="text-foreground text-sm font-medium">
        {label}
      </Text>
      <Ionicons name="close" size={15} color={String(ink)} />
    </Pressable>
  );
}

/**
 * The filters, coarsest first, after the whole project: "Whole project ›
 * brand: kapimart › mode: reference". Each filter's chip removes it; the first
 * chip removes them all.
 */
export function FilterTrail({
  filters,
  axes,
  onRemove,
  onClear,
}: {
  filters: readonly SliceFilter[];
  axes: readonly MapAxis[] | undefined;
  onRemove: (axis: string) => void;
  onClear: () => void;
}) {
  const { t } = useTranslation();
  const muted = useCSSVariable("--color-muted-foreground");
  if (filters.length === 0) return null;
  return (
    <ScrollView
      horizontal
      showsHorizontalScrollIndicator={false}
      contentContainerClassName="items-center gap-1 px-4"
      testID="explore-filters"
    >
      <Chip testID="explore-filters-clear" label={t("explore.wholeProject")} onPress={onClear} />
      {filters.map((f) => (
        <View key={f.axis} className="flex-row items-center gap-1">
          <Ionicons name="chevron-forward" size={14} color={String(muted)} />
          <FilterChip
            testID={`explore-filter-${f.axis}`}
            label={t("explore.filterChip", {
              axis: axisName(f.axis, axes, t),
              value: f.label || f.value,
            })}
            onRemove={() => onRemove(f.axis)}
          />
        </View>
      ))}
    </ScrollView>
  );
}

interface DrawProps {
  tiles: MapTile[];
  width: number;
  height: number;
  nameOf: (tile: MapTile) => string;
  onOpen: (tile: MapTile) => void;
  isDisabled: (tile: MapTile) => boolean;
}

/** The accessibility label of a tile drawn outside the treemap. */
function useTileLabel() {
  const { t } = useTranslation();
  return (tile: MapTile, name: string) => {
    const blocks = t("explore.blocks", { count: tile.blocks });
    const state = t(`explore.tone.${tileTone(tile)}`);
    return t("explore.tileLabel", { name, blocks, state });
  };
}

/** An ordered axis: its values as steps in declared order, each with a bar for its blocks. */
export function SequenceView({ tiles, nameOf, onOpen, isDisabled }: DrawProps) {
  const { i18n } = useTranslation();
  const c = useToneColors();
  const label = useTileLabel();
  const fmt = useMemo(() => new Intl.NumberFormat(i18n.language), [i18n.language]);
  const largest = tiles.reduce((m, tile) => Math.max(m, tile.blocks), 0);
  return (
    <View testID="explore-sequence" className="gap-0">
      {tiles.map((tile, i) => {
        const name = nameOf(tile);
        const outline = toneOutline(tileTone(tile), c);
        const share = largest > 0 ? tile.blocks / largest : 0;
        const disabled = isDisabled(tile);
        return (
          <View key={`${tile.ref.kind}:${tile.ref.id}`} className="flex-row gap-3">
            <View className="items-center" style={{ width: 28 }}>
              <View
                className="bg-primary items-center justify-center rounded-full"
                style={{ width: 28, height: 28 }}
              >
                <Text className="text-primary-foreground text-sm font-semibold tabular-nums">
                  {i + 1}
                </Text>
              </View>
              {i < tiles.length - 1 ? (
                <View className="bg-border flex-1" style={{ width: 2 }} />
              ) : null}
            </View>
            <Pressable
              testID={`explore-tile-${tile.ref.id || "default"}`}
              accessibilityRole="button"
              accessibilityState={{ disabled }}
              accessibilityLabel={label(tile, name)}
              disabled={disabled}
              onPress={() => onOpen(tile)}
              className="min-h-14 flex-1 gap-1.5 pb-4 active:opacity-70"
            >
              <View className="flex-row items-baseline justify-between gap-2">
                <Text className="text-foreground flex-1 text-base font-semibold" numberOfLines={1}>
                  {name}
                </Text>
                <Text className="text-muted-foreground text-sm tabular-nums">
                  {fmt.format(tile.blocks)}
                </Text>
              </View>
              <View className="bg-muted overflow-hidden rounded-md" style={{ height: 12 }}>
                <View
                  style={{
                    width: `${Math.max(share * 100, 2)}%`,
                    height: "100%",
                    backgroundColor: outline ?? c.accent,
                    borderRadius: 6,
                  }}
                />
              </View>
            </Pressable>
          </View>
        );
      })}
    </View>
  );
}

/**
 * The smallest share of a slice's treemap a tile gets. A slice usually has a
 * few values, one of them often small, and a sliver could not be read or tapped.
 */
export const SLICE_MIN_SHARE = 0.15;

/** The least height of a band, so a small range stays tappable and named. */
const BAND_MIN = 48;

/** A range axis: one band per range, lowest first, its height following its blocks. */
export function BandsView({ tiles, width, height, nameOf, onOpen, isDisabled }: DrawProps) {
  const { i18n } = useTranslation();
  const c = useToneColors();
  const label = useTileLabel();
  const fmt = useMemo(() => new Intl.NumberFormat(i18n.language), [i18n.language]);
  const total = tiles.reduce((s, tile) => s + tile.blocks, 0);
  const largest = tiles.reduce((m, tile) => Math.max(m, tile.blocks), 0);
  const spare = Math.max(height - BAND_MIN * tiles.length, 0);
  return (
    <View testID="explore-bands" style={{ width }} className="gap-1">
      {tiles.map((tile) => {
        const name = nameOf(tile);
        const outline = toneOutline(tileTone(tile), c);
        const h = BAND_MIN + (total > 0 ? Math.round((spare * tile.blocks) / total) : 0);
        const disabled = isDisabled(tile);
        return (
          <Pressable
            key={`${tile.ref.kind}:${tile.ref.id}`}
            testID={`explore-tile-${tile.ref.id || "default"}`}
            accessibilityRole="button"
            accessibilityState={{ disabled }}
            accessibilityLabel={label(tile, name)}
            disabled={disabled}
            onPress={() => onOpen(tile)}
            style={{
              height: h,
              backgroundColor: tileFill(tile, largest, c),
              borderColor: outline,
              borderWidth: outline ? 2.5 : 0,
              borderRadius: 6,
            }}
            className="flex-row items-center justify-between gap-2 px-3 active:opacity-70"
          >
            <Text
              style={{ color: c.ink }}
              className="flex-1 text-base font-semibold"
              numberOfLines={1}
            >
              {name}
            </Text>
            <Text style={{ color: c.ink }} className="text-sm tabular-nums opacity-75">
              {fmt.format(tile.blocks)}
            </Text>
          </Pressable>
        );
      })}
    </View>
  );
}

/** How many places of a group's path the heading shows, nearest last. */
const PATH_SHOWN = 3;

/**
 * A geo axis: the places as tiles, grouped under the places that contain them
 * (World › Europe › Northern Europe), outermost group first. Each group's map
 * takes a height in step with its blocks.
 */
export function PlaceGroupsView({ tiles, width, height, nameOf, onOpen, isDisabled }: DrawProps) {
  const { t } = useTranslation();
  const groups = placeGroups(tiles);
  const total = tiles.reduce((s, tile) => s + tile.blocks, 0);
  return (
    <View testID="explore-places" className="gap-3">
      {groups.map((g) => {
        const names = g.path.map((id) => placeName(id, tiles));
        const shown = names.length > PATH_SHOWN ? ["…", ...names.slice(-PATH_SHOWN)] : names;
        // The outermost places (the world) sit under no heading; the tiles
        // with no place (Not set) under their own.
        const heading =
          g.path.length > 0
            ? shown.join(" › ")
            : g.tiles.some((tile) => tile.place?.path?.length)
              ? ""
              : t("explore.noPlace");
        const h = Math.min(
          height,
          Math.max(72, total > 0 ? Math.round((height * g.blocks) / total) : 72),
        );
        return (
          <View key={g.path.join("/") || "-"} className="gap-1.5">
            {heading ? (
              <Text className="text-muted-foreground text-sm" numberOfLines={1}>
                {heading}
              </Text>
            ) : null}
            <ExploreMap
              tiles={g.tiles}
              width={width}
              height={h}
              onOpen={onOpen}
              nameOf={nameOf}
              isDisabled={isDisabled}
              minShare={SLICE_MIN_SHARE}
            />
          </View>
        );
      })}
    </View>
  );
}
