// Explore: the project's map. The project is the one the person last opened,
// shared with the Activity tab, and the button at the top picks another. A
// search finds a term by its wording. The lens chips choose what the map
// is drawn by: Places, terms, voice profiles, people or time. The filters
// chosen on Places narrow every lens. On Places, "Group by" picks the axis the map's tiles
// are the values of (brand, market, collection, file, any axis the project's
// files sit on), and tapping a tile filters to its value and groups by the
// next axis; the trail above the map holds the filters. The tiles are sized
// by blocks and outlined by state, and the "Needs a look" shelf lists the
// tiles of the slice with anything over a limit or stale, most pressing
// first. A file's tile opens its page. A server older than slices answers
// with the map of points, drawn as before, where a tile opens its place.
// The other lenses are drawn by LensView from the server's lens answer.
import type { Concept, MapTile } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQueryClient } from "@tanstack/react-query";
import { router } from "expo-router";
import { useEffect, useState } from "react";
import {
  ActivityIndicator,
  Pressable,
  RefreshControl,
  ScrollView,
  Text,
  TextInput,
  useWindowDimensions,
  View,
} from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import {
  ExploreMap,
  MapLegend,
  tileName,
  toneOutline,
  useToneColors,
} from "../../../components/explore/ExploreMap";
import { LensView } from "../../../components/explore/LensView";
import { Chip, KindIcon } from "../../../components/explore/parts";
import { QueryState } from "../../../components/List";
import { ProjectButton } from "../../../components/ProjectPicker";
import {
  AxisPicker,
  BandsView,
  FilterTrail,
  PlaceGroupsView,
  SequenceView,
  SLICE_MIN_SHARE,
  valueName,
} from "../../../components/explore/SliceViews";
import {
  needsALook,
  openNode,
  tileRef,
  useExploreSlice,
  useTermSearch,
} from "../../../lib/explore";
import { lensLabel } from "../../../lib/labels";
import { openPeriod } from "../../../lib/lens";
import { defaultGroup, isSlice, tapTile, type SliceFilter } from "../../../lib/slice";
import { usePullRefresh } from "../../../lib/pullRefresh";
import { useRecentProject, type RecentProject } from "../../../lib/recentProject";
import { tileTone } from "@neokapi/context-explorer/explore/model.ts";

function openPicker() {
  router.push("/explore/pick");
}

/** The lenses: what the map is drawn by. */
const LENSES = ["places", "terms", "voices", "people", "time"] as const;
type ExploreLens = (typeof LENSES)[number];

function Lenses({
  selected,
  onSelect,
}: {
  selected: ExploreLens;
  onSelect: (lens: ExploreLens) => void;
}) {
  return (
    <ScrollView
      horizontal
      showsHorizontalScrollIndicator={false}
      contentContainerClassName="gap-2 px-4"
      testID="explore-lenses"
    >
      {LENSES.map((lens) => (
        <Chip
          key={lens}
          testID={`explore-lens-${lens}`}
          label={lensLabel(lens)}
          selected={lens === selected}
          onPress={() => onSelect(lens)}
        />
      ))}
    </ScrollView>
  );
}

/** A concept's name: its first term. */
function conceptName(c: Concept): string {
  return c.terms[0]?.text ?? c.id;
}

/** The search field and, below it, the terms whose wording matches. */
function TermSearch({ recent }: { recent: RecentProject }) {
  const muted = useCSSVariable("--color-muted-foreground");
  const [q, setQ] = useState("");
  const scope = { workspace: recent.ws, project: recent.project };
  const found = useTermSearch(scope, q);
  const searching = q.trim().length >= 2;
  return (
    <View className="gap-1 px-4">
      <View className="bg-card border-border min-h-11 flex-row items-center gap-2 rounded-xl border px-3">
        <Ionicons name="search" size={17} color={String(muted)} />
        <TextInput
          testID="explore-search"
          value={q}
          onChangeText={setQ}
          placeholder="Find a term"
          placeholderTextColor={String(muted)}
          accessibilityLabel="Find a term"
          autoCapitalize="none"
          autoCorrect={false}
          returnKeyType="search"
          clearButtonMode="while-editing"
          className="text-foreground min-h-11 flex-1 text-base"
        />
      </View>
      {searching ? (
        found.isPending ? (
          <View className="items-center p-3">
            <ActivityIndicator />
          </View>
        ) : (found.data ?? []).length === 0 ? (
          <Text className="text-muted-foreground px-2 py-3 text-base">
            {found.isError
              ? t("Could not load this. Check your connection.")
              : t("No term matches")}
          </Text>
        ) : (
          <View className="bg-card overflow-hidden rounded-xl">
            {(found.data ?? []).slice(0, 8).map((c, i) => (
              <Pressable
                key={c.id}
                testID={`explore-term-${c.id}`}
                accessibilityRole="button"
                onPress={() =>
                  openNode(recent.ws, recent.project, {
                    kind: "concept",
                    id: c.id,
                    label: conceptName(c),
                  })
                }
                className={`min-h-11 flex-row items-center gap-2 px-3 py-2.5 active:opacity-70 ${
                  i > 0 ? "border-border border-t" : ""
                }`}
              >
                <KindIcon kind="concept" />
                <Text className="text-foreground flex-1 text-base" numberOfLines={1}>
                  {conceptName(c)}
                </Text>
                {c.domain ? (
                  <Text className="text-muted-foreground text-sm" numberOfLines={1}>
                    {c.domain}
                  </Text>
                ) : null}
              </Pressable>
            ))}
          </View>
        )
      ) : null}
    </View>
  );
}

/** A place in the "Needs a look" shelf: its name, its state and its counts. */
function LookCard({ tile, name, onOpen }: { tile: MapTile; name: string; onOpen: () => void }) {
  const c = useToneColors();
  const tone = tileTone(tile);
  const h = tile.health ?? {};
  const counts = [
    h.over_limit
      ? t("{count, plural, one {{count} over a limit} other {{count} over a limit}}", {
          count: h.over_limit,
        })
      : null,
    h.stale
      ? t("{count, plural, one {{count} stale} other {{count} stale}}", { count: h.stale })
      : null,
    h.awaiting_review
      ? t("{count, plural, one {{count} awaiting review} other {{count} awaiting review}}", {
          count: h.awaiting_review,
        })
      : null,
  ].filter(Boolean);
  return (
    <Pressable
      testID={`explore-look-${tile.ref.id || "default"}`}
      accessibilityRole="button"
      onPress={onOpen}
      style={{ width: 200, borderColor: toneOutline(tone, c) ?? c.muted }}
      className="bg-card min-h-24 gap-1 rounded-2xl border-2 p-3.5 active:opacity-70"
    >
      <Text className="text-foreground text-base font-semibold" numberOfLines={2}>
        {name}
      </Text>
      {counts.map((line) => (
        <Text key={line} className="text-muted-foreground text-sm" numberOfLines={1}>
          {line}
        </Text>
      ))}
    </Pressable>
  );
}

function ProjectMap({ recent }: { recent: RecentProject }) {
  const qc = useQueryClient();
  const { width } = useWindowDimensions();
  const scope = { workspace: recent.ws, project: recent.project };
  const [groupBy, setGroupBy] = useState<string | undefined>();
  const [filters, setFilters] = useState<SliceFilter[]>([]);
  const [lens, setLens] = useState<ExploreLens>("places");
  const map = useExploreSlice(scope, groupBy, filters);
  const pull = usePullRefresh(() =>
    qc.invalidateQueries({ queryKey: ["explore-map", recent.ws, recent.project] }),
  );
  const data = map.data;
  const slice = isSlice(data) ? data : undefined;
  // The first answer names the axes; the map opens on the coarsest that
  // splits the project.
  const opening = slice && groupBy === undefined ? defaultGroup(slice.axes) : undefined;
  useEffect(() => {
    if (opening !== undefined && opening !== slice?.group_by) setGroupBy(opening);
  }, [opening, slice?.group_by]);
  const look = needsALook(data);
  const tiles = data?.tiles ?? [];
  const mapWidth = width - 32;
  const mapHeight = Math.round(mapWidth * 0.8);
  const nameOf = (tile: MapTile) =>
    slice ? valueName(tile, slice.axis) : tileName(tile, t("Project default"));
  const action = (tile: MapTile) => (slice ? tapTile(slice, filters, tile, nameOf(tile)) : null);
  const isDisabled = (tile: MapTile) => action(tile)?.kind === "none";
  const open = (tile: MapTile) => {
    const a = action(tile);
    if (a?.kind === "filter") {
      setFilters(a.filters);
      setGroupBy(a.groupBy);
      return;
    }
    const ref = a?.kind === "open" ? a.ref : a ? undefined : tileRef(tile);
    if (ref) openNode(recent.ws, recent.project, ref);
  };
  const draw = { tiles, width: mapWidth, height: mapHeight, nameOf, onOpen: open, isDisabled };
  const kind = slice?.axis?.kind ?? "category";
  const settling = map.isPlaceholderData || (opening !== undefined && opening !== slice?.group_by);

  return (
    <ScrollView
      testID="explore-scroll"
      contentInsetAdjustmentBehavior="automatic"
      keyboardShouldPersistTaps="handled"
      contentContainerClassName="gap-4 pb-10"
      refreshControl={<RefreshControl refreshing={pull.refreshing} onRefresh={pull.onRefresh} />}
    >
      <ProjectButton
        testID="explore-project"
        name={recent.name ?? recent.project}
        hint="Shows the map of another project"
        onPress={openPicker}
      />
      <TermSearch recent={recent} />
      <Lenses selected={lens} onSelect={setLens} />
      {slice && lens === "places" ? (
        <AxisPicker
          axes={slice.axes}
          selected={groupBy ?? slice.group_by}
          onSelect={(axis) => setGroupBy(axis)}
        />
      ) : null}
      {slice ? (
        <FilterTrail
          filters={filters}
          axes={slice.axes}
          onRemove={(axis) => setFilters(filters.filter((f) => f.axis !== axis))}
          onClear={() => setFilters([])}
        />
      ) : null}
      {lens !== "places" ? (
        <LensView
          scope={scope}
          lens={lens}
          filters={filters}
          width={mapWidth}
          onOpenPeriod={(tile) => openPeriod(recent.ws, recent.project, tile, filters, slice?.axes)}
        />
      ) : data ? (
        <>
          {tiles.length === 0 ? (
            <Text className="text-muted-foreground px-5 text-base">
              Nothing pushed to this project yet
            </Text>
          ) : (
            <View
              testID="explore-tiles"
              className="gap-2"
              style={{ opacity: settling ? 0.5 : 1 }}
              pointerEvents={settling ? "none" : "auto"}
              accessibilityState={{ busy: settling }}
            >
              {slice?.axis?.unit ? (
                <Text className="text-muted-foreground px-5 text-sm">
                  {t("In {unit}", { unit: slice.axis.unit })}
                </Text>
              ) : null}
              <View className="px-4">
                {kind === "ordered" ? (
                  <SequenceView {...draw} />
                ) : kind === "range" ? (
                  <BandsView {...draw} />
                ) : kind === "geo" ? (
                  <PlaceGroupsView {...draw} />
                ) : (
                  <ExploreMap
                    {...draw}
                    nameOf={slice ? nameOf : undefined}
                    minShare={slice ? SLICE_MIN_SHARE : undefined}
                  />
                )}
              </View>
              <MapLegend />
            </View>
          )}
          <View className="gap-2.5">
            <View className="flex-row items-baseline gap-2 px-5">
              <Text accessibilityRole="header" className="text-foreground text-lg font-semibold">
                Needs a look
              </Text>
              <Text className="text-muted-foreground text-base tabular-nums">{look.length}</Text>
            </View>
            {look.length === 0 ? (
              <Text className="text-muted-foreground px-5 text-base">
                Nothing over a limit or stale
              </Text>
            ) : (
              <ScrollView
                horizontal
                showsHorizontalScrollIndicator={false}
                contentContainerClassName="gap-3 px-4"
                testID="explore-look"
              >
                {look.map((tile) => (
                  <LookCard
                    key={`${tile.ref.kind}:${tile.ref.id}`}
                    tile={tile}
                    name={nameOf(tile)}
                    onOpen={() => open(tile)}
                  />
                ))}
              </ScrollView>
            )}
          </View>
        </>
      ) : (
        <QueryState query={map} />
      )}
    </ScrollView>
  );
}

function NoProject() {
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <View className="items-center gap-3 px-8 pt-24">
      <Ionicons name="map-outline" size={44} color={String(muted)} />
      <Text className="text-foreground text-center text-lg font-semibold">No project chosen</Text>
      <Pressable
        testID="explore-pick"
        accessibilityRole="button"
        onPress={openPicker}
        className="bg-primary mt-2 min-h-11 justify-center rounded-full px-5 active:opacity-80"
      >
        <Text className="text-primary-foreground text-base font-semibold">Choose a project</Text>
      </Pressable>
    </View>
  );
}

export default function Explore() {
  const recent = useRecentProject();
  return (
    <View collapsable={false} className="bg-background flex-1">
      {recent ? (
        <ProjectMap key={`${recent.ws}/${recent.project}`} recent={recent} />
      ) : (
        <NoProject />
      )}
    </View>
  );
}
