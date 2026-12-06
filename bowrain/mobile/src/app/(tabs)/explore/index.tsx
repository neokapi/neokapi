// Explore: the project's map. The project is the one the person last opened,
// shared with the Activity tab, and the button at the top picks another. A
// search finds a term by its wording. The lens chips choose what the map
// shows; Places, the points of the project (product × channel), is the one
// built. The map's tiles are sized by blocks and outlined by state, and the
// "Needs a look" shelf lists the places with anything over a limit or stale,
// most pressing first. Tapping a tile or a card opens that place's page.
import type { Concept, MapTile } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQueryClient } from "@tanstack/react-query";
import { router } from "expo-router";
import { useState } from "react";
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
import { useTranslation } from "react-i18next";
import { useCSSVariable } from "uniwind";

import {
  ExploreMap,
  MapLegend,
  tileName,
  toneOutline,
  useToneColors,
} from "../../../components/explore/ExploreMap";
import { Chip, KindIcon } from "../../../components/explore/parts";
import { QueryState } from "../../../components/List";
import { needsALook, openNode, tileRef, useExploreMap, useTermSearch } from "../../../lib/explore";
import { usePullRefresh } from "../../../lib/pullRefresh";
import { useRecentProject, type RecentProject } from "../../../lib/recentProject";
import { tileTone } from "@neokapi/context-explorer/explore/model.ts";

function openPicker() {
  router.push("/explore/pick");
}

/** The button that names the mapped project and picks another. */
function ProjectButton({ name }: { name: string }) {
  const { t } = useTranslation();
  const primary = useCSSVariable("--color-primary");
  return (
    <View className="flex-row px-4 pt-2">
      <Pressable
        testID="explore-project"
        accessibilityRole="button"
        accessibilityLabel={t("activity.projectLabel", { name })}
        accessibilityHint={t("explore.pickHint")}
        onPress={openPicker}
        className="bg-card border-border min-h-11 max-w-full flex-row items-center gap-2 rounded-full border px-3.5 active:opacity-70"
      >
        <Ionicons name="folder-open-outline" size={17} color={String(primary)} />
        <Text className="text-foreground shrink text-base font-medium" numberOfLines={1}>
          {name}
        </Text>
        <Ionicons name="chevron-down" size={15} color={String(primary)} />
      </Pressable>
    </View>
  );
}

/** The lenses: what the map is drawn by. Places is the one built. */
const LENSES = ["places", "terms", "voices", "people", "time"] as const;

function Lenses() {
  const { t } = useTranslation();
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
          label={t(`explore.lens.${lens}`)}
          selected={lens === "places"}
          disabled={lens !== "places"}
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
  const { t } = useTranslation();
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
          placeholder={t("explore.searchPlaceholder")}
          placeholderTextColor={String(muted)}
          accessibilityLabel={t("explore.searchPlaceholder")}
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
            {found.isError ? t("common.loadFailed") : t("explore.noTerms")}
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
function LookCard({ tile, onOpen }: { tile: MapTile; onOpen: () => void }) {
  const { t } = useTranslation();
  const c = useToneColors();
  const tone = tileTone(tile);
  const name = tileName(tile, t("explore.projectDefault"));
  const h = tile.health ?? {};
  const counts = [
    h.over_limit ? t("explore.overLimitCount", { count: h.over_limit }) : null,
    h.stale ? t("explore.staleCount", { count: h.stale }) : null,
    h.awaiting_review ? t("explore.awaitingCount", { count: h.awaiting_review }) : null,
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
  const { t } = useTranslation();
  const qc = useQueryClient();
  const { width } = useWindowDimensions();
  const scope = { workspace: recent.ws, project: recent.project };
  const map = useExploreMap(scope);
  const pull = usePullRefresh(() =>
    qc.invalidateQueries({ queryKey: ["explore-map", recent.ws, recent.project] }),
  );
  const look = needsALook(map.data);
  const tiles = map.data?.tiles ?? [];
  const mapWidth = width - 32;
  const open = (tile: MapTile) => {
    const ref = tileRef(tile);
    if (ref) openNode(recent.ws, recent.project, ref);
  };

  return (
    <ScrollView
      testID="explore-scroll"
      contentInsetAdjustmentBehavior="automatic"
      keyboardShouldPersistTaps="handled"
      contentContainerClassName="gap-4 pb-10"
      refreshControl={<RefreshControl refreshing={pull.refreshing} onRefresh={pull.onRefresh} />}
    >
      <ProjectButton name={recent.name ?? recent.project} />
      <TermSearch recent={recent} />
      <Lenses />
      {map.data ? (
        <>
          {tiles.length === 0 ? (
            <Text className="text-muted-foreground px-5 text-base">{t("explore.emptyMap")}</Text>
          ) : (
            <View className="gap-2">
              <View className="px-4">
                <ExploreMap
                  tiles={tiles}
                  width={mapWidth}
                  height={Math.round(mapWidth * 0.8)}
                  onOpen={open}
                />
              </View>
              <MapLegend />
            </View>
          )}
          <View className="gap-2.5">
            <View className="flex-row items-baseline gap-2 px-5">
              <Text accessibilityRole="header" className="text-foreground text-lg font-semibold">
                {t("explore.needsALook")}
              </Text>
              <Text className="text-muted-foreground text-base tabular-nums">{look.length}</Text>
            </View>
            {look.length === 0 ? (
              <Text className="text-muted-foreground px-5 text-base">
                {t("explore.allSettled")}
              </Text>
            ) : (
              <ScrollView
                horizontal
                showsHorizontalScrollIndicator={false}
                contentContainerClassName="gap-3 px-4"
                testID="explore-look"
              >
                {look.map((tile) => (
                  <LookCard key={tile.ref.id} tile={tile} onOpen={() => open(tile)} />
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
  const { t } = useTranslation();
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <View className="items-center gap-3 px-8 pt-24">
      <Ionicons name="map-outline" size={44} color={String(muted)} />
      <Text className="text-foreground text-center text-lg font-semibold">
        {t("activity.noProject")}
      </Text>
      <Pressable
        testID="explore-pick"
        accessibilityRole="button"
        onPress={openPicker}
        className="bg-primary mt-2 min-h-11 justify-center rounded-full px-5 active:opacity-80"
      >
        <Text className="text-primary-foreground text-base font-semibold">
          {t("activity.pick")}
        </Text>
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
