// The Review tab: the suggestions and the translations waiting for the person
// across projects. A language opens its collections, and a collection opens
// its deck over the tabs.
import { Stack } from "expo-router";
import { t } from "@neokapi/i18n-react/runtime";

import { offlineLayout } from "../../../components/OfflineLine";
import { tabRoot, useStackOptions } from "../../../components/stackOptions";

export default function ReviewLayout() {
  return (
    <Stack screenOptions={useStackOptions()} screenLayout={offlineLayout}>
      <Stack.Screen name="index" options={{ ...tabRoot, title: t("Review") }} />
      <Stack.Screen name="[ws]/[project]/[locale]" options={{ title: t("Collections") }} />
    </Stack>
  );
}
