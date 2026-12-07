// A feed entry's own feed: everything it touched (GET /:ws/:id/feed/:entry/
// touched), a page at a time. A push lists the blocks it wrote, a review
// roll-up the blocks its decisions were made on, a context change the
// collections it re-governs and the blocks that hold its term. A block shows
// its source and its translation in each language, as the page answers them.
// Chips filter by kind. Each item opens its page in Explore, a block offers the blocks
// like it, and anything can be pinned.
import type { FeedPage, FeedTouchedItem, NodeKind } from "@neokapi/bowrain-client";
import { useInfiniteQuery, useQueryClient, type InfiniteData } from "@tanstack/react-query";
import { router, Stack, useLocalSearchParams } from "expo-router";
import { useMemo, useState } from "react";
import { ActivityIndicator, FlatList, Text, View } from "react-native";
import { useTranslation } from "react-i18next";

import { PinButton } from "../../../../../components/explore/PinButton";
import { Chip, KindIcon } from "../../../../../components/explore/parts";
import { QueryState } from "../../../../../components/List";
import { useAuth } from "../../../../../lib/auth";
import { itemTitle, openNode } from "../../../../../lib/explore";
import { entriesOf, entryTitle, feedKey, languageLabel } from "../../../../../lib/feed";
import { usePullRefresh } from "../../../../../lib/pullRefresh";
import { routeValue } from "../../../../../lib/routeParams";

const PAGE = 50;

/** The query key of what one entry touched. */
function touchedKey(ws: string, project: string, entry: string) {
  return ["feed-touched", ws, project, entry] as const;
}

function TouchedRow({ item, ws, project }: { item: FeedTouchedItem; ws: string; project: string }) {
  const { t, i18n } = useTranslation();
  const scope = { workspace: ws, project };
  const title = itemTitle(item, t("explore.projectDefault"));
  const targets = Object.entries(item.targets ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const facts = [item.document?.split("/").pop(), item.locale, item.status]
    .filter(Boolean)
    .join(" · ");
  return (
    <View
      testID={`touched-${item.ref.kind}`}
      className="bg-card border-border mx-4 gap-2 rounded-2xl border p-4"
    >
      <View className="flex-row items-center gap-1.5">
        <KindIcon kind={item.ref.kind} />
        <Text className="text-muted-foreground text-xs uppercase">
          {t(`explore.kind.${item.ref.kind}`)}
        </Text>
      </View>
      <Text className="text-foreground text-base" numberOfLines={3}>
        {title}
      </Text>
      {targets.map(([locale, text]) => (
        <View key={locale} testID={`touched-target-${locale}`} className="gap-0.5">
          <Text className="text-muted-foreground text-xs" numberOfLines={1}>
            {languageLabel(locale, i18n.language)}
          </Text>
          <Text className="text-foreground text-sm" numberOfLines={2}>
            {text}
          </Text>
        </View>
      ))}
      {facts ? <Text className="text-muted-foreground text-sm">{facts}</Text> : null}
      <View className="flex-row flex-wrap items-center gap-2 pt-1">
        <Chip
          testID="touched-open"
          label={t("feed.touched.open")}
          onPress={() => openNode(ws, project, item.ref)}
        />
        {item.ref.kind === "block" ? (
          <Chip
            testID="touched-similar"
            label={t("explore.moreLikeThis")}
            onPress={() =>
              router.push({
                pathname: "/explore/[ws]/[project]/similar",
                params: { ws, project, block: item.ref.id, label: title },
              })
            }
          />
        ) : null}
        <PinButton scope={scope} subject={{ ...item.ref, label: title }} compact />
      </View>
    </View>
  );
}

export default function Touched() {
  const { t, i18n } = useTranslation();
  const { client } = useAuth();
  const qc = useQueryClient();
  const params = useLocalSearchParams<{ ws: string; project: string; entry: string }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  const entryId = routeValue(params.entry) ?? "";
  const touched = useInfiniteQuery({
    queryKey: touchedKey(ws, project, entryId),
    queryFn: ({ pageParam, signal }) =>
      client.with({ signal }).feedTouched(ws, project, entryId, { limit: PAGE, offset: pageParam }),
    initialPageParam: 0,
    getNextPageParam: (last, all) => {
      const seen = all.reduce((n, p) => n + p.items.length, 0);
      return last.items.length > 0 && seen < last.total ? seen : undefined;
    },
    enabled: entryId !== "",
  });
  const pull = usePullRefresh(() =>
    qc.invalidateQueries({ queryKey: touchedKey(ws, project, entryId) }),
  );
  const entry = entriesOf(qc.getQueryData<InfiniteData<FeedPage>>(feedKey(ws, project))).find(
    (e) => e.id === entryId,
  );
  const items = useMemo(() => (touched.data?.pages ?? []).flatMap((p) => p.items), [touched.data]);
  const total = touched.data?.pages[0]?.total ?? 0;
  const floor = touched.data?.pages[0]?.floor;
  const kinds = useMemo(() => [...new Set(items.map((i) => i.ref.kind))] as NodeKind[], [items]);
  const [kind, setKind] = useState<NodeKind | null>(null);
  const shown = kind ? items.filter((i) => i.ref.kind === kind) : items;

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen
        options={{ title: entry ? entryTitle(entry, t, i18n.language) : t("feed.touched.title") }}
      />
      <FlatList
        testID="touched-list"
        contentInsetAdjustmentBehavior="automatic"
        data={shown}
        keyExtractor={(it, i) => `${it.ref.kind}:${it.ref.id}:${i}`}
        contentContainerClassName="gap-3 pb-10"
        refreshing={pull.refreshing}
        onRefresh={pull.onRefresh}
        onEndReachedThreshold={0.5}
        onEndReached={() => {
          if (touched.hasNextPage && !touched.isFetchingNextPage) void touched.fetchNextPage();
        }}
        ListHeaderComponent={
          <View className="gap-3 pt-2">
            <Text className="text-foreground px-5 text-lg font-semibold">
              {floor
                ? t("feed.touched.countFloor", { count: total })
                : t("feed.touched.count", { count: total })}
            </Text>
            {kinds.length > 1 ? (
              <View className="flex-row flex-wrap gap-2 px-4">
                <Chip
                  testID="touched-filter-all"
                  label={t("feed.touched.all")}
                  selected={kind === null}
                  onPress={() => setKind(null)}
                />
                {kinds.map((k) => (
                  <Chip
                    key={k}
                    testID={`touched-filter-${k}`}
                    label={t(`explore.kind.${k}`)}
                    selected={kind === k}
                    onPress={() => setKind(k)}
                  />
                ))}
              </View>
            ) : null}
          </View>
        }
        renderItem={({ item }) => <TouchedRow item={item} ws={ws} project={project} />}
        ListEmptyComponent={
          <QueryState query={touched} empty={touched.isSuccess && t("feed.touched.empty")} />
        }
        ListFooterComponent={
          touched.isFetchingNextPage ? (
            <View className="items-center p-4">
              <ActivityIndicator />
            </View>
          ) : undefined
        }
      />
    </View>
  );
}
