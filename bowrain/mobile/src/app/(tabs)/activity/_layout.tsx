// The Activity tab: a project's feed, an entry's detail, and the sheet that
// picks the project.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { tabRoot, useStackOptions } from "../../../components/stackOptions";

export const unstable_settings = { anchor: "index" };

export default function ActivityLayout() {
  return (
    <Stack screenOptions={useStackOptions()}>
      <Stack.Screen name="index" options={{ ...tabRoot, title: t("Activity") }} />
      <Stack.Screen name="[ws]/[project]/[entry]" options={{ title: t("Activity") }} />
      <Stack.Screen name="[ws]/[project]/touched" options={{ title: t("What it touched") }} />
      <Stack.Screen
        name="pick"
        options={{
          headerShown: false,
          presentation: "formSheet",
          sheetAllowedDetents: [0.6, 1],
          sheetGrabberVisible: true,
        }}
      />
    </Stack>
  );
}
