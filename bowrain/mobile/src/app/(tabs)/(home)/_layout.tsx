// The Home tab: what waits and the workspaces, then a workspace's projects,
// then one project, and the project's activity with an entry's detail.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { offlineLayout } from "../../../components/OfflineLine";
import { tabRoot, useStackOptions } from "../../../components/stackOptions";

// A deep link to a project lands on top of the workspace list.
export const unstable_settings = { anchor: "workspaces" };

export default function HomeLayout() {
  return (
    <Stack screenOptions={useStackOptions()} screenLayout={offlineLayout}>
      <Stack.Screen name="workspaces" options={{ ...tabRoot, title: t("Home") }} />
      <Stack.Screen name="[ws]/index" options={{ title: t("Projects") }} />
      <Stack.Screen name="[ws]/[project]/index" options={{ title: t("Project") }} />
      <Stack.Screen name="[ws]/[project]/activity" options={{ title: t("Activity") }} />
      <Stack.Screen name="activity/[ws]/[project]/[entry]" options={{ title: t("Activity") }} />
      <Stack.Screen
        name="activity/[ws]/[project]/touched"
        options={{ title: t("What it touched") }}
      />
    </Stack>
  );
}
