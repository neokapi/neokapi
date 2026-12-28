// The workspaces that accept no decisions, above what waits there. The server sends
// them with the inbox (GET /auth/me/review), and rejects a decision in one of them.
// The line has the fact and no way to buy (lib/serverError.ts has the reason).
import type { ReadOnlyWorkspace } from "@neokapi/bowrain-client";
import Ionicons from "@expo/vector-icons/Ionicons";
import { t } from "@neokapi/i18n-react/runtime";
import { Text, View } from "react-native";
import { useCSSVariable } from "uniwind";

/** Why, as a sentence that starts with the name of the workspace. */
function readOnlyFact({ reason, workspace_name: name }: ReadOnlyWorkspace): string {
  switch (reason) {
    case "trial_ended":
      return t("{name} is read-only, because its trial has ended.", { name });
    case "no_subscription":
      return t("{name} is read-only, because it has no plan.", { name });
    default:
      return t("{name} is read-only, because its plan has ended.", { name });
  }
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
        {`${readOnlyFact(w)} ${t("You can still read everything.")}`}
      </Text>
    </View>
  ));
}
