// One language's review deck split by collection, so a reviewer takes it one
// piece at a time. The server counts and orders the collections
// (GET /:ws/:id/review-deck/:ref/collections): those with anything waiting
// first, high priority before low, finished ones last. The first waiting
// collection with a high priority is marked as the place to start, and a low
// priority one says so. A row opens the deck on that collection, and the
// first row opens the whole language. It is a page of the Review tab, and in a
// wide window what the tab shows beside its languages.
import type { DeckCollection } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { useQuery } from "@tanstack/react-query";
import { router, Stack, useFocusEffect } from "expo-router";
import { memo, useCallback, useEffect } from "react";
import { FlatList, Pressable, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { QueryState } from "../List";
import { useAuth } from "../../lib/auth";
import { collectionsRead } from "../../lib/deckRead";
import { usePullRefresh } from "../../lib/pullRefresh";
import { readable } from "../../lib/wide";
import { collectionParam, decidedShare, startCollection } from "../../lib/deckCollections";
import { languageLabel } from "../../lib/feed";
import { useReadState } from "../../lib/readState";
import { useLargeText } from "../../lib/textScale";

const CollectionRow = memo(function CollectionRow({
  item,
  name,
  testID,
  start,
  onPress,
}: {
  item: DeckCollection;
  name: string;
  testID: string;
  /** The collection to review first. */
  start?: boolean;
  onPress: () => void;
}) {
  const muted = useCSSVariable("--color-muted-foreground");
  const approve = useCSSVariable("--color-approve");
  const { large, lines } = useLargeText();
  const done = item.waiting === 0;
  const progress = t("{decided} of {total} reviewed", {
    decided: item.decided,
    total: item.translations,
  });
  const groups = t("{fast} quick, {desk} for the desk", { fast: item.fast, desk: item.desk });
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      accessibilityLabel={t(
        "{count, plural, one {{name}, 1 card waiting, {decided} of {total} reviewed} other {{name}, {count, number} cards waiting, {decided} of {total} reviewed}}",
        {
          name,
          count: item.waiting,
          decided: item.decided,
          total: item.translations,
        },
      )}
      disabled={done}
      onPress={onPress}
      className="bg-card border-border gap-2 border-b px-4 py-3.5 active:opacity-70"
    >
      <View className="flex-row items-center gap-3">
        <View className="min-w-0 flex-1 gap-0.5">
          <View className="flex-row items-center gap-2">
            <Text className="text-foreground shrink text-base font-medium" numberOfLines={1}>
              {name}
            </Text>
            {start ? (
              <View testID={`${testID}-start`} className="bg-chip rounded-full px-2 py-0.5">
                <Text className="text-chip-foreground text-xs font-semibold">Start here</Text>
              </View>
            ) : !done && item.priority === "low" ? (
              <View testID={`${testID}-low`} className="bg-muted rounded-full px-2 py-0.5">
                <Text className="text-muted-foreground text-xs font-semibold">Low priority</Text>
              </View>
            ) : null}
          </View>
          <Text
            className="text-muted-foreground text-sm tabular-nums"
            numberOfLines={large ? lines : 1}
          >
            {done ? progress : `${groups} · ${progress}`}
          </Text>
        </View>
        {done ? (
          <Ionicons name="checkmark-circle" size={22} color={String(approve)} />
        ) : (
          <>
            <View className="bg-primary/10 min-w-9 items-center rounded-full px-2.5 py-1">
              <Text className="text-primary text-sm font-semibold tabular-nums">
                {item.waiting}
              </Text>
            </View>
            <Ionicons name="chevron-forward" size={18} color={String(muted)} />
          </>
        )}
      </View>
      <View className="bg-muted h-1 overflow-hidden rounded-full" importantForAccessibility="no">
        <View
          className="from-prism-1 via-prism-3 to-prism-5 h-1 rounded-full bg-linear-to-r"
          style={{ width: `${decidedShare(item) * 100}%` }}
        />
      </View>
    </Pressable>
  );
});

export function LanguageCollections({
  ws,
  project,
  locale,
  onNoSplit,
}: {
  ws: string;
  project: string;
  locale: string;
  /** Called when the server has no split by collection to show. Without it, a button opens the deck. */
  onNoSplit?: () => void;
}) {
  const { client } = useAuth();
  const list = useQuery(collectionsRead(client, { workspace: ws, project }, locale));
  const read = useReadState(list);
  const { refetch } = list;
  const pull = usePullRefresh(refetch);

  // Back from a deck, the counts have moved.
  useFocusEffect(
    useCallback(() => {
      void refetch();
    }, [refetch]),
  );

  const openDeck = useCallback(
    (collection?: DeckCollection, name?: string) => {
      router.push({
        pathname: "/[ws]/[project]/[locale]",
        params: collection
          ? { ws, project, locale, collection: collectionParam(collection.collection_id), name }
          : { ws, project, locale },
      });
    },
    [ws, project, locale],
  );

  useEffect(() => {
    if (list.data === null) onNoSplit?.();
  }, [list.data, onNoSplit]);

  const nameOf = useCallback(
    (c: DeckCollection) => (c.collection_id === "" ? t("Not in a collection") : c.name),
    [t],
  );
  const data = list.data;
  const start = startCollection(data?.collections);
  const renderItem = useCallback(
    ({ item }: { item: DeckCollection }) => (
      <CollectionRow
        item={item}
        name={nameOf(item)}
        testID={`collection-${item.collection_id || "none"}`}
        start={item.collection_id === start}
        onPress={() => openDeck(item, nameOf(item))}
      />
    ),
    [nameOf, openDeck, start],
  );

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen options={{ title: languageLabel(locale, activeLocale()) }} />
      <FlatList
        testID="collection-list"
        contentInsetAdjustmentBehavior="automatic"
        contentContainerClassName={readable}
        data={data?.collections ?? []}
        keyExtractor={(c) => c.collection_id || "-"}
        renderItem={renderItem}
        refreshing={pull.refreshing}
        onRefresh={pull.onRefresh}
        ListHeaderComponent={
          data ? (
            <View className="pb-4">
              <CollectionRow
                item={data.all}
                name={t("All collections")}
                testID="collection-all"
                onPress={() => openDeck()}
              />
            </View>
          ) : undefined
        }
        ListEmptyComponent={
          data === null && !onNoSplit ? (
            <Pressable
              testID="collections-deck"
              accessibilityRole="button"
              onPress={() => openDeck()}
              className="min-h-11 justify-center px-4 active:opacity-70"
            >
              <Text className="text-primary text-base">Open the cards</Text>
            </Pressable>
          ) : (
            <QueryState
              query={list}
              shape="progress-rows"
              empty={
                read === "ready" && data
                  ? t("Nothing in this language is waiting for review.")
                  : false
              }
            />
          )
        }
      />
    </View>
  );
}
