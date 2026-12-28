// Why a workspace accepts no decisions, above what waits there. The server sends
// the workspaces with the inbox (GET /auth/me/review), and rejects a decision in
// one of them with the same reason. Subscribing is a matter of the web app, so the
// line has no button.
import type { ReadOnlyWorkspace } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { t } from "@neokapi/i18n-react/runtime";
import { Text, View } from "react-native";
import { useCSSVariable } from "uniwind";

/** Why, as a sentence that starts with the name of the workspace. */
export function readOnlyFact({ reason, workspace_name: name }: ReadOnlyWorkspace): string {
  switch (reason) {
    case "trial_ended":
      return t("{name} is read-only, because its trial has ended.", { name });
    case "subscription_ended":
      return t("{name} is read-only, because its subscription has ended.", { name });
    case "payment_failed":
      return t("{name} is read-only, because its last payment failed.", { name });
    default:
      return t("{name} is read-only, because it has no subscription.", { name });
  }
}

/** What the owner can do about it on the web. */
function remedy({ reason }: ReadOnlyWorkspace): string {
  return reason === "payment_failed"
    ? t("The owner can pay the open invoice in Bowrain on the web.")
    : t("The owner can subscribe in Bowrain on the web.");
}

export function ReadOnlyLines({ workspaces }: { workspaces?: ReadOnlyWorkspace[] }) {
  const muted = useCSSVariable("--color-muted-foreground");
  return workspaces?.map((w) => (
    <View
      key={w.workspace}
      testID={`read-only-${w.workspace}`}
      accessible
      className="mx-4 mb-4 flex-row items-start gap-2"
    >
      <Ionicons name="lock-closed-outline" size={16} color={String(muted)} />
      <Text className="text-muted-foreground flex-1 text-sm">
        {`${readOnlyFact(w)} ${remedy(w)}`}
      </Text>
    </View>
  ));
}
