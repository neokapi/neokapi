// The Home tab: workspaces, then a workspace's projects, then a project's
// languages. A language opens its deck over the tabs.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { AccountButton } from "../../../components/home/AccountButton";
import { tabRoot, useStackOptions } from "../../../components/stackOptions";

// A deep link to a project lands on top of the workspace list.
export const unstable_settings = { anchor: "workspaces" };

export default function HomeLayout() {
  return (
    <Stack screenOptions={useStackOptions()}>
      <Stack.Screen
        name="workspaces"
        options={{ ...tabRoot, title: t("Workspaces"), headerRight: () => <AccountButton /> }}
      />
      <Stack.Screen name="[ws]/index" options={{ title: t("Projects") }} />
      <Stack.Screen name="[ws]/[project]/index" options={{ title: t("Languages") }} />
    </Stack>
  );
}
