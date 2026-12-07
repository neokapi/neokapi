// One period of the project's feed, opened from a day or week of the time
// lens: the entries from `since` up to `until`, at the axis values of the
// filters the lens was narrowed by. Back returns to the lens.
import { useQueryClient } from "@tanstack/react-query";
import { Stack, useLocalSearchParams } from "expo-router";
import { useMemo } from "react";
import { Text, View } from "react-native";
import { useTranslation } from "react-i18next";

import { FeedList } from "../../../../../components/feed/FeedList";
import { periodFeedKey, usePeriodFeed } from "../../../../../lib/feed";
import { readCoordinates } from "../../../../../lib/lens";
import { routeValue } from "../../../../../lib/routeParams";

export default function PeriodScreen() {
  const { t, i18n } = useTranslation();
  const qc = useQueryClient();
  const params = useLocalSearchParams<{
    ws: string;
    project: string;
    since: string;
    until: string;
    label?: string;
    coordinates?: string;
    wider?: string;
  }>();
  const ws = routeValue(params.ws) ?? "";
  const project = routeValue(params.project) ?? "";
  const rawCoords = routeValue(params.coordinates);
  const period = useMemo(
    () => ({
      since: routeValue(params.since) ?? "",
      until: routeValue(params.until) ?? "",
      coordinates: readCoordinates(rawCoords),
    }),
    [params.since, params.until, rawCoords],
  );
  const feed = usePeriodFeed(ws, project, period);
  const narrowed = Object.entries(period.coordinates);
  // The filters the feed cannot read: the feed is wider than the slice by these.
  const wider = Object.entries(readCoordinates(routeValue(params.wider)));
  const values = (list: [string, string][]) => list.map(([a, v]) => `${a}: ${v}`).join(", ");
  // The period is named by its first day, as the strip draws it (UTC days).
  const first = new Date(period.since);
  const label = Number.isNaN(first.getTime())
    ? (routeValue(params.label) ?? period.since)
    : new Intl.DateTimeFormat(i18n.language, { dateStyle: "medium", timeZone: "UTC" }).format(
        first,
      );

  return (
    <View collapsable={false} className="bg-background flex-1">
      <Stack.Screen options={{ title: label }} />
      <FeedList
        testID="explore-period-feed"
        ws={ws}
        project={project}
        feed={feed}
        reload={() => qc.invalidateQueries({ queryKey: periodFeedKey(ws, project, period) })}
        empty={t("explore.period.empty")}
        header={
          narrowed.length > 0 || wider.length > 0 ? (
            <View className="gap-1 px-5 pt-2">
              {narrowed.length > 0 ? (
                <Text className="text-muted-foreground text-sm" testID="explore-period-at">
                  {t("explore.period.at", { values: values(narrowed) })}
                </Text>
              ) : null}
              {wider.length > 0 ? (
                <Text className="text-muted-foreground text-sm" testID="explore-period-wider">
                  {t("explore.period.wider", { values: values(wider) })}
                </Text>
              ) : null}
            </View>
          ) : undefined
        }
      />
    </View>
  );
}
