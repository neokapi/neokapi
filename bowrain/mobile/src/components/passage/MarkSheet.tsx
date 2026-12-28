// What is recorded about a text, opened from its words or from the line beneath
// it: each mark with how it stands, the wording it proposes, who made it and
// when. The server decides all of it, and the sheet words the codes.
import type { PassageMark } from "@neokapi/contract-types";
import {
  markTone,
  wordingToShow,
  type MarkTone,
} from "@neokapi/ui-primitives/components/passage/marks.ts";
import Ionicons from "@expo/vector-icons/Ionicons";
import { Modal, Pressable, ScrollView, Text, View } from "react-native";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { ageLabel } from "../../lib/feed";
import { MARK_KINDS, markOutcome, markReasons } from "../../lib/passageWords";
import { SafeAreaView } from "../SafeArea";

const TONE_COLOR: Record<MarkTone, string> = {
  destructive: "--color-reject",
  warning: "--color-warning-foreground",
  muted: "--color-muted-foreground",
  plain: "--color-muted-foreground",
};

const TONE_TEXT: Record<MarkTone, string> = {
  destructive: "text-reject",
  warning: "text-warning-foreground",
  muted: "text-muted-foreground",
  plain: "text-muted-foreground",
};

/** The sign of a mark's kind, in the colour of how the mark stands. */
export function MarkIcon({ mark, size = 16 }: { mark: PassageMark; size?: number }) {
  const color = useCSSVariable(TONE_COLOR[markTone(mark)]);
  return <Ionicons name={MARK_KINDS[mark.kind].icon} size={size} color={String(color)} />;
}

/** Who made a mark and when, on one line. */
export function markByline({ by, at }: PassageMark): string {
  return [by, at ? ageLabel(at, activeLocale()) : ""].filter(Boolean).join(" · ");
}

function MarkDetails({ mark }: { mark: PassageMark }) {
  const outcome = markOutcome(mark);
  const reasons = markReasons(mark);
  const wording = wordingToShow(mark);
  const byline = markByline(mark);
  return (
    <View testID="passage-mark-details" className="flex-row gap-3">
      <View className="pt-0.5">
        <MarkIcon mark={mark} size={18} />
      </View>
      <View className="flex-1 gap-1">
        <View className="flex-row flex-wrap items-center gap-x-2">
          <Text className="text-muted-foreground text-xs">{MARK_KINDS[mark.kind].one()}</Text>
          {outcome ? (
            <Text className={`text-xs font-medium ${TONE_TEXT[markTone(mark)]}`}>{outcome}</Text>
          ) : null}
        </View>
        <Text className="text-foreground text-base" translate="no">
          {mark.title}
        </Text>
        {reasons ? <Text className="text-muted-foreground text-sm">{reasons}</Text> : null}
        {wording ? (
          <View>
            <Text className="text-muted-foreground text-xs">
              {mark.kind === "proposal" ? t("Proposed wording") : t("Use instead")}
            </Text>
            <Text className="text-foreground text-base" translate="no">
              {wording}
            </Text>
          </View>
        ) : null}
        {byline ? (
          <Text className="text-muted-foreground text-xs" translate="no">
            {byline}
          </Text>
        ) : null}
      </View>
    </View>
  );
}

export function MarkSheet({
  marks,
  onClose,
}: {
  /** What to show; null when closed. */
  marks: readonly PassageMark[] | null;
  onClose: () => void;
}) {
  return (
    <Modal
      visible={marks !== null}
      animationType="slide"
      presentationStyle="pageSheet"
      onRequestClose={onClose}
    >
      <SafeAreaView className="bg-background flex-1">
        <View className="flex-row items-center justify-between px-4 py-3">
          <Text accessibilityRole="header" className="text-foreground text-lg font-semibold">
            About this block
          </Text>
          <Pressable testID="passage-marks-done" accessibilityRole="button" onPress={onClose}>
            <Text className="text-primary text-base font-semibold">Done</Text>
          </Pressable>
        </View>
        <ScrollView contentContainerClassName="gap-5 px-4 pb-8">
          {marks?.map((mark, i) => (
            <MarkDetails key={`${mark.kind}:${mark.id}:${i}`} mark={mark} />
          ))}
        </ScrollView>
      </SafeAreaView>
    </Modal>
  );
}
