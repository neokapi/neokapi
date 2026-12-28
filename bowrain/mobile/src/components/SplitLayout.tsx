// A tab as a list beside its detail in a wide window, and as its stack alone in
// a narrow one. The stack is in the same place in both, so what is open in it
// stays open while the window is resized.
import Ionicons from "@expo/vector-icons/Ionicons";
import { t } from "@neokapi/i18n-react/runtime";
import { router, useSegments } from "expo-router";
import { useState, type ReactNode } from "react";
import { Platform, Pressable, Text, useWindowDimensions, View } from "react-native";
import { useSafeAreaInsets } from "react-native-safe-area-context";
import { useCSSVariable } from "uniwind";

import { isWide, listColumn } from "../lib/wide";
import { EmptyState } from "./home/parts";
import { OfflineFrame } from "./OfflineLine";
import { ListPane, Pane, type PanePart } from "./Pane";

const NO_PART: PanePart = { setPart: () => undefined };

export function SplitLayout({
  tab,
  root,
  list,
  children,
}: {
  /** The tab's route, and the route of its first screen where that has a name. */
  tab: "(home)" | "review" | "content" | "(context)";
  root?: string;
  list: ReactNode;
  children: ReactNode;
}) {
  const { width } = useWindowDimensions();
  const [shown, sharePart] = useState<PanePart>(NO_PART);
  const wide = isWide(width);
  const column = listColumn(width);
  const segments: readonly string[] = useSegments();
  // The segments are of the screen on view: this tab's, past its first one.
  const hasPage = segments[1] === tab && segments[2] !== root;
  return (
    <View collapsable={false} className="bg-background flex-1 flex-row">
      {wide ? (
        <View
          key="list"
          testID={`list-${tab.replace(/[()]/g, "")}`}
          collapsable={false}
          className="border-border border-r"
          style={{ width: column }}
        >
          <ListPane width={column} part={shown.part} setPart={shown.setPart} hasPage={hasPage}>
            {/* The detail beside it has the offline line. */}
            <OfflineFrame line={false}>{list}</OfflineFrame>
          </ListPane>
        </View>
      ) : null}
      <View key="detail" collapsable={false} className="flex-1">
        <Pane width={wide ? width - column : width} sharePart={sharePart}>
          {children}
        </Pane>
        {wide && DRAWS_BACK && hasPage ? <DetailBack /> : null}
      </View>
    </View>
  );
}

/**
 * An iPad puts the Back button of a stack in the row of its tab bar, and leaves
 * it out where the bar is in the way, as it is beside a list. So the detail has
 * a Back button of its own there, and the stack's is off (useDetailOptions).
 */
const DRAWS_BACK = Platform.OS === "ios";

/** The stack options of a detail, over the ones every stack has. */
export function useDetailOptions() {
  const { width } = useWindowDimensions();
  return isWide(width) && DRAWS_BACK ? { headerBackVisible: false } : {};
}

/** The middle of the title's row, below the status bar. */
const TITLE_ROW = 76;
const BACK_SIZE = 44;

function DetailBack() {
  const { top } = useSafeAreaInsets();
  const primary = String(useCSSVariable("--color-primary"));
  return (
    <Pressable
      testID="detail-back"
      accessibilityRole="button"
      accessibilityLabel={t("Back")}
      onPress={() => router.back()}
      className="bg-card border-border absolute left-3 items-center justify-center rounded-full border active:opacity-70"
      style={{ top: top + TITLE_ROW - BACK_SIZE / 2, width: BACK_SIZE, height: BACK_SIZE }}
    >
      <Ionicons name="chevron-back" size={22} color={primary} />
    </Pressable>
  );
}

/**
 * The name of the tab, at the top of a list pane. A pane has no header bar, so
 * the title keeps the room of one and stands level with the detail's.
 */
export function PaneTitle({ children }: { children: string }) {
  return (
    <Text
      accessibilityRole="header"
      // At a large text size the title is as large as the column allows.
      numberOfLines={1}
      adjustsFontSizeToFit
      className="text-foreground px-4 pt-14 pb-2 text-[34px] leading-10 font-bold"
    >
      {children}
    </Text>
  );
}

/** The detail before anything is opened in it. */
export function NothingOpen({
  icon,
  title,
}: {
  icon: "document-text-outline" | "map-outline";
  title: string;
}) {
  return (
    <View testID="nothing-open" className="bg-background flex-1 items-center justify-center">
      <EmptyState icon={icon} title={title} />
    </View>
  );
}
