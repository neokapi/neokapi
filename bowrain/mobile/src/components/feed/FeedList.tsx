// A feed as cards under a header per day, newest first: the Activity tab's
// whole feed, or one period of it opened from the time lens. A card opens
// what it links to (a language's deck, or the entry's detail); a language
// chip in a card opens that language's deck. Quiet runs are left out and one
// actor's changes close together fold into one card.
import { foldFeed, groupFeedByDay, type FeedEntry, type FeedPage } from "@neokapi/bowrain-client";
import type { InfiniteData, UseInfiniteQueryResult } from "@tanstack/react-query";
import { router } from "expo-router";
import { useCallback, useMemo, type ReactElement } from "react";
import { ActivityIndicator, SectionList, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";

import { dayLabel, deckLocaleOf, entriesOf } from "../../lib/feed";
import { usePullRefresh } from "../../lib/pullRefresh";
import { QueryState } from "../List";
import { FeedCardItem } from "./FeedCard";
import { openTouched } from "./TouchedLink";

export function FeedList({
  ws,
  project,
  feed,
  reload,
  header,
  empty,
  testID = "feed-list",
}: {
  ws: string;
  project: string;
  feed: UseInfiniteQueryResult<InfiniteData<FeedPage>>;
  /** Reads the feed again when the person pulls. */
  reload: () => Promise<unknown>;
  header?: ReactElement;
  /** What an empty feed says. */
  empty?: string;
  testID?: string;
}) {
  const pull = usePullRefresh(reload);

  const sections = useMemo(
    () =>
      groupFeedByDay(entriesOf(feed.data))
        .map((day) => ({
          key: day.key,
          title: dayLabel(day.daysAgo, day.date, activeLocale()),
          data: foldFeed(day.entries),
        }))
        .filter((s) => s.data.length > 0),
    [feed.data, activeLocale()],
  );

  const openLanguage = useCallback(
    (locale: string) =>
      router.push({ pathname: "/[ws]/[project]/[locale]", params: { ws, project, locale } }),
    [ws, project],
  );

  const open = useCallback(
    (entry: FeedEntry) => {
      // A review entry opens on its decisions, where each can be undone; the
      // deck is one button further.
      const locale = entry.kind === "review_summary" ? undefined : deckLocaleOf(entry);
      if (locale) {
        openLanguage(locale);
        return;
      }
      // A push or a context change opens its own feed: everything it touched.
      if (entry.kind === "push" || entry.kind === "context_change") {
        openTouched(ws, project, entry.id);
        return;
      }
      router.push({
        pathname: "/activity/[ws]/[project]/[entry]",
        params: { ws, project, entry: entry.id },
      });
    },
    [ws, project, openLanguage],
  );

  return (
    <SectionList
      testID={testID}
      contentInsetAdjustmentBehavior="automatic"
      sections={sections}
      keyExtractor={(card) => card.key}
      stickySectionHeadersEnabled={false}
      contentContainerClassName="pb-8"
      refreshing={pull.refreshing}
      onRefresh={pull.onRefresh}
      onEndReachedThreshold={0.5}
      onEndReached={() => {
        if (feed.hasNextPage && !feed.isFetchingNextPage) void feed.fetchNextPage();
      }}
      ListHeaderComponent={header}
      renderSectionHeader={({ section: { title } }) => (
        <View className="px-5 pt-5 pb-2">
          <Text accessibilityRole="header" className="text-foreground text-lg font-bold">
            {title}
          </Text>
        </View>
      )}
      renderItem={({ item }) => (
        <FeedCardItem card={item} onOpen={open} onOpenLanguage={openLanguage} />
      )}
      ListFooterComponent={
        feed.isFetchingNextPage ? (
          <View className="items-center p-4">
            <ActivityIndicator />
          </View>
        ) : undefined
      }
      ListEmptyComponent={
        <QueryState
          query={feed}
          empty={
            feed.isSuccess &&
            (empty ??
              t(
                "Nothing has happened in this project yet. Pushes, runs, reviews and context changes appear here.",
              ))
          }
        />
      }
    />
  );
}
