// The Pinned tab: the team's pinned collections in the last project opened, a
// collection's items, the preview of a change to a pinned term, and the sheet
// that picks the project.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { tabRoot, useStackOptions } from "../../../components/stackOptions";

export const unstable_settings = { anchor: "index" };

export default function PinnedLayout() {
  return (
    <Stack screenOptions={useStackOptions()}>
      <Stack.Screen name="index" options={{ ...tabRoot, title: t("Pinned") }} />
      <Stack.Screen name="[ws]/[project]/[cid]" options={{ title: "" }} />
      <Stack.Screen name="[ws]/[project]/preview" options={{ title: t("Preview a change") }} />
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
