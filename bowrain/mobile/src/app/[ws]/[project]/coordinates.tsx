// The coordinates map: a treemap of the products and their channels, each
// tile sized by its blocks, shaded by the share established in the languages
// shown, and outlined when it changed since the team last confirmed. What
// changed comes first as chips, the removed points sit under the map, and one
// confirmation records the map for the whole team
// (GET /:ws/:id/review/coordinates, POST /:ws/:id/review/plan/coordinates).
import {
  coordinatesOpen,
  type CoordinateCell,
  type CoordinateChange,
} from "@neokapi/bowrain-client";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Stack, useLocalSearchParams } from "expo-router";
import { useState } from "react";
import { Alert, Pressable, RefreshControl, ScrollView, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import {
  CoordinateCellSheet,
  CoordinatesTreemap,
  shadeSwatches,
  useMapColors,
  ZoomOut,
} from "../../../components/CoordinatesTreemap";
import { QueryState } from "../../../components/List";
import { useColumnWidth } from "../../../components/Pane";
import { useAuth } from "../../../lib/auth";
import { usePullRefresh } from "../../../lib/pullRefresh";
import { languageLabel } from "../../../lib/feed";
import { reviewCoordinatesKey, reviewPlanKey } from "../../../lib/plan";
import { useLargeText } from "../../../lib/textScale";
import { OnlineOnly } from "../../../components/OnlineOnly";
import { useReadState } from "../../../lib/readState";
import { errorText } from "../../../lib/serverError";
import { readable } from "../../../lib/wide";

/** A point's place as a person reads it: product / channel. */
function placeOf(coords: Record<string, string> | undefined): string {
  if (!coords) return "";
  return [coords.product, coords.channel].filter(Boolean).join(" / ");
}

/** A change's chip: what changed, and the place or language it changed at. */
function chipText(change: CoordinateChange, where: string, language: string): string {
  switch (change.kind) {
    case "point_added":
      return t("New: {where}", { where });
    case "point_removed":
      return t("Removed: {where}", { where });
    case "point_moved":
      return t("Moved: {where}", { where });
    case "voice_changed":
      return change.voice ? t("Voice: {where}", { where }) : t("No voice: {where}", { where });
    case "source_only_changed":
      return change.sourceOnly
        ? t("Source only: {where}", { where })
        : t("Now translated: {where}", { where });
    case "language_added":
      return t("Added: {language}", { language });
    case "language_removed":
      return t("Removed: {language}", { language });
  }
}

function ChangeChip({ change, lang }: { change: CoordinateChange; lang: (l: string) => string }) {
  const where = placeOf(change.coordinates) || change.collection || "";
  const text = chipText(change, where, lang(change.locale ?? ""));
  const tone =
    change.kind === "point_removed" || change.kind === "language_removed"
      ? "bg-removed"
      : change.kind === "point_added" || change.kind === "language_added"
        ? "bg-added"
        : "bg-warning";
  return (
    <View className={`rounded-full px-2.5 py-1 ${tone}`}>
      <Text numberOfLines={1} className="text-foreground text-xs">
        {text}
      </Text>
    </View>
  );
}

function Legend({ shown, lang }: { shown: string[]; lang: (l: string) => string }) {
  const colors = useMapColors();
  return (
    <View testID="coordinates-legend" className="gap-2 px-5 pt-3">
      <View className="flex-row flex-wrap items-center gap-x-4 gap-y-2">
        <View className="flex-row items-center gap-1">
          <Text className="text-muted-foreground text-[11px]">0%</Text>
          {shadeSwatches(colors).map((fill, i) => (
            <View
              key={`${fill}-${i}`}
              className="border-border h-3 w-4 rounded-sm border"
              style={{ backgroundColor: fill }}
            />
          ))}
          <Text className="text-muted-foreground text-[11px]">100%</Text>
        </View>
        <View className="flex-row items-center gap-1">
          <View className="h-3 w-4 rounded-sm border-2" style={{ borderColor: colors.added }} />
          <Text className="text-muted-foreground text-[11px]">New</Text>
        </View>
        <View className="flex-row items-center gap-1">
          <View className="h-3 w-4 rounded-sm border-2" style={{ borderColor: colors.changed }} />
          <Text className="text-muted-foreground text-[11px]">Changed</Text>
        </View>
      </View>
      {shown.length > 0 ? (
        <Text className="text-muted-foreground text-xs leading-4">
          {shown.length > 1
            ? t("Shade: share approved in the language furthest behind of {languages}", {
                languages: shown.map(lang).join(", "),
              })
            : t("Shade: share approved in {languages}", {
                languages: shown.map(lang).join(", "),
              })}
        </Text>
      ) : null}
    </View>
  );
}

export default function CoordinatesScreen() {
  // languages narrows the shading to the named target languages,
  // comma-separated; every target language when unset.
  const { ws, project, languages } = useLocalSearchParams<{
    ws: string;
    project: string;
    languages?: string;
  }>();
  const { client } = useAuth();
  const qc = useQueryClient();
  const scope = { workspace: ws, project };
  const [zoom, setZoom] = useState<string | null>(null);
  const [picked, setPicked] = useState<CoordinateCell | null>(null);
  const width = useColumnWidth();
  // At the largest text sizes the confirm label wraps over lines a pill
  // would clip, so the button takes rounded corners instead.
  const { large } = useLargeText();
  const map = useQuery({
    queryKey: reviewCoordinatesKey(ws, project),
    queryFn: ({ signal }) => client.with({ signal }).reviewCoordinates(scope),
  });
  const perms = useQuery({
    queryKey: ["permissions", ws, project],
    queryFn: ({ signal }) => client.with({ signal }).permissions(ws, project),
  });
  const mayManage = perms.data?.permissions.includes("manage_project") ?? false;
  const refresh = () =>
    Promise.all([
      qc.invalidateQueries({ queryKey: reviewCoordinatesKey(ws, project) }),
      qc.invalidateQueries({ queryKey: reviewPlanKey(ws, project) }),
    ]);
  const pull = usePullRefresh(refresh);
  const confirm = useMutation({
    mutationFn: () => client.confirmCoordinates(scope),
    onSuccess: () => void refresh(),
    onError: (e: Error) => Alert.alert(t("That didn't go through"), errorText(e)),
  });

  useReadState(map);
  if (!map.data) {
    return (
      <View className="bg-background flex-1">
        <Stack.Screen options={{ title: t("Your content in context") }} />
        <QueryState query={map} shape="map" size="screen" />
      </View>
    );
  }
  const { coordinates: c, cells } = map.data;
  const lang = (l: string) => languageLabel(l, activeLocale());
  const wanted = languages ? languages.split(",").filter(Boolean) : [];
  const shown =
    wanted.length > 0 ? c.targetLanguages.filter((l) => wanted.includes(l)) : c.targetLanguages;
  const open = coordinatesOpen(c);
  const name = c.confirmedByName || c.confirmedBy;
  const products = [...new Set(cells.map((cell) => cell.product))];
  // One product needs no zooming: its channels fill the map from the start.
  const only = products.length === 1 ? products[0] : null;
  const zoomed = only ?? (zoom !== null && products.includes(zoom) ? zoom : null);
  const mapWidth = Math.max(0, width - 32);
  const mapHeight = Math.min(560, Math.round(mapWidth * 1.15));
  const removed = c.changes.filter((ch) => ch.kind === "point_removed");

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen options={{ title: t("Your content in context") }} />
      <ScrollView
        testID="coordinates-screen"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={`pt-2 pb-10 ${readable}`}
        refreshControl={<RefreshControl {...pull} />}
      >
        <Text testID="coordinates-lead" className="text-foreground px-5 pb-2 text-sm leading-5">
          Check which products, channels and languages your content belongs to. They determine the
          rules, terms and voice that apply to it.
        </Text>
        <Text className="text-muted-foreground px-5 pb-3 text-sm leading-5">
          {t("{source} into {targets}", {
            source: lang(c.sourceLanguage),
            targets: c.targetLanguages.map(lang).join(", ") || "-",
          })}
        </Text>

        <View testID="coordinates-changes" className="mx-4 mb-3 gap-2">
          {!c.confirmed ? (
            <Text className="text-foreground text-sm leading-5">
              Nobody has confirmed this yet. One confirmation is enough for the whole team.
            </Text>
          ) : (
            <>
              <Text className="text-muted-foreground text-xs font-semibold uppercase">
                {name ? t("Since {name} confirmed", { name }) : t("Since the last confirmation")}
              </Text>
              {c.changes.length === 0 ? (
                <Text className="text-foreground text-sm">
                  Nothing changed since the last confirmation.
                </Text>
              ) : (
                <View className="flex-row flex-wrap gap-1.5">
                  {c.changes.map((ch, i) => (
                    <ChangeChip
                      key={`${ch.kind}-${ch.collection ?? ch.locale}-${i}`}
                      change={ch}
                      lang={lang}
                    />
                  ))}
                </View>
              )}
            </>
          )}
        </View>

        {cells.length === 0 ? (
          <Text className="text-muted-foreground px-5 text-sm">
            This project has no collections yet.
          </Text>
        ) : (
          <>
            <View className="min-h-8 justify-center px-4 pb-1">
              {zoomed !== null && only === null ? (
                <ZoomOut product={zoomed} onPress={() => setZoom(null)} />
              ) : (
                <Text className="text-muted-foreground text-xs">
                  {zoomed === null
                    ? t("Tap a product to see its channels.")
                    : t("Tap a channel for its collections.")}
                </Text>
              )}
            </View>
            <View className="px-4">
              <CoordinatesTreemap
                cells={cells}
                languages={shown}
                width={mapWidth}
                height={mapHeight}
                zoomed={zoomed}
                onZoom={setZoom}
                onOpen={setPicked}
              />
            </View>
            <Legend shown={shown} lang={lang} />
          </>
        )}

        {removed.length > 0 ? (
          <View testID="coordinates-removed" className="gap-1 px-5 pt-4">
            <Text className="text-muted-foreground text-xs font-semibold uppercase">Removed</Text>
            {removed.map((ch, i) => (
              <Text key={`${ch.collection}-${i}`} className="text-foreground text-sm">
                {[placeOf(ch.coordinates), ch.collection].filter(Boolean).join(" · ")}
              </Text>
            ))}
          </View>
        ) : null}

        {open && mayManage ? (
          <View className="mx-4 mt-5">
            <OnlineOnly className="min-h-12">
              <Pressable
                testID="coordinates-confirm"
                accessibilityRole="button"
                disabled={confirm.isPending}
                onPress={() =>
                  Alert.alert(
                    t("Confirm"),
                    t(
                      "This confirms it as it is now, for the whole team. You see later changes here.",
                    ),
                    [
                      { text: t("Cancel"), style: "cancel" },
                      { text: t("Confirm"), onPress: () => confirm.mutate() },
                    ],
                  )
                }
                className={`bg-primary items-center px-4 py-3 ${large ? "rounded-3xl" : "rounded-full"}`}
              >
                <Text className="text-primary-foreground text-center text-base font-semibold">
                  Confirm
                </Text>
              </Pressable>
            </OnlineOnly>
          </View>
        ) : null}
      </ScrollView>
      <CoordinateCellSheet
        cell={picked}
        languages={shown}
        languageLabel={lang}
        onClose={() => setPicked(null)}
      />
    </View>
  );
}
