// The Pinned tab: the team's pinned collections in the last project opened, a
// collection's items, the preview of a change to a pinned term, and the sheet
// that picks the project.
import { Stack } from "expo-router";
import { useTranslation } from "react-i18next";

import { tabRoot, useStackOptions } from "../../../components/stackOptions";

export const unstable_settings = { anchor: "index" };

export default function PinnedLayout() {
  const { t } = useTranslation();
  return (
    <Stack screenOptions={useStackOptions()}>
      <Stack.Screen name="index" options={{ ...tabRoot, title: t("pinned.title") }} />
      <Stack.Screen name="[ws]/[project]/[cid]" options={{ title: "" }} />
      <Stack.Screen name="[ws]/[project]/preview" options={{ title: t("pinned.preview.title") }} />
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
