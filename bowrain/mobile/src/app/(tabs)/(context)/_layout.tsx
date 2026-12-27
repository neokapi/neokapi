// The Context tab: the project's map and its pinned collections, then a page
// for each thing opened from them (a place, a file, a block, a term, a voice
// profile), a block's document, the feed of a period opened from the time
// lens, a collection's items, and the preview of a change to a pinned term.
// Each page pushes onto this stack, so Back walks the trail in reverse.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { offlineLayout } from "../../../components/OfflineLine";
import { tabRoot, useStackOptions } from "../../../components/stackOptions";

export const unstable_settings = { anchor: "context" };

export default function ContextLayout() {
  return (
    <Stack screenOptions={useStackOptions()} screenLayout={offlineLayout}>
      <Stack.Screen name="context" options={{ ...tabRoot, title: t("Context") }} />
      <Stack.Screen name="explore/[ws]/[project]/node" options={{ title: "" }} />
      <Stack.Screen
        name="explore/[ws]/[project]/similar"
        options={{ title: t("More like this") }}
      />
      <Stack.Screen name="explore/[ws]/[project]/period" options={{ title: "" }} />
      <Stack.Screen name="explore/[ws]/[project]/document" options={{ title: t("Document") }} />
      <Stack.Screen name="pinned/[ws]/[project]/[cid]" options={{ title: "" }} />
      <Stack.Screen
        name="pinned/[ws]/[project]/preview"
        options={{ title: t("Preview a change") }}
      />
    </Stack>
  );
}
