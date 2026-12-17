// The Explore tab: the project map, then a page for each thing opened from it
// (a place, a file, a block, a term, a voice profile), a block's document,
// the feed of a period opened from the time lens, and the sheet that picks
// the project.
// Each page pushes onto this stack, so Back walks the trail in reverse.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { tabRoot, useStackOptions } from "../../../components/stackOptions";

export const unstable_settings = { anchor: "index" };

export default function ExploreLayout() {
  return (
    <Stack screenOptions={useStackOptions()}>
      <Stack.Screen name="index" options={{ ...tabRoot, title: t("Explore") }} />
      <Stack.Screen name="[ws]/[project]/node" options={{ title: "" }} />
      <Stack.Screen name="[ws]/[project]/similar" options={{ title: t("More like this") }} />
      <Stack.Screen name="[ws]/[project]/period" options={{ title: "" }} />
      <Stack.Screen name="[ws]/[project]/document" options={{ title: "" }} />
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
