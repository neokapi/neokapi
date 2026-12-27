// The one line a screen shows while the phone has no connection: how old the
// data on the screen is, and how many decisions wait to be sent. It lies over
// the bottom of the screen, so nothing moves when it comes or goes, and it
// takes no touches. The stacks put a frame around each of their screens
// (offlineLayout), and the review deck shows the same text in its own header.
import Ionicons from "@expo/vector-icons/Ionicons";
import { activeLocale, t } from "@neokapi/i18n-react/runtime";
import { useState, type ReactElement, type ReactNode } from "react";
import { Text, View } from "react-native";
import Animated, { FadeIn, FadeOut } from "react-native-reanimated";
import { useSafeAreaInsets } from "react-native-safe-area-context";
import { useCSSVariable } from "uniwind";

import { useDecisionLog, type DecisionPhase } from "../lib/decisions";
import { shortTime } from "../lib/format";
import { useOnline } from "../lib/online";
import { createShownData, ShownDataContext, useOldestShown } from "../lib/shownData";

/** Long enough that a connection lost for a moment shows nothing. */
const APPEARS_AFTER_MS = 800;

const WAITS = new Set<DecisionPhase>(["held", "queued", "undoing"]);

/** "Offline · updated 14:05 · 2 to send". */
export function useOfflineText(): string {
  const updatedAt = useOldestShown();
  const toSend = useDecisionLog().filter((e) => WAITS.has(e.phase)).length;
  const parts = [t("Offline")];
  if (updatedAt) {
    parts.push(t("updated {time}", { time: shortTime(updatedAt, activeLocale()) }));
  }
  if (toSend > 0) {
    parts.push(
      t("{count, plural, one {{count, number} to send} other {{count, number} to send}}", {
        count: toSend,
      }),
    );
  }
  return parts.join(" · ");
}

export function OfflineLine() {
  const online = useOnline();
  return online ? null : <Line />;
}

function Line() {
  const text = useOfflineText();
  // The bar with Undo has this place while a decision can still be taken back.
  const undo = useDecisionLog().some((e) => e.phase === "held");
  const insets = useSafeAreaInsets();
  const muted = useCSSVariable("--color-muted-foreground");
  if (undo) return null;
  return (
    <Animated.View
      testID="offline-line"
      entering={FadeIn.delay(APPEARS_AFTER_MS).duration(200)}
      exiting={FadeOut.duration(200)}
      pointerEvents="none"
      accessible
      accessibilityLiveRegion="polite"
      className="absolute right-0 left-0 items-center px-4"
      style={{ bottom: insets.bottom + 8 }}
    >
      <View className="bg-card border-border flex-row items-center gap-1.5 rounded-full border px-3 py-1.5">
        <Ionicons name="cloud-offline-outline" size={14} color={String(muted)} />
        <Text numberOfLines={1} className="text-muted-foreground shrink text-xs">
          {text}
        </Text>
      </View>
    </Animated.View>
  );
}

/** A screen with the offline line over it, and the times of the data it shows. */
export function OfflineFrame({ children, line = true }: { children: ReactNode; line?: boolean }) {
  const [shown] = useState(createShownData);
  return (
    <ShownDataContext value={shown}>
      <View collapsable={false} className="flex-1">
        {children}
        {line ? <OfflineLine /> : null}
      </View>
    </ShownDataContext>
  );
}

/** The `screenLayout` of a stack whose screens show the offline line. */
export function offlineLayout({ children }: { children: ReactElement }) {
  return <OfflineFrame>{children}</OfflineFrame>;
}
