// What the person needs to see about how their decisions are kept on this
// phone (lib/decisionStore.ts): that some are not saved yet, and that some
// could not be read.
import { t } from "@neokapi/i18n-react/runtime";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { Pressable, Text, View } from "react-native";

import { useDecisionLog } from "../lib/decisions";
import {
  dismissUnreadable,
  readUnreadable,
  UNREADABLE_KEY,
  UNSAVED_KEY,
  type UnreadableEntry,
} from "../lib/decisionStore";

function Notice({
  testID,
  title,
  body,
  children,
}: {
  testID: string;
  title: string;
  body: string;
  children?: ReactNode;
}) {
  return (
    <View testID={testID} className="bg-warning mx-4 mb-3 gap-1 rounded-xl px-3 py-2">
      <Text className="text-warning-foreground text-sm font-semibold">{title}</Text>
      <Text className="text-warning-foreground text-sm">{body}</Text>
      {children}
    </View>
  );
}

/**
 * Decisions this version of the app could not read, and so did not send.
 * Their texts are still in the deck, because nothing recorded them as
 * reviewed.
 */
export function UnreadableDecisions() {
  const qc = useQueryClient();
  const count = useQuery<UnreadableEntry[]>({
    queryKey: UNREADABLE_KEY,
    queryFn: () => readUnreadable(qc),
    initialData: [],
    staleTime: Infinity,
  }).data.length;
  if (count === 0) return null;
  return (
    <Notice
      testID="decisions-unreadable"
      title={t(
        "{count, plural, one {{count, number} decision could not be read} other {{count, number} decisions could not be read}}",
        { count },
      )}
      body={t("Not sent. Review the block again.")}
    >
      <Pressable accessibilityRole="button" hitSlop={8} onPress={() => dismissUnreadable(qc)}>
        <Text className="text-warning-foreground text-sm font-semibold">Dismiss</Text>
      </Pressable>
    </Notice>
  );
}

/**
 * Waiting decisions that are in memory only, because the server has not
 * confirmed whose session this is, or the decisions on the phone are not read
 * yet.
 */
export function UnsavedDecisions() {
  const qc = useQueryClient();
  const unsaved = useQuery<boolean>({
    queryKey: UNSAVED_KEY,
    queryFn: () => qc.getQueryData<boolean>(UNSAVED_KEY) ?? false,
    initialData: false,
    staleTime: Infinity,
  }).data;
  const count = useDecisionLog().filter((e) => e.phase === "held" || e.phase === "queued").length;
  if (!unsaved || count === 0) return null;
  return (
    <Notice
      testID="decisions-unsaved"
      title={t(
        "{count, plural, one {{count, number} decision not saved yet} other {{count, number} decisions not saved yet}}",
        { count },
      )}
      body={t("Keep Bowrain open until they are sent.")}
    />
  );
}
