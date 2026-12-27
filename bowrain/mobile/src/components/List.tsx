// List rows, and what a screen shows where data is missing.
import Ionicons from "@expo/vector-icons/Ionicons";
import { ApiError } from "@neokapi/bowrain-client";
import { t } from "@neokapi/i18n-react/runtime";
import type { UseInfiniteQueryResult, UseQueryResult } from "@tanstack/react-query";
import { ActivityIndicator, Pressable, Text, View } from "react-native";
import { useCSSVariable } from "uniwind";

import { useOnline } from "../lib/online";
import { useReadState, type ReadQuery, type ReadState } from "../lib/readState";
import { isRefused } from "../lib/refusal";

/** A list row. A row that opens another screen shows a chevron. */
export function Row({
  title,
  detail,
  trailing,
  onPress,
  chevron = onPress !== undefined,
  testID,
}: {
  title: string;
  detail?: string;
  trailing?: string;
  onPress?: () => void;
  chevron?: boolean;
  testID?: string;
}) {
  const muted = useCSSVariable("--color-muted-foreground");
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      onPress={onPress}
      className="bg-card border-border flex-row items-center gap-3 border-b px-4 py-4 active:opacity-70"
    >
      <View className="flex-1 gap-0.5">
        <Text className="text-foreground text-base font-medium">{title}</Text>
        {detail ? <Text className="text-muted-foreground text-sm">{detail}</Text> : null}
      </View>
      {trailing !== undefined ? (
        <Text className="text-foreground text-base font-semibold tabular-nums">{trailing}</Text>
      ) : null}
      {chevron ? <Ionicons name="chevron-forward" size={18} color={String(muted)} /> : null}
    </Pressable>
  );
}

/**
 * How a notice is laid out. `page`: below other content, or in a list.
 * `screen`: alone, in the middle of a screen that does not scroll. `inline`: a
 * part of a screen or a sheet, beside other content.
 */
export type NoticeSize = "page" | "screen" | "inline";

/** Why there is nothing to show, for a failed read. */
function failureText(error: unknown): string {
  if (isRefused(error)) return t("This is gone, or you do not have access to it.");
  if (error instanceof ApiError) return t("Could not load this.");
  return t("Could not load this. Check your connection.");
}

/**
 * What stands where data is missing: a spinner while it loads, a line that it
 * is not on this phone when there is no connection, or the failure with a
 * retry. What is not on the phone loads by itself once the phone is online.
 */
export function ReadNotice({
  state,
  error,
  onRetry,
  title,
  size = "page",
  testID,
}: {
  state: ReadState;
  error?: unknown;
  onRetry?: () => void;
  /** What is not on the phone, where "Not on this phone" needs more. */
  title?: string;
  size?: NoticeSize;
  testID?: string;
}) {
  const muted = useCSSVariable("--color-muted-foreground");
  const inline = size === "inline";
  const fill = size === "screen" ? "flex-1 justify-center" : "";
  const box = inline ? "items-start gap-1 py-2" : `items-center gap-3 p-8 ${fill}`;
  const text = `text-muted-foreground ${inline ? "text-sm" : "text-center text-base"}`;
  switch (state) {
    case "ready":
      return null;
    case "loading":
      return (
        <View testID={testID} className={inline ? "py-4" : `items-center p-8 ${fill}`}>
          <ActivityIndicator accessibilityLabel={t("Loading")} />
        </View>
      );
    case "away":
      return (
        <View testID={testID ?? "not-on-phone"} accessible className={box}>
          <View className={inline ? "flex-row items-center gap-1.5" : "items-center gap-3"}>
            <Ionicons
              name="cloud-offline-outline"
              size={inline ? 16 : 32}
              color={String(muted)}
              importantForAccessibility="no"
            />
            <Text
              className={
                inline
                  ? "text-foreground text-sm"
                  : "text-foreground text-center text-lg font-semibold"
              }
            >
              {title ?? t("Not on this phone")}
            </Text>
          </View>
          <Text className={text}>Loads when you're online.</Text>
        </View>
      );
    case "failed":
      return (
        <View testID={testID} className={box}>
          <Text className={text}>{failureText(error)}</Text>
          {onRetry ? (
            <Pressable accessibilityRole="button" onPress={onRetry} hitSlop={8}>
              <Text className={`text-primary ${inline ? "text-sm" : "text-base"}`}>Try again</Text>
            </Pressable>
          ) : null}
        </View>
      );
  }
}

/** The states of a query without data, and the empty state of one with none in it. */
export function QueryState({
  query,
  empty,
  size,
}: {
  query: ReadQuery & Pick<UseQueryResult, "refetch">;
  empty?: string | false;
  size?: NoticeSize;
}) {
  const state = useReadState(query);
  if (state !== "ready") {
    return (
      <ReadNotice
        state={state}
        error={query.error}
        onRetry={() => void query.refetch()}
        size={size}
      />
    );
  }
  if (empty) {
    return (
      <View className="items-center p-8">
        <Text className="text-muted-foreground text-center text-base">{empty}</Text>
      </View>
    );
  }
  return null;
}

/** The foot of a list that loads in parts: the next part on its way, or waiting for a connection. */
export function MoreRows({
  query,
}: {
  query: Pick<UseInfiniteQueryResult, "hasNextPage" | "isFetchingNextPage">;
}) {
  const online = useOnline();
  if (!online && query.hasNextPage) {
    return (
      <Text
        testID="more-not-on-phone"
        className="text-muted-foreground px-8 py-4 text-center text-sm"
      >
        The rest loads when you're online.
      </Text>
    );
  }
  if (!query.isFetchingNextPage) return null;
  return (
    <View className="items-center p-4">
      <ActivityIndicator accessibilityLabel={t("Loading")} />
    </View>
  );
}
