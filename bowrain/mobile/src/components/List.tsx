// List rows, and what a screen shows where data is missing.
import Ionicons from "@expo/vector-icons/Ionicons";
import { ApiError } from "@neokapi/bowrain-client";
import { t } from "@neokapi/i18n-react/runtime";
import type { UseInfiniteQueryResult, UseQueryResult } from "@tanstack/react-query";
import { Pressable, ScrollView, Text, View } from "react-native";
import { useCSSVariable } from "uniwind";

import { useOnline } from "../lib/online";
import { useReadState, type ReadQuery, type ReadState } from "../lib/readState";
import { isRefused } from "../lib/refusal";
import { ownErrorText } from "../lib/serverError";
import { readable } from "../lib/wide";
import { Skeleton, type SkeletonShape } from "./Skeleton";
import { MoreSpinner } from "./Spinner";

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
 * `screen`: alone on a screen that does not scroll. `section`: a part of a
 * page, with the page's side padding. `inline`: a part of something that has
 * its own side padding, such as a sheet.
 */
export type NoticeSize = "page" | "screen" | "section" | "inline";

/** Why there is nothing to show, for a failed read. */
function failureText(error: unknown): string {
  const own = ownErrorText(error);
  if (own) return own;
  if (isRefused(error)) return t("This is gone, or you do not have access to it.");
  if (error instanceof ApiError) return t("Could not load this.");
  return t("Could not load this. Check your connection.");
}

/** The skeleton of a first load, laid out as the content will be. */
function FirstLoad({
  shape,
  size,
  testID,
}: {
  shape: SkeletonShape;
  size: NoticeSize;
  testID?: string;
}) {
  // The deck and the session of suggestions have their own padding around a
  // card, and start below their header.
  if (size === "screen" && shape === "review-card") {
    return <Skeleton testID={testID} shape={shape} inset={false} />;
  }
  if (size !== "screen") {
    return <Skeleton testID={testID} shape={shape} inset={size !== "inline"} />;
  }
  // iOS headers are transparent, so what a screen draws at its top is in a
  // scroll view, which starts below the header. Scrolling stays enabled: iOS
  // gives a scroll view that cannot scroll no space for the header.
  return (
    <ScrollView
      contentInsetAdjustmentBehavior="automatic"
      contentContainerClassName={`pt-4 ${readable}`}
    >
      <Skeleton testID={testID} shape={shape} />
    </ScrollView>
  );
}

/**
 * What a screen shows where data is missing: a skeleton in the shape of the content
 * while it loads, a line that it is not on this device when there is no
 * connection, or the failure with a retry. What is not on the phone loads by
 * itself once the phone is online.
 */
export function ReadNotice({
  state,
  shape,
  error,
  onRetry,
  title,
  size = "page",
  testID,
}: (
  | { state: ReadState; shape: SkeletonShape }
  // A notice that is never loading has no shape.
  | { state: Exclude<ReadState, "loading">; shape?: undefined }
) & {
  error?: unknown;
  onRetry?: () => void;
  /** What is not on the phone, where "Not on this device" needs more. */
  title?: string;
  size?: NoticeSize;
  testID?: string;
}) {
  const muted = useCSSVariable("--color-muted-foreground");
  const inline = size === "inline" || size === "section";
  const fill = size === "screen" ? "flex-1 justify-center" : "";
  const box = inline
    ? `items-start gap-1 py-2 ${size === "section" ? "px-5" : ""}`
    : `items-center gap-3 p-8 ${fill}`;
  const text = `text-muted-foreground ${inline ? "text-sm" : "text-center text-base"}`;
  switch (state) {
    case "ready":
      return null;
    case "loading":
      return shape ? <FirstLoad shape={shape} size={size} testID={testID} /> : null;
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
              {title ?? t("Not on this device")}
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
  shape,
  empty,
  size,
}: {
  query: ReadQuery & Pick<UseQueryResult, "refetch">;
  /** The shape of the content that will be here, for its first load. */
  shape: SkeletonShape;
  empty?: string | false;
  size?: NoticeSize;
}) {
  const state = useReadState(query);
  if (state !== "ready") {
    return (
      <ReadNotice
        state={state}
        shape={shape}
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
  return query.isFetchingNextPage ? <MoreSpinner /> : null;
}
