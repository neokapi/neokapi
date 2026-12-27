// The Content tab: a project's documents and languages, and the document
// opened from the list or by a link to a place in it.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { offlineLayout } from "../../../components/OfflineLine";
import { tabRoot, useStackOptions } from "../../../components/stackOptions";

export const unstable_settings = { anchor: "index" };

export default function ContentLayout() {
  return (
    <Stack screenOptions={useStackOptions()} screenLayout={offlineLayout}>
      <Stack.Screen name="index" options={{ ...tabRoot, title: t("Content") }} />
      <Stack.Screen name="[ws]/[project]/document" options={{ title: t("Document") }} />
    </Stack>
  );
}
