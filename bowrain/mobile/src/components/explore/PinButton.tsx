// The Pin button on a block, a term or a feed item. It says whether the node
// is in any of the project's collections and opens the sheet that pins it to
// one, unpins it, or starts a new collection with it.
import type { ProjectScope, RelationSubject } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { router } from "expo-router";
import { Pressable, Text } from "react-native";
import { t } from "@neokapi/i18n-react/runtime";
import { useCSSVariable } from "uniwind";

import { refString } from "../../lib/explore";
import { collectionsHolding, usePinned } from "../../lib/pinned";

/** Opens the sheet that pins a node. */
export function openPinSheet(scope: ProjectScope, ref: RelationSubject) {
  router.push({
    pathname: "/[ws]/[project]/pin",
    params: {
      ws: scope.workspace,
      project: scope.project,
      ref: refString(ref),
      label: ref.label ?? "",
    },
  });
}

export function PinButton({
  scope,
  subject,
  compact = false,
}: {
  scope: ProjectScope;
  subject: RelationSubject;
  /** A smaller button, for a row of actions under a feed item. */
  compact?: boolean;
}) {
  const primary = String(useCSSVariable("--color-primary"));
  const pinned = usePinned(scope);
  const holding = collectionsHolding(pinned.data, subject);
  const on = holding.length > 0;
  return (
    <Pressable
      testID="pin-button"
      accessibilityRole="button"
      accessibilityState={{ selected: on }}
      accessibilityLabel={
        on
          ? t(
              "{count, plural, one {Pinned in {count} collection} other {Pinned in {count} collections}}",
              { count: holding.length },
            )
          : t("Pin")
      }
      onPress={() => openPinSheet(scope, subject)}
      className={`min-h-11 flex-row items-center gap-1.5 self-start rounded-full border px-3.5 active:opacity-70 ${
        on ? "border-primary bg-chip" : "border-border bg-card"
      }`}
    >
      <Ionicons name={on ? "pin" : "pin-outline"} size={compact ? 15 : 17} color={primary} />
      <Text className={`text-primary font-semibold ${compact ? "text-sm" : "text-base"}`}>
        {on ? t("Pinned") : t("Pin")}
      </Text>
    </Pressable>
  );
}
