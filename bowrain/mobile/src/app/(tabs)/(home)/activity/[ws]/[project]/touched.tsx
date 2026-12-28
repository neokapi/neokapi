// A feed entry's own feed: everything it touched (GET /:ws/:id/feed/:entry/
// touched), a page at a time. A push lists the blocks it wrote, a review
// roll-up the blocks its decisions were made on, a context change the
// collections it re-governs and the blocks that hold its term. A block shows
// its source and its translation in each language, as the page answers them.
// Chips filter by kind. Each item opens its page in Explore, a block opens in its
// document and offers the blocks like it, and anything can be pinned.
import type { FeedTouchedItem, NodeKind } from "@neokapi/bowrain-client";
import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query";
import { router, Stack, useLocalSearchParams } from "expo-router";
import { useMemo, useState } from "react";
import { FlatList, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { PinButton } from "../../../../../../components/explore/PinButton";
import { Chip, KindIcon } from "../../../../../../components/explore/parts";
import { MoreRows, QueryState } from "../../../../../../components/List";
import { useAuth } from "../../../../../../lib/auth";
import { openText } from "../../../../../../lib/documents";
import { itemTitle, openNode } from "../../../../../../lib/explore";
import { cachedEntry, entryTitle, languageLabel } from "../../../../../../lib/feed";
import { kindLabel } from "../../../../../../lib/labels";
import { usePullRefresh } from "../../../../../../lib/pullRefresh";
import { routeValue } from "../../../../../../lib/routeParams";
import { useReadState } from "../../../../../../lib/readState";
import { readable } from "../../../../../../lib/wide";

const PAGE = 50;

/** The query key of what one entry touched. */
function touchedKey(ws: string, project: string, entry: string) {
  return ["feed-touched", ws, project, entry] as const;
}

function TouchedRow({ item, ws, project }: { item: FeedTouchedItem; ws: string; project: string }) {
  const scope = { workspace: ws, project };
  const title = itemTitle(item, t("Project default"));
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
        <Text className="text-muted-foreground text-xs uppercase">{kindLabel(item.ref.kind)}</Text>
      </View>
      <Text className="text-foreground text-base" numberOfLines={3}>
        {title}
      </Text>
      {targets.map(([locale, text]) => (
        <View key={locale} testID={`touched-target-${locale}`} className="gap-0.5">
          <Text className="text-muted-foreground text-xs" numberOfLines={1}>
            {languageLabel(locale, activeLocale())}
          </Text>
          <Text className="text-foreground text-sm" numberOfLines={2}>
            {text}
          </Text>
        </View>
      ))}
      {facts ? <Text className="text-muted-foreground text-sm">{facts}</Text> : null}
      <View className="flex-row flex-wrap items-center gap-2 pt-1">
        <Chip testID="touched-open" label="Open" onPress={() => openNode(ws, project, item.ref)} />
        {item.ref.kind === "block" && item.document ? (
          <Chip
            testID="touched-document"
            label="View in document"
            onPress={() =>
              openText(
                scope,
                { item: item.document!, blockId: item.ref.label ?? "" },
                targets.map(([locale]) => locale),
              )
            }
          />
        ) : null}
        {item.ref.kind === "block" ? (
          <Chip
            testID="touched-similar"
            label="More like this"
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
  const entry = cachedEntry(qc, ws, project, entryId);
  const read = useReadState(touched);
  const items = useMemo(() => (touched.data?.pages ?? []).flatMap((p) => p.items), [touched.data]);
  const total = touched.data?.pages[0]?.total ?? 0;
  const floor = touched.data?.pages[0]?.floor;
  const kinds = useMemo(() => [...new Set(items.map((i) => i.ref.kind))] as NodeKind[], [items]);
  const [kind, setKind] = useState<NodeKind | null>(null);
  const shown = kind ? items.filter((i) => i.ref.kind === kind) : items;

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen
        options={{ title: entry ? entryTitle(entry, activeLocale()) : t("What it touched") }}
      />
      <FlatList
        testID="touched-list"
        contentInsetAdjustmentBehavior="automatic"
        data={shown}
        keyExtractor={(it, i) => `${it.ref.kind}:${it.ref.id}:${i}`}
        contentContainerClassName={`gap-3 pb-10 ${readable}`}
        refreshing={pull.refreshing}
        onRefresh={pull.onRefresh}
        onEndReachedThreshold={0.5}
        onEndReached={() => {
          if (touched.hasNextPage && !touched.isFetchingNextPage) void touched.fetchNextPage();
        }}
        ListHeaderComponent={
          read !== "ready" ? undefined : (
            <View className="gap-3 pt-2">
              <Text className="text-foreground px-5 text-lg font-semibold">
                {floor
                  ? t(
                      "{count, plural, one {At least {count} thing} other {At least {count} things}}",
                      { count: total },
                    )
                  : t("{count, plural, one {{count} thing} other {{count} things}}", {
                      count: total,
                    })}
              </Text>
              {kinds.length > 1 ? (
                <View className="flex-row flex-wrap gap-2 px-4">
                  <Chip
                    testID="touched-filter-all"
                    label="All"
                    selected={kind === null}
                    onPress={() => setKind(null)}
                  />
                  {kinds.map((k) => (
                    <Chip
                      key={k}
                      testID={`touched-filter-${k}`}
                      label={kindLabel(k)}
                      selected={kind === k}
                      onPress={() => setKind(k)}
                    />
                  ))}
                </View>
              ) : null}
            </View>
          )
        }
        renderItem={({ item }) => <TouchedRow item={item} ws={ws} project={project} />}
        ListEmptyComponent={
          <QueryState
            query={touched}
            shape="text-cards"
            empty={t("Nothing to list for this entry")}
          />
        }
        ListFooterComponent={<MoreRows query={touched} />}
      />
    </View>
  );
}
