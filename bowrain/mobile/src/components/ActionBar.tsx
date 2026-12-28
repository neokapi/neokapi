// A round button for every gesture, laid out the way the card moves: Reject on
// the left, Approve on the right, Fix between them, with Undo and Later
// smaller at the edges. A card the person wrote offers no Approve: the server
// refuses that approval under a separation-of-duties policy. In a read-only
// workspace the buttons that decide are shown and take no press.
import Ionicons from "@expo/vector-icons/Ionicons";
import type { ComponentProps } from "react";
import { Pressable, View } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { usePaneWidth } from "./Pane";
import type { SwipeAction } from "./SwipeCard";

type IconName = ComponentProps<typeof Ionicons>["name"];

/** The widths of the five buttons together, and the padding on both sides. */
const BUTTONS = 48 + 72 + 60 + 72 + 48;
const PADDING = 32;

/** The space between two buttons: less where the column has no room for 16. */
export function buttonGap(width: number): number {
  return Math.max(4, Math.min(16, Math.floor((width - PADDING - BUTTONS) / 4)));
}

const LIFT = "0px 6px 16px rgba(15, 23, 42, 0.12), 0px 1px 3px rgba(15, 23, 42, 0.08)";

function RoundButton({
  testID,
  icon,
  color,
  size,
  label,
  hint,
  disabled,
  onPress,
}: {
  testID: string;
  icon: IconName;
  color: string;
  size: "sm" | "md" | "lg";
  label: string;
  hint?: string;
  disabled?: boolean;
  onPress: () => void;
}) {
  const box = size === "lg" ? "h-18 w-18" : size === "md" ? "h-15 w-15" : "h-12 w-12";
  const glyph = size === "lg" ? 36 : size === "md" ? 28 : 22;
  return (
    <Pressable
      testID={testID}
      accessibilityRole="button"
      accessibilityLabel={label}
      accessibilityHint={hint}
      accessibilityState={{ disabled: !!disabled }}
      disabled={disabled}
      onPress={onPress}
      hitSlop={6}
      className={`bg-card border-border items-center justify-center rounded-full border active:scale-95 active:opacity-80 ${box} ${disabled ? "opacity-35" : ""}`}
      style={disabled ? undefined : { boxShadow: LIFT }}
    >
      <Ionicons name={icon} size={glyph} color={color} />
    </Pressable>
  );
}

/**
 * The height of the bar, while the first card loads. The card above it then has
 * its final height from the start.
 */
export function ActionBarSpace() {
  return <View testID="action-bar-space" className="h-23" />;
}

export function ActionBar({
  canApprove,
  canUndo,
  onAction,
  onUndo,
  canReject = true,
  showFix = true,
  readOnly = false,
  labels,
}: {
  canApprove: boolean;
  canUndo: boolean;
  onAction: (action: SwipeAction) => void;
  onUndo: () => void;
  /** Whether Reject is offered. Offered unless false. */
  canReject?: boolean;
  /** Whether the Fix button is shown. Shown unless false. */
  showFix?: boolean;
  /** The workspace accepts no changes, so no button decides. */
  readOnly?: boolean;
  /** Labels and hints in place of the translation deck's. */
  labels?: Partial<
    Record<"approve" | "approveHint" | "approveDenied" | "reject" | "rejectHint", string>
  >;
}) {
  const [approve, reject, corrective, muted] = useCSSVariable([
    "--color-approve",
    "--color-reject",
    "--color-corrective",
    "--color-muted-foreground",
  ]);
  const gap = buttonGap(usePaneWidth());
  const closed = readOnly ? t("This workspace is read-only.") : undefined;
  return (
    <View
      testID="action-bar"
      className="flex-row items-center justify-center px-4 pt-3 pb-2"
      style={{ gap }}
    >
      <RoundButton
        testID="undo"
        icon="arrow-undo"
        color={String(muted)}
        size="sm"
        label="Undo"
        hint="Takes back the last decision."
        disabled={!canUndo}
        onPress={onUndo}
      />
      <RoundButton
        testID="action-reject"
        icon="close"
        color={String(reject)}
        size="lg"
        label={labels?.reject ?? t("Reject")}
        hint={
          closed ??
          labels?.rejectHint ??
          t("Asks for a new draft, with a reason. Same as swiping left.")
        }
        disabled={!canReject || readOnly}
        onPress={() => onAction("reject")}
      />
      {showFix ? (
        <RoundButton
          testID="action-fix"
          icon="create-outline"
          color={String(corrective)}
          size="md"
          label="Fix"
          hint={closed ?? t("Opens the fix sheet to correct the translation.")}
          disabled={readOnly}
          onPress={() => onAction("fix")}
        />
      ) : null}
      <RoundButton
        testID="action-approve"
        icon="checkmark"
        color={String(approve)}
        size="lg"
        label={labels?.approve ?? t("Approve")}
        hint={
          closed ??
          (canApprove
            ? (labels?.approveHint ?? t("Approves the translation. Same as swiping right."))
            : (labels?.approveDenied ??
              t("You wrote this translation, so another reviewer approves it.")))
        }
        disabled={!canApprove || readOnly}
        onPress={() => onAction("approve")}
      />
      <RoundButton
        testID="action-later"
        icon="arrow-up"
        color={String(muted)}
        size="sm"
        label="Later"
        hint="Moves the card to the end of the deck. Same as swiping up."
        onPress={() => onAction("later")}
      />
    </View>
  );
}
