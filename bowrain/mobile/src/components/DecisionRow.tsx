// One review decision in a list: what was decided, where it stands, the
// translation and its source, the reasons and note it was given, and Undo
// when it can still be taken back. The two texts open their document. The
// Reviewed screen lists the device's decisions with it, and a review entry of
// the feed lists the server's.
import Ionicons from "@expo/vector-icons/Ionicons";
import type { Run } from "@neokapi/kapi-format";
import type { ComponentProps } from "react";
import { Pressable, Text, View } from "react-native";
import { useCSSVariable } from "uniwind";

import { decidedLabel, reasonLabel } from "../lib/labels";
import { RunText } from "./RunText";

type IconName = ComponentProps<typeof Ionicons>["name"];

/** What a row records: a decision made, or the withdrawal of one. */
export type DecisionRowKind = "approve" | "reject" | "fix" | "withdraw";

const ICONS: Record<DecisionRowKind, IconName> = {
  approve: "checkmark-circle",
  reject: "close-circle",
  fix: "create",
  withdraw: "arrow-undo-circle",
};

export function DecisionRow({
  testID,
  kind,
  status,
  target,
  source,
  onOpen,
  dimmed,
  notRecorded,
  reasons,
  note,
  canUndo,
  undoing,
  onUndo,
}: {
  testID: string;
  kind: DecisionRowKind;
  /** Where the decision stands, and when it was made. */
  status: string;
  target: readonly Run[];
  source: readonly Run[];
  /** Opens the text in its document. */
  onOpen: () => void;
  /** A decision that no longer holds. */
  dimmed?: boolean;
  /** The server did not record the decision, so its icon is not the one of its kind. */
  notRecorded?: boolean;
  /** The reason codes the decision was given, shown as phrases. */
  reasons?: readonly string[];
  /** What the person wrote with the decision. */
  note?: string;
  canUndo: boolean;
  /** Undo was tapped and the withdrawal is on its way. */
  undoing?: boolean;
  onUndo: () => void;
}) {
  const [approve, reject, corrective, muted] = useCSSVariable([
    "--color-approve",
    "--color-reject",
    "--color-corrective",
    "--color-muted-foreground",
  ]);
  const color =
    dimmed || notRecorded || kind === "withdraw"
      ? muted
      : kind === "approve"
        ? approve
        : kind === "reject"
          ? reject
          : corrective;
  return (
    <View
      testID={testID}
      className={`bg-card border-border gap-2 rounded-xl border p-3 ${dimmed ? "opacity-60" : ""}`}
    >
      <View className="flex-row items-center gap-2">
        <Ionicons
          testID={`${testID}-icon`}
          name={notRecorded ? "alert-circle-outline" : ICONS[kind]}
          size={18}
          color={String(color)}
        />
        <Text className="text-foreground text-sm font-semibold">{decidedLabel(kind)}</Text>
        <Text className="text-muted-foreground flex-1 text-xs" numberOfLines={1}>
          {status}
        </Text>
        {undoing ? (
          <Text className="text-muted-foreground text-xs">Undoing</Text>
        ) : canUndo ? (
          <Pressable
            testID={`${testID}-undo`}
            accessibilityRole="button"
            accessibilityHint="Takes back this decision."
            onPress={onUndo}
            hitSlop={8}
            className="border-border flex-row items-center gap-1 rounded-full border px-3 py-1 active:opacity-70"
          >
            <Ionicons name="arrow-undo" size={14} color={String(muted)} />
            <Text className="text-foreground text-xs font-semibold">Undo</Text>
          </Pressable>
        ) : null}
      </View>
      <Pressable
        testID={`${testID}-open`}
        accessibilityRole="link"
        accessibilityHint="Opens the document at this block."
        onPress={onOpen}
        className="gap-2 active:opacity-70"
      >
        <RunText runs={target} />
        <RunText runs={source} muted />
      </Pressable>
      {reasons && reasons.length > 0 ? (
        <View testID={`${testID}-reasons`} className="flex-row flex-wrap gap-1.5">
          {reasons.map((r) => (
            <View key={r} className="border-border rounded-full border px-2.5 py-0.5">
              <Text className="text-foreground text-xs">{reasonLabel(r)}</Text>
            </View>
          ))}
        </View>
      ) : null}
      {note ? (
        <Text testID={`${testID}-note`} className="text-muted-foreground text-sm">
          {note}
        </Text>
      ) : null}
    </View>
  );
}
