// The Content tab: a project's documents and languages, and the document
// opened from the list or by a link to a place in it. In a wide window the
// lists stay beside the document.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { offlineLayout } from "../../../components/OfflineLine";
import { useWide } from "../../../components/Pane";
import { SplitLayout, useDetailOptions } from "../../../components/SplitLayout";
import { tabRoot, useStackOptions } from "../../../components/stackOptions";
import Content from "./index";

export const unstable_settings = { anchor: "index" };

export default function ContentLayout() {
  const wide = useWide();
  const options = { ...useStackOptions(), ...useDetailOptions() };
  return (
    <SplitLayout tab="content" list={<Content />}>
      <Stack screenOptions={options} screenLayout={offlineLayout}>
        <Stack.Screen
          name="index"
          options={wide ? { title: "" } : { ...tabRoot, title: t("Content") }}
        />
        <Stack.Screen name="[ws]/[project]/document" options={{ title: t("Document") }} />
      </Stack>
    </SplitLayout>
  );
}
